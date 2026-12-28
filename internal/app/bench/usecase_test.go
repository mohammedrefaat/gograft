package bench_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/app/bench"
	"github.com/mohammedrefaat/gograft/internal/origrunner"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/mohammedrefaat/gograft/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeBenchPort is a fake implementation of bench.BenchPort for testing.
type fakeBenchPort struct {
	getEnvironmentFunc    func(ctx context.Context, dir string, unitID string) (bench.EnvironmentInfo, error)
	loadWorkloadCasesFunc func(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error)
	executeBenchmarkFunc  func(ctx context.Context, req bench.BenchExecutionRequest) (*bench.BenchExecutionResult, error)
	saveReportFunc        func(ctx context.Context, dir, unitID string, out *bench.Output) error

	savedReport *bench.Output
}

func (f *fakeBenchPort) GetEnvironment(ctx context.Context, dir string, unitID string) (bench.EnvironmentInfo, error) {
	if f.getEnvironmentFunc != nil {
		return f.getEnvironmentFunc(ctx, dir, unitID)
	}
	return bench.EnvironmentInfo{
		CPUModel:        "AMD Ryzen 9 5900X 12-Core Processor",
		OS:              "windows/amd64",
		GoVersion:       "go1.26.0",
		OriginalRuntime: "Python 3.12.2",
		Cores:           24,
	}, nil
}

func (f *fakeBenchPort) LoadWorkloadCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
	if f.loadWorkloadCasesFunc != nil {
		return f.loadWorkloadCasesFunc(ctx, dir, unitID)
	}
	return []*adapterkit.Case{
		{
			CaseID: "workload-01",
			UnitID: unitID,
			Kind:   adapterkit.KindHappy,
			Input: adapterkit.CaseInput{
				Argv: []string{unitID, "run"},
			},
		},
	}, nil
}

func (f *fakeBenchPort) ExecuteBenchmark(ctx context.Context, req bench.BenchExecutionRequest) (*bench.BenchExecutionResult, error) {
	if f.executeBenchmarkFunc != nil {
		return f.executeBenchmarkFunc(ctx, req)
	}
	env, _ := f.GetEnvironment(ctx, req.Dir, req.UnitID)
	return &bench.BenchExecutionResult{
		Go: bench.GoBenchmarkMetrics{
			P50NS:            20000,
			P95NS:            30000,
			P99NS:            35000,
			ThroughputOpsSec: 50000,
			MeanNS:           21000,
			AllocsPerOp:      3,
			BytesPerOp:       256,
		},
		Environment: env,
	}, nil
}

func (f *fakeBenchPort) SaveReport(ctx context.Context, dir, unitID string, out *bench.Output) error {
	f.savedReport = out
	if f.saveReportFunc != nil {
		return f.saveReportFunc(ctx, dir, unitID, out)
	}
	return nil
}

type fakeOrigRunner struct {
	fn func(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts origrunner.RunOptions) (*origrunner.RunResult, error)
}

func (f *fakeOrigRunner) Run(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts origrunner.RunOptions) (*origrunner.RunResult, error) {
	return f.fn(ctx, spec, input, opts)
}

