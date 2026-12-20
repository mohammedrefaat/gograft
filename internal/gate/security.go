package gate

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/mohammedrefaat/gograft/internal/audit/rules"
)

// NewSecurityExecutor returns a CheckExecutor backed by internal/audit and the
// eight built-in Go security rules (ADR-006 / ADR-008).
// When enforce is false (v0.2.0 default), findings are reported as StatusAdvisory
// and do not block the full gate profile.
func NewSecurityExecutor(enforce, strict bool) CheckExecutor {
	return func(ctx context.Context, dir string, env []string) (string, []string, bool, error) {
		provider := rules.Provider()
		report, err := audit.Run(ctx, audit.RunConfig{
			Dir:       dir,
			Patterns:  resolveTargets(dir),
			Env:       env,
			Analyzers: provider.Analyzers,
			Metadata:  provider.Metadata,
			SkipTests: true,
		})
		if err != nil {
			return err.Error(), []string{err.Error()}, false, err
		}

		var buf bytes.Buffer
		_ = audit.ConsoleReporter{}.Report(&buf, report)
		out := buf.String()

		issues := make([]string, 0, len(report.Findings))
		for _, f := range report.Findings {
			issues = append(issues, fmt.Sprintf("%s:%d:%d [%s] %s: %s",
				f.File, f.Line, f.Col, f.RuleID, f.Severity, f.Message))
		}

		if len(report.Findings) == 0 {
			return out, nil, true, nil
		}

		if !enforce {
			return out, issues, true, ErrAdvisory
		}

		if report.HasBlockingFindings(strict) {
			return out, issues, false, nil
		}

		return out, issues, true, ErrAdvisory
	}
}

func defaultGosecExecutor(allowMissing bool) CheckExecutor {
	return func(ctx context.Context, dir string, env []string) (string, []string, bool, error) {
		bin, err := exec.LookPath("gosec")
		if err != nil {
			if allowMissing {
				return "gosec not installed (skipped)", nil, false, ErrSkipped
			}
			return "gosec executable not found in PATH", []string{"gosec not installed"}, false, err
		}
		targets := resolveTargets(dir)
		cmdArgs := append([]string{"-quiet"}, targets...)
		out, exitCode, runErr := runCmd(ctx, dir, env, bin, cmdArgs...)
		if exitCode == 0 {
			return out, nil, true, nil
		}
		return out, extractLines(out), false, runErr
	}
}
