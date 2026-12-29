package e2e_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	cliadapter "github.com/mohammedrefaat/gograft/adapters/application/cli"
	httpadapter "github.com/mohammedrefaat/gograft/adapters/application/http"
	"github.com/mohammedrefaat/gograft/internal/comparator"
	"github.com/mohammedrefaat/gograft/internal/recorder"
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/replay"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestE2E_Area1_HTTPReplayParityAndDiff(t *testing.T) {
	wsDir, headSHA := newGitWorkspace(t)
	store, err := state.InitializeWorkspace(wsDir, "http-parity-e2e", "python")
	require.NoError(t, err)

	// Legacy HTTP server
	legacySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Date"] = nil // suppress wall-clock Date header for deterministic replay
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-App-Version", "1.0")
		switch r.URL.Path {
		case "/api/calc":
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"result":42,"currency":"USD"}`))
		case "/api/error":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_amount"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":"not_found"}`))
		}
	}))
	defer legacySrv.Close()

	// Record cases against legacy HTTP server
	legacyDriver := httpadapter.NewAdapter(httpadapter.WithBaseURL(legacySrv.URL))
	rec := recorder.New(recorder.Config{
		WorkspaceRoot:  wsDir,
		SourceRevision: headSHA,
		Store:          store,
	})

	inputs := []adapterkit.CaseInput{
		{Method: http.MethodGet, Path: "/api/calc"},
		{Method: http.MethodGet, Path: "/api/error"},
	}
	for _, in := range inputs {
		res, err := rec.RecordCase(context.Background(), "billing", in, adapterkit.KindHappy, func(ctx context.Context, ci adapterkit.CaseInput) (*adapterkit.CaseOutput, error) {
			return legacyDriver.ExecuteCase(ctx, &adapterkit.Case{Input: ci})
		})
		require.NoError(t, err)
		require.NotNil(t, res.Case)
	}

	cases := loadUnitCases(t, store, "billing")
	require.Len(t, cases, 2)

	// Table-driven parity vs. mismatch targets
	tests := []struct {
		name           string
		handler        http.HandlerFunc
		wantPassed     int
		wantFailed     int
		wantPathSubstr string
	}{
		{
			name: "identical Go implementation passes all cases",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-App-Version", "1.0")
				switch r.URL.Path {
				case "/api/calc":
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"currency":"USD","result":42}`)) // key order differs; structural JSON matches
				case "/api/error":
					w.WriteHeader(http.StatusBadRequest)
					_, _ = w.Write([]byte(`{"error":"invalid_amount"}`))
				}
			},
			wantPassed: 2,
			wantFailed: 0,
		},
		{
			name: "status code mismatch fails replay",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-App-Version", "1.0")
				if r.URL.Path == "/api/calc" {
					w.WriteHeader(http.StatusCreated) // mismatch: 201 vs 200
					_, _ = w.Write([]byte(`{"result":42,"currency":"USD"}`))
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_amount"}`))
			},
			wantPassed:     1,
			wantFailed:     1,
			wantPathSubstr: "status_code",
		},
		{
			name: "JSON payload mismatch fails replay",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-App-Version", "1.0")
				if r.URL.Path == "/api/calc" {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"result":99,"currency":"USD"}`)) // mismatch: 99 vs 42
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_amount"}`))
			},
			wantPassed:     1,
			wantFailed:     1,
			wantPathSubstr: "result",
		},
		{
			name: "header mismatch fails replay",
			handler: func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.Header().Set("X-App-Version", "2.0") // mismatch: 2.0 vs 1.0
				if r.URL.Path == "/api/calc" {
					w.WriteHeader(http.StatusOK)
					_, _ = w.Write([]byte(`{"result":42,"currency":"USD"}`))
					return
				}
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":"invalid_amount"}`))
			},
			wantPassed:     0,
			wantFailed:     2,
			wantPathSubstr: "headers",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			goSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header()["Date"] = nil
				tc.handler(w, r)
			}))
			defer goSrv.Close()

			driver := httpadapter.NewAdapter(httpadapter.WithBaseURL(goSrv.URL))
			engine := replay.New(replay.WithJobs(2), replay.WithMode(comparator.ModeHTTPContract))
			report, err := engine.ReplayCases(context.Background(), "billing", cases, driver)
			require.NoError(t, err)
			assert.Equal(t, tc.wantPassed, report.PassedCases)
			assert.Equal(t, tc.wantFailed, report.FailedCases)

			if tc.wantPathSubstr != "" {
				found := false
				for _, r := range report.Results {
					for _, m := range r.Mismatches {
						if strings.Contains(strings.ToLower(m.Path), tc.wantPathSubstr) {
							found = true
						}
					}
				}
				assert.True(t, found, "expected mismatch path containing %q, got results: %+v", tc.wantPathSubstr, report.Results)
			}
		})
	}
}

