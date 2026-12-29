//go:build linux

package sandbox

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

func isUnprivilegedUsernsDisabled() bool {
	if data, err := os.ReadFile("/proc/sys/kernel/unprivileged_userns_clone"); err == nil {
		if strings.TrimSpace(string(data)) == "0" {
			return true
		}
	}
	// On Ubuntu 24.04+/26.04+, AppArmor restricts unprivileged user namespaces
	// for unconfined binaries (e.g. direct Cloneflags from Go), causing runtimes
	// like Node.js/V8 to abort on startup, while bwrap ships with an explicit
	// AppArmor profile permitting userns.
	if os.Geteuid() != 0 {
		if data, err := os.ReadFile("/proc/sys/kernel/apparmor_restrict_unprivileged_userns"); err == nil {
			if strings.TrimSpace(string(data)) == "1" {
				return true
			}
		}
	}
	return false
}

func isPermissionOrNamespaceError(err error) bool {
	if errors.Is(err, syscall.EPERM) || errors.Is(err, syscall.EINVAL) {
		return true
	}
	errStr := strings.ToLower(err.Error())
	return strings.Contains(errStr, "operation not permitted") ||
		strings.Contains(errStr, "permission denied")
}

func (r *execRunner) runPlatform(ctx context.Context, cfg Config, workingDir string, stdoutWriter, stderrWriter io.Writer) (*Result, error) {
	// Try Tier 1: Linux Namespaces (if unprivileged userns clone is not disabled)
	if !isUnprivilegedUsernsDisabled() {
		res, err := r.runLinuxNamespaces(ctx, cfg, workingDir, stdoutWriter, stderrWriter)
		if err == nil || !isPermissionOrNamespaceError(err) {
			return res, err
		}
	}

	// Try Tier 1 Fallback: Bubblewrap (bwrap)
	if bwrapPath, err := exec.LookPath("bwrap"); err == nil && bwrapPath != "" {
		res, err := r.runBubblewrap(ctx, bwrapPath, cfg, workingDir, stdoutWriter, stderrWriter)
		if err == nil || !isPermissionOrNamespaceError(err) {
			return res, err
		}
	}

	// Fallback to Tier 2: Best-Effort mode
	return r.runBestEffortLinux(ctx, cfg, workingDir, stdoutWriter, stderrWriter)
}

func (r *execRunner) runLinuxNamespaces(ctx context.Context, cfg Config, workingDir string, stdoutWriter, stderrWriter io.Writer) (*Result, error) {
	res := &Result{
		IsolationMode: "namespaces",
	}

	env := r.buildEnv(cfg, false)

	cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
	cmd.Dir = workingDir
	cmd.Env = env
	cmd.Stdin = cfg.Stdin
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter

	// Do not pass CLONE_NEWPID without remounting /proc and using an init shim:
	// exec'ing a child directly as PID 1 with the host's /proc mounted causes
	// getpid() to disagree with /proc/self, crashing runtimes like Node.js/V8
	// during startup without actually hiding host PIDs.
	cloneFlags := uintptr(syscall.CLONE_NEWNS | syscall.CLONE_NEWIPC | syscall.CLONE_NEWUTS | syscall.CLONE_NEWUSER)
	if !cfg.AllowNetwork {
		cloneFlags |= syscall.CLONE_NEWNET
	}

	cmd.SysProcAttr = &syscall.SysProcAttr{
		Cloneflags: cloneFlags,
		UidMappings: []syscall.SysProcIDMap{
			{ContainerID: 0, HostID: os.Getuid(), Size: 1},
		},
		GidMappings: []syscall.SysProcIDMap{
			{ContainerID: 0, HostID: os.Getgid(), Size: 1},
		},
		Setpgid: true,
	}

	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	waitErr := cmd.Wait()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, ErrTimeout
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, waitErr
	}

	res.ExitCode = 0
	return res, nil
}

