package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	assert.Contains(t, out, "--target <url|bin>     Target executable or service base URL (required)")
	assert.Contains(t, out, "--original-cmd")
	assert.Contains(t, out, "--original-url")
	assert.Contains(t, out, "--original-cwd")
	assert.Contains(t, out, "--env-allow")
	assert.Contains(t, out, "--allow-network")
	assert.Contains(t, out, "--dir, -d")
	assert.Contains(t, out, "--json")
	assert.Contains(t, out, "Exit Codes:")
	assert.Contains(t, out, "Rule R-3: divergence blocks gate")
}

func TestCLI_FuzzValidationErrors(t *testing.T) {
	tempDir := t.TempDir()
	nonExec := filepath.Join(tempDir, "not-exec.txt")
	require.NoError(t, os.WriteFile(nonExec, []byte("hello"), 0o644))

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
			name:     "missing_original_spec",
			args:     []string{"fuzz", "--unit=pkg/test", "--target=http://127.0.0.1:1", "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "--original-cmd",
		},
		{
			name:     "both_original_cmd_and_url",
			args:     []string{"fuzz", "--unit=pkg/test", "--target=http://127.0.0.1:1", "--original-cmd=orig", "--original-url=http://127.0.0.1:2", "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "cannot specify both",
		},
		{
			name:     "nonexistent_target",
			args:     []string{"fuzz", "--unit=pkg/test", "--original-cmd=orig", "--target=" + filepath.Join(tempDir, "missing-bin"), "--dir=" + tempDir},
			wantCode: ExitCodeInternal,
			wantErr:  "does not exist",
		},
		{
			name:     "non_executable_target",
			args:     []string{"fuzz", "--unit=pkg/test", "--original-cmd=orig", "--target=" + nonExec, "--dir=" + tempDir},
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
	require.NoError(t, os.MkdirAll(casesDir, 0o755))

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
	require.NoError(t, os.WriteFile(caseFile, append(seedData, '\n'), 0o644))

	origServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"result": 108.7,
		})
	}))
	defer origServer.Close()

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
			"--original-url=" + origServer.URL,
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
			"--original-url=" + origServer.URL,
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
	require.NoError(t, os.MkdirAll(casesDir, 0o755))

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
	require.NoError(t, os.WriteFile(filepath.Join(casesDir, "unit-err.jsonl"), append(seedData, '\n'), 0o644))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := srv.URL
	srv.Close()

	liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer liveSrv.Close()

	tests := []struct {
		name      string
		origURL   string
		targetURL string
	}{
		{name: "target_unreachable", origURL: liveSrv.URL, targetURL: closedURL},
		{name: "original_unreachable", origURL: closedURL, targetURL: liveSrv.URL},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := runCLI([]string{
				"fuzz",
				"--unit=unit-err",
				"--original-url=" + tc.origURL,
				"--target=" + tc.targetURL,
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
		})
	}
}

func TestCLI_FuzzDivergenceAndRedaction(t *testing.T) {
	const fakeAWSKey = "AKIAIOSFODNN7EXAMPLE"
	tempDir := t.TempDir()

	casesDir := filepath.Join(tempDir, ".gograft", "cases")
	require.NoError(t, os.MkdirAll(casesDir, 0o755))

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
	require.NoError(t, os.WriteFile(caseFile, append(seedData, '\n'), 0o644))

	origServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "expected-legacy",
		})
	}))
	defer origServer.Close()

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
		"--original-url=" + origServer.URL,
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

