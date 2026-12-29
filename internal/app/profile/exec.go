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

const (
	maxCapturedErrBytes       = 2048
	maxProfileFileBytes int64 = 128 << 20 // 128 MiB cap on workload-produced profile outputs
	profileOutputPrefix       = ".gograft-profile-"
)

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

func runSandboxed(ctx context.Context, sb sandbox.Runner, warnWriter io.Writer, emitWarn bool, opts profilerExecOptions, binary string, args []string, extraEnv map[string]string, langEnv []string) (*sandboxExecOutput, error) {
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

	var cleanedStderr, bannerWarn string
	if res != nil {
		cleanedStderr, bannerWarn = stripBestEffortBanner(res.Stderr)
		if emitWarn && !opts.allowNetwork {
			warn := res.IsolationWarn
			if warn == "" {
				warn = bannerWarn
			}
			if warn != "" {
				if warnWriter == nil {
					warnWriter = os.Stderr
				}
				_, _ = fmt.Fprintln(warnWriter, warn)
			}
		}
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

	if res.ExitCode != 0 {
		_ = cleanup()
		modeInfo := ""
		if res.IsolationMode != "" {
			modeInfo = fmt.Sprintf(" (sandbox=%s)", res.IsolationMode)
		}
		errTail := truncateSnippet(strings.TrimSpace(cleanedStderr), maxCapturedErrBytes)
		if errTail == "" {
			errTail = truncateSnippet(strings.TrimSpace(res.Stdout), maxCapturedErrBytes)
		}
		if errTail != "" {
			return nil, fmt.Errorf("command %q exited with code %d%s: %s", binary, res.ExitCode, modeInfo, errTail)
		}
		return nil, fmt.Errorf("command %q exited with code %d%s", binary, res.ExitCode, modeInfo)
	}

	return &sandboxExecOutput{
		stdout:         res.Stdout,
		stderr:         cleanedStderr,
		durationMS:     float64(res.Duration) / float64(time.Millisecond),
		workingCopyDir: res.WorkingCopyDir,
		cleanup:        cleanup,
	}, nil
}

// runToolOnProfileFile stages profPath into a fresh temp dir and invokes a parser tool
// inside sandbox.Runner with AllowNetwork=false. When sandboxWorkingCopyDir is non-empty
// (workload-produced output), profPath must be a contained, non-symlink regular file
// within maxProfileFileBytes.
func runToolOnProfileFile(ctx context.Context, sb sandbox.Runner, warnWriter io.Writer, sandboxWorkingCopyDir, profPath string, timeout time.Duration, binary string, buildArgs func(stagedName string) []string, langEnv []string) (*sandboxExecOutput, error) {
	requireNoSymlink := sandboxWorkingCopyDir != ""
	if requireNoSymlink {
		if _, err := ensureContainedRegularProfileFile(sandboxWorkingCopyDir, profPath, maxProfileFileBytes); err != nil {
			return nil, err
		}
	}

	stageDir, err := os.MkdirTemp("", "gograft-profile-parse-*")
	if err != nil {
		return nil, fmt.Errorf("failed to create temp directory for profile parsing: %w", err)
	}
	defer os.RemoveAll(stageDir)

	stagedName := "input" + filepath.Ext(profPath)
	stagedPath := filepath.Join(stageDir, stagedName)
	if err := copyFileTo(profPath, stagedPath, requireNoSymlink, maxProfileFileBytes); err != nil {
		return nil, fmt.Errorf("failed to stage profile file %q: %w", profPath, err)
	}

	res, err := runSandboxed(ctx, sb, warnWriter, false, profilerExecOptions{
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

func validateRegularProfileFile(path string, maxBytes int64) (os.FileInfo, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("profile output %q is not a regular file (mode %s)", path, info.Mode().Type())
	}
	if info.Size() <= 0 {
		return nil, fmt.Errorf("profile output %q is empty", path)
	}
	if maxBytes > 0 && info.Size() > maxBytes {
		return nil, fmt.Errorf("profile output %q exceeds maximum allowed size (%d > %d bytes)", path, info.Size(), maxBytes)
	}
	return info, nil
}

func ensureContainedRegularProfileFile(workingCopyDir, path string, maxBytes int64) (os.FileInfo, error) {
	info, err := validateRegularProfileFile(path, maxBytes)
	if err != nil {
		return nil, err
	}
	realBase, err := filepath.EvalSymlinks(workingCopyDir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve working copy directory: %w", err)
	}
	realPath, err := filepath.EvalSymlinks(path)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve profile output %q: %w", path, err)
	}
	if _, ok := relWithinDir(realBase, realPath); !ok {
		return nil, fmt.Errorf("profile output %q escapes working copy directory", path)
	}
	return info, nil
}

func readRegularProfileFile(workingCopyDir, path string, maxBytes int64) ([]byte, error) {
	if _, err := ensureContainedRegularProfileFile(workingCopyDir, path, maxBytes); err != nil {
		return nil, err
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	// Re-check on the open file descriptor to guard against TOCTOU swaps.
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("profile output %q is not a regular file (mode %s)", path, fi.Mode().Type())
	}
	if fi.Size() <= 0 {
		return nil, fmt.Errorf("profile output %q is empty", path)
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return nil, fmt.Errorf("profile output %q exceeds maximum allowed size (%d > %d bytes)", path, fi.Size(), maxBytes)
	}

	var reader io.Reader = f
	if maxBytes > 0 {
		reader = io.LimitReader(f, maxBytes+1)
	}
	data, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("profile output %q exceeds maximum allowed size (%d bytes)", path, maxBytes)
	}
	return data, nil
}

func copyFileTo(src, dst string, requireNoSymlink bool, maxBytes int64) error {
	var info os.FileInfo
	var err error
	if requireNoSymlink {
		_, err = validateRegularProfileFile(src, maxBytes)
	} else {
		info, err = os.Stat(src)
		if err == nil {
			if !info.Mode().IsRegular() {
				err = fmt.Errorf("profile file %q is not a regular file (mode %s)", src, info.Mode().Type())
			} else if info.Size() <= 0 {
				err = fmt.Errorf("profile file %q is empty", src)
			} else if maxBytes > 0 && info.Size() > maxBytes {
				err = fmt.Errorf("profile file %q exceeds maximum allowed size (%d > %d bytes)", src, info.Size(), maxBytes)
			}
		}
	}
	if err != nil {
		return err
	}

	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	fi, err := in.Stat()
	if err != nil {
		return err
	}
	if !fi.Mode().IsRegular() {
		return fmt.Errorf("profile file %q is not a regular file (mode %s)", src, fi.Mode().Type())
	}
	if maxBytes > 0 && fi.Size() > maxBytes {
		return fmt.Errorf("profile file %q exceeds maximum allowed size (%d > %d bytes)", src, fi.Size(), maxBytes)
	}

	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}

	var reader io.Reader = in
	if maxBytes > 0 {
		reader = io.LimitReader(in, maxBytes+1)
	}
	written, err := io.Copy(out, reader)
	if err != nil {
		_ = out.Close()
		return err
	}
	if maxBytes > 0 && written > maxBytes {
		_ = out.Close()
		_ = os.Remove(dst)
		return fmt.Errorf("profile file %q exceeds maximum allowed size (%d bytes)", src, maxBytes)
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
	if _, err := os.Lstat(candidate); err == nil {
		if _, err := ensureContainedRegularProfileFile(workingCopyDir, candidate, maxProfileFileBytes); err != nil {
			return "", err
		}
		return candidate, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if !allowWalk {
		return "", os.ErrNotExist
	}

	targetBase := filepath.Base(relPath)
	var found string
	var walkErr error
	_ = filepath.WalkDir(workingCopyDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if d.Name() != targetBase {
			return nil
		}
		if !d.Type().IsRegular() {
			walkErr = fmt.Errorf("profile output %q is not a regular file (mode %s)", path, d.Type())
			return filepath.SkipAll
		}
		if _, err := ensureContainedRegularProfileFile(workingCopyDir, path, maxProfileFileBytes); err != nil {
			walkErr = err
			return filepath.SkipAll
		}
		found = path
		return filepath.SkipAll
	})
	if walkErr != nil {
		return "", walkErr
	}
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

func stripBestEffortBanner(stderr string) (string, string) {
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\r\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\r\n"), sandbox.BestEffortWarning
	}
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\n"), sandbox.BestEffortWarning
	}
	if stderr == sandbox.BestEffortWarning {
		return "", sandbox.BestEffortWarning
	}
	return stderr, ""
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
