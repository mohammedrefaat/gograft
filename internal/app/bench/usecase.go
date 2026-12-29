package bench

import (
	"context"
	"fmt"
	"math"
	"path/filepath"
	"time"
)

// UseCase coordinates Go target latency benchmarking, optional original comparison, and memory profiling.
type UseCase struct {
	port BenchPort
}

// New creates a new benchmark UseCase.
func New(port BenchPort) *UseCase {
	if port == nil {
		port = NewDefaultBenchPort()
	}
	return &UseCase{port: port}
}

// Run executes the benchmarking pipeline against the specified target (and original when available).
func (uc *UseCase) Run(ctx context.Context, in Input) (*Output, error) {
	if in.UnitID == "" {
		return nil, fmt.Errorf("unit ID is required")
	}
	if in.Target == "" {
		return nil, fmt.Errorf("target is required")
	}

	dir := in.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory path: %w", err)
	}

	iterations := in.Iterations
	if iterations <= 0 {
		iterations = 100
	}
	warmup := in.Warmup
	if warmup <= 0 {
		warmup = 10
	}

	cases, err := uc.port.LoadWorkloadCases(ctx, absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load benchmark workload cases: %w", err)
	}
	if len(cases) == 0 {
		return nil, fmt.Errorf("no benchmark workload cases found for unit %q", in.UnitID)
	}

	sortedCases, err := sortCasesCopy(cases)
	if err != nil {
		return nil, fmt.Errorf("invalid benchmark workload cases: %w", err)
	}

	req := BenchExecutionRequest{
		UnitID:       in.UnitID,
		Iterations:   iterations,
		Warmup:       warmup,
		Target:       in.Target,
		Dir:          absDir,
		Cases:        sortedCases,
		OriginalCmd:  in.OriginalCmd,
		OriginalURL:  in.OriginalURL,
		OriginalCwd:  in.OriginalCwd,
		EnvAllowlist: append([]string(nil), in.EnvAllowlist...),
		AllowNetwork: in.AllowNetwork,
	}

	res, err := uc.port.ExecuteBenchmark(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("benchmark execution failed: %w", err)
	}

	speedupRatio := computeSpeedupRatio(res.Original, res.Go)

	var summary string
	switch {
	case res.Original != nil && speedupRatio != nil:
		summary = fmt.Sprintf("Comparative benchmark completed across %d case(s) (original mean: %.0fns vs Go mean: %.0fns, speedup: %.2fx [original.mean / go.mean], Go p50: %.0fns, p95: %.0fns, p99: %.0fns, %.1f ops/sec, %d allocs/op, %d B/op) [%d iterations, %d warmup | %s, %s]",
			len(sortedCases), res.Original.MeanNS, res.Go.MeanNS, *speedupRatio, res.Go.P50NS, res.Go.P95NS, res.Go.P99NS, res.Go.ThroughputOpsSec, res.Go.AllocsPerOp, res.Go.BytesPerOp,
			iterations, warmup, res.Environment.CPUModel, res.Environment.OS)
	case res.Original != nil:
		summary = fmt.Sprintf("Comparative benchmark completed across %d case(s) (original mean: %.0fns vs Go mean: %.0fns, speedup: n/a [Go mean is 0], Go p50: %.0fns, p95: %.0fns, p99: %.0fns, %.1f ops/sec, %d allocs/op, %d B/op) [%d iterations, %d warmup | %s, %s]",
			len(sortedCases), res.Original.MeanNS, res.Go.MeanNS, res.Go.P50NS, res.Go.P95NS, res.Go.P99NS, res.Go.ThroughputOpsSec, res.Go.AllocsPerOp, res.Go.BytesPerOp,
			iterations, warmup, res.Environment.CPUModel, res.Environment.OS)
	default:
		summary = fmt.Sprintf("Go benchmark completed across %d case(s) (p50: %.0fns, p95: %.0fns, p99: %.0fns, mean: %.0fns, %.1f ops/sec, %d allocs/op, %d B/op) [%d iterations, %d warmup | %s, %s]",
			len(sortedCases), res.Go.P50NS, res.Go.P95NS, res.Go.P99NS, res.Go.MeanNS, res.Go.ThroughputOpsSec, res.Go.AllocsPerOp, res.Go.BytesPerOp,
			iterations, warmup, res.Environment.CPUModel, res.Environment.OS)
	}

	timestamp := time.Now().UTC().Format(time.RFC3339)

	out := &Output{
		SchemaVersion: "v2",
		UnitID:        in.UnitID,
		Original:      res.Original,
		Go:            res.Go,
		SpeedupRatio:  speedupRatio,
		Iterations:    iterations,
		Warmup:        warmup,
		Environment:   res.Environment,
		Summary:       summary,
		Timestamp:     timestamp,
	}

	// Persist report under .gograft/reports/bench_<unit>.json
	if err := uc.port.SaveReport(ctx, absDir, in.UnitID, out); err != nil {
		return nil, fmt.Errorf("failed to save benchmark report: %w", err)
	}

	return out, nil
}

// computeSpeedupRatio computes original.mean_ns / go.mean_ns.
// Mean latency is used rather than p50 so sub-tick runs on coarse OS timers (e.g. Windows)
// still produce accurate ratios. Returns nil when no original metrics were measured or
// go.mean_ns is zero (div-by-zero guard).
func computeSpeedupRatio(orig *LatencyPercentiles, goMetrics GoBenchmarkMetrics) *float64 {
	if orig == nil || goMetrics.MeanNS <= 0 {
		return nil
	}
	ratio := orig.MeanNS / goMetrics.MeanNS
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return nil
	}
	return &ratio
}

// Run is a convenience function.
func Run(ctx context.Context, in Input, port ...BenchPort) (*Output, error) {
	var p BenchPort
	if len(port) > 0 {
		p = port[0]
	}
	return New(p).Run(ctx, in)
}