func TestE2E_Area1_CLIReplayParityAndMismatch(t *testing.T) {
	wsDir, headSHA := newGitWorkspace(t)
	store, err := state.InitializeWorkspace(wsDir, "cli-parity-e2e", "go")
	require.NoError(t, err)

	legacyBin := buildFixtureBinary(t, "legacy-cli", `package main
import (
	"fmt"
	"os"
)
func main() {
	if len(os.Args) > 1 && os.Args[1] == "fail" {
		fmt.Fprintln(os.Stderr, "bad input")
		os.Exit(2)
	}
	fmt.Println("ok:42")
}
`)
	portedGoodBin := buildFixtureBinary(t, "ported-good-cli", `package main
import (
	"fmt"
	"os"
)
func main() {
	if len(os.Args) > 1 && os.Args[1] == "fail" {
		fmt.Fprintln(os.Stderr, "bad input")
		os.Exit(2)
	}
	fmt.Println("ok:42")
}
`)
	portedBadBin := buildFixtureBinary(t, "ported-bad-cli", `package main
import (
	"fmt"
	"os"
)
func main() {
	if len(os.Args) > 1 && os.Args[1] == "fail" {
		fmt.Fprintln(os.Stderr, "different error")
		os.Exit(1)
	}
	fmt.Println("ok:42")
}
`)

	legacyDriver := cliadapter.NewAdapter(legacyBin, cliadapter.WithWorkingDir(wsDir))
	rec := recorder.New(recorder.Config{
		WorkspaceRoot:  wsDir,
		SourceRevision: headSHA,
		Store:          store,
	})

	for _, argv := range [][]string{{"ok"}, {"fail"}} {
		_, err := rec.RecordCase(context.Background(), "cli-unit", adapterkit.CaseInput{Argv: argv}, adapterkit.KindHappy, func(ctx context.Context, ci adapterkit.CaseInput) (*adapterkit.CaseOutput, error) {
			return legacyDriver.ExecuteCase(ctx, &adapterkit.Case{Input: ci})
		})
		require.NoError(t, err)
	}

	cases := loadUnitCases(t, store, "cli-unit")
	require.Len(t, cases, 2)

	engine := replay.New(replay.WithJobs(2))

	goodReport, err := engine.ReplayCases(context.Background(), "cli-unit", cases, cliadapter.NewAdapter(portedGoodBin, cliadapter.WithWorkingDir(wsDir)))
	require.NoError(t, err)
	assert.Equal(t, 2, goodReport.PassedCases)
	assert.Equal(t, 0, goodReport.FailedCases)

	badReport, err := engine.ReplayCases(context.Background(), "cli-unit", cases, cliadapter.NewAdapter(portedBadBin, cliadapter.WithWorkingDir(wsDir)))
	require.NoError(t, err)
	assert.Equal(t, 1, badReport.PassedCases)
	assert.Equal(t, 1, badReport.FailedCases)
}

