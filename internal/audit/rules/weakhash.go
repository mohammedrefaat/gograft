package rules

import (
	"go/ast"
	"regexp"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// WeakHashAnalyzer flags crypto/md5 and crypto/sha1 usage when arguments suggest credentials.
var WeakHashAnalyzer = &analysis.Analyzer{
	Name:     "ga_weakhash",
	Doc:      "detects crypto/md5 and crypto/sha1 used for passwords, tokens, or secrets",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      runWeakHash,
}

var credentialArgRe = regexp.MustCompile(`(?i)password|passwd|pass|secret|token|credential|otp|pin`)

func runWeakHash(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	insp.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		var alg string
		switch {
		case isPkgFuncCall(pass.TypesInfo, call, "crypto/md5", "Sum"):
			alg = "md5.Sum"
		case isPkgFuncCall(pass.TypesInfo, call, "crypto/sha1", "Sum"):
			alg = "sha1.Sum"
		default:
			return
		}

		for _, arg := range call.Args {
			if exprMentionsCredential(arg) {
				pass.Reportf(call.Pos(), "%s: weak hash %s used on credential-like input", RuleWeakHash, alg)
				return
			}
		}
	})
	return nil, nil
}

func exprMentionsCredential(expr ast.Expr) bool {
	matched := false
	ast.Inspect(expr, func(n ast.Node) bool {
		if matched {
			return false
		}
		if id, ok := n.(*ast.Ident); ok && credentialArgRe.MatchString(id.Name) {
			matched = true
			return false
		}
		return true
	})
	return matched
}
