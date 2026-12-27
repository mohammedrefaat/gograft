package fuzz_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/app/fuzz"
	"github.com/mohammedrefaat/gograft/internal/origrunner"
	"github.com/mohammedrefaat/gograft/internal/state"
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

	lastReq       fuzz.FuzzExecutionRequest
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
	f.lastReq = req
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

type mockOrigRunner struct {
	runFunc func(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts origrunner.RunOptions) (*origrunner.RunResult, error)
}

func (m *mockOrigRunner) Run(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts origrunner.RunOptions) (*origrunner.RunResult, error) {
	return m.runFunc(ctx, spec, input, opts)
}

func TestFuzz_ZeroDivergences(t *testing.T) {
	port := &fakeFuzzPort{}
	uc := fuzz.New(port)

	out, err := uc.Run(context.Background(), fuzz.Input{
		UnitID:      "unit-calculator",
		Target:      "http://127.0.0.1:8081",
		OriginalURL: "http://127.0.0.1:8080",
		Dir:         t.TempDir(),
		Runs:        50,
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
	require.NotNil(t, port.lastReq.OriginalSpec)
	assert.Equal(t, adapterkit.OriginalTransportHTTP, port.lastReq.OriginalSpec.Transport)
	assert.Equal(t, "http://127.0.0.1:8080", port.lastReq.OriginalSpec.BaseURL)

	// Validate JSON schema
	data, err := json.Marshal(out)
	require.NoError(t, err)
	err = schemas.ValidateV2("fuzz.report.schema.json", data)
	require.NoError(t, err, "fuzz output JSON must satisfy v2 schema: %s", string(data))
}

func TestFuzz_WithDivergences_PromotionToggle(t *testing.T) {
	divergentCase := &adapterkit.Case{
		CaseID: "fuzz-unit-calculator-0001",
		UnitID: "unit-calculator",
		Kind:   adapterkit.KindFuzz,
		Input: adapterkit.CaseInput{
			Argv: []string{"calculate", "-0"},
		},
		ExpectedOutput: adapterkit.CaseOutput{
			Stdout:   "real-orig-output\n",
			ExitCode: 0,
		},
	}

	tests := []struct {
		name            string
		promote         bool
		wantPromotedLen int
	}{
		{name: "no_promotion", promote: false, wantPromotedLen: 0},
		{name: "with_promotion", promote: true, wantPromotedLen: 1},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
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
				UnitID:          "unit-calculator",
				Target:          "http://127.0.0.1:8081",
				OriginalURL:     "http://127.0.0.1:8080",
				Dir:             t.TempDir(),
				Runs:            100,
				PromoteFindings: tc.promote,
			})
			require.NoError(t, err)
			require.NotNil(t, out)

			assert.Equal(t, "unit-calculator", out.UnitID)
			assert.Equal(t, 100, out.TotalRuns)
			assert.Equal(t, 1, out.DivergencesCount)
			assert.Len(t, out.Divergences, 1)
			assert.Equal(t, tc.wantPromotedLen, out.PromotedCount)
			assert.Len(t, out.PromotedCases, tc.wantPromotedLen)
			assert.Len(t, port.promotedCases, tc.wantPromotedLen)
			assert.False(t, out.Passed)
			assert.Contains(t, out.Summary, "FAIL")

			if tc.promote {
				assert.Equal(t, "real-orig-output\n", port.promotedCases[0].ExpectedOutput.Stdout)
			}

			data, err := json.Marshal(out)
			require.NoError(t, err)
			err = schemas.ValidateV2("fuzz.report.schema.json", data)
			require.NoError(t, err)
		})
	}
}

