package bench

import (
	"context"
	"fmt"
	"path/filepath"
	"time"
)

// UseCase coordinates Go target latency benchmarking and memory profiling.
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

// Run executes the benchmarking pipeline against the specified target.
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

	req := BenchExecutionRequest{
		UnitID:     in.UnitID,
		Iterations: iterations,
		Warmup:     warmup,
		Target:     in.Target,
		Dir:        absDir,
		Cases:      cases,
	}

	res, err := uc.port.ExecuteBenchmark(ctx, req)
	if err != nil {
		return nil, fmt.Errorf("benchmark execution failed: %w", err)
	}

	// Always attach Environment and Iterations for reproducibility.
	summary := fmt.Sprintf("Go benchmark completed (p50: %.0fns, p95: %.0fns, p99: %.0fns, mean: %.0fns, %.1f ops/sec, %d allocs/op, %d B/op) [%d iterations, %d warmup | %s, %s]",
		res.Go.P50NS, res.Go.P95NS, res.Go.P99NS, res.Go.MeanNS, res.Go.ThroughputOpsSec, res.Go.AllocsPerOp, res.Go.BytesPerOp,
		iterations, warmup, res.Environment.CPUModel, res.Environment.OS)

	timestamp := time.Now().UTC().Format(time.RFC3339)

	out := &Output{
		SchemaVersion: "v2",
		UnitID:        in.UnitID,
		Go:            res.Go,
		Iterations:    iterations,
		Warmup:        warmup,
		Environment:   res.Environment,
		Summary:       summary,
		Timestamp:     timestamp,
	}

	// Persist report under .gograft/reports/bench_<unit>.json
	_ = uc.port.SaveReport(ctx, absDir, in.UnitID, out)

	return out, nil
}

// Run is a convenience function.
func Run(ctx context.Context, in Input, port ...BenchPort) (*Output, error) {
	var p BenchPort
	if len(port) > 0 {
		p = port[0]
	}
	return New(p).Run(ctx, in)
}