func TestCLI_FuzzPromoteFindings_SavesRealOriginalOutputRedacted(t *testing.T) {
	const fakeAWSKey = "AKIAIOSFODNN7EXAMPLE"
	tempDir := t.TempDir()

	casesDir := filepath.Join(tempDir, ".gograft", "cases")
	require.NoError(t, os.MkdirAll(casesDir, 0o755))

	seedCase := adapterkit.Case{
		SchemaVersion: adapterkit.SchemaVersionV1Alpha1,
		CaseID:        "seed-001",
		UnitID:        "unit-promote",
		Kind:          adapterkit.KindHappy,
		Input: adapterkit.CaseInput{
			Method: "POST",
			Path:   "/transform",
			Body:   "seed-payload",
		},
		// Stale seed output — promoted case MUST NOT use this!
		ExpectedOutput: adapterkit.CaseOutput{
			StatusCode: http.StatusOK,
			Body:       "stale-seed-output",
		},
	}
	seedData, err := json.Marshal(seedCase)
	require.NoError(t, err)
	caseFile := filepath.Join(casesDir, "unit-promote.jsonl")
	require.NoError(t, os.WriteFile(caseFile, append(seedData, '\n'), 0o644))

	origServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("orig-real:" + string(body) + ":" + fakeAWSKey))
	}))
	defer origServer.Close()

	targetServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("wrong-target-output"))
	}))
	defer targetServer.Close()

	var stdout, stderr bytes.Buffer
	err = runCLI([]string{
		"fuzz",
		"--unit=unit-promote",
		"--original-url=" + origServer.URL,
		"--target=" + targetServer.URL,
		"--seed=99",
		"--runs=3",
		"--promote-findings",
		"--dir=" + tempDir,
		"--json",
	}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))

	var report map[string]any
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
	assert.Equal(t, float64(3), report["promoted_count"])
	assert.NotContains(t, stdout.String(), fakeAWSKey)

	raw, err := os.ReadFile(caseFile)
	require.NoError(t, err)
	assert.NotContains(t, string(raw), fakeAWSKey, "promoted cases must redact secrets before writing to disk")

	var promoted []adapterkit.Case
	scanner := bufio.NewScanner(bytes.NewReader(raw))
	for scanner.Scan() {
		var c adapterkit.Case
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &c))
		if c.Kind == adapterkit.KindFuzz {
			promoted = append(promoted, c)
		}
	}
	require.Len(t, promoted, 3)
	for _, c := range promoted {
		bodyStr, ok := c.ExpectedOutput.Body.(string)
		require.True(t, ok)
		assert.Contains(t, bodyStr, "orig-real:")
		assert.NotContains(t, bodyStr, "stale-seed-output")
		assert.NotContains(t, bodyStr, "wrong-target-output")
		assert.NotContains(t, bodyStr, fakeAWSKey)
	}
}

func buildHelperCLI(t *testing.T, dir, name, src string) string {
	t.Helper()
	srcPath := filepath.Join(dir, name+".go")
	require.NoError(t, os.WriteFile(srcPath, []byte(src), 0o644))
	binName := name
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "failed to build %s: %s", name, string(out))
	return binPath
}

func TestCLI_FuzzCLI_MatchingAndExitCodeDivergence(t *testing.T) {
	binDir := t.TempDir()
	origSrc := `package main
import (
	"fmt"
	"io"
	"os"
	"strings"
)
func main() {
	b, _ := io.ReadAll(os.Stdin)
	fmt.Printf("args=%s|stdin=%s\n", strings.Join(os.Args[1:], ","), string(b))
}
`
	buggyExitSrc := `package main
import (
	"fmt"
	"io"
	"os"
	"strings"
)
func main() {
	b, _ := io.ReadAll(os.Stdin)
	fmt.Printf("args=%s|stdin=%s\n", strings.Join(os.Args[1:], ","), string(b))
	os.Exit(7)
}
`
	origBin := buildHelperCLI(t, binDir, "origcli", origSrc)
	matchBin := filepath.Join(binDir, "matchcli"+filepath.Ext(origBin))
	origBytes, err := os.ReadFile(origBin)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(matchBin, origBytes, 0o755))
	buggyBin := buildHelperCLI(t, binDir, "buggycli", buggyExitSrc)

	wsDir := t.TempDir()
	casesDir := filepath.Join(wsDir, ".gograft", "cases")
	require.NoError(t, os.MkdirAll(casesDir, 0o755))
	seed := adapterkit.Case{
		SchemaVersion: adapterkit.SchemaVersionV1Alpha1,
		CaseID:        "cli-seed-1",
		UnitID:        "unit-cli",
		Kind:          adapterkit.KindHappy,
		Input: adapterkit.CaseInput{
			Argv: []string{"hello", "world"},
			Body: "sample-body",
		},
	}
	seedBytes, err := json.Marshal(seed)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(casesDir, "unit-cli.jsonl"), append(seedBytes, '\n'), 0o644))

	t.Run("matching_cli_passes", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"fuzz",
			"--unit=unit-cli",
			"--original-cmd=" + origBin,
			"--target=" + matchBin,
			"--seed=123",
			"--runs=6",
			"--dir=" + wsDir,
			"--json",
		}, &stdout, &stderr)
		require.NoError(t, err)

		var report map[string]any
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		assert.Equal(t, true, report["passed"])
		assert.Equal(t, float64(6), report["total_runs"])
		assert.Equal(t, float64(0), report["divergences_count"])
	})

	t.Run("planted_exit_code_divergence_fails", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{
			"fuzz",
			"--unit=unit-cli",
			"--original-cmd=" + origBin,
			"--target=" + buggyBin,
			"--seed=123",
			"--runs=3",
			"--dir=" + wsDir,
			"--json",
		}, &stdout, &stderr)
		require.Error(t, err)
		assert.Equal(t, ExitCodeFail, GetExitCode(err), "unexpected error: %v", err)

		var report map[string]any
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		assert.Equal(t, false, report["passed"])
		assert.Equal(t, float64(3), report["divergences_count"])
		assert.Contains(t, stdout.String(), "exit_code")
	})
}