func TestFuzz_OriginalSpecResolution(t *testing.T) {
	t.Run("missing_original_spec_fails_closed_with_hint", func(t *testing.T) {
		port := &fakeFuzzPort{}
		uc := fuzz.New(port)

		_, err := uc.Run(context.Background(), fuzz.Input{
			UnitID: "pkg/missing",
			Target: "http://127.0.0.1:8081",
			Dir:    t.TempDir(),
			Runs:   5,
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "gograft record")
		assert.Contains(t, err.Error(), "--original-cmd")
	})

	t.Run("loads_recorded_unit_original", func(t *testing.T) {
		dir := t.TempDir()
		store := state.NewStore(dir)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			ID: "pkg/recorded",
			Original: &adapterkit.OriginalSpec{
				Transport: adapterkit.OriginalTransportHTTP,
				BaseURL:   "http://127.0.0.1:9001",
			},
		}))

		port := &fakeFuzzPort{}
		uc := fuzz.New(port)

		out, err := uc.Run(context.Background(), fuzz.Input{
			UnitID: "pkg/recorded",
			Target: "http://127.0.0.1:9002",
			Dir:    dir,
			Runs:   3,
		})
		require.NoError(t, err)
		assert.True(t, out.Passed)
		require.NotNil(t, port.lastReq.OriginalSpec)
		assert.Equal(t, "http://127.0.0.1:9001", port.lastReq.OriginalSpec.BaseURL)
	})

	t.Run("override_takes_precedence_over_unit_original", func(t *testing.T) {
		dir := t.TempDir()
		store := state.NewStore(dir)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			ID: "pkg/override",
			Original: &adapterkit.OriginalSpec{
				Transport: adapterkit.OriginalTransportHTTP,
				BaseURL:   "http://127.0.0.1:9001",
			},
		}))

		port := &fakeFuzzPort{}
		uc := fuzz.New(port)

		out, err := uc.Run(context.Background(), fuzz.Input{
			UnitID:       "pkg/override",
			Target:       "http://127.0.0.1:9002",
			OriginalURL:  "http://127.0.0.1:9999",
			EnvAllowlist: []string{"APP_MODE"},
			AllowNetwork: true,
			Dir:          dir,
			Runs:         3,
		})
		require.NoError(t, err)
		assert.True(t, out.Passed)
		require.NotNil(t, port.lastReq.OriginalSpec)
		assert.Equal(t, "http://127.0.0.1:9999", port.lastReq.OriginalSpec.BaseURL)
		assert.Equal(t, []string{"APP_MODE"}, port.lastReq.OriginalSpec.EnvAllowlist)
		assert.True(t, port.lastReq.OriginalSpec.AllowNetwork)
	})
}

