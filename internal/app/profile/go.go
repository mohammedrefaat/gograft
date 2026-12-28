package profile

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

var (
	pprofSampleLineRE  = regexp.MustCompile(`^\s*(\d+)\s+(\d+)\s*:\s*(.*)$`)
	pprofLocLineRE     = regexp.MustCompile(`^\s*(\d+):\s+\S+\s+(?:M=\d+\s+)?(.+)$`)
	pprofStartLineRE   = regexp.MustCompile(`\s+s=\d+$`)
	pprofFileLineColRE = regexp.MustCompile(`^(.*):(\d+):(\d+)$`)
	pprofFileLineRE    = regexp.MustCompile(`^(.*):(\d+)$`)
)

func (p *DefaultProfilePort) profileGo(ctx context.Context, opts profilerExecOptions) (*ProfileExecutionResult, error) {
	if len(opts.cmdTokens) == 0 {
		return nil, fmt.Errorf("go profiling requires a target command or --profile-file")
	}

	if _, err := exec.LookPath("go"); err != nil {
		return nil, fmt.Errorf("go runtime not found: install Go and ensure 'go' is on PATH")
	}

	defaultProfName, err := generateProfileFilename(".pprof")
	if err != nil {
		return nil, err
	}

	bin, args, profRelPath, usedDefault, err := prepareGoProfileCommand(opts.cmdTokens, opts.workDir, defaultProfName)
	if err != nil {
		return nil, err
	}

	extraEnv := map[string]string{
		"GOGRAFT_CPUPROFILE": profRelPath,
	}

	execRes, err := runSandboxed(ctx, p.sb, opts, bin, args, extraEnv, goToolchainEnv)
	if err != nil {
		return nil, fmt.Errorf("go profile execution failed: %w", err)
	}
	defer execRes.cleanup()

	profPath, err := locateProfileFile(execRes.workingCopyDir, profRelPath, usedDefault)
	if err != nil {
		return nil, fmt.Errorf("go command exited without producing a CPU profile at %q; use 'go test ...', include '-cpuprofile=<path>' or '{cpuprofile}', honor GOGRAFT_CPUPROFILE, or pass --profile-file", profRelPath)
	}
	info, err := os.Stat(profPath)
	if err != nil || info.Size() == 0 {
		return nil, fmt.Errorf("go command exited without producing a CPU profile at %q; use 'go test ...', include '-cpuprofile=<path>' or '{cpuprofile}', honor GOGRAFT_CPUPROFILE, or pass --profile-file", profRelPath)
	}

	res, err := p.profileGoFileWithRoots(ctx, execRes.workingCopyDir, opts.workspaceDir, opts.workDir, profPath, opts.timeout)
	if err != nil {
		return nil, err
	}
	if res.TotalDurationMS <= 0 {
		res.TotalDurationMS = execRes.durationMS
	}
	return res, nil
}

func (p *DefaultProfilePort) profileGoFile(ctx context.Context, workspaceDir, profPath string, timeout time.Duration) (*ProfileExecutionResult, error) {
	return p.profileGoFileWithRoots(ctx, workspaceDir, workspaceDir, workspaceDir, profPath, timeout)
}

func (p *DefaultProfilePort) profileGoFileWithRoots(ctx context.Context, workingCopyDir, workspaceDir, workDir, profPath string, timeout time.Duration) (*ProfileExecutionResult, error) {
	goBin, err := exec.LookPath("go")
	if err != nil {
		return nil, fmt.Errorf("go runtime not found: install Go and ensure 'go' is on PATH")
	}

	info, err := os.Stat(profPath)
	if err != nil {
		return nil, fmt.Errorf("go profile file %q not accessible: %w", profPath, err)
	}
	if info.Size() == 0 {
		return nil, fmt.Errorf("go profile file %q is empty", profPath)
	}

	rawRes, err := runToolOnProfileFile(ctx, p.sb, profPath, timeout, goBin, func(stagedName string) []string {
		return []string{"tool", "pprof", "-raw", stagedName}
	}, goToolchainEnv)
	if err != nil {
		return nil, fmt.Errorf("failed to parse go pprof file %q: %w", profPath, err)
	}
	defer rawRes.cleanup()

	candidates, durationMS, err := parsePprofRawWithRoots(rawRes.stdout, workingCopyDir, workspaceDir, workDir)
	if err != nil {
		return nil, err
	}

	return &ProfileExecutionResult{
		Language:        "go",
		Profiler:        "pprof",
		TotalDurationMS: durationMS,
		Candidates:      candidates,
	}, nil
}

