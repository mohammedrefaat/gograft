package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/mohammedrefaat/gograft/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_BenchHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"bench", "--help"}, &stdout, &stderr)
	require.NoError(t, err)

	out := stdout.String()
	assert.Contains(t, out, "Usage:")
	assert.Contains(t, out, "gograft bench")
	assert.Contains(t, out, "--unit, -u")
	assert.Contains(t, out, "--iterations, -n")
	assert.Contains(t, out, "--warmup")
	assert.Contains(t, out, "--target, -t")
	assert.Contains(t, out, "--original-cmd")
	assert.Contains(t, out, "--original-url")
	assert.Contains(t, out, "--original-cwd")
	assert.Contains(t, out, "--env-allow")
	assert.Contains(t, out, "--allow-network")
	assert.Contains(t, out, "--dir, -d")
	assert.Contains(t, out, "--json")
	assert.Contains(t, out, "Exit Codes:")
}

func TestCLI_BenchValidationErrors(t *testing.T) {
	tempDir, server := setupBenchWorkspace(t, "pkg/test")
	defer server.Close()

	emptyDir := t.TempDir()

	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{
			name:     "missing_unit",
			args:     []string{"bench"},
			wantCode: ExitCodeUsage,
			wantErr:  "flag --unit (-u) is required",
		},
		{
			name:     "missing_target",
			args:     []string{"bench", "--unit=pkg/test"},
			wantCode: ExitCodeUsage,
			wantErr:  "flag --target (-t) is required",
		},
		{
			name:     "invalid_iterations",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + server.URL, "--iterations=0", "--dir=" + tempDir},
			wantCode: ExitCodeUsage,
			wantErr:  "must be positive",
		},
		{
			name:     "negative_warmup",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + server.URL, "--warmup=-1", "--dir=" + tempDir},
			wantCode: ExitCodeUsage,
			wantErr:  "must be non-negative",
		},
		{
			name:     "empty_original_cmd",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + server.URL, "--original-cmd=", "--dir=" + tempDir},
			wantCode: ExitCodeUsage,
			wantErr:  "--original-cmd cannot be empty",
		},
		{
			name:     "both_original_cmd_and_url",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + server.URL, "--original-cmd=echo hi", "--original-url=" + server.URL, "--dir=" + tempDir},
			wantCode: ExitCodeUsage,
			wantErr:  "cannot specify both --original-cmd and --original-url",
		},
		{
			name:     "zero_cases_fails_closed",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + server.URL, "--dir=" + emptyDir},
			wantCode: ExitCodeInternal,
			wantErr:  "no benchmark cases found",
		},
		{
			name:     "nonexistent_target",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + filepath.Join(tempDir, "missing-bin"), "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "does not exist or is not executable",
		},
		{
			name:     "failing_original_cmd",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + filepath.Join(tempDir, "missing-bin"), "--original-cmd=definitely-missing-original-bin", "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
		},
		{
			name:     "transport_mismatch_original_cmd_with_http_target",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + server.URL, "--original-cmd=echo hi", "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "transport mismatch",
		},
		{
			name:     "override_without_unit_original",
			args:     []string{"bench", "--unit=pkg/test", "--target=" + server.URL, "--original-cwd=sub", "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "has no recorded original command or URL",
		},
		{
			name:     "invalid_flag",
			args:     []string{"bench", "--unit=pkg/test", "--invalid-flag"},
			wantCode: ExitCodeUsage,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := runCLI(tc.args, &stdout, &stderr)
			require.Error(t, err)
			assert.Equal(t, tc.wantCode, GetExitCode(err))
			if tc.wantErr != "" {
				assert.Contains(t, err.Error(), tc.wantErr)
			}
			assert.NotContains(t, stdout.String(), "Benchmark Report")
			assert.NotContains(t, stdout.String(), "speedup_ratio")
		})
	}
}