func TestFuzz_NegativeCases(t *testing.T) {
	dir := t.TempDir()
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
			input:   fuzz.Input{Target: "http://127.0.0.1:8081", OriginalURL: "http://127.0.0.1:8080", Dir: dir, Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "unit ID is required",
		},
		{
			name:    "missing_target",
			input:   fuzz.Input{UnitID: "unit-calc", OriginalURL: "http://127.0.0.1:8080", Dir: dir, Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "target is required",
		},
		{
			name:    "whitespace_target",
			input:   fuzz.Input{UnitID: "unit-calc", Target: "   ", OriginalURL: "http://127.0.0.1:8080", Dir: dir, Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "target is required",
		},
		{
			name:    "both_original_cmd_and_url",
			input:   fuzz.Input{UnitID: "unit-calc", Target: "http://127.0.0.1:8081", OriginalCmd: "orig-bin", OriginalURL: "http://127.0.0.1:8080", Dir: dir, Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "cannot specify both",
		},
		{
			name:    "missing_original_spec",
			input:   fuzz.Input{UnitID: "unit-no-orig", Target: "http://127.0.0.1:8081", Dir: dir, Runs: 5},
			port:    &fakeFuzzPort{},
			wantErr: "--original-cmd",
		},
		{
			name:  "zero_comparisons_fails",
			input: fuzz.Input{UnitID: "unit-calc", Target: "http://127.0.0.1:8081", OriginalURL: "http://127.0.0.1:8080", Dir: dir, Runs: 0, Time: 10 * time.Millisecond},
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
			input: fuzz.Input{UnitID: "unit-calc", Target: "http://127.0.0.1:8081", OriginalURL: "http://127.0.0.1:8080", Dir: dir, Runs: 5},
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
			input: fuzz.Input{UnitID: "unit-calc", Target: "http://127.0.0.1:8081", OriginalURL: "http://127.0.0.1:8080", Dir: dir, Runs: 5},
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

func TestDefaultFuzzPort_TargetAndSpecValidation(t *testing.T) {
	dir := t.TempDir()
	nonExec := filepath.Join(dir, "not-executable.txt")
	require.NoError(t, os.WriteFile(nonExec, []byte("plain text"), 0o644))
	subDir := filepath.Join(dir, "subdir")
	require.NoError(t, os.Mkdir(subDir, 0o755))

	httpSpec := &adapterkit.OriginalSpec{
		Transport: adapterkit.OriginalTransportHTTP,
		BaseURL:   "http://127.0.0.1:8080",
	}
	cliSpec := &adapterkit.OriginalSpec{
		Transport: adapterkit.OriginalTransportCLI,
		Cmd:       []string{"orig-bin"},
	}

	tests := []struct {
		name    string
		spec    *adapterkit.OriginalSpec
		target  string
		wantErr string
	}{
		{name: "nil_original_spec", spec: nil, target: "http://127.0.0.1:8081", wantErr: "--original-cmd"},
		{name: "transport_mismatch_http_vs_cli", spec: httpSpec, target: nonExec, wantErr: "transport mismatch"},
		{name: "transport_mismatch_cli_vs_http", spec: cliSpec, target: "http://127.0.0.1:8081", wantErr: "transport mismatch"},
		{name: "empty_target", spec: cliSpec, target: "", wantErr: "target is required"},
		{name: "nonexistent_target", spec: cliSpec, target: filepath.Join(dir, "does-not-exist"), wantErr: "does not exist"},
		{name: "non_executable_target", spec: cliSpec, target: nonExec, wantErr: "not executable"},
		{name: "directory_target", spec: cliSpec, target: subDir, wantErr: "is a directory"},
		{name: "invalid_url", spec: httpSpec, target: "http://", wantErr: "invalid target URL"},
	}

	port := fuzz.NewDefaultFuzzPort()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := port.ExecuteFuzz(context.Background(), fuzz.FuzzExecutionRequest{
				UnitID:       "u1",
				Target:       tc.target,
				OriginalSpec: tc.spec,
				Runs:         3,
				Dir:          dir,
			})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestDefaultFuzzPort_DifferentialHTTP(t *testing.T) {
	t.Run("exact_same_mutated_input_matching_passes", func(t *testing.T) {
		var mu sync.Mutex
		var origBodies, targetBodies []string

		origSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			origBodies = append(origBodies, string(body))
			mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("echo:" + string(body)))
		}))
		defer origSrv.Close()

		targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			targetBodies = append(targetBodies, string(body))
			mu.Unlock()
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("echo:" + string(body)))
		}))
		defer targetSrv.Close()

		port := fuzz.NewDefaultFuzzPort()
		res, err := port.ExecuteFuzz(context.Background(), fuzz.FuzzExecutionRequest{
			UnitID: "u-echo",
			Target: targetSrv.URL,
			OriginalSpec: &adapterkit.OriginalSpec{
				Transport: adapterkit.OriginalTransportHTTP,
				BaseURL:   origSrv.URL,
			},
			Seed: 42,
			Runs: 8,
			Dir:  t.TempDir(),
			SeedCases: []*adapterkit.Case{
				{
					CaseID: "seed-1",
					UnitID: "u-echo",
					Input:  adapterkit.CaseInput{Method: "POST", Path: "/echo", Body: `{"msg":"hello"}`},
				},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, 8, res.TotalRuns)
		assert.Equal(t, 8, res.Comparisons)
		assert.Equal(t, 0, res.ErrorCount)
		assert.Equal(t, 0, res.DivergencesCount)
		assert.Equal(t, origBodies, targetBodies, "original and target must receive the exact same mutated inputs")
	})

	t.Run("planted_divergence_uses_real_original_output", func(t *testing.T) {
		origSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{"echo": string(body), "source": "orig"})
		}))
		defer origSrv.Close()

		targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			body, _ := io.ReadAll(r.Body)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			// Planted bug: returns wrong source value on every mutated input
			_ = json.NewEncoder(w).Encode(map[string]any{"echo": string(body), "source": "buggy-target"})
		}))
		defer targetSrv.Close()

		port := fuzz.NewDefaultFuzzPort()
		res, err := port.ExecuteFuzz(context.Background(), fuzz.FuzzExecutionRequest{
			UnitID: "u-div",
			Target: targetSrv.URL,
			OriginalSpec: &adapterkit.OriginalSpec{
				Transport: adapterkit.OriginalTransportHTTP,
				BaseURL:   origSrv.URL,
			},
			Seed: 7,
			Runs: 4,
			Dir:  t.TempDir(),
			SeedCases: []*adapterkit.Case{
				{
					CaseID:         "seed-1",
					UnitID:         "u-div",
					Input:          adapterkit.CaseInput{Method: "POST", Path: "/echo", Body: `{"x":1}`},
					ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Body: map[string]any{"stale": "seed"}},
				},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, 4, res.TotalRuns)
		assert.Equal(t, 4, res.Comparisons)
		assert.Equal(t, 0, res.ErrorCount)
		assert.Equal(t, 4, res.DivergencesCount)
		require.Len(t, res.DivergentCases, 4)

		for i, c := range res.DivergentCases {
			bodyStr, ok := c.ExpectedOutput.Body.(string)
			require.True(t, ok, "expected original raw body string on case %d", i)
			assert.Contains(t, bodyStr, `"source":"orig"`)
			assert.NotContains(t, bodyStr, "stale")
			assert.NotContains(t, bodyStr, "buggy-target")
		}
		// Rule 2: sorted deterministically by CaseID
		for i := 1; i < len(res.Divergences); i++ {
			assert.LessOrEqual(t, res.Divergences[i-1].CaseID, res.Divergences[i].CaseID)
		}
	})

	t.Run("execution_errors_on_either_side_count_as_failures", func(t *testing.T) {
		closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
		closedURL := closedSrv.URL
		closedSrv.Close()

		liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ok"))
		}))
		defer liveSrv.Close()

		cases := []struct {
			name      string
			origURL   string
			targetURL string
			wantDiff  string
		}{
			{name: "original_error", origURL: closedURL, targetURL: liveSrv.URL, wantDiff: "original execution error"},
			{name: "target_error", origURL: liveSrv.URL, targetURL: closedURL, wantDiff: "target execution error"},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				port := fuzz.NewDefaultFuzzPort()
				res, err := port.ExecuteFuzz(context.Background(), fuzz.FuzzExecutionRequest{
					UnitID: "u-err",
					Target: tc.targetURL,
					OriginalSpec: &adapterkit.OriginalSpec{
						Transport: adapterkit.OriginalTransportHTTP,
						BaseURL:   tc.origURL,
					},
					Runs: 3,
					Dir:  t.TempDir(),
					SeedCases: []*adapterkit.Case{
						{
							CaseID: "seed-1",
							UnitID: "u-err",
							Input:  adapterkit.CaseInput{Method: "GET", Path: "/ping"},
						},
					},
				})
				require.NoError(t, err)
				assert.Equal(t, 3, res.TotalRuns)
				assert.Equal(t, 0, res.Comparisons)
				assert.Equal(t, 3, res.ErrorCount)
				assert.Equal(t, 3, res.DivergencesCount)
				assert.Empty(t, res.DivergentCases, "execution errors must not promote incomplete cases")
				for _, d := range res.Divergences {
					assert.Contains(t, d.Diff, tc.wantDiff)
				}
			})
		}
	})

	t.Run("mock_orig_runner_error_counted", func(t *testing.T) {
		liveSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		}))
		defer liveSrv.Close()

		port := fuzz.NewDefaultFuzzPortWithRunner(&mockOrigRunner{
			runFunc: func(ctx context.Context, spec *adapterkit.OriginalSpec, input adapterkit.CaseInput, opts origrunner.RunOptions) (*origrunner.RunResult, error) {
				return nil, errors.New("boom from original")
			},
		})
		res, err := port.ExecuteFuzz(context.Background(), fuzz.FuzzExecutionRequest{
			UnitID: "u-mock",
			Target: liveSrv.URL,
			OriginalSpec: &adapterkit.OriginalSpec{
				Transport: adapterkit.OriginalTransportHTTP,
				BaseURL:   liveSrv.URL,
			},
			Runs: 2,
			Dir:  t.TempDir(),
			SeedCases: []*adapterkit.Case{
				{CaseID: "s1", UnitID: "u-mock", Input: adapterkit.CaseInput{Method: "GET", Path: "/"}},
			},
		})
		require.NoError(t, err)
		assert.Equal(t, 2, res.ErrorCount)
		assert.Equal(t, 0, res.Comparisons)
		assert.Contains(t, res.Divergences[0].Diff, "boom from original")
	})
}

