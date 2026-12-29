package main

import (
	"bytes"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	approveTestCommitSHA = "0123456789abcdef0123456789abcdef01234567"
	approveOtherSHA      = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func newApproveEvidence(unitID string, profile adapterkit.EvidenceProfile, commitSHA string) *adapterkit.Evidence {
	var profileChecks []string
	var checks []adapterkit.GateCheck
	if profile == adapterkit.ProfileFull {
		profileChecks = []string{
			"build", "format", "vet", "staticcheck", "race",
			"govulncheck", "replay", "error_paths", "api_compat",
		}
	} else {
		profileChecks = []string{"replay"}
	}
	for _, name := range profileChecks {
		checks = append(checks, adapterkit.GateCheck{
			Name:   name,
			Status: adapterkit.StatusPass,
		})
	}
	return &adapterkit.Evidence{
		SchemaVersion:   adapterkit.SchemaVersionV2,
		EvidenceID:      "evi-" + unitID,
		UnitID:          unitID,
		CommitSHA:       commitSHA,
		Profile:         profile,
		ProfileVersion:  adapterkit.CurrentProfileVersion,
		ProfileChecks:   profileChecks,
		VerifiedAt:      time.Now().UTC().Format(time.RFC3339),
		VerifiedBy:      "test-runner",
		Checks:          checks,
		MismatchesCount: 0,
	}
}

func initEmptyTestGitRepo(t *testing.T, dir string) string {
	t.Helper()
	runGit := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
		return strings.TrimSpace(string(out))
	}
	runGit("init")
	runGit("-c", "user.name=Test", "-c", "user.email=test@example.com", "-c", "commit.gpgsign=false",
		"commit", "--allow-empty", "-m", "init")
	return runGit("rev-parse", "HEAD")
}

func TestCLI_Approve_EvidenceValidation(t *testing.T) {
	cases := []struct {
		name       string
		profile    adapterkit.EvidenceProfile
		startState adapterkit.UnitState
		skipShadow bool
		useGitRepo bool
		buildEv    func(unitID, headSHA string) *adapterkit.Evidence
		wantErr    bool
		wantSubstr string
	}{
		{
			name:       "replay/no evidence fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			buildEv:    func(_, _ string) *adapterkit.Evidence { return nil },
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "full/no evidence fails",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateShadow,
			buildEv:    func(_, _ string) *adapterkit.Evidence { return nil },
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "replay/stale 1.1.0 evidence fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileReplay, approveTestCommitSHA)
				ev.ProfileVersion = adapterkit.FullProfileVersionV110
				return ev
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "full/stale 1.1.0 evidence fails",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileFull, approveTestCommitSHA)
				ev.ProfileVersion = adapterkit.FullProfileVersionV110
				return ev
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "replay/missing profile_version fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateShadow,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileReplay, approveTestCommitSHA)
				ev.ProfileVersion = ""
				return ev
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "full/missing profile_version fails",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateShadow,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileFull, approveTestCommitSHA)
				ev.ProfileVersion = ""
				return ev
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "replay/stale schema v1 fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileReplay, approveTestCommitSHA)
				ev.SchemaVersion = adapterkit.SchemaVersionV1
				return ev
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "full/empty profile_checks fails",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileFull, approveTestCommitSHA)
				ev.ProfileChecks = nil
				return ev
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "replay/mismatched commit SHA fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			useGitRepo: true,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				return newApproveEvidence(unitID, adapterkit.ProfileReplay, approveOtherSHA)
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "full/mismatched commit SHA fails",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateShadow,
			useGitRepo: true,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				return newApproveEvidence(unitID, adapterkit.ProfileFull, approveOtherSHA)
			},
			wantErr:    true,
			wantSubstr: "re-run gate",
		},
		{
			name:       "replay/failing check fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			buildEv: func(unitID, _ string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileReplay, approveTestCommitSHA)
				ev.Checks[0].Status = adapterkit.StatusFail
				return ev
			},
			wantErr:    true,
			wantSubstr: "replay",
		},
		{
			name:       "replay/valid 1.2.0 evidence passes from Verified",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			useGitRepo: true,
			buildEv: func(unitID, headSHA string) *adapterkit.Evidence {
				return newApproveEvidence(unitID, adapterkit.ProfileReplay, headSHA)
			},
			wantErr: false,
		},
		{
			name:       "full/valid 1.2.0 evidence passes from Shadow",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateShadow,
			useGitRepo: true,
			buildEv: func(unitID, headSHA string) *adapterkit.Evidence {
				return newApproveEvidence(unitID, adapterkit.ProfileFull, headSHA)
			},
			wantErr: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			headSHA := approveTestCommitSHA
			if tc.useGitRepo {
				headSHA = initEmptyTestGitRepo(t, dir)
			}

			store, err := state.InitializeWorkspace(dir, "approve-test", "go")
			require.NoError(t, err)

			unitID := "unit-approve"
			unit := &adapterkit.Unit{
				SchemaVersion:   adapterkit.SchemaVersionV2,
				ID:              unitID,
				Name:            "Approve Test Unit",
				State:           tc.startState,
				EvidenceProfile: tc.profile,
			}
			require.NoError(t, store.SaveUnit(unit))

			if ev := tc.buildEv(unitID, headSHA); ev != nil {
				require.NoError(t, store.SaveEvidence(ev))
			}

			args := []string{"approve", unitID, "--actor=lead-dev", "--dir=" + dir}
			if tc.skipShadow {
				args = append(args, "--skip-shadow")
			}

			var stdout, stderr bytes.Buffer
			err = runCLI(args, &stdout, &stderr)

			got, getErr := store.GetUnit(unitID)
			require.NoError(t, getErr)

			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantSubstr)
				assert.Equal(t, tc.startState, got.State, "state must not change on failed approve")
				assert.Nil(t, got.Metadata["approved_by"], "approved_by metadata must not be written on failed approve")
				assert.Nil(t, got.Metadata["approved_at"], "approved_at metadata must not be written on failed approve")
			} else {
				require.NoError(t, err)
				assert.Equal(t, adapterkit.StateApproved, got.State)
				assert.Equal(t, "lead-dev", got.Metadata["approved_by"])
				assert.NotEmpty(t, got.Metadata["approved_at"])
				assert.Equal(t, tc.skipShadow, got.Metadata["shadow_skipped"])
			}
		})
	}
}