func TestBench_Success(t *testing.T) {
	port := &fakeBenchPort{}
	uc := bench.New(port)

	out, err := uc.Run(context.Background(), bench.Input{
		UnitID:     "unit-crypto",
		Target:     "http://127.0.0.1:8080",
		Iterations: 100,
		Warmup:     10,
	})
	require.NoError(t, err)
	require.NotNil(t, out)

	assert.Equal(t, "unit-crypto", out.UnitID)
	assert.Equal(t, 100, out.Iterations)
	assert.Equal(t, 10, out.Warmup)

	// Verify Go metrics
	assert.Equal(t, 20000.0, out.Go.P50NS)
	assert.Equal(t, uint64(3), out.Go.AllocsPerOp)
	assert.Equal(t, uint64(256), out.Go.BytesPerOp)
	assert.Nil(t, out.Original)
	assert.Nil(t, out.SpeedupRatio)

	// Verify Environment attached (Mandatory Rule)
	assert.Equal(t, "AMD Ryzen 9 5900X 12-Core Processor", out.Environment.CPUModel)
	assert.Equal(t, "windows/amd64", out.Environment.OS)
	assert.Equal(t, 24, out.Environment.Cores)
	assert.NotEmpty(t, out.Timestamp)
	assert.Contains(t, out.Summary, "Go benchmark completed")
	assert.Contains(t, out.Summary, "across 1 case(s)")
	assert.Contains(t, out.Summary, "100 iterations")
	assert.NotContains(t, out.Summary, "faster than original")
	assert.NotContains(t, out.Summary, "speedup")

	// Validate JSON omits original/speedup_ratio fields and satisfies v2 schema
	data, err := json.Marshal(out)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	assert.NotContains(t, raw, "original")
	assert.NotContains(t, raw, "speedup_ratio")

	err = schemas.ValidateV2("bench.report.schema.json", data)
	require.NoError(t, err, "bench output JSON must satisfy v2 schema: %s", string(data))
}

func TestBench_ComparativeAndSpeedupRatio(t *testing.T) {
	tests := []struct {
		name      string
		origP50   float64
		goP50     float64
		wantRatio *float64
	}{
		{
			name:      "go_faster_than_original",
			origP50:   40_000_000,
			goP50:     10_000_000,
			wantRatio: ptrFloat64(4.0),
		},
		{
			name:      "go_slower_than_original",
			origP50:   10_000_000,
			goP50:     20_000_000,
			wantRatio: ptrFloat64(0.5),
		},
		{
			name:      "go_mean_zero_guards_div_by_zero",
			origP50:   40_000_000,
			goP50:     0,
			wantRatio: nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			port := &fakeBenchPort{
				executeBenchmarkFunc: func(ctx context.Context, req bench.BenchExecutionRequest) (*bench.BenchExecutionResult, error) {
					env, _ := (&fakeBenchPort{}).GetEnvironment(ctx, req.Dir, req.UnitID)
					return &bench.BenchExecutionResult{
						Original: &bench.LatencyPercentiles{
							P50NS:            tc.origP50,
							P95NS:            tc.origP50 * 1.1,
							P99NS:            tc.origP50 * 1.2,
							MeanNS:           tc.origP50,
							ThroughputOpsSec: 25,
						},
						Go: bench.GoBenchmarkMetrics{
							P50NS:            tc.goP50,
							P95NS:            tc.goP50 * 1.1,
							P99NS:            tc.goP50 * 1.2,
							MeanNS:           tc.goP50,
							ThroughputOpsSec: 100,
							AllocsPerOp:      2,
							BytesPerOp:       128,
						},
						Environment: env,
					}, nil
				},
			}

			out, err := bench.New(port).Run(context.Background(), bench.Input{
				UnitID:      "unit-comp",
				Target:      "http://127.0.0.1:8080",
				OriginalURL: "http://127.0.0.1:9090",
				Iterations:  5,
				Warmup:      1,
			})
			require.NoError(t, err)
			require.NotNil(t, out.Original)

			data, err := json.Marshal(out)
			require.NoError(t, err)
			require.NoError(t, schemas.ValidateV2("bench.report.schema.json", data))

			var raw map[string]any
			require.NoError(t, json.Unmarshal(data, &raw))
			assert.Contains(t, raw, "original")

			if tc.wantRatio == nil {
				assert.Nil(t, out.SpeedupRatio)
				assert.NotContains(t, raw, "speedup_ratio")
				assert.Contains(t, out.Summary, "speedup: n/a")
			} else {
				require.NotNil(t, out.SpeedupRatio)
				assert.InDelta(t, *tc.wantRatio, *out.SpeedupRatio, 1e-9)
				assert.Contains(t, raw, "speedup_ratio")
				assert.Contains(t, out.Summary, "original.mean / go.mean")
			}
		})
	}
}

