package audit_test

import (
	"context"
	"go/ast"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/packages"
)

type stubLoader struct {
	pkgs []*packages.Package
	err  error
}

func (s stubLoader) Load(context.Context, string, ...string) ([]*packages.Package, error) {
	return s.pkgs, s.err
}

type testsEnabledLoader struct{}

func (testsEnabledLoader) Load(ctx context.Context, dir string, patterns ...string) ([]*packages.Package, error) {
	return audit.PackagesLoader{Tests: true}.Load(ctx, dir, patterns...)
}

func TestRun_EmptyAnalyzersReturnsEmptyV2Report(t *testing.T) {
	report, err := audit.Run(context.Background(), audit.RunConfig{
		Dir:      t.TempDir(),
		Loader:   stubLoader{},
		Patterns: []string{"./..."},
	})
	require.NoError(t, err)
	assert.Equal(t, audit.SchemaVersion, report.SchemaVersion)
	assert.Equal(t, "v2", report.SchemaVersion)
	assert.NotNil(t, report.Findings)
	assert.NotNil(t, report.Suppressed)
	assert.Empty(t, report.Findings)
	assert.Empty(t, report.Suppressed)
	assert.Equal(t, 0, report.Summary.Total)
	assert.Nil(t, report.Summary.ByRule)
}

func TestRun_SkipTestsFiltersTestFileFindings(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/skiptests\n\ngo 1.27\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample.go"), []byte("package sample\n\nfunc Add(a, b int) int { return a + b }\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "sample_test.go"), []byte("package sample\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n"), 0644))

	fileAnalyzer := &analysis.Analyzer{
		Name: "test_file_scan",
		Doc:  "reports one diagnostic per analyzed file",
		Run: func(pass *analysis.Pass) (any, error) {
			for _, file := range pass.Files {
				pos := pass.Fset.Position(file.Pos())
				if pos.Filename == "" {
					continue
				}
				pass.Reportf(file.Pos(), "GA-TEST: scanned %s", filepath.Base(pos.Filename))
			}
			return nil, nil
		},
	}
	meta := map[string]audit.RuleMeta{
		"GA-TEST": {ID: "GA-TEST", Severity: audit.SeverityLow, Confidence: audit.ConfidenceHigh},
	}

	baseCfg := audit.RunConfig{
		Dir:       dir,
		Patterns:  []string{"./..."},
		Loader:    testsEnabledLoader{},
		Analyzers: []*analysis.Analyzer{fileAnalyzer},
		Metadata:  meta,
	}

	t.Run("skip tests enabled excludes test files", func(t *testing.T) {
		cfg := baseCfg
		cfg.SkipTests = true
		report, err := audit.Run(context.Background(), cfg)
		require.NoError(t, err)
		require.NotEmpty(t, report.Findings)
		for _, f := range report.Findings {
			assert.False(t, strings.HasSuffix(f.File, "_test.go"), "unexpected test finding in %s", f.File)
		}
		foundSample := false
		for _, f := range report.Findings {
			if f.File == "sample.go" {
				foundSample = true
			}
		}
		assert.True(t, foundSample, "non-test findings must still be reported")
	})

	t.Run("skip tests disabled includes test files", func(t *testing.T) {
		cfg := baseCfg
		cfg.SkipTests = false
		report, err := audit.Run(context.Background(), cfg)
		require.NoError(t, err)
		foundTest := false
		for _, f := range report.Findings {
			if strings.HasSuffix(f.File, "_test.go") {
				foundTest = true
			}
		}
		assert.True(t, foundTest, "test file findings must be reported when SkipTests is false")
	})
}

func TestRun_BrokenAndMissingPackageReturnsError(t *testing.T) {
	t.Run("broken syntax package", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/brokenpkg\n\ngo 1.27\n"), 0644))
		require.NoError(t, os.WriteFile(filepath.Join(dir, "broken.go"), []byte("package brokenpkg\n\nfunc Broken( {\n"), 0644))

		_, err := audit.Run(context.Background(), audit.RunConfig{
			Dir:      dir,
			Patterns: []string{"./..."},
			Analyzers: []*analysis.Analyzer{{
				Name: "noop",
				Doc:  "noop analyzer",
				Run: func(*analysis.Pass) (any, error) {
					return nil, nil
				},
			}},
		})
		require.Error(t, err)
	})

	t.Run("missing package pattern", func(t *testing.T) {
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/missingpkg\n\ngo 1.27\n"), 0644))

		_, err := audit.Run(context.Background(), audit.RunConfig{
			Dir:      dir,
			Patterns: []string{"./does-not-exist/..."},
			Analyzers: []*analysis.Analyzer{{
				Name: "noop",
				Doc:  "noop analyzer",
				Run: func(*analysis.Pass) (any, error) {
					return nil, nil
				},
			}},
		})
		require.Error(t, err)
	})
}

func TestRun_SuppressionCaseInsensitiveAndAdjacentLines(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/supedge\n\ngo 1.27\n"), 0644))
	src := `package supedge

func f() {
	//ga:ignore ga-test reviewed same rule case
	one()
	two() //ga:ignore GA-TEST reviewed same line
	//ga:ignore GA-TEST reviewed previous line
	three()
	//ga:ignore GA-TEST
	four()
}

func one()   {}
func two()   {}
func three() {}
func four()  {}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "supedge.go"), []byte(src), 0644))

	analyzer := &analysis.Analyzer{
		Name: "dummy",
		Doc:  "flags function calls",
		Run: func(pass *analysis.Pass) (any, error) {
			for _, file := range pass.Files {
				ast.Inspect(file, func(n ast.Node) bool {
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
		Analyzers: []*analysis.Analyzer{analyzer},
		Metadata: map[string]audit.RuleMeta{
			"GA-TEST": {ID: "GA-TEST", Severity: audit.SeverityMedium, Confidence: audit.ConfidenceHigh},
		},
	})
	require.NoError(t, err)
	require.Len(t, report.Findings, 1, "only reasonless directive must fail to suppress")
	assert.Contains(t, report.Findings[0].Message, "four")
	require.Len(t, report.Suppressed, 3)
}
