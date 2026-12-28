package profile

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/sandbox"
)

const maxCapturedErrBytes = 2048

type profilerExecOptions struct {
	workDir      string
	workspaceDir string
	cmdTokens    []string
	timeout      time.Duration
	allowNetwork bool
	envAllowlist []string
}

type execOutput struct {
	stdout     string
	stderr     string
	durationMS float64
}

func runSubprocess(ctx context.Context, workDir string, timeout time.Duration, binary string, args []string, extraEnv map[string]string, allowNetwork bool) (*execOutput, error) {
	execCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		execCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}

	cmd := exec.CommandContext(execCtx, binary, args...)
	cmd.Dir = workDir
	cmd.Env = buildProfilerEnv(extraEnv, allowNetwork)

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	start := time.Now()
	err := cmd.Run()
	elapsedMS := float64(time.Since(start)) / float64(time.Millisecond)

	if err != nil {
		if errors.Is(execCtx.Err(), context.DeadlineExceeded) && ctx.Err() == nil {
			return nil, fmt.Errorf("command %q timed out after %s", binary, timeout)
		}
		errTail := truncateSnippet(strings.TrimSpace(stderr.String()), maxCapturedErrBytes)
		if errTail == "" {
			errTail = truncateSnippet(strings.TrimSpace(stdout.String()), maxCapturedErrBytes)
		}
		if errTail != "" {
			return nil, fmt.Errorf("command %q failed: %w: %s", binary, err, errTail)
		}
		return nil, fmt.Errorf("command %q failed: %w", binary, err)
	}

	return &execOutput{
		stdout:     stdout.String(),
		stderr:     stderr.String(),
		durationMS: elapsedMS,
	}, nil
}

// buildProfilerEnv preserves toolchain environment variables required by python/node/go
// while applying best-effort proxy blocking when allowNetwork is false.
func buildProfilerEnv(extraEnv map[string]string, allowNetwork bool) []string {
	proxyKeys := map[string]bool{
		"HTTP_PROXY":  true,
		"HTTPS_PROXY": true,
		"ALL_PROXY":   true,
		"NO_PROXY":    true,
	}

	var env []string
	for _, entry := range os.Environ() {
		parts := strings.SplitN(entry, "=", 2)
		if len(parts) != 2 {
			continue
		}
		upper := strings.ToUpper(parts[0])
		if !allowNetwork && proxyKeys[upper] {
			continue
		}
		if _, overridden := extraEnv[parts[0]]; overridden {
			continue
		}
		env = append(env, entry)
	}

	if !allowNetwork {
		sink := sandbox.DefaultInvalidProxySink
		env = append(env,
			"HTTP_PROXY="+sink,
			"http_proxy="+sink,
			"HTTPS_PROXY="+sink,
			"https_proxy="+sink,
			"ALL_PROXY="+sink,
			"all_proxy="+sink,
			"NO_PROXY=",
			"no_proxy=",
		)
	}

	for k, v := range extraEnv {
		env = append(env, k+"="+v)
	}

	return env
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
