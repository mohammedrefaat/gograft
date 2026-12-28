package profile

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/sandbox"
)

const maxCapturedErrBytes = 2048

const profileOutputPrefix = ".gograft-profile-"

type profilerExecOptions struct {
	workDir      string
	workspaceDir string
	cmdTokens    []string
	timeout      time.Duration
	allowNetwork bool
	envAllowlist []string
}

type sandboxExecOutput struct {
	stdout         string
	stderr         string
	durationMS     float64
	workingCopyDir string
	cleanup        func() error
}

var (
	goToolchainEnv = []string{
		"GOROOT", "GOPATH", "GOMODCACHE", "GOCACHE", "GOENV",
		"CGO_ENABLED", "CC", "CXX", "XDG_CACHE_HOME",
	}
	pythonToolchainEnv = []string{
		"PYTHONPATH", "PYTHONHOME", "VIRTUAL_ENV", "CONDA_PREFIX",
	}
	nodeToolchainEnv = []string{
		"NODE_PATH",
	}
)

func baseToolchainEnv() []string {
	vars := []string{"PATH", "HOME", "TMPDIR", "TEMP", "TMP", "LANG", "LC_ALL"}
	if runtime.GOOS == "windows" {
		vars = append(vars,
			"SystemRoot", "WINDIR", "COMSPEC", "PATHEXT",
			"USERPROFILE", "LOCALAPPDATA", "APPDATA",
			"ProgramFiles", "ProgramFiles(x86)", "ProgramData",
		)
	}
	return vars
}

func mergeEnvAllowlist(groups ...[]string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, group := range groups {
		for _, k := range group {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			key := k
			if runtime.GOOS == "windows" {
				key = strings.ToUpper(k)
			}
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, k)
		}
	}
	return out
}

func runSandboxed(ctx context.Context, sb sandbox.Runner, opts profilerExecOptions, binary string, args []string, extraEnv map[string]string, langEnv []string) (*sandboxExecOutput, error) {
	if sb == nil {
		sb = sandbox.New()
	}

	customEnv := make(map[string]string, len(extraEnv)+1)
	for k, v := range extraEnv {
		customEnv[k] = v
	}

	// Bubblewrap mounts $HOME read-only and a writable tmpfs at /tmp.
	// Ensure Go has a writable build cache path on Linux when invoked by absolute path.
	if runtime.GOOS == "linux" && baseBinaryStem(binary) == "go" {
		if _, has := customEnv["GOCACHE"]; !has {
			customEnv["GOCACHE"] = filepath.Join("/tmp", fmt.Sprintf("gograft-gocache-%d", os.Getuid()))
		}
	}

	cfg := sandbox.Config{
		Command:           binary,
		Args:              args,
		WorkingDir:        opts.workDir,
		AllowNetwork:      opts.allowNetwork,
		EnvAllowlist:      mergeEnvAllowlist(baseToolchainEnv(), langEnv, opts.envAllowlist),
		CustomEnv:         customEnv,
		TempWorkingCopy:   true,
		RetainWorkingCopy: true,
		Timeout:           opts.timeout,
	}

	res, err := sb.Run(ctx, cfg)
	cleanup := func() error { return nil }
	if res != nil && res.Cleanup != nil {
		cleanup = res.Cleanup
	}

	if err != nil {
		_ = cleanup()
		if errors.Is(err, sandbox.ErrTimeout) || (res != nil && res.TimedOut) {
			return nil, fmt.Errorf("command %q timed out after %s", binary, opts.timeout)
		}
		return nil, fmt.Errorf("command %q failed: %w", binary, err)
	}
	if res == nil {
		return nil, fmt.Errorf("command %q failed: sandbox returned nil result", binary)
	}
	if res.TimedOut {
		_ = cleanup()
		return nil, fmt.Errorf("command %q timed out after %s", binary, opts.timeout)
	}

	cleanedStderr := stripBestEffortBanner(res.Stderr)
	if res.ExitCode != 0 {
		_ = cleanup()
		errTail := truncateSnippet(strings.TrimSpace(cleanedStderr), maxCapturedErrBytes)
		if errTail == "" {
			errTail = truncateSnippet(strings.TrimSpace(res.Stdout), maxCapturedErrBytes)
		}
		if errTail != "" {
			return nil, fmt.Errorf("command %q exited with code %d: %s", binary, res.ExitCode, errTail)
		}
		return nil, fmt.Errorf("command %q exited with code %d", binary, res.ExitCode)
	}

	return &sandboxExecOutput{
		stdout:         res.Stdout,
		stderr:         cleanedStderr,
		durationMS:     float64(res.Duration) / float64(time.Millisecond),
		workingCopyDir: res.WorkingCopyDir,
		cleanup:        cleanup,
	}, nil
}

