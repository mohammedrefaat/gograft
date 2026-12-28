package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

const pythonCProfileRunScript = `
import cProfile, os, runpy, sys
out_path = os.path.abspath(sys.argv[1])
args = sys.argv[2:]
pr = cProfile.Profile()
rc = 0
if args and args[0] == "-m":
    if len(args) < 2:
        sys.stderr.write("missing module name after -m\n")
        sys.exit(2)
    mod = args[1]
    sys.argv = [mod] + args[2:]
    pr.enable()
    try:
        runpy.run_module(mod, run_name="__main__", alter_sys=True)
    except SystemExit as e:
        rc = e.code if isinstance(e.code, int) else (0 if e.code is None else 1)
    finally:
        pr.disable()
        pr.dump_stats(out_path)
else:
    script = args[0]
    script_dir = os.path.dirname(os.path.abspath(script))
    if script_dir and script_dir not in sys.path:
        sys.path.insert(0, script_dir)
    sys.argv = args
    pr.enable()
    try:
        runpy.run_path(script, run_name="__main__")
    except SystemExit as e:
        rc = e.code if isinstance(e.code, int) else (0 if e.code is None else 1)
    finally:
        pr.disable()
        pr.dump_stats(out_path)
sys.exit(rc)
`

const pythonPstatsDumpScript = `
import json, pstats, sys
st = pstats.Stats(sys.argv[1])
entries = []
for (filename, lineno, funcname), (cc, nc, tt, ct, callers) in st.stats.items():
    entries.append({
        "func": funcname,
        "file": filename,
        "line": int(lineno),
        "ncalls": int(nc),
        "tottime": float(tt),
        "cumtime": float(ct),
    })
print(json.dumps({"total_time": float(st.total_tt), "entries": entries}))
`

type pythonPstatsReport struct {
	TotalTime float64             `json:"total_time"`
	Entries   []pythonPstatsEntry `json:"entries"`
}

type pythonPstatsEntry struct {
	Func    string  `json:"func"`
	File    string  `json:"file"`
	Line    int     `json:"line"`
	NCalls  int64   `json:"ncalls"`
	TotTime float64 `json:"tottime"`
	CumTime float64 `json:"cumtime"`
}

func (p *DefaultProfilePort) profilePython(ctx context.Context, opts profilerExecOptions) (*ProfileExecutionResult, error) {
	if len(opts.cmdTokens) == 0 {
		return nil, fmt.Errorf("python profiling requires a target command")
	}

	pyBin, targetArgs, err := resolvePythonBinaryAndArgs(opts.cmdTokens)
	if err != nil {
		return nil, err
	}
	if len(targetArgs) == 0 {
		return nil, fmt.Errorf("python profiling requires an entry script or module argument")
	}
	if targetArgs[0] == "-c" {
		return nil, fmt.Errorf("python cProfile does not support inline '-c' commands; provide a script path or '-m <module>'")
	}

	pstatsName, err := generateProfileFilename(".pstats")
	if err != nil {
		return nil, err
	}
	profileArgs := append([]string{"-c", pythonCProfileRunScript, pstatsName}, targetArgs...)

	execRes, err := runSandboxed(ctx, p.sb, p.warnWriter, true, opts, pyBin, profileArgs, nil, pythonToolchainEnv)
	if err != nil {
		return nil, fmt.Errorf("python cProfile execution failed: %w", err)
	}
	defer execRes.cleanup()

	pstatsPath, err := locateProfileFile(execRes.workingCopyDir, pstatsName, false)
	if err != nil {
		return nil, fmt.Errorf("python cProfile produced no valid profile output at %q: %w", pstatsName, err)
	}

	dumpRes, err := runToolOnProfileFile(ctx, p.sb, p.warnWriter, execRes.workingCopyDir, pstatsPath, opts.timeout, pyBin, func(stagedName string) []string {
		return []string{"-c", pythonPstatsDumpScript, stagedName}
	}, pythonToolchainEnv)
	if err != nil {
		return nil, fmt.Errorf("failed to parse python cProfile output: %w", err)
	}
	defer dumpRes.cleanup()

	var report pythonPstatsReport
	if err := json.Unmarshal([]byte(strings.TrimSpace(dumpRes.stdout)), &report); err != nil {
		return nil, fmt.Errorf("failed to decode python cProfile JSON: %w", err)
	}

	candidates, err := buildPythonCandidatesWithRoots(report, execRes.workingCopyDir, opts.workspaceDir, opts.workDir)
	if err != nil {
		return nil, err
	}

	durationMS := execRes.durationMS
	if report.TotalTime*1000 > durationMS {
		durationMS = report.TotalTime * 1000
	}

	return &ProfileExecutionResult{
		Language:        "python",
		Profiler:        "cProfile",
		TotalDurationMS: durationMS,
		Candidates:      candidates,
	}, nil
}

