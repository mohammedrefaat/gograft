package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/origrunner"
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// DefaultProfileTimeout is the default execution timeout for a profiling run.
const DefaultProfileTimeout = 30 * time.Second

// ProfileExecutionResult holds raw profiling results for a unit.
type ProfileExecutionResult struct {
	Language        string
	Profiler        string
	TotalDurationMS float64
	Candidates      []Candidate
}

// ProfilePort abstracts language detection, profiling execution, and report persistence.
type ProfilePort interface {
	DetectLanguage(ctx context.Context, dir, unitID string) (string, error)
	ProfileUnit(ctx context.Context, dir, unitID, language string, top int) (*ProfileExecutionResult, error)
	SaveReport(ctx context.Context, dir, unitID string, out *Output) error
}

// ProfileUnitWithOptionsPort is an optional extension of ProfilePort that accepts
// execution options such as Cmd, Cwd, Timeout, and ProfileFile.
type ProfileUnitWithOptionsPort interface {
	ProfileUnitWithOptions(ctx context.Context, opts RunOptions) (*ProfileExecutionResult, error)
}

// DefaultPortOption configures a DefaultProfilePort.
type DefaultPortOption func(*DefaultProfilePort)

// WithSandbox overrides the sandbox.Runner used to execute profiled workloads.
func WithSandbox(r sandbox.Runner) DefaultPortOption {
	return func(p *DefaultProfilePort) {
		if r != nil {
			p.sb = r
		}
	}
}

// WithWarningWriter overrides the writer receiving best-effort sandbox warnings (default: os.Stderr).
func WithWarningWriter(w io.Writer) DefaultPortOption {
	return func(p *DefaultProfilePort) {
		if w != nil {
			p.warnWriter = w
		}
	}
}

// DefaultProfilePort implements ProfilePort and ProfileUnitWithOptionsPort.
type DefaultProfilePort struct {
	sb         sandbox.Runner
	warnWriter io.Writer
}

// NewDefaultProfilePort creates a new DefaultProfilePort.
func NewDefaultProfilePort(opts ...DefaultPortOption) *DefaultProfilePort {
	p := &DefaultProfilePort{
		sb:         sandbox.New(),
		warnWriter: os.Stderr,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// DetectLanguage identifies the source programming language for the target unit.
func (p *DefaultProfilePort) DetectLanguage(ctx context.Context, dir, unitID string) (string, error) {
	store := state.NewStore(dir)
	if u, err := store.GetUnit(unitID); err == nil && u != nil {
		if lang, ok := u.Metadata["language"].(string); ok && lang != "" {
			return strings.ToLower(lang), nil
		}
		if u.PackagePath != "" {
			if strings.HasSuffix(u.PackagePath, ".py") {
				return "python", nil
			}
			if strings.HasSuffix(u.PackagePath, ".ts") || strings.HasSuffix(u.PackagePath, ".js") {
				return "typescript", nil
			}
			if strings.HasSuffix(u.PackagePath, ".go") {
				return "go", nil
			}
		}
	}

	if m, err := store.GetManifest(); err == nil && m != nil && m.SourceLanguage != "" {
		return strings.ToLower(m.SourceLanguage), nil
	}

	errFound := errors.New("language detected")
	detected := ""
	_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() {
			name := d.Name()
			if name == ".git" || name == ".gograft" || name == "node_modules" {
				return filepath.SkipDir
			}
			return nil
		}
		switch strings.ToLower(filepath.Ext(d.Name())) {
		case ".py":
			detected = "python"
			return errFound
		case ".ts", ".js":
			detected = "typescript"
			return errFound
		case ".go":
			detected = "go"
			return errFound
		}
		return nil
	})
	if detected != "" {
		return detected, nil
	}

	return "", fmt.Errorf("profiling not supported: unable to detect source language in %q", dir)
}

// ProfileUnit executes profiling using recorded unit metadata (no CLI overrides).
func (p *DefaultProfilePort) ProfileUnit(ctx context.Context, dir, unitID, language string, top int) (*ProfileExecutionResult, error) {
	return p.ProfileUnitWithOptions(ctx, RunOptions{
		Dir:      dir,
		UnitID:   unitID,
		Language: language,
		Top:      top,
	})
}