func TestE2E_Area1_EdgeCases_VolatileTimeoutMalformedLargeAndDeterminism(t *testing.T) {
	t.Run("malformed and truncated JSONL recordings fail closed on load", func(t *testing.T) {
		wsDir := t.TempDir()
		store, err := state.InitializeWorkspace(wsDir, "malformed-e2e", "go")
		require.NoError(t, err)

		casesFile := filepath.Join(store.CasesDir(), "broken.jsonl")
		require.NoError(t, os.WriteFile(casesFile, []byte("{\"case_id\":\"c1\",\"unit_id\":\"broken\"}\n{\"case_id\":\"c2\",\"truncated"), 0644))

		// Invoke real gograft CLI replay against malformed JSONL — must fail with non-zero exit code
		_, stderr, code := runGograft(t, wsDir, nil, "replay", "--unit=broken", "--target=http://127.0.0.1:1", "--dir="+wsDir)
		assert.NotEqual(t, 0, code, "truncated JSONL recording must fail closed in CLI replay")
		assert.NotEmpty(t, stderr)
	})

	t.Run("nondeterministic volatile fields auto-detected via dual-run and wildcarded in replay", func(t *testing.T) {
		wsDir, headSHA := newGitWorkspace(t)
		store, err := state.InitializeWorkspace(wsDir, "volatile-e2e", "go")
		require.NoError(t, err)

		var seq atomic.Int64
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			n := seq.Add(1)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			payload := map[string]any{
				"status":     "ok",
				"timestamp":  time.Now().UTC().Add(time.Duration(n) * time.Second).Format(time.RFC3339Nano),
				"request_id": fmt.Sprintf("550e8400-e29b-41d4-a716-44665544%04d", n),
			}
			_ = json.NewEncoder(w).Encode(payload)
		}))
		defer srv.Close()

		driver := httpadapter.NewAdapter(httpadapter.WithBaseURL(srv.URL))
		rec := recorder.New(recorder.Config{
			WorkspaceRoot:  wsDir,
			SourceRevision: headSHA,
			Store:          store,
		})

		res, err := rec.RecordCase(context.Background(), "volatile-unit", adapterkit.CaseInput{
			Method: http.MethodGet,
			Path:   "/ping",
		}, adapterkit.KindHappy, func(ctx context.Context, ci adapterkit.CaseInput) (*adapterkit.CaseOutput, error) {
			return driver.ExecuteCase(ctx, &adapterkit.Case{Input: ci})
		})
		require.NoError(t, err)
		require.NotEmpty(t, res.Wildcards, "dual-run recorder must detect volatile timestamp/request_id fields")

		rules, err := store.GetRules()
		require.NoError(t, err)
		cases := loadUnitCases(t, store, "volatile-unit")

		engine := replay.New(replay.WithRules(rules), replay.WithMode(comparator.ModeHTTPContract))
		report, err := engine.ReplayCases(context.Background(), "volatile-unit", cases, driver)
		require.NoError(t, err)
		assert.Equal(t, 1, report.PassedCases, "replay with auto-detected wildcard rules should pass despite changing volatile fields; results=%+v", report.Results)
		assert.Equal(t, 0, report.FailedCases)
	})

	t.Run("per-case execution timeout reports failure cleanly without leak", func(t *testing.T) {
		slowSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			select {
			case <-time.After(2 * time.Second):
				w.WriteHeader(http.StatusOK)
			case <-r.Context().Done():
			}
		}))
		defer slowSrv.Close()

		cases := []*adapterkit.Case{
			{
				CaseID: "case-timeout-001",
				UnitID: "timeout-unit",
				Kind:   adapterkit.KindEdge,
				Input:  adapterkit.CaseInput{Method: http.MethodGet, Path: "/slow"},
				ExpectedOutput: adapterkit.CaseOutput{
					StatusCode: http.StatusOK,
				},
			},
		}

		driver := httpadapter.NewAdapter(httpadapter.WithBaseURL(slowSrv.URL), httpadapter.WithTimeout(100*time.Millisecond))
		engine := replay.New(replay.WithTimeout(120*time.Millisecond), replay.WithMode(comparator.ModeHTTPContract))

		report, err := engine.ReplayCases(context.Background(), "timeout-unit", cases, driver)
		require.NoError(t, err)
		require.Len(t, report.Results, 1)
		assert.False(t, report.Results[0].Passed)
		assert.NotEmpty(t, report.Results[0].Error)
	})

	t.Run("large payload and concurrent replay determinism sorted by case_id", func(t *testing.T) {
		// 1 MB deterministic JSON payload
		largeBlob := strings.Repeat("a", 1024*1024)
		largeBody := map[string]any{"blob": largeBlob, "ok": true}
		largeBytes, err := json.Marshal(largeBody)
		require.NoError(t, err)

		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if r.URL.Path == "/large" {
				_, _ = w.Write(largeBytes)
				return
			}
			_, _ = fmt.Fprintf(w, `{"path":%q}`, r.URL.Path)
		}))
		defer srv.Close()

		// Deliberately unsorted case IDs to verify Rule 2 sorting
		cases := []*adapterkit.Case{
			{
				CaseID: "case-09",
				UnitID: "det-unit",
				Kind:   adapterkit.KindHappy,
				Input:  adapterkit.CaseInput{Method: http.MethodGet, Path: "/large"},
				ExpectedOutput: adapterkit.CaseOutput{
					StatusCode: http.StatusOK,
					Headers:    map[string]string{"Content-Type": "application/json"},
					Body:       largeBody,
				},
			},
			{
				CaseID: "case-02",
				UnitID: "det-unit",
				Kind:   adapterkit.KindHappy,
				Input:  adapterkit.CaseInput{Method: http.MethodGet, Path: "/p2"},
				ExpectedOutput: adapterkit.CaseOutput{
					StatusCode: http.StatusOK,
					Headers:    map[string]string{"Content-Type": "application/json"},
					Body:       map[string]any{"path": "/p2"},
				},
			},
			{
				CaseID: "case-05",
				UnitID: "det-unit",
				Kind:   adapterkit.KindHappy,
				Input:  adapterkit.CaseInput{Method: http.MethodGet, Path: "/p5"},
				ExpectedOutput: adapterkit.CaseOutput{
					StatusCode: http.StatusOK,
					Headers:    map[string]string{"Content-Type": "application/json"},
					Body:       map[string]any{"path": "/p5"},
				},
			},
			{
				CaseID: "case-01",
				UnitID: "det-unit",
				Kind:   adapterkit.KindHappy,
				Input:  adapterkit.CaseInput{Method: http.MethodGet, Path: "/p1"},
				ExpectedOutput: adapterkit.CaseOutput{
					StatusCode: http.StatusOK,
					Headers:    map[string]string{"Content-Type": "application/json"},
					Body:       map[string]any{"path": "/p1"},
				},
			},
		}

		driver := httpadapter.NewAdapter(httpadapter.WithBaseURL(srv.URL))
		engine := replay.New(replay.WithJobs(4), replay.WithMode(comparator.ModeHTTPContract))

		report, err := engine.ReplayCases(context.Background(), "det-unit", cases, driver)
		require.NoError(t, err)
		assert.Equal(t, 4, report.PassedCases)
		assert.Equal(t, 0, report.FailedCases)

		gotIDs := make([]string, len(report.Results))
		for i, r := range report.Results {
			gotIDs[i] = r.CaseID
		}
		assert.Equal(t, []string{"case-01", "case-02", "case-05", "case-09"}, gotIDs, "results must be strictly sorted by case_id")
	})
}

