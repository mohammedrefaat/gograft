package audit_test

import (
	"context"
	"go/ast"
	"go/types"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

func TestDriver_RealTypesInfoAndRequiresResultOf(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/test\n\ngo 1.27\n"), 0644))
	src := `package sample

import "database/sql"

func run(db *sql.DB) {
	_, _ = db.Query("SELECT 1")
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample.go"), []byte(src), 0644))

	sqlDBAnalyzer := &analysis.Analyzer{
		Name:     "test_sqldb",
		Doc:      "verifies pass.TypesInfo and inspect.Analyzer ResultOf work",
		Requires: []*analysis.Analyzer{inspect.Analyzer},
		Run: func(pass *analysis.Pass) (any, error) {
			insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
			insp.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
				call := n.(*ast.CallExpr)
				sel, ok := call.Fun.(*ast.SelectorExpr)
				if !ok || sel.Sel.Name != "Query" {
					return
				}
				tv := pass.TypesInfo.TypeOf(sel.X)
				if ptr, ok := tv.(*types.Pointer); ok {
					if named, ok := ptr.Elem().(*types.Named); ok {
						if named.Obj().Pkg() != nil && named.Obj().Pkg().Path() == "database/sql" && named.Obj().Name() == "DB" {
							pass.Reportf(call.Pos(), "GA-TEST: resolved *database/sql.DB.Query")
						}
					}
				}
			})
			return nil, nil
		},
	}

	report, err := audit.Run(context.Background(), audit.RunConfig{
		Dir:       dir,
		Patterns:  []string{"./..."},
		Analyzers: []*analysis.Analyzer{sqlDBAnalyzer},
		Metadata: map[string]audit.RuleMeta{
			"GA-TEST": {
				ID:         "GA-TEST",
				Severity:   audit.SeverityHigh,
				Confidence: audit.ConfidenceHigh,
				CWE:        "CWE-89",
			},
		},
	})
	require.NoError(t, err)
	require.Len(t, report.Findings, 1)
	assert.Equal(t, "GA-TEST", report.Findings[0].RuleID)
	assert.Equal(t, audit.SeverityHigh, report.Findings[0].Severity)
	assert.Equal(t, "sample.go", report.Findings[0].File)
	assert.Equal(t, 6, report.Findings[0].Line)
}

func TestDriver_SuppressionsRequireReason(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/sup\n\ngo 1.27\n"), 0644))
	src := `package sup

func f() {
	//ga:ignore GA-TEST
	unsuppressed()
	//ga:ignore GA-TEST verified safe literal
	suppressed()
	sameLine() //ga:ignore GA-TEST reviewed in PR-12
}

func unsuppressed() {}
func suppressed() {}
func sameLine() {}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sup.go"), []byte(src), 0644))

	dummyAnalyzer := &analysis.Analyzer{
		Name: "dummy",
		Doc:  "flags calls",
		Run: func(pass *analysis.Pass) (any, error) {
			for _, f := range pass.Files {
				ast.Inspect(f, func(n ast.Node) bool {
					call, ok := n.(*ast.CallExpr)
					if !ok {
						return true
					}
					if id, ok := call.Fun.(*ast.Ident); ok {
						pass.Reportf(call.Pos(), "GA-TEST: call to %s", id.Name)
					}
					return true
				})
			}
			return nil, nil
		},
	}

	report, err := audit.Run(context.Background(), audit.RunConfig{
		Dir:       dir,
		Patterns:  []string{"./..."},
		Analyzers: []*analysis.Analyzer{dummyAnalyzer},
		Metadata: map[string]audit.RuleMeta{
			"GA-TEST": {ID: "GA-TEST", Severity: audit.SeverityMedium, Confidence: audit.ConfidenceHigh},
		},
	})
	require.NoError(t, err)
	assert.Len(t, report.Findings, 1, "directive without reason must NOT suppress")
	assert.Contains(t, report.Findings[0].Message, "unsuppressed")
	require.Len(t, report.Suppressed, 2)
	assert.Equal(t, "verified safe literal", report.Suppressed[0].Reason)
	assert.Equal(t, "reviewed in PR-12", report.Suppressed[1].Reason)
	assert.Equal(t, 1, report.Summary.Total)
	assert.Equal(t, 2, report.Summary.Suppressed)
}

func TestSortFindings_Deterministic(t *testing.T) {
	findings := []audit.Finding{
		{File: "b.go", Line: 2, RuleID: "GA-TLS"},
		{File: "a.go", Line: 10, RuleID: "GA-SQLI"},
		{File: "a.go", Line: 2, RuleID: "GA-WEAKRAND"},
		{File: "a.go", Line: 2, RuleID: "GA-CMDI"},
	}
	audit.SortFindings(findings)
	assert.Equal(t, []string{"GA-CMDI", "GA-WEAKRAND", "GA-SQLI", "GA-TLS"}, []string{
		findings[0].RuleID, findings[1].RuleID, findings[2].RuleID, findings[3].RuleID,
	})
}
