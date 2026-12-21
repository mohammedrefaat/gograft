package analyzers

import (
	"context"
	"fmt"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"golang.org/x/tools/go/analysis"
)

// All returns all custom quality gate analyzers.
func All() []*analysis.Analyzer {
	return []*analysis.Analyzer{
		HandlerPanicAnalyzer,
		GoroutineContextAnalyzer,
	}
}

// Diagnostic represents an issue reported by a custom analyzer.
type Diagnostic struct {
	Analyzer string `json:"analyzer"`
	Pos      string `json:"pos"`
	Message  string `json:"message"`
}

// CheckPackage inspects Go files in dir using the shared go/packages + go/analysis/checker
// driver in internal/audit and returns all diagnostics in deterministic order.
func CheckPackage(ctx context.Context, dir string, analyzers ...*analysis.Analyzer) ([]Diagnostic, error) {
	if len(analyzers) == 0 {
		analyzers = All()
	}

	report, err := audit.Run(ctx, audit.RunConfig{
		Dir:       dir,
		Patterns:  []string{"."},
		Analyzers: analyzers,
	})
	if err != nil {
		return nil, err
	}

	diagnostics := make([]Diagnostic, 0, len(report.Findings))
	for _, f := range report.Findings {
		diagnostics = append(diagnostics, Diagnostic{
			Analyzer: f.RuleID,
			Pos:      fmt.Sprintf("%s:%d:%d", f.File, f.Line, f.Col),
			Message:  f.Message,
		})
	}
	return diagnostics, nil
}
