package rules

import (
	"go/ast"
	"regexp"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// WeakRandAnalyzer flags math/rand (v1/v2) calls inside functions or vars whose names suggest secrets.
var WeakRandAnalyzer = &analysis.Analyzer{
	Name:     "ga_weakrand",
	Doc:      "detects math/rand usage in functions or variables whose names suggest security-sensitive values",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      runWeakRand,
}

var sensitiveNameRe = regexp.MustCompile(`(?i)token|secret|password|passwd|nonce|salt|session|otp|csrf|key`)

func runWeakRand(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	nodeFilter := []ast.Node{
		(*ast.FuncDecl)(nil),
		(*ast.ValueSpec)(nil),
	}
	insp.Preorder(nodeFilter, func(n ast.Node) {
		switch node := n.(type) {
		case *ast.FuncDecl:
			if node.Body == nil || !sensitiveNameRe.MatchString(node.Name.Name) {
				return
			}
			flagMathRandCalls(pass, node.Body, node.Name.Name)
		case *ast.ValueSpec:
			for i, name := range node.Names {
				if !sensitiveNameRe.MatchString(name.Name) {
					continue
				}
				if i < len(node.Values) {
					flagMathRandCalls(pass, node.Values[i], name.Name)
				}
			}
		}
	})
	return nil, nil
}

func flagMathRandCalls(pass *analysis.Pass, root ast.Node, contextName string) {
	ast.Inspect(root, func(n ast.Node) bool {
		call, ok := n.(*ast.CallExpr)
		if !ok {
			return true
		}
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok || pass.TypesInfo == nil {
			return true
		}
		obj := pass.TypesInfo.Uses[sel.Sel]
		if obj == nil || obj.Pkg() == nil {
			return true
		}
		pkgPath := obj.Pkg().Path()
		if pkgPath == "math/rand" || pkgPath == "math/rand/v2" {
			pass.Reportf(call.Pos(), "%s: %s.%s used in security-sensitive context %q", RuleWeakRand, pkgPath, sel.Sel.Name, contextName)
		}
		return true
	})
}
