package rules

import (
	"go/ast"
	"go/types"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// SQLIAnalyzer flags database/sql, sqlx, and gorm queries constructed from non-constant strings.
var SQLIAnalyzer = &analysis.Analyzer{
	Name:     "ga_sqli",
	Doc:      "detects SQL queries built with fmt.Sprintf, string concatenation, or strings.Builder",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      runSQLI,
}

var sqlQueryArgIndex = map[string]int{
	"Query":           0,
	"QueryRow":        0,
	"Exec":            0,
	"Prepare":         0,
	"QueryContext":    1,
	"QueryRowContext": 1,
	"ExecContext":     1,
	"PrepareContext":  1,
}

func runSQLI(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	insp.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		sel, ok := call.Fun.(*ast.SelectorExpr)
		if !ok {
			return
		}
		methodName := sel.Sel.Name
		argIdx, ok := sqlArgIndex(pass.TypesInfo, sel.X, methodName)
		if !ok || argIdx >= len(call.Args) {
			return
		}

		arg := call.Args[argIdx]
		if isConstantString(pass.TypesInfo, arg) {
			return
		}
		if reason := dynamicQueryReason(pass.TypesInfo, arg); reason != "" {
			pass.Reportf(call.Pos(), "%s: SQL query passed to %s built dynamically (%s)", RuleSQLI, methodName, reason)
		}
	})
	return nil, nil
}

func sqlArgIndex(info *types.Info, recv ast.Expr, method string) (int, bool) {
	if info == nil {
		return 0, false
	}
	tv := info.TypeOf(recv)
	if tv == nil {
		return 0, false
	}
	if ptr, ok := tv.(*types.Pointer); ok {
		tv = ptr.Elem()
	}
	named, ok := tv.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return 0, false
	}
	pkgPath := named.Obj().Pkg().Path()
	typeName := named.Obj().Name()

	switch pkgPath {
	case "database/sql":
		if typeName == "DB" || typeName == "Tx" || typeName == "Conn" {
			idx, found := sqlQueryArgIndex[method]
			return idx, found
		}
	case "github.com/jmoiron/sqlx":
		if typeName == "DB" || typeName == "Tx" || typeName == "Conn" {
			if idx, found := sqlQueryArgIndex[method]; found {
				return idx, true
			}
			if method == "Get" || method == "Select" {
				return 1, true
			}
			if method == "GetContext" || method == "SelectContext" {
				return 2, true
			}
		}
	case "gorm.io/gorm":
		if typeName == "DB" && (method == "Raw" || method == "Exec") {
			return 0, true
		}
	}
	return 0, false
}

func isConstantString(info *types.Info, expr ast.Expr) bool {
	if info == nil {
		return false
	}
	tv, ok := info.Types[expr]
	return ok && tv.Value != nil
}

func dynamicQueryReason(info *types.Info, expr ast.Expr) string {
	switch e := expr.(type) {
	case *ast.CallExpr:
		if isPkgFuncCall(info, e, "fmt", "Sprintf") {
			return "fmt.Sprintf"
		}
		if sel, ok := e.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "String" {
			if isTypeNamed(info.TypeOf(sel.X), "strings", "Builder") {
				return "strings.Builder.String()"
			}
		}
	case *ast.BinaryExpr:
		if e.Op.String() == "+" && !isConstantString(info, e) {
			return "string concatenation"
		}
	case *ast.Ident:
		if e.Obj != nil {
			if assign, ok := e.Obj.Decl.(*ast.AssignStmt); ok && len(assign.Rhs) == 1 {
				return dynamicQueryReason(info, assign.Rhs[0])
			}
			if spec, ok := e.Obj.Decl.(*ast.ValueSpec); ok && len(spec.Values) == 1 {
				return dynamicQueryReason(info, spec.Values[0])
			}
		}
	}
	return ""
}

func isPkgFuncCall(info *types.Info, call *ast.CallExpr, pkgPath, funcName string) bool {
	sel, ok := call.Fun.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != funcName || info == nil {
		return false
	}
	pkgIdent, ok := sel.X.(*ast.Ident)
	if !ok {
		return false
	}
	if _, isPkgName := info.Uses[pkgIdent].(*types.PkgName); !isPkgName {
		return false
	}
	obj := info.Uses[sel.Sel]
	if obj == nil || obj.Pkg() == nil {
		return false
	}
	return obj.Pkg().Path() == pkgPath && obj.Name() == funcName
}

func isTypeNamed(t types.Type, pkgPath, typeName string) bool {
	if t == nil {
		return false
	}
	if ptr, ok := t.(*types.Pointer); ok {
		t = ptr.Elem()
	}
	named, ok := t.(*types.Named)
	if !ok || named.Obj() == nil || named.Obj().Pkg() == nil {
		return false
	}
	return strings.EqualFold(named.Obj().Pkg().Path(), pkgPath) && named.Obj().Name() == typeName
}
