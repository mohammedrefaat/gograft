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
		var nameIdx, startFlagIdx int
		switch {
		case isPkgFuncCall(pass.TypesInfo, call, "os/exec", "Command"):
			nameIdx, startFlagIdx = 0, 1
		case isPkgFuncCall(pass.TypesInfo, call, "os/exec", "CommandContext"):
			nameIdx, startFlagIdx = 1, 2
		default:
			return
		}
		if len(call.Args) <= startFlagIdx+1 {
			return
		}

		shellName, ok := constStringValue(pass.TypesInfo, call.Args[nameIdx])
		if !ok || !isShellBinary(shellName) {
			return
		}

		// Scan recognized shell options (e.g. bash -e -c "...") until we locate -c / /c / -Command.
		for i := startFlagIdx; i < len(call.Args)-1; i++ {
			flagVal, ok := constStringValue(pass.TypesInfo, call.Args[i])
			if !ok {
				break
			}
			if isShellCommandFlag(flagVal) {
				if !isConstantString(pass.TypesInfo, call.Args[i+1]) {
					pass.Reportf(call.Pos(), "%s: shell %s invoked with %s and non-constant command argument", RuleCMDI, shellName, flagVal)
				}
				return
			}
			if !strings.HasPrefix(flagVal, "-") && !strings.HasPrefix(flagVal, "/") {
				break
			}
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
