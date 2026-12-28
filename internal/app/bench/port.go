package bench

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	cliadapter "github.com/mohammedrefaat/gograft/adapters/application/cli"
	httpadapter "github.com/mohammedrefaat/gograft/adapters/application/http"
	"github.com/mohammedrefaat/gograft/internal/origrunner"
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// BenchExecutionRequest defines parameters for benchmark execution.
type BenchExecutionRequest struct {
	UnitID       string
	Iterations   int
	Warmup       int
	Target       string
	Dir          string
	Cases        []*adapterkit.Case
	OriginalCmd  string
	OriginalURL  string
	OriginalCwd  string
	EnvAllowlist []string
	AllowNetwork bool
}

// BenchExecutionResult contains measured metrics for the Go target and optional original target.
type BenchExecutionResult struct {
	Original    *LatencyPercentiles
	Go          GoBenchmarkMetrics
	Environment EnvironmentInfo
}

// BenchPort abstracts host environment inspection, workload loading, execution, and report persistence.
type BenchPort interface {
	GetEnvironment(ctx context.Context, dir, unitID string) (EnvironmentInfo, error)
	LoadWorkloadCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error)
	ExecuteBenchmark(ctx context.Context, req BenchExecutionRequest) (*BenchExecutionResult, error)
	SaveReport(ctx context.Context, dir, unitID string, out *Output) error
}

// DefaultPortOption configures a DefaultBenchPort.
type DefaultPortOption func(*DefaultBenchPort)

// WithOriginalRunner overrides the origrunner.Runner used to execute original units.
func WithOriginalRunner(r origrunner.Runner) DefaultPortOption {
	return func(p *DefaultBenchPort) {
		if r != nil {
			p.origRunner = r
		}
	}
}

// DefaultBenchPort implements BenchPort using local drivers, origrunner, host telemetry, and state store.
type DefaultBenchPort struct {
	origRunner origrunner.Runner
}

// NewDefaultBenchPort creates a new DefaultBenchPort.
func NewDefaultBenchPort(opts ...DefaultPortOption) *DefaultBenchPort {
	p := &DefaultBenchPort{
		origRunner: origrunner.New(),
	}
	for _, opt := range opts {
		if opt != nil {
			opt(p)
		}
	}
	return p
}

// GetEnvironment detects host hardware and runtime environment.
func (p *DefaultBenchPort) GetEnvironment(ctx context.Context, dir, unitID string) (EnvironmentInfo, error) {
	cores := runtime.NumCPU()
	if cores < 1 {
		cores = 1
	}

	cpuModel := detectCPUModel()
	osArch := fmt.Sprintf("%s/%s", runtime.GOOS, runtime.GOARCH)
	goVer := runtime.Version()

	origRuntime := "Legacy Runtime"
	store := state.NewStore(dir)
	if u, err := store.GetUnit(unitID); err == nil && u != nil {
		if u.Metadata != nil {
			if r, ok := u.Metadata["runtime"].(string); ok && r != "" {
				origRuntime = r
			}
		}
	}

	return EnvironmentInfo{
		CPUModel:        cpuModel,
		OS:              osArch,
		GoVersion:       goVer,
		OriginalRuntime: origRuntime,
		Cores:           cores,
	}, nil
}

func detectCPUModel() string {
	if procID := os.Getenv("PROCESSOR_IDENTIFIER"); procID != "" {
		return strings.TrimSpace(procID)
	}

	if runtime.GOOS == "windows" {
		cmd := exec.Command("wmic", "cpu", "get", "name")
		if out, err := cmd.Output(); err == nil {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) > 1 && strings.TrimSpace(lines[1]) != "" {
				return strings.TrimSpace(lines[1])
			}
		}
	} else if runtime.GOOS == "linux" {
		if data, err := os.ReadFile("/proc/cpuinfo"); err == nil {
			scanner := bufio.NewScanner(strings.NewReader(string(data)))
			for scanner.Scan() {
				line := scanner.Text()
				if strings.HasPrefix(line, "model name") {
					parts := strings.Split(line, ":")
					if len(parts) > 1 {
						return strings.TrimSpace(parts[1])
					}
				}
			}
		}
	} else if runtime.GOOS == "darwin" {
		cmd := exec.Command("sysctl", "-n", "machdep.cpu.brand_string")
		if out, err := cmd.Output(); err == nil {
			return strings.TrimSpace(string(out))
		}
	}

	return fmt.Sprintf("%s Processor (%d cores)", runtime.GOARCH, runtime.NumCPU())
}