func runToolOnProfileFile(ctx context.Context, sb sandbox.Runner, profPath string, timeout time.Duration, binary string, buildArgs func(stagedName string) []string, langEnv []string) (*sandboxExecOutput, error) {
	stageDir, err := os.MkdirTemp("", "gograft-profile-parse-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp directory for profile parsing: %w", err)
	}
	defer os.RemoveAll(stageDir)

	stagedName := "input" + filepath.Ext(profPath)
	stagedPath := filepath.Join(stageDir, stagedName)
	if err := copyFileTo(profPath, stagedPath); err != nil {
		return nil, fmt.Errorf("failed to stage profile file %q: %w", profPath, err)
	}

	res, err := runSandboxed(ctx, sb, profilerExecOptions{
		workDir:      stageDir,
		workspaceDir: stageDir,
		timeout:      timeout,
		allowNetwork: false,
	}, binary, buildArgs(stagedName), nil, langEnv)
	if err != nil {
		return nil, err
	}
	return res, nil
}

func copyFileTo(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func generateProfileFilename(ext string) (string, error) {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return "", fmt.Errorf("failed to generate profile filename: %w", err)
	}
	return profileOutputPrefix + hex.EncodeToString(b[:]) + ext, nil
}

func locateProfileFile(workingCopyDir, relPath string, allowWalk bool) (string, error) {
	candidate := filepath.Join(workingCopyDir, filepath.FromSlash(relPath))
	if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
		return candidate, nil
	}
	if !allowWalk {
		return "", os.ErrNotExist
	}

	targetBase := filepath.Base(relPath)
	var found string
	_ = filepath.WalkDir(workingCopyDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() == targetBase {
			found = path
			return filepath.SkipAll
		}
		return nil
	})
	if found != "" {
		return found, nil
	}
	return "", os.ErrNotExist
}

func workspaceRelativeFromCopy(workingCopyDir, workspaceDir, workDir, targetFile string) (string, bool) {
	if rel, ok := isWithinDir(workingCopyDir, targetFile); ok {
		if workspaceDir != "" && workDir != "" && workDir != workspaceDir {
			if subRel, okSub := isWithinDir(workspaceDir, workDir); okSub && subRel != "." && subRel != "" {
				return filepath.ToSlash(filepath.Join(subRel, filepath.FromSlash(rel))), true
			}
		}
		return rel, true
	}
	if rel, ok := isWithinDir(workspaceDir, targetFile); ok {
		return rel, true
	}
	if workDir != workspaceDir {
		return isWithinDir(workDir, targetFile)
	}
	return "", false
}

func stripBestEffortBanner(stderr string) string {
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\r\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\r\n")
	}
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\n")
	}
	if stderr == sandbox.BestEffortWarning {
		return ""
	}
	return stderr
}

func truncateSnippet(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	return s[:maxBytes] + "...(truncated)"
}

func clampPercent(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return math.Round(v*100) / 100
}

func isWithinDir(baseDir, targetPath string) (string, bool) {
	if targetPath == "" || baseDir == "" {
		return "", false
	}
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", false
	}
	absTarget := targetPath
	if !filepath.IsAbs(absTarget) {
		absTarget = filepath.Join(absBase, absTarget)
	}
	absTarget, err = filepath.Abs(absTarget)
	if err != nil {
		return "", false
	}
	if rel, ok := relWithinDir(absBase, absTarget); ok {
		return rel, true
	}
	// Resolve symlinks (e.g. macOS /var -> /private/var) so paths reported by
	// runtimes like Node.js and Go pprof still match symlinked workspace roots.
	realBase, errBase := filepath.EvalSymlinks(absBase)
	realTarget, errTarget := filepath.EvalSymlinks(absTarget)
	if errBase != nil || errTarget != nil {
		return "", false
	}
	return relWithinDir(realBase, realTarget)
}

func relWithinDir(absBase, absTarget string) (string, bool) {
	if runtime.GOOS == "windows" {
		if !strings.EqualFold(filepath.VolumeName(absBase), filepath.VolumeName(absTarget)) {
			return "", false
		}
		rel, err := filepath.Rel(strings.ToLower(absBase), strings.ToLower(absTarget))
		if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			return "", false
		}
		// Preserve original casing from absTarget for display.
		if len(absTarget) >= len(absBase) && strings.EqualFold(absTarget[:len(absBase)], absBase) {
			trimmed := strings.TrimPrefix(absTarget[len(absBase):], string(filepath.Separator))
			if trimmed == "" {
				return ".", true
			}
			return filepath.ToSlash(trimmed), true
		}
		return filepath.ToSlash(rel), true
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	return filepath.ToSlash(rel), true
}

func baseBinaryStem(token string) string {
	base := strings.ToLower(filepath.Base(token))
	base = strings.TrimSuffix(base, ".exe")
	base = strings.TrimSuffix(base, ".cmd")
	base = strings.TrimSuffix(base, ".bat")
	return base
}

func purityReason(profiler string) string {
	return fmt.Sprintf("Measured via %s; static side-effect analysis not performed (heuristic)", profiler)
}
