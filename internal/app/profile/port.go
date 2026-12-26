package profile

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/state"
)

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

// DefaultProfilePort implements ProfilePort.
type DefaultProfilePort struct{}

// NewDefaultProfilePort creates a new DefaultProfilePort.
func NewDefaultProfilePort() *DefaultProfilePort {
	return &DefaultProfilePort{}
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

// ProfileUnit executes profiling and extracts candidate functions.
// Real profiling runners are not yet wired for Go, TypeScript, or Python without a target command;
// fail closed with a clear "not supported" error rather than returning placeholder data.
func (p *DefaultProfilePort) ProfileUnit(ctx context.Context, dir, unitID, language string, top int) (*ProfileExecutionResult, error) {
	switch strings.ToLower(language) {
	case "typescript", "javascript", "node":
		return p.profileTypeScript(ctx, dir, unitID, top)
	case "go", "golang":
		return p.profileGo(ctx, dir, unitID, top)
	case "python":
		return p.profilePython(ctx, dir, unitID, top)
	default:
		return nil, fmt.Errorf("profiling is not supported for language %q", language)
	}
}

func (p *DefaultProfilePort) profilePython(ctx context.Context, dir, unitID string, top int) (*ProfileExecutionResult, error) {
	return nil, fmt.Errorf("profiling is not supported for python yet: real cProfile execution requires a target entry command (no fallback or placeholder data is returned)")
}

func (p *DefaultProfilePort) profileTypeScript(ctx context.Context, dir, unitID string, top int) (*ProfileExecutionResult, error) {
	return nil, fmt.Errorf("profiling is not supported for typescript yet: no real v8 cpuprofile runner is implemented")
}

func (p *DefaultProfilePort) profileGo(ctx context.Context, dir, unitID string, top int) (*ProfileExecutionResult, error) {
	return nil, fmt.Errorf("profiling is not supported for go yet: no real pprof runner is implemented")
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
