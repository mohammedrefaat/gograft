package audit

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/checker"
	"golang.org/x/tools/go/packages"
)

// DefaultLoadMode requests full syntax and type information so analysis passes
// receive real TypesInfo, Pkg, Imports, and ResultOf values.
const DefaultLoadMode = packages.NeedName |
	packages.NeedFiles |
	packages.NeedCompiledGoFiles |
	packages.NeedSyntax |
	packages.NeedTypes |
	packages.NeedTypesInfo |
	packages.NeedTypesSizes |
	packages.NeedImports |
	packages.NeedDeps

// PackagesLoader implements Loader using golang.org/x/tools/go/packages.
type PackagesLoader struct {
	Mode         packages.LoadMode
	Tests        bool
	Env          []string
	AllowNetwork bool
}

// Load loads Go packages matching patterns relative to dir.
func (l PackagesLoader) Load(ctx context.Context, dir string, patterns ...string) ([]*packages.Package, error) {
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("resolve directory %q: %w", dir, err)
	}

	mode := l.Mode
	if mode == 0 {
		mode = DefaultLoadMode
	}

	env := append([]string{}, l.Env...)
	if len(env) == 0 {
		env = os.Environ()
	}

	// Enforce no-network defaults unless the caller explicitly opts in (Execution Rule 3).
	if !l.AllowNetwork {
		env = append(env, "GOPROXY=off", "GOSUMDB=off", "GOTOOLCHAIN=local")
	}

	// If no go.mod exists in absDir or its ancestors, run in GOPATH/off mode so
	// standalone package directories (e.g. test fixtures) still load with full type info.
	if !hasGoMod(absDir) {
		env = append(env, "GO111MODULE=off")
	}

	cfg := &packages.Config{
		Context: ctx,
		Dir:     absDir,
		Mode:    mode,
		Tests:   l.Tests,
		Env:     env,
	}

	pkgs, err := packages.Load(cfg, patterns...)
	if err != nil {
		return nil, fmt.Errorf("load packages in %s: %w", absDir, err)
	}
	if len(pkgs) == 0 {
		return nil, fmt.Errorf("no packages matched patterns %v in %s", patterns, absDir)
	}

	var loadErrs []string
	for _, pkg := range pkgs {
		for _, e := range pkg.Errors {
			loadErrs = append(loadErrs, e.Error())
		}
	}
	if len(loadErrs) > 0 {
		return nil, fmt.Errorf("package load errors in %s: %s", absDir, strings.Join(loadErrs, "; "))
	}

	return pkgs, nil
}

// RunConfig configures an audit analysis run.
type RunConfig struct {
	Dir          string
	Patterns     []string
	Env          []string
	AllowNetwork bool
	Loader       Loader
	Analyzers    []*analysis.Analyzer
	Metadata     map[string]RuleMeta
	SkipTests    bool
}