func prepareGoProfileCommand(tokens []string, workDir, defaultProfName string) (string, []string, string, bool, error) {
	// Replace explicit {cpuprofile} placeholder anywhere in tokens.
	profRelPath := defaultProfName
	replaced := false
	usedDefault := true
	resolved := make([]string, len(tokens))
	for i, tok := range tokens {
		if strings.Contains(tok, "{cpuprofile}") {
			resolved[i] = strings.ReplaceAll(tok, "{cpuprofile}", defaultProfName)
			replaced = true
		} else {
			resolved[i] = tok
		}
	}

	// Detect explicit -cpuprofile=<path> or -cpuprofile <path>.
	if !replaced {
		for i, tok := range resolved {
			var explicit string
			var hasExplicit bool
			if strings.HasPrefix(tok, "-cpuprofile=") {
				explicit = strings.TrimPrefix(tok, "-cpuprofile=")
				hasExplicit = true
			} else if tok == "-cpuprofile" && i+1 < len(resolved) {
				explicit = resolved[i+1]
				hasExplicit = true
			}
			if hasExplicit {
				rel, ok := isWithinDir(workDir, explicit)
				if !ok || rel == "" {
					return "", nil, "", false, fmt.Errorf("profile output path %q must be within working directory %q", explicit, workDir)
				}
				profRelPath = rel
				if filepath.IsAbs(explicit) {
					if strings.HasPrefix(tok, "-cpuprofile=") {
						resolved[i] = "-cpuprofile=" + rel
					} else {
						resolved[i+1] = rel
					}
				}
				replaced = true
				usedDefault = false
				break
			}
		}
	}

	stem := baseBinaryStem(resolved[0])
	if stem == "go" {
		goBin, err := exec.LookPath(resolved[0])
		if err != nil {
			goBin, err = exec.LookPath("go")
			if err != nil {
				return "", nil, "", false, fmt.Errorf("go runtime not found: install Go and ensure 'go' is on PATH")
			}
		}
		args := resolved[1:]
		if !replaced && len(args) > 0 && args[0] == "test" {
			args = append([]string{"test", "-cpuprofile=" + defaultProfName}, args[1:]...)
		}
		return goBin, args, profRelPath, usedDefault, nil
	}

	if resolved[0] == "test" {
		goBin, err := exec.LookPath("go")
		if err != nil {
			return "", nil, "", false, fmt.Errorf("go runtime not found: install Go and ensure 'go' is on PATH")
		}
		args := resolved
		if !replaced {
			args = append([]string{"test", "-cpuprofile=" + defaultProfName}, resolved[1:]...)
		}
		return goBin, args, profRelPath, usedDefault, nil
	}

	bin, err := exec.LookPath(resolved[0])
	if err != nil {
		return "", nil, "", false, fmt.Errorf("go target binary %q not found: %w", resolved[0], err)
	}
	return bin, resolved[1:], profRelPath, usedDefault, nil
}

type pprofFrame struct {
	fn   string
	file string
	line int
}

func parsePprofRaw(raw, workspaceDir string) ([]Candidate, float64, error) {
	return parsePprofRawWithRoots(raw, workspaceDir, workspaceDir, workspaceDir)
}

