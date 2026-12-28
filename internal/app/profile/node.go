package profile

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
)

type v8CPUProfile struct {
	Nodes      []v8ProfileNode `json:"nodes"`
	StartTime  int64           `json:"startTime"`
	EndTime    int64           `json:"endTime"`
	Samples    []int           `json:"samples"`
	TimeDeltas []int64         `json:"timeDeltas"`
}

type v8ProfileNode struct {
	ID        int         `json:"id"`
	CallFrame v8CallFrame `json:"callFrame"`
	HitCount  int64       `json:"hitCount"`
	Children  []int       `json:"children"`
}

type v8CallFrame struct {
	FunctionName string `json:"functionName"`
	ScriptID     string `json:"scriptId"`
	URL          string `json:"url"`
	LineNumber   int    `json:"lineNumber"`
	ColumnNumber int    `json:"columnNumber"`
}

func (p *DefaultProfilePort) profileNode(ctx context.Context, language string, opts profilerExecOptions) (*ProfileExecutionResult, error) {
	if len(opts.cmdTokens) == 0 {
		return nil, fmt.Errorf("%s profiling requires a target command", language)
	}

	nodeBin, targetArgs, err := resolveNodeBinaryAndArgs(opts.cmdTokens)
	if err != nil {
		return nil, err
	}
	if len(targetArgs) == 0 {
		return nil, fmt.Errorf("%s profiling requires an entry script argument", language)
	}

	profName, err := generateProfileFilename(".cpuprofile")
	if err != nil {
		return nil, err
	}
	nodeArgs := append([]string{
		"--cpu-prof",
		"--cpu-prof-dir=.",
		"--cpu-prof-name=" + profName,
	}, targetArgs...)

	execRes, err := runSandboxed(ctx, p.sb, p.warnWriter, true, opts, nodeBin, nodeArgs, nil, nodeToolchainEnv)
	if err != nil {
		return nil, fmt.Errorf("node cpuprofile execution failed: %w", err)
	}
	defer execRes.cleanup()

	profPath, err := locateProfileFile(execRes.workingCopyDir, profName, false)
	if err != nil {
		return nil, fmt.Errorf("node cpuprofile produced no valid output at %q: %w", profName, err)
	}
	data, err := readRegularProfileFile(execRes.workingCopyDir, profPath, maxProfileFileBytes)
	if err != nil {
		return nil, fmt.Errorf("node cpuprofile output %q rejected: %w", profName, err)
	}

	var prof v8CPUProfile
	if err := json.Unmarshal(data, &prof); err != nil {
		return nil, fmt.Errorf("failed to parse V8 cpuprofile JSON: %w", err)
	}

	candidates, totalDurationMS, err := buildNodeCandidatesWithRoots(prof, execRes.workingCopyDir, opts.workspaceDir, opts.workDir)
	if err != nil {
		return nil, err
	}
	if totalDurationMS <= 0 {
		totalDurationMS = execRes.durationMS
	}

	return &ProfileExecutionResult{
		Language:        language,
		Profiler:        "v8_cpuprofile",
		TotalDurationMS: totalDurationMS,
		Candidates:      candidates,
	}, nil
}

func resolveNodeBinaryAndArgs(tokens []string) (string, []string, error) {
	stem := baseBinaryStem(tokens[0])
	if stem == "node" || stem == "nodejs" {
		bin, err := exec.LookPath(tokens[0])
		if err != nil {
			if filepath.Base(tokens[0]) == tokens[0] {
				bin, err = exec.LookPath("node")
			}
			if err != nil {
				return "", nil, fmt.Errorf("node runtime not found: install Node.js and ensure 'node' is on PATH")
			}
		}
		return bin, tokens[1:], nil
	}

	bin, err := exec.LookPath("node")
	if err != nil {
		return "", nil, fmt.Errorf("node runtime not found: install Node.js and ensure 'node' is on PATH")
	}
	return bin, tokens, nil
}

func buildNodeCandidates(prof v8CPUProfile, workspaceDir, workDir string) ([]Candidate, float64, error) {
	return buildNodeCandidatesWithRoots(prof, workspaceDir, workspaceDir, workDir)
}