func TestBench_SaveReportErrorPropagated(t *testing.T) {
	port := &fakeBenchPort{
		saveReportFunc: func(ctx context.Context, dir, unitID string, out *bench.Output) error {
			return errors.New("disk full")
		},
	}

	out, err := bench.New(port).Run(context.Background(), bench.Input{
		UnitID:     "unit-save-fail",
		Target:     "http://127.0.0.1:8080",
		Iterations: 5,
		Warmup:     1,
	})
	require.Error(t, err)
	assert.Nil(t, out)
	assert.ErrorContains(t, err, "failed to save benchmark report")
	assert.ErrorContains(t, err, "disk full")
}

func TestBench_ZeroCasesFailsClosed(t *testing.T) {
	port := &fakeBenchPort{
		loadWorkloadCasesFunc: func(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
			return []*adapterkit.Case{}, nil
		},
	}

	out, err := bench.New(port).Run(context.Background(), bench.Input{
		UnitID: "unit-empty",
		Target: "http://127.0.0.1:8080",
	})
	require.Error(t, err)
	assert.Nil(t, out)
	assert.ErrorContains(t, err, "no benchmark workload cases")
}

func TestBench_AllCasesSortedDeterministically(t *testing.T) {
	var seenIDs []string
	port := &fakeBenchPort{
		loadWorkloadCasesFunc: func(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
			return []*adapterkit.Case{
				{CaseID: "c-03", UnitID: unitID},
				{CaseID: "c-01", UnitID: unitID},
				{CaseID: "c-02", UnitID: unitID},
			}, nil
		},
		executeBenchmarkFunc: func(ctx context.Context, req bench.BenchExecutionRequest) (*bench.BenchExecutionResult, error) {
			for _, c := range req.Cases {
				seenIDs = append(seenIDs, c.CaseID)
			}
			env, _ := (&fakeBenchPort{}).GetEnvironment(ctx, req.Dir, req.UnitID)
			return &bench.BenchExecutionResult{
				Go:          bench.GoBenchmarkMetrics{P50NS: 100, MeanNS: 100, ThroughputOpsSec: 1000},
				Environment: env,
			}, nil
		},
	}

	out, err := bench.New(port).Run(context.Background(), bench.Input{
		UnitID:     "unit-order",
		Target:     "http://127.0.0.1:8080",
		Iterations: 2,
		Warmup:     1,
	})
	require.NoError(t, err)
	assert.Equal(t, []string{"c-01", "c-02", "c-03"}, seenIDs)
	assert.Contains(t, out.Summary, "across 3 case(s)")
}

