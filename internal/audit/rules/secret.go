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
	secretIdentRe  = regexp.MustCompile(`(?i)(?:^|_)(?:pass(?:word|wd)?|secret|token|api[_-]?key|private[_-]?key|client[_-]?secret)(?:$|_)`)
	placeholderSet = []string{"changeme", "example", "placeholder", "your-", "your_", "todo", "xxx", "<", "${", "dummy", "redacted", "test-secret", "fake"}
)

func runSecret(pass *analysis.Pass) (any, error) {
	for _, file := range pass.Files {
		pos := pass.Fset.Position(file.Pos())
		if strings.HasSuffix(pos.Filename, "_test.go") {
			continue
		}

		ast.Inspect(file, func(n ast.Node) bool {
			switch node := n.(type) {
			case *ast.AssignStmt:
				for i := 0; i < len(node.Lhs) && i < len(node.Rhs); i++ {
					checkSecretExpr(pass, exprIdentName(node.Lhs[i]), node.Rhs[i])
				}
			case *ast.ValueSpec:
				for i := 0; i < len(node.Names) && i < len(node.Values); i++ {
					checkSecretExpr(pass, node.Names[i].Name, node.Values[i])
				}
			case *ast.KeyValueExpr:
				checkSecretExpr(pass, exprIdentName(node.Key), node.Value)
			}
			return true
		})
	}
	return nil, nil
}

func checkSecretExpr(pass *analysis.Pass, lhsName string, rhs ast.Expr) {
	lit, ok := rhs.(*ast.BasicLit)
	if !ok || lit.Kind != token.STRING {
		return
	}
	val, err := strconv.Unquote(lit.Value)
	if err != nil || len(val) < 8 || isPlaceholder(val) {
		return
	}

	// 1. Always check against shared redactor detectors (single regex source).
	for _, f := range redactor.Detect(val) {
		if f.Kind == redactor.KindEmail || f.Kind == redactor.KindCreditCard {
			continue
		}
		pass.Reportf(lit.Pos(), "%s: hardcoded %s literal detected", RuleSecret, f.Kind)
		return
	}

	// 2. Check secret-named assignments with length floor >= 12.
	if lhsName != "" && len(val) >= 12 && secretIdentRe.MatchString(lhsName) {
		pass.Reportf(lit.Pos(), "%s: hardcoded credential literal assigned to %q", RuleSecret, lhsName)
	}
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
	lower := strings.ToLower(strings.TrimSpace(val))
	for _, p := range placeholderSet {
		if strings.Contains(lower, p) {
			return true
		}
	}
	return false
}