func setupBenchWorkspace(t *testing.T, unitID string) (string, *httptest.Server) {
	t.Helper()
	tempDir := t.TempDir()

	casesDir := filepath.Join(tempDir, ".gograft", "cases", filepath.Dir(unitID))
	require.NoError(t, os.MkdirAll(casesDir, 0755))

	seedCase := adapterkit.Case{
		SchemaVersion:  adapterkit.SchemaVersionV1Alpha1,
		CaseID:         "bench-seed-001",
		UnitID:         unitID,
		Kind:           adapterkit.KindHappy,
		SourceRevision: "v1.0.0",
		Runtime:        "go",
		CapturedAt:     time.Now().UTC().Format(time.RFC3339),
		Input: adapterkit.CaseInput{
			Method: "GET",
			Path:   "/convert?amount=100&from=EUR&to=USD",
		},
		ExpectedOutput: adapterkit.CaseOutput{
			StatusCode: http.StatusOK,
			Body: map[string]any{
				"result": 108.7,
			},
		},
	}
	seedData, err := json.Marshal(seedCase)
	require.NoError(t, err)

	caseFile := filepath.Join(tempDir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	require.NoError(t, os.WriteFile(caseFile, append(seedData, '\n'), 0644))

	// Fast in-memory server
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"result":108.7}`))
	}))

	return tempDir, server
}

func TestCLI_BenchDogfoodService(t *testing.T) {
	tempDir, server := setupBenchWorkspace(t, "pkg/currency")
	defer server.Close()

	// 1. Markdown output test
	t.Run("markdown_table_output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"bench",
			"--unit=pkg/currency",
			"--target=" + server.URL,
			"--iterations=50",
			"--warmup=5",
			"--dir=" + tempDir,
		}, &stdout, &stderr)
		require.NoError(t, err)

		out := stdout.String()
		assert.Contains(t, out, "# Benchmark Report: unit `pkg/currency`")
		assert.Contains(t, out, "## Go Benchmark Results")
		assert.NotContains(t, out, "Performance Comparison")
		assert.NotContains(t, out, "Speedup Ratio")
		assert.NotContains(t, out, "Original Runtime")
		assert.Contains(t, out, "p50 Latency")
		assert.Contains(t, out, "p95 Latency")
		assert.Contains(t, out, "p99 Latency")
		assert.Contains(t, out, "Throughput")
		assert.Contains(t, out, "## Memory Allocations (Go Implementation)")
		assert.Contains(t, out, "Allocs / Op:")
		assert.Contains(t, out, "Bytes / Op:")
		assert.Contains(t, out, "## Execution Environment & Reproducibility Parameters")
		assert.Contains(t, out, "CPU Model")
		assert.Contains(t, out, "Operating System")
		assert.Contains(t, out, "Go Version")
		assert.Contains(t, out, "Measured Iterations")
		assert.Contains(t, out, "50")
	})

	// 2. JSON output and schema validation test
	t.Run("json_schema_validation", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"bench",
			"--unit=pkg/currency",
			"--target=" + server.URL,
			"--iterations=40",
			"--warmup=5",
			"--dir=" + tempDir,
			"--json",
		}, &stdout, &stderr)
		require.NoError(t, err)

		jsonData := stdout.Bytes()
		err = schemas.ValidateV2("bench.report.schema.json", jsonData)
		require.NoError(t, err, "bench --json output must validate against bench.report.schema.json")

		var report map[string]any
		require.NoError(t, json.Unmarshal(jsonData, &report))
		assert.Equal(t, "pkg/currency", report["unit_id"])
		assert.Equal(t, float64(40), report["iterations"])
		assert.Equal(t, float64(5), report["warmup"])
		assert.NotContains(t, report, "original")
		assert.NotContains(t, report, "speedup_ratio")
		assert.NotNil(t, report["go"])
		assert.NotNil(t, report["environment"])
		assert.NotEmpty(t, report["summary"])
		assert.NotContains(t, report["summary"], "faster than original")

		// Confirm report was persisted under .gograft/reports/bench_pkg_currency.json
		reportPath := filepath.Join(tempDir, ".gograft", "reports", "bench_pkg_currency.json")
		assert.FileExists(t, reportPath)
	})
}

func TestCLI_BenchComparativeHTTP(t *testing.T) {
	tempDir, fastGo := setupBenchWorkspace(t, "pkg/currency")
	defer fastGo.Close()

	slowOrig := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(40 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"result":108.7}`))
	}))
	defer slowOrig.Close()

	t.Run("json_comparative", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"bench",
			"--unit=pkg/currency",
			"--target=" + fastGo.URL,
			"--original-url=" + slowOrig.URL,
			"--iterations=4",
			"--warmup=1",
			"--dir=" + tempDir,
			"--json",
		}, &stdout, &stderr)
		require.NoError(t, err)

		jsonData := stdout.Bytes()
		require.NoError(t, schemas.ValidateV2("bench.report.schema.json", jsonData))

		var report struct {
			Original struct {
				P50NS float64 `json:"p50_ns"`
			} `json:"original"`
			Go struct {
				P50NS float64 `json:"p50_ns"`
			} `json:"go"`
			SpeedupRatio float64 `json:"speedup_ratio"`
		}
		require.NoError(t, json.Unmarshal(jsonData, &report))
		assert.GreaterOrEqual(t, report.Original.P50NS, float64(30*time.Millisecond))
		assert.Greater(t, report.SpeedupRatio, 2.0)

		reportPath := filepath.Join(tempDir, ".gograft", "reports", "bench_pkg_currency.json")
		assert.FileExists(t, reportPath)
	})

	t.Run("markdown_comparative", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"bench",
			"--unit=pkg/currency",
			"--target=" + fastGo.URL,
			"--original-url=" + slowOrig.URL,
			"--iterations=3",
			"--warmup=1",
			"--dir=" + tempDir,
		}, &stdout, &stderr)
		require.NoError(t, err)

		out := stdout.String()
		assert.Contains(t, out, "## Performance Comparison")
		assert.Contains(t, out, "| Metric | Original | Ported Go |")
		assert.Contains(t, out, "Speedup Ratio (`original.mean_ns / go.mean_ns`)")
		assert.Contains(t, out, "Original Runtime")
	})
}

func TestCLI_BenchReproducibility(t *testing.T) {
	tempDir, server := setupBenchWorkspace(t, "pkg/currency")
	defer server.Close()

	for i := 0; i < 3; i++ {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"bench",
			"--unit=pkg/currency",
			"--target=" + server.URL,
			"--iterations=60",
			"--warmup=10",
			"--dir=" + tempDir,
			"--json",
		}, &stdout, &stderr)
		require.NoError(t, err)

		var report struct {
			Go struct {
				P50NS float64 `json:"p50_ns"`
			} `json:"go"`
			Environment struct {
				CPUModel string `json:"cpu_model"`
			} `json:"environment"`
		}
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		require.NotEmpty(t, report.Environment.CPUModel, "CPU model must be populated for reproducibility")
		assert.GreaterOrEqual(t, report.Go.P50NS, 0.0)
	}
}