func resolvePythonBinaryAndArgs(tokens []string) (string, []string, error) {
	stem := baseBinaryStem(tokens[0])
	if stem == "python" || stem == "python3" || strings.HasPrefix(stem, "python3.") {
		bin, err := exec.LookPath(tokens[0])
		if err != nil {
			// Fall back to python3 then python only when caller wrote a bare alias.
			if filepath.Base(tokens[0]) == tokens[0] {
				bin, err = findPythonBinary()
			}
			if err != nil {
				return "", nil, err
			}
		}
		return bin, tokens[1:], nil
	}

	bin, err := findPythonBinary()
	if err != nil {
		return "", nil, err
	}
	return bin, tokens, nil
}

func findPythonBinary() (string, error) {
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		// Guard against the Windows Store python3 stub that exists on PATH but cannot execute Python.
		cmd := exec.Command(path, "--version")
		if err := cmd.Run(); err == nil {
			return path, nil
		}
	}
	return "", fmt.Errorf("python runtime not found: install python3 or python and ensure it is on PATH")
}

func buildPythonCandidates(report pythonPstatsReport, workspaceDir, workDir string) ([]Candidate, error) {
	return buildPythonCandidatesWithRoots(report, workspaceDir, workspaceDir, workDir)
}

func buildPythonCandidatesWithRoots(report pythonPstatsReport, workingCopyDir, workspaceDir, workDir string) ([]Candidate, error) {
	if report.TotalTime <= 0 || len(report.Entries) == 0 {
		return nil, fmt.Errorf("python cProfile produced no measured samples (0 functions)")
	}

	type scoredEntry struct {
		entry   pythonPstatsEntry
		display string
		inProj  bool
	}

	var allEntries []scoredEntry
	var projEntries []scoredEntry

	for _, e := range report.Entries {
		if isIgnoredPythonEntry(e) {
			continue
		}
		rel, ok := workspaceRelativeFromCopy(workingCopyDir, workspaceDir, workDir, e.File)
		display := filepath.ToSlash(e.File)
		if ok {
			display = rel
		}
		se := scoredEntry{entry: e, display: display, inProj: ok}
		allEntries = append(allEntries, se)
		if ok {
			projEntries = append(projEntries, se)
		}
	}

	selected := allEntries
	if len(projEntries) > 0 {
		selected = projEntries
	}
	if len(selected) == 0 {
		return nil, fmt.Errorf("python cProfile produced no measured functions (0 functions)")
	}

	// Deterministic sort by cumtime desc, then function name asc, file asc, line asc.
	sort.Slice(selected, func(i, j int) bool {
		if selected[i].entry.CumTime != selected[j].entry.CumTime {
			return selected[i].entry.CumTime > selected[j].entry.CumTime
		}
		if selected[i].entry.Func != selected[j].entry.Func {
			return selected[i].entry.Func < selected[j].entry.Func
		}
		if selected[i].display != selected[j].display {
			return selected[i].display < selected[j].display
		}
		return selected[i].entry.Line < selected[j].entry.Line
	})

	candidates := make([]Candidate, 0, len(selected))
	for _, se := range selected {
		ncalls := se.entry.NCalls
		if ncalls < 0 {
			ncalls = 0
		}
		line := se.entry.Line
		if line < 0 {
			line = 0
		}
		candidates = append(candidates, Candidate{
			FunctionName:      se.entry.Func,
			File:              se.display,
			Line:              line,
			SelfPercent:       clampPercent((se.entry.TotTime / report.TotalTime) * 100.0),
			CumulativePercent: clampPercent((se.entry.CumTime / report.TotalTime) * 100.0),
			CallCount:         ncalls,
			IsPureHeuristic:   false,
			PurityReason:      purityReason("cProfile"),
		})
	}

	return candidates, nil
}

func isIgnoredPythonEntry(e pythonPstatsEntry) bool {
	if e.File == "~" || e.File == "" {
		return true
	}
	if strings.HasPrefix(e.File, "<") && strings.HasSuffix(e.File, ">") {
		return true
	}
	base := strings.ToLower(filepath.Base(e.File))
	if base == "cprofile.py" || base == "profile.py" {
		return true
	}
	if e.Func == "<module>" && e.TotTime == 0 && e.NCalls <= 1 {
		// Still keep <module> only if no project functions exist? Actually skip pure wrapper noise only when trivial.
		return false
	}
	return false
}