func TestE2E_Area1_Security_FailClosedRedactionAndSandboxEnvIsolation(t *testing.T) {
	t.Run("secrets in recorded HTTP inputs and outputs are redacted before disk write", func(t *testing.T) {
		wsDir, headSHA := newGitWorkspace(t)
		store, err := state.InitializeWorkspace(wsDir, "redact-e2e", "go")
		require.NoError(t, err)

		const (
			rawAWSKey    = "AKIAIOSFODNN7EXAMPLE"
			rawGitHubTok = "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
			rawJWT       = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
		)

		rec := recorder.New(recorder.Config{
			WorkspaceRoot:  wsDir,
			SourceRevision: headSHA,
			Store:          store,
		})

		_, err = rec.RecordCase(context.Background(), "secret-unit", adapterkit.CaseInput{
			Method: http.MethodPost,
			Path:   "/auth",
			Headers: map[string]string{
				"Authorization": "Bearer " + rawJWT,
				"X-GitHub":      rawGitHubTok,
			},
			Body: map[string]any{"aws_key": rawAWSKey},
		}, adapterkit.KindHappy, func(ctx context.Context, ci adapterkit.CaseInput) (*adapterkit.CaseOutput, error) {
			return &adapterkit.CaseOutput{
				StatusCode: http.StatusOK,
				Headers:    map[string]string{"Content-Type": "application/json"},
				Body: map[string]any{
					"echo_aws": rawAWSKey,
					"token":    rawGitHubTok,
					"jwt":      rawJWT,
				},
			}, nil
		})
		require.NoError(t, err)

		rawDiskBytes, err := os.ReadFile(filepath.Join(store.CasesDir(), "secret-unit.jsonl"))
		require.NoError(t, err)
		diskContent := string(rawDiskBytes)

		assert.NotContains(t, diskContent, rawAWSKey, "raw AWS access key must never reach disk")
		assert.NotContains(t, diskContent, rawGitHubTok, "raw GitHub token must never reach disk")
		assert.NotContains(t, diskContent, rawJWT, "raw JWT must never reach disk")
	})

	t.Run("unparseable JSON fails closed in redactor", func(t *testing.T) {
		r := redactor.New()
		_, _, err := r.RedactJSON([]byte(`{"broken": `))
		require.ErrorIs(t, err, redactor.ErrUnparseablePayload)
	})

	t.Run("sandbox strips non-allowlisted host secrets from subprocess environment", func(t *testing.T) {
		t.Setenv("GOGRAFT_E2E_HOST_SECRET", "super-secret-value-999")

		envEchoBin := buildFixtureBinary(t, "env-echo", `package main
import (
	"fmt"
	"os"
)
func main() {
	fmt.Printf("SECRET=%s;ALLOWED=%s\n", os.Getenv("GOGRAFT_E2E_HOST_SECRET"), os.Getenv("GOGRAFT_E2E_ALLOWED"))
}
`)
		t.Setenv("GOGRAFT_E2E_ALLOWED", "visible-ok")

		sb := sandbox.New()
		res, err := sb.Run(context.Background(), sandbox.Config{
			Command:      envEchoBin,
			WorkingDir:   t.TempDir(),
			EnvAllowlist: []string{"GOGRAFT_E2E_ALLOWED"},
			Timeout:      10 * time.Second,
		})
		require.NoError(t, err)
		assert.Equal(t, 0, res.ExitCode)
		assert.NotContains(t, res.Stdout, "super-secret-value-999", "host secret not in allowlist must be stripped by sandbox")
		assert.Contains(t, res.Stdout, "ALLOWED=visible-ok")
	})
}
