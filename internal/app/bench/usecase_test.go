package bench_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/app/bench"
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

	// Verify Environment attached (Mandatory Rule)
	assert.Equal(t, "AMD Ryzen 9 5900X 12-Core Processor", out.Environment.CPUModel)
	assert.Equal(t, "windows/amd64", out.Environment.OS)
	assert.Equal(t, 24, out.Environment.Cores)
	assert.NotEmpty(t, out.Timestamp)
	assert.Contains(t, out.Summary, "Go benchmark completed")
	assert.Contains(t, out.Summary, "100 iterations")
	assert.NotContains(t, out.Summary, "faster than original")
	assert.NotContains(t, out.Summary, "2.5")

	// Validate JSON omits invented original/speedup_ratio fields and satisfies v2 schema
	data, err := json.Marshal(out)
	require.NoError(t, err)

	var raw map[string]any
	require.NoError(t, json.Unmarshal(data, &raw))
	assert.NotContains(t, raw, "original")
	assert.NotContains(t, raw, "speedup_ratio")

	err = schemas.ValidateV2("bench.report.schema.json", data)
	require.NoError(t, err, "bench output JSON must satisfy v2 schema: %s", string(data))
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

func TestBench_DefaultPortFailClosed(t *testing.T) {
	tempDir := t.TempDir()
	subDir := filepath.Join(tempDir, "a-dir")
	require.NoError(t, os.MkdirAll(subDir, 0755))

	// Create and immediately close an HTTP server to get an unreachable localhost URL.
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	unreachableURL := closedSrv.URL
	closedSrv.Close()

	tests := []struct {
		name    string
		target  string
		wantErr string
	}{
		{
			name:    "empty_target",
			target:  "",
			wantErr: "target is required",
		},
		{
			name:    "nonexistent_binary",
			target:  filepath.Join(tempDir, "does-not-exist-binary"),
			wantErr: "does not exist or is not executable",
		},
		{
			name:    "target_is_directory",
			target:  subDir,
			wantErr: "is a directory",
		},
		{
			name:    "invalid_url",
			target:  "http://",
			wantErr: "invalid target URL",
		},
		{
			name:    "unreachable_http_target",
			target:  unreachableURL,
			wantErr: "benchmark",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			port := bench.NewDefaultBenchPort()
			res, err := port.ExecuteBenchmark(context.Background(), bench.BenchExecutionRequest{
				UnitID:     "unit-test",
				Iterations: 5,
				Warmup:     1,
				Target:     tc.target,
				Dir:        tempDir,
				Cases: []*adapterkit.Case{
					{
						CaseID: "c1",
						UnitID: "unit-test",
						Kind:   adapterkit.KindHappy,
						Input:  adapterkit.CaseInput{Method: "GET", Path: "/"},
					},
				},
			})
			require.Error(t, err)
			assert.Nil(t, res)
			assert.ErrorContains(t, err, tc.wantErr)
		})
	}
}
