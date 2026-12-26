package fuzz_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/app/fuzz"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/mohammedrefaat/gograft/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeFuzzPort is a fake implementation of fuzz.FuzzPort for testing.
type fakeFuzzPort struct {
	loadSeedCasesFunc func(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error)
	executeFuzzFunc   func(ctx context.Context, req fuzz.FuzzExecutionRequest) (*fuzz.FuzzExecutionResult, error)
	promoteCasesFunc  func(ctx context.Context, dir, unitID string, cases []*adapterkit.Case) error
	saveReportFunc    func(ctx context.Context, dir, unitID string, out *fuzz.Output) error

	promotedCases []*adapterkit.Case
	savedReport   *fuzz.Output
}

func (f *fakeFuzzPort) LoadSeedCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
	if f.loadSeedCasesFunc != nil {
		return f.loadSeedCasesFunc(ctx, dir, unitID)
	}
	return []*adapterkit.Case{
		{
			CaseID: "seed-001",
			UnitID: unitID,
			Kind:   adapterkit.KindHappy,
			Input: adapterkit.CaseInput{
				Argv: []string{"calculate", "42"},
			},
			ExpectedOutput: adapterkit.CaseOutput{
				Stdout:   "42\n",
				ExitCode: 0,
			},
		},
	}, nil
}

func (f *fakeFuzzPort) ExecuteFuzz(ctx context.Context, req fuzz.FuzzExecutionRequest) (*fuzz.FuzzExecutionResult, error) {
	if f.executeFuzzFunc != nil {
		return f.executeFuzzFunc(ctx, req)
	}
	return &fuzz.FuzzExecutionResult{
		TotalRuns:        req.Runs,
		Comparisons:      req.Runs,
		DivergencesCount: 0,
		Divergences:      []fuzz.DivergenceRecord{},
		DivergentCases:   []*adapterkit.Case{},
	}, nil
}

func (f *fakeFuzzPort) PromoteCases(ctx context.Context, dir, unitID string, cases []*adapterkit.Case) error {
	f.promotedCases = append(f.promotedCases, cases...)
	if f.promoteCasesFunc != nil {
		return f.promoteCasesFunc(ctx, dir, unitID, cases)
	}
	return nil
}

func (f *fakeFuzzPort) SaveReport(ctx context.Context, dir, unitID string, out *fuzz.Output) error {
	f.savedReport = out
	if f.saveReportFunc != nil {
		return f.saveReportFunc(ctx, dir, unitID, out)
	}
	return nil
}

func TestFuzz_ZeroDivergences(t *testing.T) {
	port := &fakeFuzzPort{}
	uc := fuzz.New(port)

	out, err := uc.Run(context.Background(), fuzz.Input{
		UnitID: "unit-calculator",
		Target: "http://example.invalid",
		Runs:   50,
	})
	require.NoError(t, err)
	require.NotNil(t, out)

	assert.Equal(t, "unit-calculator", out.UnitID)
	assert.Equal(t, 50, out.TotalRuns)
	assert.Equal(t, 0, out.DivergencesCount)
	assert.Empty(t, out.Divergences)
	assert.Equal(t, 0, out.PromotedCount)
	assert.Empty(t, out.PromotedCases)
	assert.True(t, out.Passed)
	assert.Contains(t, out.Summary, "PASS")

	// Validate JSON schema
	data, err := json.Marshal(out)
	require.NoError(t, err)
	err = schemas.ValidateV2("fuzz.report.schema.json", data)
	require.NoError(t, err, "fuzz output JSON must satisfy v2 schema: %s", string(data))
}

func TestFuzz_WithDivergences_NoPromotion(t *testing.T) {
	divergentCase := &adapterkit.Case{
		CaseID: "fuzz-unit-calc-0001",
		UnitID: "unit-calculator",
		Kind:   adapterkit.KindFuzz,
		Input: adapterkit.CaseInput{
			Argv: []string{"calculate", "-0"},
		},
		ExpectedOutput: adapterkit.CaseOutput{
			Stdout:   "0\n",
			ExitCode: 0,
		},
	}

	port := &fakeFuzzPort{
		executeFuzzFunc: func(ctx context.Context, req fuzz.FuzzExecutionRequest) (*fuzz.FuzzExecutionResult, error) {
			return &fuzz.FuzzExecutionResult{
				TotalRuns:        req.Runs,
				Comparisons:      req.Runs,
				DivergencesCount: 1,
				Divergences: []fuzz.DivergenceRecord{
					{
						CaseID:       divergentCase.CaseID,
						Input:        divergentCase.Input,
						LegacyOutput: divergentCase.ExpectedOutput,
						ModernOutput: adapterkit.CaseOutput{Stdout: "-0\n", ExitCode: 0},
						Diff:         "output stdout mismatch",
					},
				},
				DivergentCases: []*adapterkit.Case{divergentCase},
			}, nil
		},
	}
	uc := fuzz.New(port)

	out, err := uc.Run(context.Background(), fuzz.Input{
		UnitID: "unit-calculator",
		Target: "http://example.invalid",
		Runs:   100,
	})
	require.NoError(t, err)
	require.NotNil(t, out)

	assert.Equal(t, "unit-calculator", out.UnitID)
	assert.Equal(t, 100, out.TotalRuns)
	assert.Equal(t, 1, out.DivergencesCount)
	assert.Len(t, out.Divergences, 1)
	assert.Equal(t, 0, out.PromotedCount)
	assert.Empty(t, out.PromotedCases)
	assert.False(t, out.Passed)
	assert.Contains(t, out.Summary, "FAIL")
	assert.Empty(t, port.promotedCases)

	// Validate JSON schema
	data, err := json.Marshal(out)
	require.NoError(t, err)
	err = schemas.ValidateV2("fuzz.report.schema.json", data)
	require.NoError(t, err)
}