func parsePprofRawWithRoots(raw, workingCopyDir, workspaceDir, workDir string) ([]Candidate, float64, error) {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")

	type rawSample struct {
		count int64
		value int64
		locs  []string
	}

	var (
		section    string
		samples    []rawSample
		locs       = make(map[string][]pprofFrame)
		lastLocID  string
		durationMS float64
	)

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "Duration:") {
			dStr := strings.TrimSpace(strings.TrimPrefix(trimmed, "Duration:"))
			if d, err := time.ParseDuration(dStr); err == nil {
				durationMS = float64(d) / float64(time.Millisecond)
			}
			continue
		}
		switch trimmed {
		case "Samples:":
			section = "samples"
			continue
		case "Locations":
			section = "locations"
			continue
		case "Mappings":
			section = "mappings"
			continue
		}

		switch section {
		case "samples":
			m := pprofSampleLineRE.FindStringSubmatch(line)
			if m == nil {
				continue
			}
			cnt, err1 := strconv.ParseInt(m[1], 10, 64)
			val, err2 := strconv.ParseInt(m[2], 10, 64)
			if err1 != nil || err2 != nil {
				continue
			}
			locIDs := strings.Fields(m[3])
			samples = append(samples, rawSample{count: cnt, value: val, locs: locIDs})

		case "locations":
			if m := pprofLocLineRE.FindStringSubmatch(line); m != nil {
				lastLocID = m[1]
				if f, ok := parsePprofFrame(m[2]); ok {
					locs[lastLocID] = append(locs[lastLocID], f)
				}
			} else if lastLocID != "" && (strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t")) {
				// Inlined frames attached to the previous location ID.
				if f, ok := parsePprofFrame(trimmed); ok {
					locs[lastLocID] = append(locs[lastLocID], f)
				}
			}
		}
	}

	if len(samples) == 0 {
		return nil, durationMS, fmt.Errorf("go pprof produced no measured samples (0 functions)")
	}

	type aggKey struct {
		fn   string
		file string
		line int
	}
	type aggVal struct {
		self   int64
		cum    int64
		count  int64
		inProj bool
	}

	agg := make(map[aggKey]*aggVal)
	var totalValue int64

	for _, s := range samples {
		weight := s.value
		if weight <= 0 {
			weight = s.count
		}
		if weight <= 0 {
			continue
		}
		totalValue += weight

		visited := make(map[aggKey]bool)
		first := true
		for _, locID := range s.locs {
			frames := locs[locID]
			for _, f := range frames {
				rel, inProj := workspaceRelativeFromCopy(workingCopyDir, workspaceDir, workDir, f.file)
				displayFile := filepath.ToSlash(f.file)
				if inProj {
					displayFile = rel
				}
				if displayFile == "" {
					displayFile = "<unknown>"
				}
				key := aggKey{fn: f.fn, file: displayFile, line: f.line}
				v := agg[key]
				if v == nil {
					v = &aggVal{inProj: inProj}
					agg[key] = v
				}
				if first {
					v.self += weight
					v.count += s.count
					first = false
				}
				if !visited[key] {
					visited[key] = true
					v.cum += weight
				}
			}
		}
	}

	if totalValue <= 0 || len(agg) == 0 {
		return nil, durationMS, fmt.Errorf("go pprof produced no measured functions (0 functions)")
	}

	type kv struct {
		k aggKey
		v *aggVal
	}
	var allEntries []kv
	var projEntries []kv
	var nonRuntimeEntries []kv

	for k, v := range agg {
		item := kv{k: k, v: v}
		allEntries = append(allEntries, item)
		if v.inProj {
			projEntries = append(projEntries, item)
		}
		if !isGoRuntimeFrame(k.fn, k.file) {
			nonRuntimeEntries = append(nonRuntimeEntries, item)
		}
	}

	selected := projEntries
	if len(selected) == 0 {
		selected = nonRuntimeEntries
	}
	if len(selected) == 0 {
		selected = allEntries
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
		cnt := item.v.count
		if cnt < 0 {
			cnt = 0
		}
		line := item.k.line
		if line < 0 {
			line = 0
		}
		candidates = append(candidates, Candidate{
			FunctionName:      item.k.fn,
			File:              item.k.file,
			Line:              line,
			SelfPercent:       clampPercent(float64(item.v.self) / float64(totalValue) * 100.0),
			CumulativePercent: clampPercent(float64(item.v.cum) / float64(totalValue) * 100.0),
			CallCount:         cnt,
			IsPureHeuristic:   false,
			PurityReason:      purityReason("pprof"),
		})
	}

	return candidates, durationMS, nil
}

func parsePprofFrame(rest string) (pprofFrame, bool) {
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return pprofFrame{}, false
	}
	// Format from `go tool pprof -raw`: "<func> <file>:<line> [s=<n>]" or "<func> <file>"
	idx := strings.IndexAny(rest, " \t")
	if idx < 0 {
		return pprofFrame{fn: rest}, true
	}
	fn := strings.TrimSpace(rest[:idx])
	filePart := strings.TrimSpace(rest[idx+1:])
	filePart = strings.TrimSpace(pprofStartLineRE.ReplaceAllString(filePart, ""))
	if m := pprofFileLineColRE.FindStringSubmatch(filePart); m != nil {
		line, _ := strconv.Atoi(m[2])
		return pprofFrame{
			fn:   fn,
			file: strings.TrimSpace(m[1]),
			line: line,
		}, true
	}
	if m := pprofFileLineRE.FindStringSubmatch(filePart); m != nil {
		line, _ := strconv.Atoi(m[2])
		return pprofFrame{
			fn:   fn,
			file: strings.TrimSpace(m[1]),
			line: line,
		}, true
	}
	return pprofFrame{fn: fn, file: filePart}, true
}

func isGoRuntimeFrame(fn, file string) bool {
	if fn == "" || file == "<autogenerated>" {
		return true
	}
	return strings.HasPrefix(fn, "runtime.") ||
		strings.HasPrefix(fn, "runtime/") ||
		strings.HasPrefix(fn, "testing.") ||
		strings.HasPrefix(fn, "internal/")
}
