package main

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/gate"
	"github.com/mohammedrefaat/gograft/internal/gate/scorecard"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_Init_GitignoresReports(t *testing.T) {
	tests := []struct {
		name             string
		initialGitignore string
		runTwice         bool
	}{
		{
			name: "fresh_workspace",
		},
		{
			name:             "existing_gitignore_with_captures_no_trailing_newline",
			initialGitignore: "*.capture\n.gograft/captures/",
		},
		{
			name:             "idempotent_when_init_runs_twice",
			initialGitignore: "",
			runTwice:         true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.initialGitignore != "" {
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(tc.initialGitignore), 0o644))
			}

			var stdout, stderr bytes.Buffer
			require.NoError(t, runCLI([]string{"init", "--source=python", dir}, &stdout, &stderr))
			if tc.runTwice {
				stdout.Reset()
				stderr.Reset()
				require.NoError(t, runCLI([]string{"init", "--source=python", dir}, &stdout, &stderr))
			}

			giBytes, err := os.ReadFile(filepath.Join(dir, ".gitignore"))
			require.NoError(t, err)
			gi := string(giBytes)
			assert.Contains(t, gi, ".gograft/local/")
			assert.Contains(t, gi, ".gograft/reports/")
			assert.Equal(t, 1, strings.Count(gi, ".gograft/reports/"), "must not duplicate .gograft/reports/ entry")
		})
	}
}

func TestCLI_ReplayVerifyGate_RedactSecretsInReportsAndOutput(t *testing.T) {
	const (
		fakeAWS    = "AKIAIOSFODNN7EXAMPLE"
		fakeBearer = "secretBearerToken987654321"
		fakeAPIKey = "prod_secret_api_key_abc123"
	)

	setupWorkspace := func(t *testing.T, targetURL string) string {
		t.Helper()
		dir := t.TempDir()
		var stdout, stderr bytes.Buffer
		require.NoError(t, runCLI([]string{"init", "--source=python", dir}, &stdout, &stderr))

		store := state.NewStore(dir)
		unit := &adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV1Alpha1,
			ID:              "billing",
			Name:            "Billing",
			Wave:            0,
			State:           adapterkit.StateReady,
			EvidenceProfile: adapterkit.ProfileReplay,
			Metadata:        map[string]any{"target": targetURL, "comparison_mode": "http_contract"},
		}
		require.NoError(t, store.SaveUnit(unit))

		c := &adapterkit.Case{
			SchemaVersion:  adapterkit.SchemaVersionV1Alpha1,
			CaseID:         "case-billing-001",
			UnitID:         "billing",
			Kind:           adapterkit.KindHappy,
			SourceRevision: "head",
			Runtime:        "python3",
			CapturedAt:     time.Now().UTC().Format(time.RFC3339),
			Input: adapterkit.CaseInput{
				Method: "GET",
				Path:   "/invoice",
			},
			ExpectedOutput: adapterkit.CaseOutput{
				StatusCode: 200,
				Body:       `{"total":100,"status":"ok"}`,
			},
		}
		data, err := json.Marshal(c)
		require.NoError(t, err)
		require.NoError(t, os.WriteFile(filepath.Join(store.CasesDir(), "billing.jsonl"), append(data, '\n'), 0o644))
		initTestGitRepo(t, dir)
		return dir
	}

	assertNoLeaks := func(t *testing.T, dir, stdout, stderr string, err error) {
		t.Helper()
		secrets := []string{fakeAWS, fakeBearer, fakeAPIKey}
		for _, s := range secrets {
			assert.NotContains(t, stdout, s, "secret leaked to stdout")
			assert.NotContains(t, stderr, s, "secret leaked to stderr")
			if err != nil {
				assert.NotContains(t, err.Error(), s, "secret leaked to error message")
			}
		}

		// Scan every file written under .gograft/reports/
		reportsDir := filepath.Join(dir, ".gograft", "reports")
		entries, readDirErr := os.ReadDir(reportsDir)
		if readDirErr == nil {
			for _, entry := range entries {
				if entry.IsDir() {
					continue
				}
				content, readErr := os.ReadFile(filepath.Join(reportsDir, entry.Name()))
				require.NoError(t, readErr)
				for _, s := range secrets {
					assert.NotContains(t, string(content), s, "secret leaked to report file %s", entry.Name())
				}
			}
		}
	}

	leakyServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Authorization", "Bearer "+fakeBearer)
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = w.Write([]byte(`{"error":"boom ` + fakeAWS + `","api_key":"` + fakeAPIKey + `"}`))
	}))
	defer leakyServer.Close()

	tests := []struct {
		name      string
		args      func(dir string) []string
		wantState adapterkit.UnitState
		checkRep  bool
	}{
		{
			name: "replay_failing_redacts_report_and_terminal",
			args: func(dir string) []string {
				return []string{"replay", "--unit=billing", "--target=" + leakyServer.URL, "--mode=http_contract", "--dir=" + dir}
			},
			wantState: adapterkit.StateReady,
			checkRep:  true,
		},
		{
			name: "verify_failing_redacts_report_and_error",
			args: func(dir string) []string {
				return []string{"verify", "billing", "--target=" + leakyServer.URL, "--mode=http_contract", "--dir=" + dir}
			},
			wantState: adapterkit.StateReady,
			checkRep:  true,
		},
		{
			name: "gate_text_failing_redacts_terminal",
			args: func(dir string) []string {
				return []string{"gate", "--unit=billing", "--profile=replay", "--dir=" + dir}
			},
			wantState: adapterkit.StateReady,
		},
		{
			name: "gate_json_failing_redacts_terminal",
			args: func(dir string) []string {
				return []string{"gate", "--unit=billing", "--profile=replay", "--json", "--dir=" + dir}
			},
			wantState: adapterkit.StateReady,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := setupWorkspace(t, leakyServer.URL)
			var stdout, stderr bytes.Buffer

			err := runCLI(tc.args(dir), &stdout, &stderr)
			require.Error(t, err, "failing target must return error")

			assertNoLeaks(t, dir, stdout.String(), stderr.String(), err)

			if tc.checkRep {
				repPath := filepath.Join(dir, ".gograft", "reports", "rep-billing-replay.json")
				require.FileExists(t, repPath)
			}

			store := state.NewStore(dir)
			u, getErr := store.GetUnit("billing")
			require.NoError(t, getErr)
			assert.Equal(t, tc.wantState, u.State, "failing check must not advance state")
		})
	}
}

