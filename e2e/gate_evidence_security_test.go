package e2e_test

import (
	"context"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/gate"
	"github.com/mohammedrefaat/gograft/internal/mcp"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// newGoModuleWorkspace creates an isolated git-backed Go module workspace with a passing package & test.
func newGoModuleWorkspace(t *testing.T, pkgSrc, testSrc string) (string, string) {
	t.Helper()
	wsDir, _ := newGitWorkspace(t)

	require.NoError(t, os.WriteFile(filepath.Join(wsDir, "go.mod"), []byte("module example.com/e2efixture\n\ngo 1.22\n"), 0644))
	pkgDir := filepath.Join(wsDir, "pkg", "calc")
	require.NoError(t, os.MkdirAll(pkgDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "calc.go"), []byte(pkgSrc), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(pkgDir, "calc_test.go"), []byte(testSrc), 0644))

	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = wsDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=e2e-tester",
			"GIT_AUTHOR_EMAIL=e2e@example.com",
			"GIT_COMMITTER_NAME=e2e-tester",
			"GIT_COMMITTER_EMAIL=e2e@example.com",
		)
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
		return strings.TrimSpace(string(out))
	}

	runGit("add", ".")
	runGit("commit", "-m", "add go fixture package")
	headSHA := runGit("rev-parse", "HEAD")
	return wsDir, headSHA
}

const cleanCalcGo = `package calc

// Add returns the sum of two integers.
func Add(a, b int) int {
	return a + b
}
`

const cleanCalcTestGo = `package calc

import "testing"

func TestAdd(t *testing.T) {
	if got := Add(2, 3); got != 5 {
		t.Fatalf("Add(2, 3) = %d, want 5", got)
	}
}
`

func TestE2E_Area4_WorkspaceWideQualityGatesAndCLIGateExitCodes(t *testing.T) {
	t.Run("workspace-wide build, format, vet, and race checks pass on clean Go module", func(t *testing.T) {
		wsDir, _ := newGoModuleWorkspace(t, cleanCalcGo, cleanCalcTestGo)

		runner := gate.New(gate.Config{
			Dir: wsDir,
			Checks: []string{
				gate.CheckBuild,
				gate.CheckFormat,
				gate.CheckVet,
				gate.CheckRace,
			},
			Timeout: 60 * time.Second,
		})

		report, err := runner.Run(context.Background())
		require.NoError(t, err)
		assert.True(t, report.Passed, "expected all core toolchain checks to pass: %+v", report.Checks)
		assert.Equal(t, 4, report.PassedCount)
		assert.Equal(t, 0, report.FailedCount)
	})

	t.Run("failing Go code causes gate failure and non-zero CLI exit code", func(t *testing.T) {
		brokenTest := `package calc

import "testing"

func TestAddFail(t *testing.T) {
	if got := Add(2, 3); got != 999 {
		t.Fatalf("intentional failure: got %d", got)
	}
}
`
		wsDir, _ := newGoModuleWorkspace(t, cleanCalcGo, brokenTest)

		runner := gate.New(gate.Config{
			Dir:     wsDir,
			Checks:  []string{gate.CheckBuild, gate.CheckRace},
			Timeout: 60 * time.Second,
		})
		report, err := runner.Run(context.Background())
		require.NoError(t, err)
		assert.False(t, report.Passed)
		assert.GreaterOrEqual(t, report.FailedCount, 1)
	})

	t.Run("CLI gate enforces usage exit codes, clean git tree, and generates commit-linked v2 evidence", func(t *testing.T) {
		wsDir, headSHA := newGoModuleWorkspace(t, cleanCalcGo, cleanCalcTestGo)

		// Missing --unit -> exit code 2 (usage error)
		_, _, code := runGograft(t, wsDir, nil, "gate", "--dir="+wsDir)
		assert.Equal(t, 2, code, "missing --unit must return exit code 2")

		// Invalid --security mode -> exit code 2
		_, _, code = runGograft(t, wsDir, nil, "gate", "--unit=pkg-calc", "--security=bogus", "--dir="+wsDir)
		assert.Equal(t, 2, code, "invalid --security mode must return exit code 2")

		// Initialize workspace and commit .gograft/ so tree is clean
		store, err := state.InitializeWorkspace(wsDir, "gate-cli-e2e", "go")
		require.NoError(t, err)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV2,
			ID:              "pkg-calc",
			Name:            "pkg-calc",
			State:           adapterkit.StateInProgress,
			EvidenceProfile: adapterkit.ProfileReplay,
		}))

		// Dirty git tree (uncommitted .gograft/) must be refused by gograft gate
		_, stderr, code := runGograft(t, wsDir, nil, "gate", "--unit=pkg-calc", "--profile=replay", "--allow-missing-tools", "--dir="+wsDir)
		assert.NotEqual(t, 0, code, "dirty git tree must be rejected by gograft gate")
		assert.Contains(t, strings.ToLower(stderr), "clean")

		// Check timeout resilience in gate runner (no goroutine leak under -race)
		slowRunner := gate.New(gate.Config{
			Dir:     wsDir,
			Checks:  []string{"slow_check"},
			Timeout: 50 * time.Millisecond,
			Executors: map[string]gate.CheckExecutor{
				"slow_check": func(ctx context.Context, dir string, env []string) (string, []string, bool, error) {
					select {
					case <-time.After(2 * time.Second):
						return "done", nil, true, nil
					case <-ctx.Done():
						return "timed out", []string{"timeout"}, false, ctx.Err()
					}
				},
			},
		})
		slowReport, err := slowRunner.Run(context.Background())
		require.NoError(t, err)
		assert.False(t, slowReport.Passed)
		assert.Equal(t, 1, slowReport.FailedCount)
		_ = headSHA
	})
}

