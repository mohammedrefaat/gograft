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

func TestCLI_FuzzHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"fuzz", "--help"}, &stdout, &stderr)
	require.NoError(t, err)

	out := stdout.String()
	assert.Contains(t, out, "Usage:")
	assert.Contains(t, out, "gograft fuzz")
	assert.Contains(t, out, "--unit, -u")
	assert.Contains(t, out, "--time, -t")
	assert.Contains(t, out, "--runs, -r")
	assert.Contains(t, out, "--seed")
	assert.Contains(t, out, "--max-input-bytes")
	assert.Contains(t, out, "--promote-findings")
	assert.Contains(t, out, "P1.3")
	assert.Contains(t, out, "--target <url|bin>     Target executable or service base URL (required)")
	assert.Contains(t, out, "--dir, -d")
	assert.Contains(t, out, "--json")
	assert.Contains(t, out, "Exit Codes:")
	assert.Contains(t, out, "Rule R-3: divergence blocks gate")
}

func TestCLI_FuzzValidationErrors(t *testing.T) {
	tempDir := t.TempDir()
	nonExec := filepath.Join(tempDir, "not-exec.txt")
	require.NoError(t, os.WriteFile(nonExec, []byte("hello"), 0644))

	tests := []struct {
		name     string
		args     []string
		wantCode int
		wantErr  string
	}{
		{
			name:     "missing_unit",
			args:     []string{"fuzz"},
			wantCode: ExitCodeUsage,
			wantErr:  "flag --unit (-u) is required",
		},
		{
			name:     "missing_target",
			args:     []string{"fuzz", "--unit=pkg/test", "--dir=" + tempDir},
			wantCode: ExitCodeUsage,
			wantErr:  "flag --target is required",
		},
		{
			name:     "promote_findings_disabled",
			args:     []string{"fuzz", "--unit=pkg/test", "--target=http://127.0.0.1:1", "--promote-findings", "--dir=" + tempDir},
			wantCode: ExitCodeUsage,
			wantErr:  "P1.3",
		},
		{
			name:     "nonexistent_target",
			args:     []string{"fuzz", "--unit=pkg/test", "--target=" + filepath.Join(tempDir, "missing-bin"), "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "does not exist",
		},
		{
			name:     "non_executable_target",
			args:     []string{"fuzz", "--unit=pkg/test", "--target=" + nonExec, "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "not executable",
		},
		{
			name:     "invalid_flag",
			args:     []string{"fuzz", "--unit=pkg/test", "--invalid-flag"},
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
		})
	}
}

func TestCLI_FuzzDogfoodService(t *testing.T) {
	tempDir := t.TempDir()

	// Initialize workspace layout
	casesDir := filepath.Join(tempDir, ".gograft", "cases", "pkg")
	require.NoError(t, os.MkdirAll(casesDir, 0755))

	seedCase := adapterkit.Case{
		SchemaVersion:  adapterkit.SchemaVersionV1Alpha1,
		CaseID:         "dogfood-curr-001",
		UnitID:         "pkg/currency",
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

	caseFile := filepath.Join(casesDir, "currency.jsonl")
	require.NoError(t, os.WriteFile(caseFile, append(seedData, '\n'), 0644))

	matchingServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": 108.7,
		})
	}))
	defer matchingServer.Close()

	// Run fuzz command against matching target (table output)
	t.Run("table_output", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"fuzz",
			"--unit=pkg/currency",
			"--target=" + matchingServer.URL,
			"--runs=10",
			"--dir=" + tempDir,
		}, &stdout, &stderr)
		require.NoError(t, err)

		out := stdout.String()
		assert.Contains(t, out, `gograft fuzz: unit "pkg/currency"`)
		assert.Contains(t, out, "Total Runs:        10")
		assert.Contains(t, out, "Divergences:       0")
		assert.Contains(t, out, "Status:            PASS")
	})

	// Run fuzz command with --json and validate against schema
	t.Run("json_schema_validation", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"fuzz",
			"--unit=pkg/currency",
			"--target=" + matchingServer.URL,
			"--runs=15",
			"--dir=" + tempDir,
			"--json",
		}, &stdout, &stderr)
		require.NoError(t, err)

		jsonData := stdout.Bytes()
		err = schemas.ValidateV2("fuzz.report.schema.json", jsonData)
		require.NoError(t, err, "fuzz --json output must validate against fuzz.report.schema.json")

		var report map[string]any
		require.NoError(t, json.Unmarshal(jsonData, &report))
		assert.Equal(t, "pkg/currency", report["unit_id"])
		assert.Equal(t, float64(15), report["total_runs"])
		assert.Equal(t, float64(0), report["divergences_count"])
		assert.Equal(t, true, report["passed"])

		// Verify report persisted to .gograft/reports/fuzz_pkg_currency.json
		reportFile := filepath.Join(tempDir, ".gograft", "reports", "fuzz_pkg_currency.json")
		assert.FileExists(t, reportFile)
	})
}

