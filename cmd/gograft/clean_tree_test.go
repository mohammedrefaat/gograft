package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/gitutil"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runTestGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s failed: %s", strings.Join(args, " "), string(out))
	return strings.TrimSpace(string(out))
}

func initTestGitRepo(t *testing.T, dir string) string {
	t.Helper()
	runTestGit(t, dir, "init")
	runTestGit(t, dir, "add", ".")
	runTestGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "initial fixture")
	return runTestGit(t, dir, "rev-parse", "HEAD")
}

func setupCleanGitWorkspace(t *testing.T, targetURL string, initGit bool) (string, string) {
	t.Helper()
	dir := t.TempDir()
	var stdout, stderr bytes.Buffer
	require.NoError(t, runCLI([]string{"init", "--name=clean-tree-test", dir}, &stdout, &stderr))

	require.NoError(t, os.WriteFile(filepath.Join(dir, "service.go"), []byte("package service\n"), 0o644))

	store := state.NewStore(dir)
	unit := &adapterkit.Unit{
		SchemaVersion:   adapterkit.SchemaVersionV2,
		ID:              "billing",
		Name:            "Billing",
		Wave:            0,
		State:           adapterkit.StateReady,
		EvidenceProfile: adapterkit.ProfileReplay,
		Metadata:        map[string]any{"target": targetURL, "comparison_mode": "http_contract"},
	}
	require.NoError(t, store.SaveUnit(unit))

	c := &adapterkit.Case{
		SchemaVersion:  adapterkit.SchemaVersionV2,
		CaseID:         "case-billing-001",
		UnitID:         "billing",
		Kind:           adapterkit.KindHappy,
		SourceRevision: "head",
		Runtime:        "go",
		CapturedAt:     time.Now().UTC().Format(time.RFC3339),
		Input: adapterkit.CaseInput{
			Method: "GET",
			Path:   "/ok",
		},
		ExpectedOutput: adapterkit.CaseOutput{
			StatusCode: http.StatusOK,
			Body:       `{"ok":true}`,
		},
	}
	data, err := json.Marshal(c)
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(store.CasesDir(), "billing.jsonl"), append(data, '\n'), 0o644))

	if !initGit {
		return dir, ""
	}
	return dir, initTestGitRepo(t, dir)
}

func TestCleanTree_CLI_VerifyAndGate(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer server.Close()

	tests := []struct {
		name    string
		initGit bool
		mutate  func(t *testing.T, dir string)
		wantErr string
	}{
		{
			name:    "non_git_dir_refused",
			initGit: false,
			wantErr: "resolve HEAD",
		},
		{
			name:    "modified_tracked_file_refused",
			initGit: true,
			mutate: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "service.go"), []byte("package service // dirty\n"), 0o644))
			},
			wantErr: "working tree must be clean",
		},
		{
			name:    "untracked_non_gograft_file_refused",
			initGit: true,
			mutate: func(t *testing.T, dir string) {
				require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked.go"), []byte("package service\n"), 0o644))
			},
			wantErr: "working tree must be clean",
		},
		{
			name:    "clean_git_repo_succeeds_with_gograft_runtime_files",
			initGit: true,
			mutate: func(t *testing.T, dir string) {
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".gograft", "reports"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".gograft", "reports", "scratch.json"), []byte("{}"), 0o644))
			},
		},
	}

	for _, tc := range tests {
		t.Run("verify/"+tc.name, func(t *testing.T) {
			dir, wantSHA := setupCleanGitWorkspace(t, server.URL, tc.initGit)
			if tc.mutate != nil {
				tc.mutate(t, dir)
			}

			var stdout, stderr bytes.Buffer
			err := runCLI([]string{
				"verify",
				"billing",
				"--target=" + server.URL,
				"--mode=http_contract",
				"--dir=" + dir,
			}, &stdout, &stderr)

			store := state.NewStore(dir)
			u, getErr := store.GetUnit("billing")
			require.NoError(t, getErr)

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Equal(t, adapterkit.StateReady, u.State, "refused verify must not advance unit state")
				evList, _ := store.ListEvidenceForUnit("billing")
				assert.Empty(t, evList, "refused verify must not persist evidence (no all-zero SHA)")
				return
			}

			require.NoError(t, err, "stderr: %s\nstdout: %s", stderr.String(), stdout.String())
			assert.Equal(t, adapterkit.StateVerified, u.State)
			evList, err := store.ListEvidenceForUnit("billing")
			require.NoError(t, err)
			require.Len(t, evList, 1)
			assert.Equal(t, wantSHA, evList[0].CommitSHA)
			assert.NotEqual(t, gitutil.ZeroCommitSHA, evList[0].CommitSHA)
		})

		t.Run("gate/"+tc.name, func(t *testing.T) {
			dir, wantSHA := setupCleanGitWorkspace(t, server.URL, tc.initGit)
			if tc.mutate != nil {
				tc.mutate(t, dir)
			}

			var stdout, stderr bytes.Buffer
			err := runCLI([]string{
				"gate",
				"--unit=billing",
				"--profile=replay",
				"--dir=" + dir,
			}, &stdout, &stderr)

			store := state.NewStore(dir)

			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				assert.Equal(t, ExitCodeFail, GetExitCode(err))
				evList, _ := store.ListEvidenceForUnit("billing")
				assert.Empty(t, evList, "refused gate must not persist evidence (no all-zero SHA)")
				return
			}

			require.NoError(t, err, "stderr: %s\nstdout: %s", stderr.String(), stdout.String())
			assert.Contains(t, stdout.String(), wantSHA)
			evList, err := store.ListEvidenceForUnit("billing")
			require.NoError(t, err)
			require.Len(t, evList, 1)
			assert.Equal(t, wantSHA, evList[0].CommitSHA)
			assert.NotEqual(t, gitutil.ZeroCommitSHA, evList[0].CommitSHA)
		})
	}
}