// LoadWorkloadCases loads all recorded cases from .gograft/cases/<unit>.jsonl sorted by case_id.
// Fails closed if the cases file is missing, invalid, or contains zero cases.
func (p *DefaultBenchPort) LoadWorkloadCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
	casesPath := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	file, err := os.Open(casesPath)
	if err != nil && os.IsNotExist(err) {
		sanitized := strings.ReplaceAll(unitID, "/", "_")
		altPath := filepath.Join(dir, ".gograft", "cases", sanitized+".jsonl")
		if altFile, altErr := os.Open(altPath); altErr == nil {
			casesPath = altPath
			file = altFile
			err = nil
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			return nil, fmt.Errorf("no benchmark cases found for unit %q (expected %s): run 'gograft record --unit %s' first", unitID, casesPath, unitID)
		}
		return nil, fmt.Errorf("failed to open cases file: %w", err)
	}
	defer file.Close()

	var cases []*adapterkit.Case
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	lineNum := 0
	for scanner.Scan() {
		lineNum++
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var c adapterkit.Case
		if err := json.Unmarshal([]byte(line), &c); err != nil {
			return nil, fmt.Errorf("invalid case JSON in %s at line %d: %w", casesPath, lineNum, err)
		}
		cases = append(cases, &c)
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed reading cases file %s: %w", casesPath, err)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("no benchmark cases found for unit %q in %s", unitID, casesPath)
	}

	sort.SliceStable(cases, func(i, j int) bool {
		return cases[i].CaseID < cases[j].CaseID
	})
	return cases, nil
}

