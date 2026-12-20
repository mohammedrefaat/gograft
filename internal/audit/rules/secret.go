package rules

import (
	"go/ast"
	"go/token"
	"regexp"
	"strconv"
	"strings"

	"github.com/mohammedrefaat/gograft/internal/redactor"
	"golang.org/x/tools/go/analysis"
)

// SecretAnalyzer flags hardcoded secret string literals reusing internal/redactor.Detect
// as the single regex source of truth. Test files (*_test.go) are skipped.
var SecretAnalyzer = &analysis.Analyzer{
	Name: "ga_secret",
	Doc:  "detects hardcoded secret literals using internal/redactor.Detect",
	Run:  runSecret,
}

var (
	secretIdentRe  = regexp.MustCompile(`(?i)(?:^|_|[a-z0-9])(?:pass(?:word|wd)?|secret|token|api[_-]?key|private[_-]?key|client[_-]?secret)(?:$|_|[A-Z])|(?i)(?:password|passwd|secret|token|apikey|privatekey|clientsecret)$`)
	placeholderSet = []string{"changeme", "example", "placeholder", "your-", "your_", "todo", "dummy", "redacted", "test-secret", "fake"}
)

func runSecret(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		pos := pass.Fset.Position(file.Pos())
		if strings.HasSuffix(pos.Filename, "_test.go") {
			continue
		}

		reported := make(map[token.Pos]bool)
		checkNamed := func(lhsName string, rhs ast.Expr) {
			if lit, ok := rhs.(*ast.BasicLit); ok && lit.Kind == token.STRING {
				if checkSecretLit(pass, lhsName, lit, reported) {
					reported[lit.Pos()] = true
				}
			}
		}

		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for i := 0; i < len(node.Lhs) && i < len(node.Rhs); i++ {
					checkNamed(exprIdentName(node.Lhs[i]), node.Rhs[i])
				}
			case *ast.ValueSpec:
				for i := 0; i < len(node.Names) && i < len(node.Values); i++ {
					checkNamed(node.Names[i].Name, node.Values[i])
				}
			case *ast.KeyValueExpr:
				checkNamed(exprIdentName(node.Key), node.Value)
			case *ast.BasicLit:
				if node.Kind == token.STRING && !reported[node.Pos()] {
					if checkSecretFormatOnly(pass, node) {
						reported[node.Pos()] = true
					}
				}
			}
			return true
		})
	}
	return nil, nil
}

func checkSecretFormatOnly(pass *analysis.Pass, lit *ast.BasicLit) bool {
	val, err := strconv.Unquote(lit.Value)
	if err != nil || len(val) < 8 || isPlaceholder(val) {
		return false
	}
	for _, f := range redactor.Detect(val) {
		if f.Kind == redactor.KindEmail || f.Kind == redactor.KindCreditCard {
			continue
		}
		pass.Reportf(lit.Pos(), "%s: hardcoded %s literal detected", RuleSecret, f.Kind)
		return true
	}
	return false
}

func checkSecretLit(pass *analysis.Pass, lhsName string, lit *ast.BasicLit, reported map[token.Pos]bool) bool {
	if reported[lit.Pos()] {
		return false
	}
	val, err := strconv.Unquote(lit.Value)
	if err != nil || len(val) < 8 || isPlaceholder(val) {
		return false
	}

	// 1. Always check against shared redactor detectors (single regex source).
	if checkSecretFormatOnly(pass, lit) {
		return true
	}

	// 2. Check secret-named assignments with length floor >= 12.
	if lhsName != "" && len(val) >= 12 && secretIdentRe.MatchString(lhsName) {
		pass.Reportf(lit.Pos(), "%s: hardcoded credential literal assigned to %q", RuleSecret, lhsName)
		return true
	}
	return false
}

func exprIdentName(expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.Ident:
		return e.Name
	case *ast.SelectorExpr:
		return e.Sel.Name
	default:
		return ""
	}
}

func isPlaceholder(val string) bool {
	trimmed := strings.TrimSpace(val)
	if trimmed == "" {
		return true
	}
	// Complete placeholder wrapper forms: <...>, ${...}, {{...}}
	if (strings.HasPrefix(trimmed, "<") && strings.HasSuffix(trimmed, ">")) ||
		(strings.HasPrefix(trimmed, "${") && strings.HasSuffix(trimmed, "}")) ||
		(strings.HasPrefix(trimmed, "{{") && strings.HasSuffix(trimmed, "}}")) {
		return true
	}
	lower := strings.ToLower(trimmed)
	// Repeated single-character dummy strings like "xxxxxxxx"
	if strings.Trim(lower, "x") == "" || strings.Trim(lower, "*") == "" {
		return true
	}
	for _, p := range placeholderSet {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}