type errorStringDriver struct {
	err error
}

func (e errorStringDriver) DriverName() string { return "err-mock" }
func (e errorStringDriver) ExecuteCase(context.Context, *adapterkit.Case) (*adapterkit.CaseOutput, error) {
	return nil, e.err
}
func (e errorStringDriver) Close() error { return nil }

func TestGate_ReplayCheck_And_Scorecard_RedactSecrets(t *testing.T) {
	const fakeAWS = "AKIAIOSFODNN7EXAMPLE"

	checker := &gate.ReplayChecker{
		UnitID: "billing",
		Cases: []*adapterkit.Case{
			{
				CaseID: "case-1",
				UnitID: "billing",
				Kind:   adapterkit.KindHappy,
			},
		},
		Driver: errorStringDriver{err: &testErr{msg: "target crashed with " + fakeAWS}},
	}
	out, issues, passed, err := checker.Check(context.Background())
	require.NoError(t, err)
	assert.False(t, passed)
	assert.NotContains(t, out, fakeAWS)
	for _, issue := range issues {
		assert.NotContains(t, issue, fakeAWS)
	}

	scPath := filepath.Join(t.TempDir(), ".gograft", "reports", "scorecard.md")
	require.NoError(t, scorecard.SaveScorecard(scPath, scorecard.ScorecardData{
		ProjectName: "svc-" + fakeAWS,
		CommitSHA:   "deadbeef",
		GeneratedAt: time.Now().UTC(),
		Units: []scorecard.UnitScorecard{
			{UnitID: "billing", State: adapterkit.StateVerified},
		},
	}))
	data, err := os.ReadFile(scPath)
	require.NoError(t, err)
	assert.NotContains(t, string(data), fakeAWS)
	assert.Contains(t, string(data), "AKIA")
}

type testErr struct {
	msg string
}

func (e *testErr) Error() string { return e.msg }