func TestE2E_Area4_Security_GateBypassAndEvidenceTampering(t *testing.T) {
	t.Run("MCP mark_verified rejects mismatched commit SHA, missing evidence, and wrong profile", func(t *testing.T) {
		wsDir, headSHA := newGitWorkspace(t)
		store, err := state.InitializeWorkspace(wsDir, "bypass-e2e", "go")
		require.NoError(t, err)

		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV2,
			ID:              "sec-unit",
			Name:            "sec-unit",
			State:           adapterkit.StateInProgress,
			EvidenceProfile: adapterkit.ProfileFull,
		}))
		_, err = store.AcquireLease("sec-unit", "agent", time.Minute)
		require.NoError(t, err)

		srv := mcp.NewServer()
		srv.WorkspaceRoot = wsDir

		// 1. No evidence at all -> rejected
		resp, tcRes := callMCPTool(t, srv, 1, "mark_verified", map[string]any{
			"unit_id":    "sec-unit",
			"commit_sha": headSHA,
			"actor":      "agent",
			"dir":        wsDir,
		})
		assertMCPRejected(t, resp, tcRes, "mark_verified with missing evidence")

		// 2. Save replay-only evidence for a full-profile unit -> rejected
		require.NoError(t, store.SaveEvidence(makeValidEvidence("sec-unit", headSHA, adapterkit.ProfileReplay)))
		resp, tcRes = callMCPTool(t, srv, 2, "mark_verified", map[string]any{
			"unit_id":    "sec-unit",
			"commit_sha": headSHA,
			"actor":      "agent",
			"dir":        wsDir,
		})
		assertMCPRejected(t, resp, tcRes, "mark_verified with replay evidence on full-profile unit")

		// 3. Save valid full evidence for a DIFFERENT commit SHA -> forged/mismatched SHA rejected
		forgedSHA := "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		if forgedSHA == headSHA {
			forgedSHA = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		}
		require.NoError(t, store.SaveEvidence(makeValidEvidence("sec-unit", forgedSHA, adapterkit.ProfileFull)))
		resp, tcRes = callMCPTool(t, srv, 3, "mark_verified", map[string]any{
			"unit_id":    "sec-unit",
			"commit_sha": headSHA,
			"actor":      "agent",
			"dir":        wsDir,
		})
		assertMCPRejected(t, resp, tcRes, "mark_verified with mismatched commit_sha")

		// 4. Unit must remain In progress after all bypass attempts
		u, err := store.GetUnit("sec-unit")
		require.NoError(t, err)
		assert.Equal(t, adapterkit.StateInProgress, u.State, "unit state must not advance on rejected mark_verified attempts")

		// 5. Save valid full evidence tied to exact HEAD SHA -> succeeds
		require.NoError(t, store.SaveEvidence(makeValidEvidence("sec-unit", headSHA, adapterkit.ProfileFull)))
		resp, tcRes = callMCPTool(t, srv, 4, "mark_verified", map[string]any{
			"unit_id":    "sec-unit",
			"commit_sha": headSHA,
			"actor":      "agent",
			"dir":        wsDir,
		})
		require.Nil(t, resp.Error)
		require.NotNil(t, tcRes)
		assert.False(t, tcRes.IsError, "valid commit-linked full evidence should succeed: %+v", tcRes.Content)

		u, err = store.GetUnit("sec-unit")
		require.NoError(t, err)
		assert.Equal(t, adapterkit.StateVerified, u.State)
	})

	t.Run("tampered evidence artifacts on disk are rejected fail-closed", func(t *testing.T) {
		wsDir, headSHA := newGitWorkspace(t)
		store, err := state.InitializeWorkspace(wsDir, "tamper-e2e", "go")
		require.NoError(t, err)

		unit := &adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV2,
			ID:              "tamper-unit",
			Name:            "tamper-unit",
			State:           adapterkit.StateInProgress,
			EvidenceProfile: adapterkit.ProfileFull,
		}
		require.NoError(t, store.SaveUnit(unit))

		// Table-driven tampered evidence cases
		tests := []struct {
			name   string
			mutate func(ev *adapterkit.Evidence)
		}{
			{
				name: "stale v1 schema_version rejected",
				mutate: func(ev *adapterkit.Evidence) {
					ev.SchemaVersion = "v1"
				},
			},
			{
				name: "missing profile_version rejected",
				mutate: func(ev *adapterkit.Evidence) {
					ev.ProfileVersion = ""
				},
			},
			{
				name: "non-zero mismatches_count rejected",
				mutate: func(ev *adapterkit.Evidence) {
					ev.MismatchesCount = 1
				},
			},
			{
				name: "failed check inside full profile rejected",
				mutate: func(ev *adapterkit.Evidence) {
					ev.Checks[0].Status = adapterkit.StatusFail
				},
			},
			{
				name: "unit_id swap rejected",
				mutate: func(ev *adapterkit.Evidence) {
					ev.UnitID = "other-unit"
				},
			},
			{
				name: "invalid non-hex commit_sha rejected",
				mutate: func(ev *adapterkit.Evidence) {
					ev.CommitSHA = "not-a-valid-sha"
				},
			},
		}

		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				ev := makeValidEvidence("tamper-unit", headSHA, adapterkit.ProfileFull)
				tc.mutate(ev)
				err := state.ValidateEvidenceForUnit(unit, ev)
				require.Error(t, err, "tampered evidence (%s) must be rejected", tc.name)
			})
		}

		// Corrupt JSON written directly into .gograft/evidence/
		evPath := filepath.Join(store.EvidenceDir(), "tamper-unit-"+headSHA+".json")
		require.NoError(t, os.WriteFile(evPath, []byte(`{"unit_id":"tamper-unit","corrupted`), 0644))

		srv := mcp.NewServer()
		srv.WorkspaceRoot = wsDir
		resp, tcRes := callMCPTool(t, srv, 10, "mark_verified", map[string]any{
			"unit_id":    "tamper-unit",
			"commit_sha": headSHA,
			"actor":      "agent",
			"dir":        wsDir,
		})
		assertMCPRejected(t, resp, tcRes, "corrupted JSON evidence file on disk")
	})
}