// ExecuteBenchmark runs all workload cases (sorted by case_id) against the Go target,
// and against the original implementation via origrunner when an original spec or override exists.
func (p *DefaultBenchPort) ExecuteBenchmark(ctx context.Context, req BenchExecutionRequest) (*BenchExecutionResult, error) {
	if req.Target == "" {
		return nil, fmt.Errorf("target is required")
	}
	if len(req.Cases) == 0 {
		return nil, fmt.Errorf("no benchmark workload cases available")
	}

	cases, err := sortCasesCopy(req.Cases)
	if err != nil {
		return nil, err
	}

	env, err := p.GetEnvironment(ctx, req.Dir, req.UnitID)
	if err != nil {
		return nil, err
	}

	driver, goTransport, err := p.resolveDriver(req.Target, req.AllowNetwork)
	if err != nil {
		return nil, err
	}
	defer driver.Close()

	origSpec, err := p.resolveOptionalOriginalSpec(req)
	if err != nil {
		return nil, err
	}
	if origSpec != nil {
		if origSpec.Transport != goTransport {
			return nil, fmt.Errorf("transport mismatch: Go target uses %q while original uses %q; both sides must use the same transport", goTransport, origSpec.Transport)
		}
		if env.OriginalRuntime == "Legacy Runtime" {
			if origSpec.Transport == adapterkit.OriginalTransportCLI && len(origSpec.Cmd) > 0 {
				env.OriginalRuntime = "cli:" + filepath.Base(origSpec.Cmd[0])
			} else {
				env.OriginalRuntime = string(origSpec.Transport)
			}
		}
	}

	iterations := req.Iterations
	if iterations <= 0 {
		iterations = 100
	}
	warmup := req.Warmup
	if warmup < 0 {
		warmup = 10
	}

	// 1. Warmup Go target across all cases in deterministic case_id order
	for i := 0; i < warmup; i++ {
		for _, tc := range cases {
			if _, err := driver.ExecuteCase(ctx, tc); err != nil {
				return nil, fmt.Errorf("benchmark warmup failed on iteration %d case %q: %w", i+1, tc.CaseID, err)
			}
		}
	}

	// 2. Measure Go target across all cases
	totalSamples := iterations * len(cases)
	goLatencies := make([]float64, 0, totalSamples)
	var mStart, mEnd runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&mStart)
	startGo := time.Now()

	for i := 0; i < iterations; i++ {
		for _, tc := range cases {
			iterStart := time.Now()
			if _, err := driver.ExecuteCase(ctx, tc); err != nil {
				return nil, fmt.Errorf("benchmark execution failed on iteration %d case %q: %w", i+1, tc.CaseID, err)
			}
			goLatencies = append(goLatencies, float64(time.Since(iterStart).Nanoseconds()))
		}
	}

	goDuration := time.Since(startGo)
	runtime.ReadMemStats(&mEnd)

	allocBytes := uint64(0)
	if mEnd.TotalAlloc >= mStart.TotalAlloc {
		allocBytes = mEnd.TotalAlloc - mStart.TotalAlloc
	}
	allocObjects := uint64(0)
	if mEnd.Mallocs >= mStart.Mallocs {
		allocObjects = mEnd.Mallocs - mStart.Mallocs
	}

	goPercentiles := calculatePercentiles(goLatencies, goDuration)
	goMetrics := GoBenchmarkMetrics{
		P50NS:            goPercentiles.P50NS,
		P95NS:            goPercentiles.P95NS,
		P99NS:            goPercentiles.P99NS,
		ThroughputOpsSec: goPercentiles.ThroughputOpsSec,
		MeanNS:           goPercentiles.MeanNS,
		AllocsPerOp:      allocObjects / uint64(len(goLatencies)),
		BytesPerOp:       allocBytes / uint64(len(goLatencies)),
	}

	// 3. Optionally benchmark original implementation via origrunner using the same transport and iterations
	var origMetrics *LatencyPercentiles
	if origSpec != nil {
		origRunner := p.origRunner
		if origRunner == nil {
			origRunner = origrunner.New()
		}
		runOpts := origrunner.RunOptions{
			WorkspaceRoot: req.Dir,
			AllowNetwork:  req.AllowNetwork,
		}

		for i := 0; i < warmup; i++ {
			for _, tc := range cases {
				res, err := origRunner.Run(ctx, origSpec, tc.Input, runOpts)
				if err != nil {
					return nil, fmt.Errorf("original benchmark warmup failed on iteration %d case %q: %w", i+1, tc.CaseID, err)
				}
				if res == nil {
					return nil, fmt.Errorf("original benchmark warmup returned nil result on iteration %d case %q", i+1, tc.CaseID)
				}
				if res.TimedOut {
					return nil, fmt.Errorf("original benchmark warmup timed out on iteration %d case %q", i+1, tc.CaseID)
				}
			}
		}

		origLatencies := make([]float64, 0, totalSamples)
		var origSum time.Duration
		startOrig := time.Now()
		for i := 0; i < iterations; i++ {
			for _, tc := range cases {
				res, err := origRunner.Run(ctx, origSpec, tc.Input, runOpts)
				if err != nil {
					return nil, fmt.Errorf("original benchmark execution failed on iteration %d case %q: %w", i+1, tc.CaseID, err)
				}
				if res == nil {
					return nil, fmt.Errorf("original benchmark execution returned nil result on iteration %d case %q", i+1, tc.CaseID)
				}
				if res.TimedOut {
					return nil, fmt.Errorf("original benchmark execution timed out on iteration %d case %q", i+1, tc.CaseID)
				}
				origLatencies = append(origLatencies, float64(res.Duration.Nanoseconds()))
				origSum += res.Duration
			}
		}
		origDuration := origSum
		if origDuration <= 0 {
			origDuration = time.Since(startOrig)
		}

		metrics := calculatePercentiles(origLatencies, origDuration)
		origMetrics = &metrics
	}

	return &BenchExecutionResult{
		Original:    origMetrics,
		Go:          goMetrics,
		Environment: env,
	}, nil
}

func (p *DefaultBenchPort) resolveOptionalOriginalSpec(req BenchExecutionRequest) (*adapterkit.OriginalSpec, error) {
	overrides := origrunner.OverrideOptions{
		Cmd:          req.OriginalCmd,
		URL:          req.OriginalURL,
		Cwd:          req.OriginalCwd,
		EnvAllowlist: req.EnvAllowlist,
		AllowNetwork: req.AllowNetwork,
	}
	hasOverride := overrides.Cmd != "" ||
		overrides.URL != "" ||
		overrides.Cwd != "" ||
		len(overrides.EnvAllowlist) > 0

	var unit *adapterkit.Unit
	if req.Dir != "" && req.UnitID != "" {
		store := state.NewStore(req.Dir)
		u, err := store.GetUnit(req.UnitID)
		if err != nil {
			if !errors.Is(err, state.ErrUnitNotFound) {
				return nil, fmt.Errorf("failed to load unit %q: %w", req.UnitID, err)
			}
		} else {
			unit = u
		}
	}

	if hasOverride {
		spec, err := origrunner.ResolveOriginalSpec(unit, overrides)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve original spec: %w", err)
		}
		return spec, nil
	}

	if unit != nil && unit.Original != nil {
		spec, err := origrunner.ResolveOriginalSpec(unit, origrunner.OverrideOptions{
			AllowNetwork: overrides.AllowNetwork,
		})
		if err != nil {
			return nil, fmt.Errorf("failed to resolve recorded original spec for unit %q: %w", req.UnitID, err)
		}
		return spec, nil
	}

	return nil, nil
}

