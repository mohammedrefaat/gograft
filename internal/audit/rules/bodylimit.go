package rules

import (
	"go/ast"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// BodyLimitAnalyzer flags unbounded io.ReadAll or json.NewDecoder reads of (*net/http.Request).Body
// inside functions that do not wrap the body with http.MaxBytesReader.
var BodyLimitAnalyzer = &analysis.Analyzer{
	Name:     "ga_bodylimit",
	Doc:      "detects unbounded reads of (*net/http.Request).Body without http.MaxBytesReader",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      runBodyLimit,
}

func runBodyLimit(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	insp.Preorder([]ast.Node{(*ast.FuncDecl)(nil), (*ast.FuncLit)(nil)}, func(n ast.Node) {
		var body *ast.BlockStmt
		switch fn := n.(type) {
		case *ast.FuncDecl:
			body = fn.Body
		case *ast.FuncLit:
			body = fn.Body
		}
		if body == nil || hasMaxBytesReader(pass.TypesInfo, body) {
			return
		}

		ast.Inspect(body, func(inner ast.Node) bool {
			if _, isLit := inner.(*ast.FuncLit); isLit && inner != body {
				return false
			}
			call, ok := inner.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			var callee string
			switch {
			case isPkgFuncCall(pass.TypesInfo, call, "io", "ReadAll"):
				callee = "io.ReadAll"
			case isPkgFuncCall(pass.TypesInfo, call, "encoding/json", "NewDecoder"):
				callee = "json.NewDecoder"
			default:
				return true
			}
			if isHTTPRequestBody(pass.TypesInfo, call.Args[0]) {
				pass.Reportf(call.Pos(), "%s: %s reads (*net/http.Request).Body without http.MaxBytesReader", RuleBodyLimit, callee)
			}
			return true
		})
	})
	return nil, nil
}

func hasMaxBytesReader(info *types.Info, body *ast.BlockStmt) bool {
	found := false
	ast.Inspect(body, func(n ast.Node) bool {
		if found {
			return false
		}
		call, ok := n.(*ast.CallExpr)
		if ok && isPkgFuncCall(info, call, "net/http", "MaxBytesReader") {
			found = true
			return false
		}
		return true
	})
	return found
}

func isHTTPRequestBody(info *types.Info, expr ast.Expr) bool {
	if info == nil {
		return false
	}
	sel, ok := expr.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "Body" {
		return false
	}
	return isTypeNamed(info.TypeOf(sel.X), "net/http", "Request")
}