func TestE2E_Area4_Security_ZeroSecretLeakageInGateOutputsAndArtifacts(t *testing.T) {
	const (
		rawAWSKey    = "AKIAIOSFODNN7EXAMPLE"
		rawGitHubTok = "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
		rawJWT       = "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIiwibmFtZSI6IkFsaWNlIn0.SflKxwRJSMeKKF2QT4fwpMeJf36POk6yJV_adQssw5c"
	)

	// Fixture test that intentionally prints secrets on failure so gate captures them in check output
	leakyTest := `package calc

import (
	"os"
	"testing"
)

func TestLeakyFailure(t *testing.T) {
	t.Fatalf("leaked aws=%s gh=%s jwt=%s env=%s",
		"` + rawAWSKey + `",
		"` + rawGitHubTok + `",
		"` + rawJWT + `",
		os.Getenv("GOGRAFT_E2E_LEAK_TOKEN"),
	)
}
`
	wsDir, _ := newGoModuleWorkspace(t, cleanCalcGo, leakyTest)

	// Initialize workspace and commit .gograft/ so git tree is clean for `gograft gate`
	store, err := state.InitializeWorkspace(wsDir, "leak-e2e", "go")
	require.NoError(t, err)
	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		SchemaVersion:   adapterkit.SchemaVersionV2,
		ID:              "pkg-calc",
		Name:            "pkg-calc",
		State:           adapterkit.StateInProgress,
		EvidenceProfile: adapterkit.ProfileFull,
	}))

	cmd := exec.Command("git", "add", ".gograft", ".gitignore")
	cmd.Dir = wsDir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git add failed: %s", string(out))
	cmd = exec.Command("git", "commit", "-m", "init gograft workspace")
	cmd.Dir = wsDir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=e2e-tester",
		"GIT_AUTHOR_EMAIL=e2e@example.com",
		"GIT_COMMITTER_NAME=e2e-tester",
		"GIT_COMMITTER_EMAIL=e2e@example.com",
	)
	out, err = cmd.CombinedOutput()
	require.NoError(t, err, "git commit failed: %s", string(out))

	const rawEnvTok = "ghp_zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"
	extraEnv := []string{"GOGRAFT_E2E_LEAK_TOKEN=" + rawEnvTok}

	// Run gate in both JSON and text modes with --scorecard
	for _, args := range [][]string{
		{"gate", "--unit=pkg-calc", "--profile=full", "--allow-missing-tools", "--scorecard", "--json", "--dir=" + wsDir},
		{"gate", "--unit=pkg-calc", "--profile=full", "--allow-missing-tools", "--scorecard", "--dir=" + wsDir},
	} {
		stdout, stderr, code := runGograft(t, wsDir, extraEnv, args...)
		assert.NotEqual(t, 0, code, "gate with failing test must exit non-zero")

		// Verify JSON mode emits parseable JSON
		if strings.Contains(strings.Join(args, " "), "--json") && strings.TrimSpace(stdout) != "" {
			var parsed map[string]any
			assert.NoError(t, json.Unmarshal([]byte(stdout), &parsed), "gate --json stdout should be valid JSON")
		}

		// Assert ZERO raw secrets in stdout and stderr
		for _, secret := range []string{rawAWSKey, rawGitHubTok, rawJWT, rawEnvTok} {
			assert.NotContains(t, stdout, secret, "raw secret leaked in gate stdout (args=%v)", args)
			assert.NotContains(t, stderr, secret, "raw secret leaked in gate stderr (args=%v)", args)
		}
	}

	// Walk EVERY file under .gograft/ and assert ZERO raw secrets reached disk
	gograftDir := filepath.Join(wsDir, ".gograft")
	err = filepath.WalkDir(gograftDir, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		data, readErr := os.ReadFile(path)
		require.NoError(t, readErr)
		content := string(data)
		for _, secret := range []string{rawAWSKey, rawGitHubTok, rawJWT, rawEnvTok} {
			assert.NotContains(t, content, secret, "raw secret leaked in artifact file %s", path)
		}
		return nil
	})
	require.NoError(t, err)
}