// Run executes the configured analyzers via golang.org/x/tools/go/analysis/checker,
// applies //ga:ignore suppressions (requiring a non-empty reason), and returns a
// deterministically sorted Report.
func Run(ctx context.Context, cfg RunConfig) (Report, error) {
	if cfg.Dir == "" {
		cfg.Dir = "."
	}
	absDir, err := filepath.Abs(cfg.Dir)
	if err != nil {
		return Report{}, fmt.Errorf("resolve audit directory %q: %w", cfg.Dir, err)
	}

	loader := cfg.Loader
	if loader == nil {
		var env []string
		if len(cfg.Env) > 0 {
			env = append(os.Environ(), cfg.Env...)
		}
		loader = PackagesLoader{
			Tests:        !cfg.SkipTests,
			Env:          env,
			AllowNetwork: cfg.AllowNetwork,
		}
	}

	pkgs, err := loader.Load(ctx, absDir, cfg.Patterns...)
	if err != nil {
		return Report{}, err
	}

	if len(cfg.Analyzers) == 0 {
		return Report{
			SchemaVersion: SchemaVersion,
			Findings:      []Finding{},
			Suppressed:    []SuppressedFinding{},
			Summary:       BuildSummary(nil, nil),
		}, nil
	}

	graph, err := checker.Analyze(cfg.Analyzers, pkgs, &checker.Options{
		Sequential: true,
	})
	if err != nil {
		return Report{}, fmt.Errorf("run analysis checker: %w", err)
	}

	relPath := func(filename string) string {
		if filename == "" {
			return ""
		}
		if rel, err := filepath.Rel(absDir, filename); err == nil {
			return normalizeSlash(rel)
		}
		return normalizeSlash(filename)
	}

	// Collect suppressions from all analyzed root packages.
	suppressions := make(map[string]map[int][]Suppression)
	seenPkg := make(map[*packages.Package]bool)
	for _, pkg := range pkgs {
		if seenPkg[pkg] {
			continue
		}
		seenPkg[pkg] = true
		pkgSup := ParseSuppressions(pkg.Fset, pkg.Syntax, relPath)
		for file, byLine := range pkgSup {
			if suppressions[file] == nil {
				suppressions[file] = make(map[int][]Suppression)
			}
			for line, list := range byLine {
				suppressions[file][line] = append(suppressions[file][line], list...)
			}
		}
	}

	findings := make([]Finding, 0)
	suppressed := make([]SuppressedFinding, 0)

	for _, act := range graph.Roots {
		if act.Err != nil {
			return Report{}, fmt.Errorf("analyzer %s failed on %s: %w", act.Analyzer.Name, act.Package.PkgPath, act.Err)
		}
		meta := lookupRuleMeta(cfg.Metadata, act.Analyzer.Name)
		for _, diag := range act.Diagnostics {
			pos := act.Package.Fset.Position(diag.Pos)
			file := relPath(pos.Filename)
			if cfg.SkipTests && strings.HasSuffix(file, "_test.go") {
				continue
			}

			ruleID, message := splitRulePrefix(diag.Message, meta.ID, act.Analyzer.Name)
			ruleMeta := lookupRuleMeta(cfg.Metadata, ruleID)
			if ruleMeta.ID == "" {
				ruleMeta = meta
			}

			f := Finding{
				RuleID:     ruleID,
				Severity:   defaultSeverity(ruleMeta.Severity),
				Confidence: defaultConfidence(ruleMeta.Confidence),
				File:       file,
				Line:       pos.Line,
				Col:        pos.Column,
				Message:    message,
				FixHint:    ruleMeta.FixHint,
				CWE:        ruleMeta.CWE,
			}

			if sup, ok := matchSuppression(suppressions, f); ok {
				suppressed = append(suppressed, SuppressedFinding{
					Finding: f,
					Reason:  sup.Reason,
				})
				continue
			}
			findings = append(findings, f)
		}
	}

	SortFindings(findings)
	SortSuppressed(suppressed)

	return Report{
		SchemaVersion: SchemaVersion,
		Findings:      findings,
		Suppressed:    suppressed,
		Summary:       BuildSummary(findings, suppressed),
	}, nil
}

func lookupRuleMeta(metadata map[string]RuleMeta, key string) RuleMeta {
	if metadata == nil {
		return RuleMeta{}
	}
	if m, ok := metadata[key]; ok {
		return m
	}
	for _, m := range metadata {
		if strings.EqualFold(m.ID, key) {
			return m
		}
	}
	return RuleMeta{}
}

func splitRulePrefix(msg, metaID, analyzerName string) (string, string) {
	if strings.HasPrefix(msg, "GA-") {
		parts := strings.SplitN(msg, ":", 2)
		if len(parts) == 2 {
			return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
		}
	}
	if metaID != "" {
		return metaID, msg
	}
	return analyzerName, msg
}

func defaultSeverity(s Severity) Severity {
	if s == "" {
		return SeverityMedium
	}
	return s
}

func defaultConfidence(c Confidence) Confidence {
	if c == "" {
		return ConfidenceMedium
	}
	return c
}

func hasGoMod(dir string) bool {
	cur := dir
	for {
		if _, err := os.Stat(filepath.Join(cur, "go.mod")); err == nil {
			return true
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return false
		}
		cur = parent
	}
}
