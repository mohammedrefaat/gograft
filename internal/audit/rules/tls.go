package rules

import (
	"crypto/tls"
	"go/ast"
	"go/constant"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// TLSAnalyzer flags insecure crypto/tls.Config literals (InsecureSkipVerify: true or MinVersion < TLS 1.2).
var TLSAnalyzer = &analysis.Analyzer{
	Name:     "ga_tls",
	Doc:      "detects tls.Config with InsecureSkipVerify: true or MinVersion below TLS 1.2",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      runTLS,
}

func runTLS(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	insp.Preorder([]ast.Node{(*ast.CompositeLit)(nil)}, func(n ast.Node) {
		lit := n.(*ast.CompositeLit)
		if pass.TypesInfo == nil || !isTypeNamed(pass.TypesInfo.TypeOf(lit), "crypto/tls", "Config") {
			return
		}
		for _, elt := range lit.Elts {
			kv, ok := elt.(*ast.KeyValueExpr)
			if !ok {
				continue
			}
			key, ok := kv.Key.(*ast.Ident)
			if !ok {
				continue
			}
			switch key.Name {
			case "InsecureSkipVerify":
				tv, ok := pass.TypesInfo.Types[kv.Value]
				if ok && tv.Value != nil && tv.Value.Kind() == constant.Bool && constant.BoolVal(tv.Value) {
					pass.Reportf(kv.Pos(), "%s: tls.Config sets InsecureSkipVerify to true", RuleTLS)
				}
			case "MinVersion":
				tv, ok := pass.TypesInfo.Types[kv.Value]
				if ok && tv.Value != nil && tv.Value.Kind() == constant.Int {
					if v, exact := constant.Uint64Val(tv.Value); exact && v < uint64(tls.VersionTLS12) {
						pass.Reportf(kv.Pos(), "%s: tls.Config sets MinVersion below tls.VersionTLS12", RuleTLS)
					}
				}
			}
		}
	})
	return nil, nil
}
