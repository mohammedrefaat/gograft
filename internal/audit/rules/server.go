package rules

import (
	"go/ast"
	"go/constant"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// ServerAnalyzer flags http.Server literals missing ReadHeaderTimeout and bare http.ListenAndServe calls.
var ServerAnalyzer = &analysis.Analyzer{
	Name:     "ga_server",
	Doc:      "detects http.Server without ReadHeaderTimeout and bare http.ListenAndServe calls",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      runServer,
}

func runServer(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	insp.Preorder([]ast.Node{(*ast.CompositeLit)(nil), (*ast.CallExpr)(nil)}, func(n ast.Node) {
		switch node := n.(type) {
		case *ast.CompositeLit:
			if pass.TypesInfo == nil || !isTypeNamed(pass.TypesInfo.TypeOf(node), "net/http", "Server") {
				return
			}
			hasTimeout := false
			zeroTimeout := false
			for _, elt := range node.Elts {
				kv, ok := elt.(*ast.KeyValueExpr)
				if !ok {
					continue
				}
				if key, ok := kv.Key.(*ast.Ident); ok && key.Name == "ReadHeaderTimeout" {
					hasTimeout = true
					if tv, ok := pass.TypesInfo.Types[kv.Value]; ok && tv.Value != nil && tv.Value.Kind() == constant.Int {
						if v, exact := constant.Int64Val(tv.Value); exact && v == 0 {
							zeroTimeout = true
						}
					}
					break
				}
			}
			if !hasTimeout {
				pass.Reportf(node.Pos(), "%s: http.Server composite literal missing ReadHeaderTimeout", RuleServer)
			} else if zeroTimeout {
				pass.Reportf(node.Pos(), "%s: http.Server composite literal sets ReadHeaderTimeout to 0", RuleServer)
			}
		case *ast.CallExpr:
			if isPkgFuncCall(pass.TypesInfo, node, "net/http", "ListenAndServe") {
				pass.Reportf(node.Pos(), "%s: bare http.ListenAndServe has no ReadHeaderTimeout", RuleServer)
			} else if isPkgFuncCall(pass.TypesInfo, node, "net/http", "ListenAndServeTLS") {
				pass.Reportf(node.Pos(), "%s: bare http.ListenAndServeTLS has no ReadHeaderTimeout", RuleServer)
			}
		}
	})
	return nil, nil
}