func TestBench_ValidationErrors(t *testing.T) {
	tests := []struct {
		name    string
		input   bench.Input
		wantErr string
	}{
		{
			name:    "missing_unit",
			input:   bench.Input{Target: "http://127.0.0.1:8080"},
			wantErr: "unit ID is required",
		},
		{
			name:    "missing_target",
			input:   bench.Input{UnitID: "unit-crypto"},
			wantErr: "target is required",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uc := bench.New(&fakeBenchPort{})
			out, err := uc.Run(context.Background(), tc.input)
			require.Error(t, err)
			assert.Nil(t, out)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestBench_DefaultValues(t *testing.T) {
	var capturedReq bench.BenchExecutionRequest
	port := &fakeBenchPort{
		executeBenchmarkFunc: func(ctx context.Context, req bench.BenchExecutionRequest) (*bench.BenchExecutionResult, error) {
			capturedReq = req
			return &bench.BenchExecutionResult{
				Go: bench.GoBenchmarkMetrics{P50NS: 50, P95NS: 100, P99NS: 150, ThroughputOpsSec: 20, MeanNS: 75, AllocsPerOp: 1, BytesPerOp: 64},
				Environment: bench.EnvironmentInfo{
					CPUModel:        "Test CPU",
					OS:              "linux/amd64",
					GoVersion:       "go1.26.0",
					OriginalRuntime: "go",
					Cores:           4,
				},
			}, nil
		},
	}
	uc := bench.New(port)

	out, err := uc.Run(context.Background(), bench.Input{
		UnitID: "unit-auth",
		Target: "http://127.0.0.1:8080",
	})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, 100, capturedReq.Iterations) // default 100
	assert.Equal(t, 10, capturedReq.Warmup)      // default 10
	assert.Equal(t, 50.0, out.Go.P50NS)
}

func TestBench_DefaultPortLoadWorkloadCasesFailClosed(t *testing.T) {
	t.Run("missing_file", func(t *testing.T) {
		port := bench.NewDefaultBenchPort()
		cases, err := port.LoadWorkloadCases(context.Background(), t.TempDir(), "pkg/missing")
		require.Error(t, err)
		assert.Nil(t, cases)
		assert.ErrorContains(t, err, "no benchmark cases found")
	})

	t.Run("empty_file", func(t *testing.T) {
		dir := t.TempDir()
		caseFile := filepath.Join(dir, ".gograft", "cases", "pkg", "empty.jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(caseFile), 0755))
		require.NoError(t, os.WriteFile(caseFile, []byte("\n   \n"), 0644))

		port := bench.NewDefaultBenchPort()
		cases, err := port.LoadWorkloadCases(context.Background(), dir, "pkg/empty")
		require.Error(t, err)
		assert.Nil(t, cases)
		assert.ErrorContains(t, err, "no benchmark cases found")
	})

	t.Run("invalid_json_line", func(t *testing.T) {
		dir := t.TempDir()
		caseFile := filepath.Join(dir, ".gograft", "cases", "pkg", "bad.jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(caseFile), 0755))
		require.NoError(t, os.WriteFile(caseFile, []byte("{not-json\n"), 0644))

		port := bench.NewDefaultBenchPort()
		cases, err := port.LoadWorkloadCases(context.Background(), dir, "pkg/bad")
		require.Error(t, err)
		assert.Nil(t, cases)
		assert.ErrorContains(t, err, "invalid case JSON")
	})

	t.Run("sorted_by_case_id", func(t *testing.T) {
		dir := t.TempDir()
		caseFile := filepath.Join(dir, ".gograft", "cases", "pkg", "multi.jsonl")
		require.NoError(t, os.MkdirAll(filepath.Dir(caseFile), 0755))
		writeJSONLCases(t, caseFile, []*adapterkit.Case{
			{CaseID: "case-b", UnitID: "pkg/multi", Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Method: "GET", Path: "/b"}},
			{CaseID: "case-a", UnitID: "pkg/multi", Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Method: "GET", Path: "/a"}},
		})

		port := bench.NewDefaultBenchPort()
		cases, err := port.LoadWorkloadCases(context.Background(), dir, "pkg/multi")
		require.NoError(t, err)
		require.Len(t, cases, 2)
		assert.Equal(t, "case-a", cases[0].CaseID)
		assert.Equal(t, "case-b", cases[1].CaseID)
	})
}

func TestBench_DefaultPortDualSideHTTP(t *testing.T) {
	dir := t.TempDir()
	unitID := "pkg/calc"
	caseFile := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(caseFile), 0755))
	writeJSONLCases(t, caseFile, []*adapterkit.Case{
		{CaseID: "c-02", UnitID: unitID, Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Method: "GET", Path: "/op?id=2"}},
		{CaseID: "c-01", UnitID: unitID, Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Method: "GET", Path: "/op?id=1"}},
	})

	var goHits, origHits []string
	var goMu, origMu sync.Mutex

	fastGo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		goMu.Lock()
		goHits = append(goHits, r.URL.RawQuery)
		goMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer fastGo.Close()

	slowOrig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(40 * time.Millisecond)
		origMu.Lock()
		origHits = append(origHits, r.URL.RawQuery)
		origMu.Unlock()
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer slowOrig.Close()

	out, err := bench.New(bench.NewDefaultBenchPort()).Run(context.Background(), bench.Input{
		UnitID:      unitID,
		Target:      fastGo.URL,
		OriginalURL: slowOrig.URL,
		Iterations:  4,
		Warmup:      1,
		Dir:         dir,
	})
	require.NoError(t, err)
	require.NotNil(t, out.Original)
	require.NotNil(t, out.SpeedupRatio)

	// 1 warmup + 4 measured iterations across 2 cases = 10 hits each in deterministic c-01, c-02 order
	expectedHits := []string{"id=1", "id=2", "id=1", "id=2", "id=1", "id=2", "id=1", "id=2", "id=1", "id=2"}
	assert.Equal(t, expectedHits, goHits)
	assert.Equal(t, expectedHits, origHits)

	assert.GreaterOrEqual(t, out.Original.P50NS, float64(30*time.Millisecond))
	assert.Greater(t, *out.SpeedupRatio, 2.0)

	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, schemas.ValidateV2("bench.report.schema.json", data))
}

