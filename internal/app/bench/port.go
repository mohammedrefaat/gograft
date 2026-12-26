package bench

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// BenchExecutionRequest defines parameters for benchmark execution.
type BenchExecutionRequest struct {
	UnitID     string
	Iterations int
	Warmup     int
	Target     string
	Dir        string
	Cases      []*adapterkit.Case
}

// BenchExecutionResult contains measured metrics for the Go target.
type BenchExecutionResult struct {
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

// DefaultBenchPort implements BenchPort using local drivers, host telemetry, and state store.
type DefaultBenchPort struct{}

// NewDefaultBenchPort creates a new DefaultBenchPort.
func NewDefaultBenchPort() *DefaultBenchPort {
	return &DefaultBenchPort{}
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

// LoadWorkloadCases loads benchmark input cases from .gograft/cases/<unit>.jsonl.
func (p *DefaultBenchPort) LoadWorkloadCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
	casesPath := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	file, err := os.Open(casesPath)
	if err != nil && os.IsNotExist(err) {
		sanitized := strings.ReplaceAll(unitID, "/", "_")
		casesPath = filepath.Join(dir, ".gograft", "cases", sanitized+".jsonl")
		file, err = os.Open(casesPath)
	}
	if err != nil {
		if os.IsNotExist(err) {
			return []*adapterkit.Case{
				{
					CaseID: "bench-default-1",
					UnitID: unitID,
					Kind:   adapterkit.KindHappy,
					Input: adapterkit.CaseInput{
						Argv: []string{unitID, "run"},
					},
					ExpectedOutput: adapterkit.CaseOutput{
						Stdout:   "OK\n",
						ExitCode: 0,
					},
				},
			}, nil
		}
		return nil, fmt.Errorf("failed to open cases file: %w", err)
	}
	defer file.Close()

	var cases []*adapterkit.Case
	scanner := bufio.NewScanner(file)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var c adapterkit.Case
		if err := json.Unmarshal([]byte(line), &c); err == nil {
			cases = append(cases, &c)
		}
	}
	if len(cases) == 0 {
		cases = append(cases, &adapterkit.Case{
			CaseID: "bench-default-1",
			UnitID: unitID,
			Kind:   adapterkit.KindHappy,
			Input: adapterkit.CaseInput{
				Argv: []string{unitID, "run"},
			},
		})
	}
	return cases, nil
}

// ExecuteBenchmark runs workload benchmarks against the specified Go target.
func (p *DefaultBenchPort) ExecuteBenchmark(ctx context.Context, req BenchExecutionRequest) (*BenchExecutionResult, error) {
	if req.Target == "" {
		return nil, fmt.Errorf("target is required")
	}
	if len(req.Cases) == 0 {
		return nil, fmt.Errorf("no benchmark workload cases available")
	}

	env, err := p.GetEnvironment(ctx, req.Dir, req.UnitID)
	if err != nil {
		return nil, err
	}

	driver, err := p.resolveDriver(req.Target)
	if err != nil {
		return nil, err
	}
	defer driver.Close()

	iterations := req.Iterations
	if iterations <= 0 {
		iterations = 100
	}
	warmup := req.Warmup
	if warmup < 0 {
		warmup = 10
	}

	testCase := req.Cases[0]

	// 1. Warmup Go target
	for i := 0; i < warmup; i++ {
		if _, err := driver.ExecuteCase(ctx, testCase); err != nil {
			return nil, fmt.Errorf("benchmark warmup failed on iteration %d: %w", i+1, err)
		}
	}

	// 2. Measure Go Target
	goLatencies := make([]float64, iterations)
	var mStart, mEnd runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&mStart)
	startGo := time.Now()

	for i := 0; i < iterations; i++ {
		iterStart := time.Now()
		if _, err := driver.ExecuteCase(ctx, testCase); err != nil {
			return nil, fmt.Errorf("benchmark execution failed on iteration %d: %w", i+1, err)
		}
		goLatencies[i] = float64(time.Since(iterStart).Nanoseconds())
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

	goPercentiles := calculatePercentiles(goLatencies, iterations, goDuration)
	goMetrics := GoBenchmarkMetrics{
		P50NS:            goPercentiles.P50NS,
		P95NS:            goPercentiles.P95NS,
		P99NS:            goPercentiles.P99NS,
		ThroughputOpsSec: goPercentiles.ThroughputOpsSec,
		MeanNS:           goPercentiles.MeanNS,
		AllocsPerOp:      allocObjects / uint64(iterations),
		BytesPerOp:       allocBytes / uint64(iterations),
	}

	return &BenchExecutionResult{
		Go:          goMetrics,
		Environment: env,
	}, nil
}

func calculatePercentiles(latencies []float64, iterations int, totalDuration time.Duration) LatencyPercentiles {
	if len(latencies) == 0 {
		return LatencyPercentiles{}
	}

	sorted := append([]float64{}, latencies...)
	sort.Float64s(sorted)

	p50 := sorted[int(float64(len(sorted))*0.50)]
	p95 := sorted[int(float64(len(sorted))*0.95)]
	p99 := sorted[int(float64(len(sorted))*0.99)]

	sum := 0.0
	for _, l := range sorted {
		sum += l
	}
	mean := sum / float64(len(sorted))

	throughput := 0.0
	if totalDuration.Seconds() > 0 {
		throughput = float64(iterations) / totalDuration.Seconds()
	}

	return LatencyPercentiles{
		P50NS:            p50,
		P95NS:            p95,
		P99NS:            p99,
		ThroughputOpsSec: throughput,
		MeanNS:           mean,
	}
}

func (p *DefaultBenchPort) resolveDriver(target string) (adapterkit.Replay, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("target is required")
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		parsed, err := url.ParseRequestURI(target)
		if err != nil || parsed.Host == "" {
			return nil, fmt.Errorf("invalid target URL %q", target)
		}
		return httpadapter.NewAdapter(httpadapter.WithBaseURL(target)), nil
	}
	if info, err := os.Stat(target); err == nil {
		if info.IsDir() {
			return nil, fmt.Errorf("target %q is a directory, not an executable", target)
		}
		if runtime.GOOS != "windows" && info.Mode()&0111 == 0 {
			return nil, fmt.Errorf("target %q is not executable", target)
		}
		return cliadapter.NewAdapter(target), nil
	} else if resolved, lookErr := exec.LookPath(target); lookErr == nil {
		return cliadapter.NewAdapter(resolved), nil
	} else {
		return nil, fmt.Errorf("target %q does not exist or is not executable: %w", target, err)
	}
}

// SaveReport writes the bench report to .gograft/reports/bench_<unit>.json.
func (p *DefaultBenchPort) SaveReport(ctx context.Context, dir, unitID string, out *Output) error {
	reportsDir := filepath.Join(dir, ".gograft", "reports")
	sanitized := strings.ReplaceAll(unitID, "/", "_")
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