func sortCasesCopy(cases []*adapterkit.Case) ([]*adapterkit.Case, error) {
	cp := make([]*adapterkit.Case, len(cases))
	for i, c := range cases {
		if c == nil {
			return nil, fmt.Errorf("benchmark workload case at index %d is nil", i)
		}
		cp[i] = c
	}
	sort.SliceStable(cp, func(i, j int) bool {
		return cp[i].CaseID < cp[j].CaseID
	})
	return cp, nil
}

func calculatePercentiles(latencies []float64, totalDuration time.Duration) LatencyPercentiles {
	if len(latencies) == 0 {
		return LatencyPercentiles{}
	}

	sorted := append([]float64(nil), latencies...)
	sort.Float64s(sorted)

	n := len(sorted)
	p50 := sorted[percentileIndex(n, 0.50)]
	p95 := sorted[percentileIndex(n, 0.95)]
	p99 := sorted[percentileIndex(n, 0.99)]

	sum := 0.0
	for _, l := range sorted {
		sum += l
	}
	mean := sum / float64(n)
	if mean == 0 && totalDuration > 0 {
		mean = float64(totalDuration.Nanoseconds()) / float64(n)
	}

	throughput := 0.0
	if totalDuration.Seconds() > 0 {
		throughput = float64(n) / totalDuration.Seconds()
	}

	return LatencyPercentiles{
		P50NS:            p50,
		P95NS:            p95,
		P99NS:            p99,
		ThroughputOpsSec: throughput,
		MeanNS:           mean,
	}
}

func percentileIndex(n int, p float64) int {
	if n <= 1 {
		return 0
	}
	idx := int(math.Ceil(p*float64(n))) - 1
	if idx < 0 {
		return 0
	}
	if idx >= n {
		return n - 1
	}
	return idx
}

func (p *DefaultBenchPort) resolveDriver(target string, allowNetwork bool) (adapterkit.Replay, adapterkit.OriginalTransport, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, "", fmt.Errorf("target is required")
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		parsed, err := url.ParseRequestURI(target)
		if err != nil || parsed.Host == "" {
			return nil, "", fmt.Errorf("invalid target URL %q", target)
		}
		return httpadapter.NewAdapter(httpadapter.WithBaseURL(target)), adapterkit.OriginalTransportHTTP, nil
	}
	if info, err := os.Stat(target); err == nil {
		if info.IsDir() {
			return nil, "", fmt.Errorf("target %q is a directory, not an executable", target)
		}
		if runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
			return nil, "", fmt.Errorf("target %q is not executable", target)
		}
		return cliadapter.NewAdapter(target, cliadapter.WithAllowNetwork(allowNetwork)), adapterkit.OriginalTransportCLI, nil
	} else if resolved, lookErr := exec.LookPath(target); lookErr == nil {
		return cliadapter.NewAdapter(resolved, cliadapter.WithAllowNetwork(allowNetwork)), adapterkit.OriginalTransportCLI, nil
	} else {
		return nil, "", fmt.Errorf("target %q does not exist or is not executable: %w", target, err)
	}
}

// SaveReport writes the bench report to .gograft/reports/bench_<unit>.json.
func (p *DefaultBenchPort) SaveReport(ctx context.Context, dir, unitID string, out *Output) error {
	reportsDir := filepath.Join(dir, ".gograft", "reports")
	sanitized := strings.ReplaceAll(strings.ReplaceAll(unitID, "/", "_"), `\`, "_")
	reportPath := filepath.Join(reportsDir, fmt.Sprintf("bench_%s.json", sanitized))
	if err := os.MkdirAll(filepath.Dir(reportPath), 0755); err != nil {
		return fmt.Errorf("failed to create reports dir: %w", err)
	}

	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal bench report: %w", err)
	}
	return redactor.WriteRedactedJSONFile(reportPath, data, 0644)
}