func TestFuzz_NegativeCases(t *testing.T) {
	tests := []struct {
		name        string
		input       fuzz.Input
		port        *fakeFuzzPort
		wantErr     string
		wantPassed  bool
		wantSummary string
	}{
		{
			name:    "missing_unit_id",
			input:   fuzz.Input{Target: "http://example.invalid", Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "unit ID is required",
		},
		{
			name:    "missing_target",
			input:   fuzz.Input{UnitID: "unit-calc", Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "target is required",
		},
		{
			name:    "whitespace_target",
			input:   fuzz.Input{UnitID: "unit-calc", Target: "   ", Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "target is required",
		},
		{
			name:    "promote_findings_disabled",
			input:   fuzz.Input{UnitID: "unit-calc", Target: "http://example.invalid", Runs: 5, PromoteFindings: true},
			port:    &fakeFuzzPort{},
			wantErr: "P1.3",
		},
		{
			name:  "zero_comparisons_fails",
			input: fuzz.Input{UnitID: "unit-calc", Target: "http://example.invalid", Runs: 0, Time: 10 * time.Millisecond},
			port: &fakeFuzzPort{
				executeFuzzFunc: func(ctx context.Context, req fuzz.FuzzExecutionRequest) (*fuzz.FuzzExecutionResult, error) {
					return &fuzz.FuzzExecutionResult{
						TotalRuns:        0,
						Comparisons:      0,
						DivergencesCount: 0,
					}, nil
				},
			},
			wantPassed:  false,
			wantSummary: "0/0",
		},
		{
			name:  "all_runs_error_fails",
			input: fuzz.Input{UnitID: "unit-calc", Target: "http://example.invalid", Runs: 5},
			port: &fakeFuzzPort{
				executeFuzzFunc: func(ctx context.Context, req fuzz.FuzzExecutionRequest) (*fuzz.FuzzExecutionResult, error) {
					return &fuzz.FuzzExecutionResult{
						TotalRuns:        5,
						Comparisons:      0,
						ErrorCount:       5,
						DivergencesCount: 5,
					}, nil
				},
			},
			wantPassed:  false,
			wantSummary: "FAIL",
		},
		{
			name:  "partial_errors_with_clean_comparisons_fails",
			input: fuzz.Input{UnitID: "unit-calc", Target: "http://example.invalid", Runs: 5},
			port: &fakeFuzzPort{
				executeFuzzFunc: func(ctx context.Context, req fuzz.FuzzExecutionRequest) (*fuzz.FuzzExecutionResult, error) {
					return &fuzz.FuzzExecutionResult{
						TotalRuns:        5,
						Comparisons:      4,
						ErrorCount:       1,
						DivergencesCount: 0,
					}, nil
				},
			},
			wantPassed:  false,
			wantSummary: "error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			uc := fuzz.New(tc.port)
			out, err := uc.Run(context.Background(), tc.input)
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				return
			}
			require.NoError(t, err)
			require.NotNil(t, out)
			assert.Equal(t, tc.wantPassed, out.Passed)
			assert.Contains(t, out.Summary, tc.wantSummary)
		})
	}
}

func TestDefaultFuzzPort_TargetValidation(t *testing.T) {
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "not-executable.txt")
	require.NoError(t, os.WriteFile(nonExec, []byte("plain text"), 0644))
	subDir := filepath.Join(dir, "subdir")
	require.NoError(t, os.Mkdir(subDir, 0755))

	tests := []struct {
		name    string
		target  string
		wantErr string
	}{
		{name: "empty_target", target: "", wantErr: "target is required"},
		{name: "nonexistent_target", target: filepath.Join(dir, "does-not-exist"), wantErr: "does not exist"},
		{name: "non_executable_target", target: nonExec, wantErr: "not executable"},
		{name: "directory_target", target: subDir, wantErr: "is a directory"},
		{name: "invalid_url", target: "http://", wantErr: "invalid target URL"},
	}

	port := fuzz.NewDefaultFuzzPort()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := port.ExecuteFuzz(context.Background(), fuzz.FuzzExecutionRequest{
				UnitID: "u1",
				Target: tc.target,
				Runs:   3,
				Dir:    dir,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestDefaultFuzzPort_ExecutionErrorsAreCountedAsFailures(t *testing.T) {
	// Closed local server guarantees every HTTP ExecuteCase returns a connection error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := srv.URL
	srv.Close()

	port := fuzz.NewDefaultFuzzPort()
	res, err := port.ExecuteFuzz(context.Background(), fuzz.FuzzExecutionRequest{
		UnitID: "u-err",
		Target: closedURL,
		Runs:   3,
		Dir:    t.TempDir(),
		SeedCases: []*adapterkit.Case{
			{
				CaseID: "seed-1",
				UnitID: "u-err",
				Input:  adapterkit.CaseInput{Method: "GET", Path: "/ping"},
				ExpectedOutput: adapterkit.CaseOutput{
					StatusCode: http.StatusOK,
				},
			},
		},
	})
	require.NoError(t, err)
	assert.Equal(t, 3, res.TotalRuns)
	assert.Equal(t, 0, res.Comparisons)
	assert.Equal(t, 3, res.ErrorCount)
	assert.Equal(t, 3, res.DivergencesCount)
	assert.Len(t, res.Divergences, 3)
	for _, d := range res.Divergences {
		assert.Contains(t, d.Diff, "execution error")
	}
}

func TestDefaultFuzzPort_SaveReport_RedactsSecretsAndFailsClosed(t *testing.T) {
	const fakeAWSKey = "AKIAIOSFODNN7EXAMPLE"

	t.Run("redacts_aws_key", func(t *testing.T) {
		dir := t.TempDir()
		port := fuzz.NewDefaultFuzzPort()
		out := &fuzz.Output{
			SchemaVersion:    "v2",
			UnitID:           "pkg/secret",
			TotalRuns:        1,
			DivergencesCount: 1,
			Divergences: []fuzz.DivergenceRecord{
				{
					CaseID:       "fuzz-pkg/secret-0001",
					Input:        map[string]any{"note": "ok"},
					LegacyOutput: map[string]any{"stdout": "token=" + fakeAWSKey},
					ModernOutput: map[string]any{"stdout": "token=" + fakeAWSKey},
					Diff:         "mismatch leaked " + fakeAWSKey,
				},
			},
			PromotedCases: []string{},
			CorpusPath:    filepath.Join(dir, ".gograft", "cases", "pkg_secret.jsonl"),
			Passed:        false,
			Summary:       "FAIL: detected 1 divergence(s) across 1 run(s)",
		}

		err := port.SaveReport(context.Background(), dir, "pkg/secret", out)
		require.NoError(t, err)

		reportPath := filepath.Join(dir, ".gograft", "reports", "fuzz_pkg_secret.json")
		raw, err := os.ReadFile(reportPath)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), fakeAWSKey)
		assert.Contains(t, string(raw), "AKIA")
	})

	t.Run("fails_closed_on_malformed_embedded_json", func(t *testing.T) {
		dir := t.TempDir()
		port := fuzz.NewDefaultFuzzPort()
		out := &fuzz.Output{
			SchemaVersion:    "v2",
			UnitID:           "pkg/malformed",
			TotalRuns:        1,
			DivergencesCount: 1,
			Divergences: []fuzz.DivergenceRecord{
				{
					CaseID:       "fuzz-pkg/malformed-0001",
					Input:        map[string]any{"body": "{broken json " + fakeAWSKey},
					LegacyOutput: map[string]any{"stdout": "ok"},
					ModernOutput: map[string]any{"stdout": "bad"},
					Diff:         "mismatch",
				},
			},
			PromotedCases: []string{},
			CorpusPath:    filepath.Join(dir, ".gograft", "cases", "pkg_malformed.jsonl"),
			Passed:        false,
		}

		err := port.SaveReport(context.Background(), dir, "pkg/malformed", out)
		require.Error(t, err)
		assert.Contains(t, err.Error(), "redact")

		reportPath := filepath.Join(dir, ".gograft", "reports", "fuzz_pkg_malformed.json")
		_, statErr := os.Stat(reportPath)
		assert.True(t, os.IsNotExist(statErr), "report file must not be written if redaction fails")
	})
}

func TestFuzz_Timeout(t *testing.T) {
	port := &fakeFuzzPort{
		executeFuzzFunc: func(ctx context.Context, req fuzz.FuzzExecutionRequest) (*fuzz.FuzzExecutionResult, error) {
			return &fuzz.FuzzExecutionResult{
				TotalRuns:        5,
				Comparisons:      5,
				DivergencesCount: 0,
				Divergences:      []fuzz.DivergenceRecord{},
				DivergentCases:   []*adapterkit.Case{},
			}, nil
		},
	}
	uc := fuzz.New(port)

	out, err := uc.Run(context.Background(), fuzz.Input{
		UnitID: "unit-calculator",
		Target: "http://example.invalid",
		Time:   10 * time.Millisecond,
		Runs:   0,
	})
	require.NoError(t, err)
	assert.True(t, out.Passed)
}