func TestBench_DefaultPortDualSideUnitOriginal(t *testing.T) {
	dir := t.TempDir()
	unitID := "pkg/recorded"
	caseFile := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(caseFile), 0755))
	writeJSONLCases(t, caseFile, []*adapterkit.Case{
		{CaseID: "c-01", UnitID: unitID, Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Method: "GET", Path: "/ping"}},
	})

	fastGo := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer fastGo.Close()

	slowOrig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(40 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer slowOrig.Close()

	store := state.NewStore(dir)
	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		SchemaVersion: "v2",
		ID:            unitID,
		State:         adapterkit.StateRecorded,
	}))
	require.NoError(t, store.SetOriginalSpec(unitID, &adapterkit.OriginalSpec{
		Transport: adapterkit.OriginalTransportHTTP,
		BaseURL:   slowOrig.URL,
	}))

	// No override flags passed — should automatically use unit.Original.
	out, err := bench.New(bench.NewDefaultBenchPort()).Run(context.Background(), bench.Input{
		UnitID:     unitID,
		Target:     fastGo.URL,
		Iterations: 3,
		Warmup:     1,
		Dir:        dir,
	})
	require.NoError(t, err)
	require.NotNil(t, out.Original)
	require.NotNil(t, out.SpeedupRatio)
	assert.GreaterOrEqual(t, out.Original.P50NS, float64(30*time.Millisecond))
	assert.Greater(t, *out.SpeedupRatio, 2.0)
}

func TestBench_DefaultPortCLIDualSide(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping CLI compilation test in -short mode")
	}

	dir := t.TempDir()
	fastBin := buildBenchHelperBinary(t, dir, "fast_go", 0)
	slowBin := buildBenchHelperBinary(t, dir, "slow_orig", 80*time.Millisecond)

	unitID := "pkg/cliunit"
	caseFile := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(caseFile), 0755))
	writeJSONLCases(t, caseFile, []*adapterkit.Case{
		{CaseID: "cli-02", UnitID: unitID, Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Argv: []string{"two"}}},
		{CaseID: "cli-01", UnitID: unitID, Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Argv: []string{"one"}}},
	})

	out, err := bench.New(bench.NewDefaultBenchPort()).Run(context.Background(), bench.Input{
		UnitID:      unitID,
		Target:      fastBin,
		OriginalCmd: filepath.ToSlash(slowBin),
		Iterations:  2,
		Warmup:      1,
		Dir:         dir,
	})
	require.NoError(t, err)
	require.NotNil(t, out.Original)
	require.NotNil(t, out.SpeedupRatio)
	assert.GreaterOrEqual(t, out.Original.P50NS, float64(60*time.Millisecond))
	assert.Greater(t, *out.SpeedupRatio, 2.0)
}