func buildNodeCandidatesWithRoots(prof v8CPUProfile, workingCopyDir, workspaceDir, workDir string) ([]Candidate, float64, error) {
	if len(prof.Nodes) == 0 {
		return nil, 0, fmt.Errorf("v8 cpuprofile produced no measured samples (0 functions)")
	}

	nodeByID := make(map[int]v8ProfileNode, len(prof.Nodes))
	parentByID := make(map[int]int, len(prof.Nodes))
	for _, n := range prof.Nodes {
		nodeByID[n.ID] = n
	}
	for _, n := range prof.Nodes {
		for _, childID := range n.Children {
			parentByID[childID] = n.ID
		}
	}

	selfWeight := make(map[int]float64, len(prof.Nodes))
	sampleHits := make(map[int]int64, len(prof.Nodes))

	if len(prof.Samples) > 0 && len(prof.Samples) == len(prof.TimeDeltas) {
		for i, nodeID := range prof.Samples {
			delta := prof.TimeDeltas[i]
			if delta < 0 {
				delta = 0
			}
			selfWeight[nodeID] += float64(delta)
			sampleHits[nodeID]++
		}
	} else {
		for _, n := range prof.Nodes {
			if n.HitCount > 0 {
				selfWeight[n.ID] = float64(n.HitCount)
				sampleHits[n.ID] = n.HitCount
			}
		}
	}

	var totalNonIdleWeight float64
	cumWeight := make(map[int]float64, len(prof.Nodes))
	for nodeID, w := range selfWeight {
		if w <= 0 {
			continue
		}
		node, ok := nodeByID[nodeID]
		if !ok || isV8MetaFrame(node.CallFrame) {
			continue
		}
		totalNonIdleWeight += w

		visited := make(map[int]bool)
		curr := nodeID
		for {
			if visited[curr] {
				break
			}
			visited[curr] = true
			cumWeight[curr] += w
			parent, hasParent := parentByID[curr]
			if !hasParent {
				break
			}
			curr = parent
		}
	}

	if totalNonIdleWeight <= 0 {
		return nil, 0, fmt.Errorf("v8 cpuprofile produced no measured non-idle samples (0 functions)")
	}

	type aggKey struct {
		fn   string
		file string
		line int
	}
	type aggVal struct {
		self   float64
		cum    float64
		hits   int64
		inProj bool
	}

	agg := make(map[aggKey]*aggVal)
	for _, n := range prof.Nodes {
		if isIgnoredNodeFrame(n.CallFrame) {
			continue
		}
		s := selfWeight[n.ID]
		c := cumWeight[n.ID]
		if s <= 0 && c <= 0 {
			continue
		}

		filePath := normalizeV8URL(n.CallFrame.URL)
		rel, inProj := workspaceRelativeFromCopy(workingCopyDir, workspaceDir, workDir, filePath)
		displayFile := filepath.ToSlash(filePath)
		if inProj {
			displayFile = rel
		}
		if displayFile == "" {
			displayFile = "<unknown>"
		}

		fnName := n.CallFrame.FunctionName
		if fnName == "" {
			fnName = "(anonymous)"
		}

		line := 0
		if n.CallFrame.LineNumber >= 0 && filePath != "" {
			line = n.CallFrame.LineNumber + 1
		}

		key := aggKey{fn: fnName, file: displayFile, line: line}
		v := agg[key]
		if v == nil {
			v = &aggVal{inProj: inProj}
			agg[key] = v
		}
		v.self += s
		v.cum += c
		if n.HitCount > 0 {
			v.hits += n.HitCount
		} else {
			v.hits += sampleHits[n.ID]
		}
	}

	var allEntries []struct {
		k aggKey
		v *aggVal
	}
	var projEntries []struct {
		k aggKey
		v *aggVal
	}
	for k, v := range agg {
		item := struct {
			k aggKey
			v *aggVal
		}{k: k, v: v}
		allEntries = append(allEntries, item)
		if v.inProj {
			projEntries = append(projEntries, item)
		}
	}

	selected := allEntries
	if len(projEntries) > 0 {
		selected = projEntries
	}
	if len(selected) == 0 {
		return nil, 0, fmt.Errorf("v8 cpuprofile produced no measured user function samples (0 functions)")
	}

	sort.Slice(selected, func(i, j int) bool {
		if selected[i].v.self != selected[j].v.self {
			return selected[i].v.self > selected[j].v.self
		}
		if selected[i].v.cum != selected[j].v.cum {
			return selected[i].v.cum > selected[j].v.cum
		}
		if selected[i].k.fn != selected[j].k.fn {
			return selected[i].k.fn < selected[j].k.fn
		}
		if selected[i].k.file != selected[j].k.file {
			return selected[i].k.file < selected[j].k.file
		}
		return selected[i].k.line < selected[j].k.line
	})

	candidates := make([]Candidate, 0, len(selected))
	for _, item := range selected {
		hits := item.v.hits
		if hits < 0 {
			hits = 0
		}
		candidates = append(candidates, Candidate{
			FunctionName:      item.k.fn,
			File:              item.k.file,
			Line:              item.k.line,
			SelfPercent:       clampPercent((item.v.self / totalNonIdleWeight) * 100.0),
			CumulativePercent: clampPercent((item.v.cum / totalNonIdleWeight) * 100.0),
			CallCount:         hits,
			IsPureHeuristic:   false,
			PurityReason:      purityReason("v8_cpuprofile"),
		})
	}

	var totalDurationMS float64
	if prof.EndTime > prof.StartTime {
		totalDurationMS = float64(prof.EndTime-prof.StartTime) / 1000.0
	}
	return candidates, totalDurationMS, nil
}

func isV8MetaFrame(cf v8CallFrame) bool {
	switch cf.FunctionName {
	case "(idle)", "(root)", "(program)", "(garbage collector)":
		return true
	}
	return false
}

func isIgnoredNodeFrame(cf v8CallFrame) bool {
	if isV8MetaFrame(cf) {
		return true
	}
	if strings.HasPrefix(cf.URL, "node:") || strings.HasPrefix(cf.URL, "internal/") {
		return true
	}
	return false
}

func normalizeV8URL(raw string) string {
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "file://") {
		u, err := url.Parse(raw)
		if err == nil {
			p := u.Path
			if runtime.GOOS == "windows" && len(p) >= 3 && p[0] == '/' && p[2] == ':' {
				p = p[1:]
			}
			return filepath.FromSlash(p)
		}
	}
	return raw
}