func (r *execRunner) runBubblewrap(ctx context.Context, bwrapPath string, cfg Config, workingDir string, stdoutWriter, stderrWriter io.Writer) (*Result, error) {
	// Mirror exec.Command semantics: fail before spawning bwrap when the target
	// command cannot be resolved, rather than letting bwrap exit with status 1.
	lookupCmd := cfg.Command
	if !filepath.IsAbs(lookupCmd) && strings.ContainsRune(lookupCmd, os.PathSeparator) && workingDir != "" {
		lookupCmd = filepath.Join(workingDir, lookupCmd)
	}
	if _, err := exec.LookPath(lookupCmd); err != nil {
		return nil, err
	}

	res := &Result{
		IsolationMode: "bubblewrap",
	}

	env := r.buildEnv(cfg, false)
	var bwrapGoCacheHost string
	if filepath.Base(cfg.Command) == "go" {
		// Bubblewrap mounts a fresh tmpfs at /tmp while $HOME is read-only.
		// Bind a dedicated per-UID cache directory so Go 1.27+ doesn't recompile
		// stdlib and `go tool pprof` from scratch on every sandbox invocation.
		const sandboxGoCache = "/tmp/go-build-cache"
		hostCache := filepath.Join(os.TempDir(), fmt.Sprintf("gograft-bwrap-gocache-%d", os.Getuid()))
		if err := os.MkdirAll(hostCache, 0700); err == nil {
			bwrapGoCacheHost = hostCache
		}
		hasGOCACHE := false
		for i, kv := range env {
			if strings.HasPrefix(kv, "GOCACHE=") {
				env[i] = "GOCACHE=" + sandboxGoCache
				hasGOCACHE = true
				break
			}
		}
		if !hasGOCACHE {
			env = append(env, "GOCACHE="+sandboxGoCache)
		}
	}

	bwrapArgs := []string{
		"--ro-bind", "/", "/",
		"--dev", "/dev",
		"--proc", "/proc",
		"--tmpfs", "/tmp",
	}

	if bwrapGoCacheHost != "" {
		bwrapArgs = append(bwrapArgs, "--bind", bwrapGoCacheHost, "/tmp/go-build-cache")
	}

	if !cfg.AllowNetwork {
		bwrapArgs = append(bwrapArgs, "--unshare-net")
	}

	if workingDir != "" {
		bwrapArgs = append(bwrapArgs, "--bind", workingDir, workingDir, "--chdir", workingDir)
	}

	// Because --tmpfs /tmp hides host /tmp entries outside workingDir, expose
	// an absolute command binary under /tmp (such as go test binaries or
	// compiled temp helpers) read-only so bwrap can exec it.
	if filepath.IsAbs(cfg.Command) {
		cleanCmd := filepath.Clean(cfg.Command)
		cleanWD := filepath.Clean(workingDir)
		inWorkingDir := workingDir != "" && (cleanCmd == cleanWD || strings.HasPrefix(cleanCmd, cleanWD+string(os.PathSeparator)))
		if strings.HasPrefix(cleanCmd, "/tmp/") && !inWorkingDir {
			bwrapArgs = append(bwrapArgs, "--ro-bind", cleanCmd, cleanCmd)
		}
	}

	bwrapArgs = append(bwrapArgs, "--", cfg.Command)
	bwrapArgs = append(bwrapArgs, cfg.Args...)

	cmd := exec.CommandContext(ctx, bwrapPath, bwrapArgs...)
	cmd.Env = env
	cmd.Stdin = cfg.Stdin
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter

	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}

	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	if err := cmd.Start(); err != nil {
		return nil, err
	}

	waitErr := cmd.Wait()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, ErrTimeout
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, waitErr
	}

	res.ExitCode = 0
	return res, nil
}

func (r *execRunner) runBestEffortLinux(ctx context.Context, cfg Config, workingDir string, stdoutWriter, stderrWriter io.Writer) (*Result, error) {
	res := &Result{
		IsolationMode: "best-effort",
		IsolationWarn: BestEffortWarning,
	}

	// Emit best-effort warning to host diagnostics without polluting captured child stderr.
	_, _ = fmt.Fprintln(os.Stderr, BestEffortWarning)

	env := r.buildEnv(cfg, true)

	cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
	cmd.Dir = workingDir
	cmd.Env = env
	cmd.Stdin = cfg.Stdin
	cmd.Stdout = stdoutWriter
	cmd.Stderr = stderrWriter

	cmd.SysProcAttr = &syscall.SysProcAttr{
		Setpgid: true,
	}

	cmd.Cancel = func() error {
		if cmd.Process != nil {
			_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
			return cmd.Process.Kill()
		}
		return nil
	}
	cmd.WaitDelay = 2 * time.Second

	if err := cmd.Start(); err != nil {
		return res, fmt.Errorf("failed to start process: %w", err)
	}

	waitErr := cmd.Wait()

	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		res.TimedOut = true
		res.ExitCode = -1
		return res, ErrTimeout
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			res.ExitCode = exitErr.ExitCode()
			return res, nil
		}
		return res, waitErr
	}

	res.ExitCode = 0
	return res, nil
}