func TestBench_DefaultPortFailClosed(t *testing.T) {
	tempDir := t.TempDir()
	subDir := filepath.Join(tempDir, "a-dir")
	require.NoError(t, os.MkdirAll(subDir, 0755))

	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	unreachableURL := closedSrv.URL
	closedSrv.Close()

	liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer liveSrv.Close()

	tests := []struct {
		name    string
		req     bench.BenchExecutionRequest
		runner  origrunner.Runner
		wantErr string
	}{
		{
			name: "empty_target",
			req: bench.BenchExecutionRequest{
				UnitID:     "unit-test",
				Iterations: 5,
				Warmup:     1,
				Target:     "",
				Dir:        tempDir,
				Cases:      []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			wantErr: "target is required",
		},
		{
			name: "nonexistent_binary",
			req: bench.BenchExecutionRequest{
				UnitID:     "unit-test",
				Iterations: 5,
				Warmup:     1,
				Target:     filepath.Join(tempDir, "does-not-exist-binary"),
				Dir:        tempDir,
				Cases:      []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			wantErr: "does not exist or is not executable",
		},
		{
			name: "target_is_directory",
			req: bench.BenchExecutionRequest{
				UnitID:     "unit-test",
				Iterations: 5,
				Warmup:     1,
				Target:     subDir,
				Dir:        tempDir,
				Cases:      []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			wantErr: "is a directory",
		},
		{
			name: "invalid_url",
			req: bench.BenchExecutionRequest{
				UnitID:     "unit-test",
				Iterations: 5,
				Warmup:     1,
				Target:     "http://",
				Dir:        tempDir,
				Cases:      []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			wantErr: "invalid target URL",
		},
		{
			name: "unreachable_http_target",
			req: bench.BenchExecutionRequest{
				UnitID:     "unit-test",
				Iterations: 5,
				Warmup:     1,
				Target:     unreachableURL,
				Dir:        tempDir,
				Cases:      []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			wantErr: "benchmark",
		},
		{
			name: "transport_mismatch",
			req: bench.BenchExecutionRequest{
				UnitID:      "unit-test",
				Iterations:  2,
				Warmup:      0,
				Target:      liveSrv.URL,
				OriginalCmd: "echo hi",
				Dir:         tempDir,
				Cases:       []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			wantErr: "transport mismatch",
		},
		{
			name: "original_runner_error",
			req: bench.BenchExecutionRequest{
				UnitID:      "unit-test",
				Iterations:  2,
				Warmup:      0,
				Target:      liveSrv.URL,
				OriginalURL: liveSrv.URL,
				Dir:         tempDir,
				Cases:       []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			runner: &fakeOrigRunner{
				fn: func(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts origrunner.RunOptions) (*origrunner.RunResult, error) {
					return nil, errors.New("orig boom")
				},
			},
			wantErr: "orig boom",
		},
		{
			name: "original_runner_timeout",
			req: bench.BenchExecutionRequest{
				UnitID:      "unit-test",
				Iterations:  2,
				Warmup:      0,
				Target:      liveSrv.URL,
				OriginalURL: liveSrv.URL,
				Dir:         tempDir,
				Cases:       []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			runner: &fakeOrigRunner{
				fn: func(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts origrunner.RunOptions) (*origrunner.RunResult, error) {
					return &origrunner.RunResult{TimedOut: true, Duration: time.Second}, nil
				},
			},
			wantErr: "timed out",
		},
		{
			name: "override_without_unit_original",
			req: bench.BenchExecutionRequest{
				UnitID:      "unit-test",
				Iterations:  2,
				Warmup:      0,
				Target:      liveSrv.URL,
				OriginalCwd: "sub",
				Dir:         tempDir,
				Cases:       []*adapterkit.Case{{CaseID: "c1", UnitID: "unit-test", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}}},
			},
			wantErr: "has no recorded original command or URL",
		},
		{
			name: "nil_case_rejected",
			req: bench.BenchExecutionRequest{
				UnitID:     "unit-test",
				Iterations: 1,
				Warmup:     0,
				Target:     liveSrv.URL,
				Dir:        tempDir,
				Cases:      []*adapterkit.Case{nil},
			},
			wantErr: "is nil",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var opts []bench.DefaultPortOption
			if tc.runner != nil {
				opts = append(opts, bench.WithOriginalRunner(tc.runner))
			}
			port := bench.NewDefaultBenchPort(opts...)
			res, err := port.ExecuteBenchmark(context.Background(), tc.req)
			require.Error(t, err)
			assert.Nil(t, res)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}

func TestBench_DefaultPortAllowNetworkWithoutUnitOriginal(t *testing.T) {
	dir := t.TempDir()
	unitID := "pkg/go_only"
	caseFile := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(caseFile), 0755))
	writeJSONLCases(t, caseFile, []*adapterkit.Case{
		{CaseID: "c-01", UnitID: unitID, Kind: adapterkit.KindHappy, Input: adapterkit.CaseInput{Method: "GET", Path: "/ping"}},
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	// Go-only HTTP benchmark with AllowNetwork=true and no recorded original must succeed.
	out, err := bench.New(bench.NewDefaultBenchPort()).Run(context.Background(), bench.Input{
		UnitID:       unitID,
		Target:       srv.URL,
		AllowNetwork: true,
		Iterations:   2,
		Warmup:       1,
		Dir:          dir,
	})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Nil(t, out.Original)
	assert.Nil(t, out.SpeedupRatio)
	assert.Contains(t, out.Summary, "Go benchmark completed")

	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, schemas.ValidateV2("bench.report.schema.json", data))
}

func TestBench_DefaultPortSaveReportRedactsSecrets(t *testing.T) {
	dir := t.TempDir()
	port := bench.NewDefaultBenchPort()
	secret := "sk_" + "live_" + "TESTSECRET1234567890abcdefghijklmn"

	err := port.SaveReport(context.Background(), dir, "pkg/sec", &bench.Output{
		SchemaVersion: "v2",
		UnitID:        "pkg/sec",
		Go:            bench.GoBenchmarkMetrics{P50NS: 100, MeanNS: 100, ThroughputOpsSec: 1000},
		Iterations:    1,
		Warmup:        0,
		Environment:   bench.EnvironmentInfo{CPUModel: "test", OS: "linux/amd64", GoVersion: "go1.26", OriginalRuntime: "go", Cores: 1},
		Summary:       "leak check " + secret,
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
	})
	if err != nil {
		// Fail-closed redaction error is acceptable; secret must never appear on disk.
		_, statErr := os.Stat(filepath.Join(dir, ".gograft", "reports", "bench_pkg_sec.json"))
		assert.True(t, os.IsNotExist(statErr))
		return
	}
	raw, readErr := os.ReadFile(filepath.Join(dir, ".gograft", "reports", "bench_pkg_sec.json"))
	require.NoError(t, readErr)
	assert.NotContains(t, string(raw), secret)
}

func writeJSONLCases(t *testing.T, path string, cases []*adapterkit.Case) {
	t.Helper()
	var buf []byte
	for _, c := range cases {
		if c.SchemaVersion == "" {
			c.SchemaVersion = adapterkit.SchemaVersionV1Alpha1
		}
		if c.CapturedAt == "" {
			c.CapturedAt = time.Now().UTC().Format(time.RFC3339)
		}
		if c.SourceRevision == "" {
			c.SourceRevision = "v1.0.0"
		}
		if c.Runtime == "" {
			c.Runtime = "go"
		}
		line, err := json.Marshal(c)
		require.NoError(t, err)
		buf = append(buf, line...)
		buf = append(buf, '\n')
	}
	require.NoError(t, os.WriteFile(path, buf, 0644))
}

func buildBenchHelperBinary(t *testing.T, dir, name string, sleepDur time.Duration) string {
	t.Helper()
	srcDir := filepath.Join(dir, "src_"+name)
	require.NoError(t, os.MkdirAll(srcDir, 0755))
	src := "package main\nimport (\n\t\"fmt\"\n\t\"os\"\n\t\"time\"\n)\nfunc main() {\n\ttime.Sleep(time.Duration(" +
		itoa64(sleepDur.Nanoseconds()) + "))\n\tfmt.Println(\"ok\", os.Args[1:])\n}\n"
	srcPath := filepath.Join(srcDir, "main.go")
	require.NoError(t, os.WriteFile(srcPath, []byte(src), 0644))

	binName := name
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "go build failed: %s", string(out))
	return binPath
}

func itoa64(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func ptrFloat64(v float64) *float64 {
	return &v
}