// ProfileUnitWithOptions executes a real profiler (cProfile, node --cpu-prof, or go pprof)
// for the specified language and options, failing closed whenever a required runtime,
// target command/profile file, or measured sample is missing.
func (p *DefaultProfilePort) ProfileUnitWithOptions(ctx context.Context, opts RunOptions) (*ProfileExecutionResult, error) {
	lang := strings.ToLower(strings.TrimSpace(opts.Language))
	switch lang {
	case "python", "py":
		lang = "python"
	case "typescript", "ts", "javascript", "js", "node":
		if lang == "ts" {
			lang = "typescript"
		} else if lang == "js" || lang == "node" {
			lang = "javascript"
		}
	case "go", "golang":
		lang = "go"
	default:
		return nil, fmt.Errorf("profiling is not supported for language %q", opts.Language)
	}

	if opts.ProfileFile != "" && lang != "go" {
		return nil, fmt.Errorf("profiling flag --profile-file is only supported for go, not %q", lang)
	}

	absDir, err := filepath.Abs(opts.Dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve workspace directory: %w", err)
	}

	// Go supports profiling an existing .pprof file directly without executing a command.
	if lang == "go" && opts.ProfileFile != "" {
		profPath := opts.ProfileFile
		if !filepath.IsAbs(profPath) {
			profPath = filepath.Join(absDir, profPath)
		}
		timeout := opts.Timeout
		if timeout <= 0 {
			timeout = DefaultProfileTimeout
		}
		return p.profileGoFile(ctx, absDir, profPath, timeout)
	}

	spec, err := resolveProfileSpec(absDir, opts)
	if err != nil {
		return nil, err
	}

	workDir, err := resolveWorkDir(absDir, spec.Cwd)
	if err != nil {
		return nil, err
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		if spec.TimeoutMS > 0 {
			timeout = time.Duration(spec.TimeoutMS) * time.Millisecond
		} else {
			timeout = DefaultProfileTimeout
		}
	}

	execOpts := profilerExecOptions{
		workDir:      workDir,
		workspaceDir: absDir,
		cmdTokens:    spec.Cmd,
		timeout:      timeout,
		allowNetwork: spec.AllowNetwork,
		envAllowlist: spec.EnvAllowlist,
	}

	switch lang {
	case "python":
		return p.profilePython(ctx, execOpts)
	case "typescript", "javascript":
		return p.profileNode(ctx, lang, execOpts)
	case "go":
		return p.profileGo(ctx, execOpts)
	default:
		return nil, fmt.Errorf("profiling is not supported for language %q", opts.Language)
	}
}

func resolveProfileSpec(absDir string, opts RunOptions) (*adapterkit.OriginalSpec, error) {
	store := state.NewStore(absDir)
	unit, err := store.GetUnit(opts.UnitID)
	if err != nil {
		unit = nil
	}

	overrides := origrunner.OverrideOptions{
		Cmd: opts.Cmd,
		Cwd: opts.Cwd,
	}

	if overrides.Cmd == "" && (unit == nil || unit.Original == nil) {
		return nil, fmt.Errorf("profiling is not supported without a target command: unit %q has no recorded original command; pass --cmd (or --profile-file for go)", opts.UnitID)
	}

	spec, err := origrunner.ResolveOriginalSpec(unit, overrides)
	if err != nil {
		return nil, err
	}
	if spec.Transport != adapterkit.OriginalTransportCLI {
		return nil, fmt.Errorf("profiling is not supported for %q transport on unit %q: pass a CLI entry command via --cmd (or --profile-file for go)", spec.Transport, opts.UnitID)
	}
	if len(spec.Cmd) == 0 {
		return nil, fmt.Errorf("profiling is not supported without a target command for unit %q", opts.UnitID)
	}
	return spec, nil
}

func resolveWorkDir(absRoot, cwd string) (string, error) {
	if cwd == "" || cwd == "." {
		return absRoot, nil
	}
	joined := filepath.Join(absRoot, filepath.FromSlash(cwd))
	absWork, err := filepath.Abs(joined)
	if err != nil {
		return "", fmt.Errorf("failed to resolve working directory %q: %w", cwd, err)
	}
	rel, err := filepath.Rel(absRoot, absWork)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("working directory %q escapes workspace root", cwd)
	}
	return absWork, nil
}

// SaveReport writes the profile report JSON to .gograft/reports/profile_<unit>.json.
func (p *DefaultProfilePort) SaveReport(ctx context.Context, dir, unitID string, out *Output) error {
	reportsDir := filepath.Join(dir, ".gograft", "reports")
	sanitized := strings.ReplaceAll(unitID, "/", "_")
	reportPath := filepath.Join(reportsDir, fmt.Sprintf("profile_%s.json", sanitized))
	if err := os.MkdirAll(filepath.Dir(reportPath), 0755); err != nil {
		return fmt.Errorf("failed to create reports dir: %w", err)
	}

	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal profile report: %w", err)
	}
	return redactor.WriteRedactedJSONFile(reportPath, data, 0644)
}