func TestDefaultFuzzPort_PromoteCases_RedactsAndFailsClosed(t *testing.T) {
	const fakeAWSKey = "AKIAIOSFODNN7EXAMPLE"

	t.Run("redacts_secrets_and_preserves_original_output", func(t *testing.T) {
		dir := t.TempDir()
		port := fuzz.NewDefaultFuzzPort()
		err := port.PromoteCases(context.Background(), dir, "pkg/promote", []*adapterkit.Case{
			{
				SchemaVersion: adapterkit.SchemaVersionV1Alpha1,
				CaseID:        "fuzz-pkg/promote-0001",
				UnitID:        "pkg/promote",
				Kind:          adapterkit.KindFuzz,
				Input:         adapterkit.CaseInput{Argv: []string{"--token=" + fakeAWSKey}, Body: "hello " + fakeAWSKey},
				ExpectedOutput: adapterkit.CaseOutput{
					Stdout:       "orig-out " + fakeAWSKey,
					Stderr:       "orig-err " + fakeAWSKey,
					ErrorMessage: "orig-err " + fakeAWSKey,
					ExitCode:     2,
				},
			},
		})
		require.NoError(t, err)

		casesPath := filepath.Join(dir, ".gograft", "cases", "pkg", "promote.jsonl")
		raw, err := os.ReadFile(casesPath)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), fakeAWSKey, "promoted case must never contain raw secret")

		scanner := bufio.NewScanner(bytes.NewReader(raw))
		require.True(t, scanner.Scan())
		var promoted adapterkit.Case
		require.NoError(t, json.Unmarshal(scanner.Bytes(), &promoted))
		assert.Equal(t, adapterkit.KindFuzz, promoted.Kind)
		assert.Equal(t, 2, promoted.ExpectedOutput.ExitCode)
		assert.Contains(t, promoted.ExpectedOutput.Stdout, "orig-out ")
		assert.NotContains(t, promoted.ExpectedOutput.Stdout, fakeAWSKey)
		assert.NotContains(t, promoted.ExpectedOutput.Stderr, fakeAWSKey)
		assert.NotContains(t, promoted.ExpectedOutput.ErrorMessage, fakeAWSKey)
	})

	t.Run("fails_closed_on_malformed_json_without_creating_dir", func(t *testing.T) {
		dir := t.TempDir()
		port := fuzz.NewDefaultFuzzPort()
		err := port.PromoteCases(context.Background(), dir, "pkg/bad", []*adapterkit.Case{
			{
				CaseID: "fuzz-bad-0001",
				UnitID: "pkg/bad",
				Input:  adapterkit.CaseInput{Body: "{aest\": true}"},
			},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "redact")

		_, statErr := os.Stat(filepath.Join(dir, ".gograft", "cases"))
		assert.True(t, os.IsNotExist(statErr), "cases dir must not be created on redaction error")
	})

	t.Run("rejects_path_traversal_unit_id", func(t *testing.T) {
		dir := t.TempDir()
		port := fuzz.NewDefaultFuzzPort()
		err := port.PromoteCases(context.Background(), dir, "../escape", []*adapterkit.Case{
			{CaseID: "c1", UnitID: "../escape"},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "escapes")
	})
}

func TestDefaultFuzzPort_SaveReport_RedactsSecretsAndHandlesMalformedJSON(t *testing.T) {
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

	t.Run("handles_mutated_malformed_json_and_redacts_secrets", func(t *testing.T) {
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
					Input:        map[string]any{"body": `{aest": true} ` + fakeAWSKey},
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
		require.NoError(t, err)

		reportPath := filepath.Join(dir, ".gograft", "reports", "fuzz_pkg_malformed.json")
		raw, err := os.ReadFile(reportPath)
		require.NoError(t, err)
		assert.NotContains(t, string(raw), fakeAWSKey, "secret inside malformed mutated JSON must be redacted")
		assert.Contains(t, string(raw), `{aest`)

		// Verify MarshalRedactedReportJSON matches for stdout --json
		jsonBytes, err := fuzz.MarshalRedactedReportJSON(out)
		require.NoError(t, err)
		assert.NotContains(t, string(jsonBytes), fakeAWSKey)
		assert.NoError(t, schemas.ValidateV2("fuzz.report.schema.json", jsonBytes))
	})

	t.Run("rejects_traversal_without_creating_reports_dir", func(t *testing.T) {
		dir := t.TempDir()
		port := fuzz.NewDefaultFuzzPort()
		err := port.SaveReport(context.Background(), dir, "../escape", &fuzz.Output{
			SchemaVersion: "v2",
			UnitID:        "../escape",
			Divergences:   []fuzz.DivergenceRecord{},
			PromotedCases: []string{},
		})
		require.Error(t, err)

		_, statErr := os.Stat(filepath.Join(dir, ".gograft", "reports"))
		assert.True(t, os.IsNotExist(statErr), "reports dir must not be created on error")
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
		UnitID:      "unit-calculator",
		Target:      "http://127.0.0.1:8081",
		OriginalURL: "http://127.0.0.1:8080",
		Dir:         t.TempDir(),
		Time:        10 * time.Millisecond,
		Runs:        0,
	})
	require.NoError(t, err)
	assert.True(t, out.Passed)
}
