package rules

import (
	"go/ast"
	"go/constant"
	"go/types"
	"path/filepath"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/passes/inspect"
	"golang.org/x/tools/go/ast/inspector"
)

// CMDIAnalyzer flags os/exec.Command/CommandContext invoking a shell with -c and non-constant script text.
var CMDIAnalyzer = &analysis.Analyzer{
	Name:     "ga_cmdi",
	Doc:      "detects shell command injection via os/exec with sh/bash/cmd/powershell -c and dynamic script arguments",
	Requires: []*analysis.Analyzer{inspect.Analyzer},
	Run:      runCMDI,
}

func runCMDI(pass *analysis.Pass) (any, error) {
	insp := pass.ResultOf[inspect.Analyzer].(*inspector.Inspector)
	insp.Preorder([]ast.Node{(*ast.CallExpr)(nil)}, func(n ast.Node) {
		call := n.(*ast.CallExpr)
		var nameIdx, flagIdx, scriptIdx int
		switch {
		case isPkgFuncCall(pass.TypesInfo, call, "os/exec", "Command"):
			nameIdx, flagIdx, scriptIdx = 0, 1, 2
		case isPkgFuncCall(pass.TypesInfo, call, "os/exec", "CommandContext"):
			nameIdx, flagIdx, scriptIdx = 1, 2, 3
		default:
			return
		}
		if len(call.Args) <= scriptIdx {
			return
		}

		shellName, ok := constStringValue(pass.TypesInfo, call.Args[nameIdx])
		if !ok || !isShellBinary(shellName) {
			return
		}
		flagVal, ok := constStringValue(pass.TypesInfo, call.Args[flagIdx])
		if !ok || !isShellCommandFlag(flagVal) {
			return
		}

		if !isConstantString(pass.TypesInfo, call.Args[scriptIdx]) {
			pass.Reportf(call.Pos(), "%s: shell %s invoked with %s and non-constant command argument", RuleCMDI, shellName, flagVal)
		}
	})
	return nil, nil
}

func constStringValue(info *types.Info, expr ast.Expr) (string, bool) {
	if info == nil {
		return "", false
	}
	tv, ok := info.Types[expr]
	if !ok || tv.Value == nil || tv.Value.Kind() != constant.String {
		return "", false
	}
	return constant.StringVal(tv.Value), true
}

func isShellBinary(name string) bool {
	base := strings.ToLower(filepath.Base(strings.ReplaceAll(name, "\\", "/")))
	base = strings.TrimSuffix(base, ".exe")
	switch base {
	case "sh", "bash", "cmd", "powershell", "pwsh":
		return true
	default:
		return false
	}
}

func isShellCommandFlag(flag string) bool {
	switch strings.ToLower(strings.TrimSpace(flag)) {
	case "-c", "/c", "-command":
		return true
	default:
		return false
	}
}