func TestApproveTransition_EnforcesEvidence(t *testing.T) {
	cases := []struct {
		name       string
		profile    adapterkit.EvidenceProfile
		startState adapterkit.UnitState
		skipShadow bool
		saveEv     func(unitID string) *adapterkit.Evidence
		optEv      func(unitID string) *adapterkit.Evidence
		wantErr    error
		wantSubstr string
	}{
		{
			name:       "Verified to Approved without evidence fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			wantErr:    state.ErrEvidenceMissing,
			wantSubstr: "re-run gate",
		},
		{
			name:       "Shadow to Approved without evidence fails",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateShadow,
			wantErr:    state.ErrEvidenceMissing,
			wantSubstr: "re-run gate",
		},
		{
			name:       "Shadow to Approved with stale 1.1.0 evidence on disk fails",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateShadow,
			saveEv: func(unitID string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileReplay, approveTestCommitSHA)
				ev.ProfileVersion = adapterkit.FullProfileVersionV110
				return ev
			},
			wantErr:    state.ErrEvidenceProfileUnsatisfied,
			wantSubstr: "re-run gate",
		},
		{
			name:       "Verified to Approved with stale 1.1.0 full evidence fails",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			optEv: func(unitID string) *adapterkit.Evidence {
				ev := newApproveEvidence(unitID, adapterkit.ProfileFull, approveTestCommitSHA)
				ev.ProfileVersion = adapterkit.FullProfileVersionV110
				return ev
			},
			wantErr:    state.ErrEvidenceProfileUnsatisfied,
			wantSubstr: "re-run gate",
		},
		{
			name:       "Verified to Approved with valid 1.2.0 evidence on disk succeeds",
			profile:    adapterkit.ProfileReplay,
			startState: adapterkit.StateVerified,
			skipShadow: true,
			saveEv: func(unitID string) *adapterkit.Evidence {
				return newApproveEvidence(unitID, adapterkit.ProfileReplay, approveTestCommitSHA)
			},
		},
		{
			name:       "Shadow to Approved with valid 1.2.0 full evidence succeeds",
			profile:    adapterkit.ProfileFull,
			startState: adapterkit.StateShadow,
			saveEv: func(unitID string) *adapterkit.Evidence {
				return newApproveEvidence(unitID, adapterkit.ProfileFull, approveTestCommitSHA)
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := state.InitializeWorkspace(dir, "state-approve-test", "go")
			require.NoError(t, err)

			unitID := "unit-lib-approve"
			unit := &adapterkit.Unit{
				SchemaVersion:   adapterkit.SchemaVersionV2,
				ID:              unitID,
				Name:            "Library Approve Unit",
				State:           tc.startState,
				EvidenceProfile: tc.profile,
			}
			require.NoError(t, store.SaveUnit(unit))

			if tc.saveEv != nil {
				require.NoError(t, store.SaveEvidence(tc.saveEv(unitID)))
			}

			opts := state.TransitionOptions{
				Actor:      "human-approver",
				SkipShadow: tc.skipShadow,
			}
			if tc.optEv != nil {
				opts.Evidence = tc.optEv(unitID)
			}

			got, err := store.Transition(unitID, adapterkit.StateApproved, opts)
			if tc.wantErr != nil {
				require.Error(t, err)
				assert.ErrorIs(t, err, tc.wantErr)
				assert.Contains(t, err.Error(), tc.wantSubstr)
				assert.Nil(t, got)
				persisted, getErr := store.GetUnit(unitID)
				require.NoError(t, getErr)
				assert.Equal(t, tc.startState, persisted.State)
			} else {
				require.NoError(t, err)
				assert.Equal(t, adapterkit.StateApproved, got.State)
			}
		})
	}
}