func TestCLI_FuzzAllRunsErrorFails(t *testing.T) {
	tempDir := t.TempDir()
	casesDir := filepath.Join(tempDir, ".gograft", "cases")
	require.NoError(t, os.MkdirAll(casesDir, 0755))

	seedCase := adapterkit.Case{
		SchemaVersion: adapterkit.SchemaVersionV1Alpha1,
		CaseID:        "err-seed-001",
		UnitID:        "unit-err",
		Kind:          adapterkit.KindHappy,
		Input:         adapterkit.CaseInput{Method: "GET", Path: "/ping"},
		ExpectedOutput: adapterkit.CaseOutput{
			StatusCode: http.StatusOK,
		},
	}
	seedData, err := json.Marshal(seedCase)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(casesDir, "unit-err.jsonl"), append(seedData, '\n'), 0644))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := srv.URL
	srv.Close()

	var stdout, stderr bytes.Buffer
	err = runCLI([]string{
		"fuzz",
		"--unit=unit-err",
		"--target=" + closedURL,
		"--runs=3",
		"--dir=" + tempDir,
		"--json",
	}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))

	var report map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
	assert.Equal(t, false, report["passed"])
	assert.Equal(t, float64(3), report["total_runs"])
	assert.Equal(t, float64(3), report["divergences_count"])
}

func TestCLI_FuzzDivergenceAndRedaction(t *testing.T) {
	const fakeAWSKey = "AKIAIOSFODNN7EXAMPLE"
	tempDir := t.TempDir()

	casesDir := filepath.Join(tempDir, ".gograft", "cases")
	require.NoError(t, os.MkdirAll(casesDir, 0755))

	seedCase := adapterkit.Case{
		SchemaVersion:  adapterkit.SchemaVersionV1Alpha1,
		CaseID:         "seed-001",
		UnitID:         "unit-diverge",
		Kind:           adapterkit.KindHappy,
		SourceRevision: "v1.0.0",
		Runtime:        "go",
		CapturedAt:     time.Now().UTC().Format(time.RFC3339),
		Input: adapterkit.CaseInput{
			Method: "GET",
			Path:   "/test",
		},
		ExpectedOutput: adapterkit.CaseOutput{
			StatusCode: http.StatusOK,
			Body: map[string]any{
				"status": "expected-legacy",
			},
		},
	}
	seedData, err := json.Marshal(seedCase)
	require.NoError(t, err)

	caseFile := filepath.Join(casesDir, "unit-diverge.jsonl")
	require.NoError(t, os.WriteFile(caseFile, append(seedData, '\n'), 0644))

	// Mock server that produces diverging responses containing a fake AWS key.
	divergentServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "divergent-modern-output-" + fakeAWSKey,
		})
	}))
	defer divergentServer.Close()

	var stdout, stderr bytes.Buffer
	err = runCLI([]string{
		"fuzz",
		"--unit=unit-diverge",
		"--target=" + divergentServer.URL,
		"--runs=5",
		"--dir=" + tempDir,
		"--json",
	}, &stdout, &stderr)

	// Rule R-3: divergence blocks gate -> exit code 1
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))

	jsonData := stdout.Bytes()
	err = schemas.ValidateV2("fuzz.report.schema.json", jsonData)
	require.NoError(t, err)
	assert.NotContains(t, string(jsonData), fakeAWSKey, "fake AWS key must not appear in stdout")

	var report map[string]any
	require.NoError(t, json.Unmarshal(jsonData, &report))
	assert.Equal(t, "unit-diverge", report["unit_id"])
	assert.Equal(t, false, report["passed"])
	assert.Greater(t, report["divergences_count"], float64(0))
	assert.Equal(t, float64(0), report["promoted_count"])

	reportFile := filepath.Join(tempDir, ".gograft", "reports", "fuzz_unit-diverge.json")
	saved, err := os.ReadFile(reportFile)
	require.NoError(t, err)
	assert.NotContains(t, string(saved), fakeAWSKey, "fake AWS key must not appear in fuzz report")
}
