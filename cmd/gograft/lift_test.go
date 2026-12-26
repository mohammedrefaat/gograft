package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildCLITestBinary(t *testing.T, dir, name, source string) string {
	t.Helper()
	srcPath := filepath.Join(dir, name+".go")
	require.NoError(t, os.WriteFile(srcPath, []byte(source), 0644))

	binName := name
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "failed building test binary %s: %s", name, string(out))
	return binPath
}

func setupCLILiftWorkspace(t *testing.T, unitID string, cases []*adapterkit.Case, metadata map[string]any) (string, *state.Store) {
	t.Helper()
	wsDir := t.TempDir()
	store, err := state.InitializeWorkspace(wsDir, "lift-cli-test", "python")
	require.NoError(t, err)

	// Initialize git repo so detectGitCommitSHA resolves a deterministic SHA
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = wsDir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
		return string(bytes.TrimSpace(out))
	}
	runGit("init")
	runGit("config", "user.email", "test@example.com")
	runGit("config", "user.name", "Test User")

	legacyDir := filepath.Join(wsDir, "legacy")
	require.NoError(t, os.MkdirAll(legacyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(legacyDir, "orig.py"), []byte("print('total=100')\n"), 0644))

	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["original_path"] = "legacy/orig.py"

	unit := &adapterkit.Unit{
		SchemaVersion:   adapterkit.SchemaVersionV2,
		ID:              unitID,
		Name:            unitID,
		State:           adapterkit.StateCutover,
		EvidenceProfile: adapterkit.ProfileReplay,
		FallbackCount:   0,
		Metadata:        metadata,
	}
	require.NoError(t, store.SaveUnit(unit))
	require.NoError(t, store.SaveManifest(&adapterkit.Manifest{
		SchemaVersion: adapterkit.SchemaVersionV2,
		ProjectName:   "lift-cli-test",
		Units:         []string{unitID},
	}))

	// Commit legacy file so HEAD has a real SHA
	runGit("add", "legacy/orig.py")
	runGit("commit", "-m", "initial")
	commitSHA := runGit("rev-parse", "HEAD")

	// Save valid v2 / current profile_version replay evidence
	ev := &adapterkit.Evidence{
		SchemaVersion:   adapterkit.SchemaVersionV2,
		EvidenceID:      "ev-" + unitID,
		UnitID:          unitID,
		CommitSHA:       commitSHA,
		Profile:         adapterkit.ProfileReplay,
		ProfileVersion:  adapterkit.CurrentProfileVersion,
		ProfileChecks:   []string{"replay"},
		VerifiedAt:      time.Now().UTC().Format(time.RFC3339),
		VerifiedBy:      "test-verifier",
		MismatchesCount: 0,
		Checks: []adapterkit.GateCheck{
			{Name: "replay", Status: adapterkit.StatusPass},
		},
	}
	require.NoError(t, store.SaveEvidence(ev))

	// Write recorded cases JSONL
	if cases != nil {
		casesDir := filepath.Join(wsDir, ".gograft", "cases")
		require.NoError(t, os.MkdirAll(casesDir, 0755))
		var buf bytes.Buffer
		for _, c := range cases {
			line, err := json.Marshal(c)
			require.NoError(t, err)
			buf.Write(line)
			buf.WriteByte('\n')
		}
		require.NoError(t, os.WriteFile(filepath.Join(casesDir, unitID+".jsonl"), buf.Bytes(), 0644))
	}

	return wsDir, store
}

func TestCLI_Lift(t *testing.T) {
	const rawSecret = "AKIAIOSFODNN7EXAMPLE"

	goodSrc := `package main
import "fmt"
func main() { fmt.Print("total=100\n") }
`
	wrongStdoutSrc := `package main
import "fmt"
func main() { fmt.Print("total=999999\n") }
`
	wrongExitSrc := `package main
import (
	"fmt"
	"os"
)
func main() {
	fmt.Print("total=100\n")
	os.Exit(7)
}
`
	secretLeakSrc := `package main
import "fmt"
func main() { fmt.Printf("[WARN] bad token=%s\n", "` + rawSecret + `") }
`
	unexpectedStderrSrc := `package main
import (
	"fmt"
	"os"
)
func main() {
	fmt.Print("total=100\n")
	fmt.Fprint(os.Stderr, "unexpected warning\n")
}
`

	buildDir := t.TempDir()
	goodBin := buildCLITestBinary(t, buildDir, "good_port", goodSrc)
	wrongStdoutBin := buildCLITestBinary(t, buildDir, "wrong_stdout", wrongStdoutSrc)
	wrongExitBin := buildCLITestBinary(t, buildDir, "wrong_exit", wrongExitSrc)
	secretLeakBin := buildCLITestBinary(t, buildDir, "secret_leak", secretLeakSrc)
	unexpectedStderrBin := buildCLITestBinary(t, buildDir, "unexpected_stderr", unexpectedStderrSrc)

	baseCases := []*adapterkit.Case{
		{
			SchemaVersion: adapterkit.SchemaVersionV1,
			CaseID:        "case-001",
			UnitID:        "calc",
			Kind:          adapterkit.KindHappy,
			Input: adapterkit.CaseInput{
				Argv: []string{"calc"},
			},
			ExpectedOutput: adapterkit.CaseOutput{
				Stdout:   "total=100\n",
				ExitCode: 0,
			},
		},
	}

	tests := []struct {
		name           string
		cases          []*adapterkit.Case
		metaTarget     string
		flagTarget     string
		wantErr        bool
		wantStderr     string
		wantNotStderr  string
		wantState      adapterkit.UnitState
		wantOrigExists bool
	}{
		{
			name:           "passing port via --target succeeds and removes original",
			cases:          baseCases,
			flagTarget:     goodBin,
			wantErr:        false,
			wantState:      adapterkit.StateCompleted,
			wantOrigExists: false,
		},
		{
			name:           "passing port via metadata.target succeeds and removes original",
			cases:          baseCases,
			metaTarget:     goodBin,
			wantErr:        false,
			wantState:      adapterkit.StateCompleted,
			wantOrigExists: false,
		},
		{
			name:           "breaking stdout after verify blocks lift and keeps original intact",
			cases:          baseCases,
			flagTarget:     wrongStdoutBin,
			wantErr:        true,
			wantStderr:     "1/1 cases mismatched",
			wantState:      adapterkit.StateCutover,
			wantOrigExists: true,
		},
		{
			name:           "breaking exit code after verify blocks lift and keeps original intact",
			cases:          baseCases,
			flagTarget:     wrongExitBin,
			wantErr:        true,
			wantStderr:     "exit_code",
			wantState:      adapterkit.StateCutover,
			wantOrigExists: true,
		},
		{
			name:           "unexpected stderr after verify blocks lift and keeps original intact",
			cases:          baseCases,
			flagTarget:     unexpectedStderrBin,
			wantErr:        true,
			wantStderr:     "stderr",
			wantState:      adapterkit.StateCutover,
			wantOrigExists: true,
		},
		{
			name:           "missing target blocks lift and keeps original intact",
			cases:          baseCases,
			wantErr:        true,
			wantStderr:     "no replay target configured",
			wantState:      adapterkit.StateCutover,
			wantOrigExists: true,
		},
		{
			name:           "zero recorded cases blocks lift and keeps original intact",
			cases:          []*adapterkit.Case{},
			flagTarget:     goodBin,
			wantErr:        true,
			wantStderr:     "no recorded cases found",
			wantState:      adapterkit.StateCutover,
			wantOrigExists: true,
		},
		{
			name:           "missing cases file blocks lift and keeps original intact",
			cases:          nil,
			flagTarget:     goodBin,
			wantErr:        true,
			wantStderr:     "no recorded cases found",
			wantState:      adapterkit.StateCutover,
			wantOrigExists: true,
		},
		{
			name:           "mismatch output redacts secrets in stderr",
			cases:          baseCases,
			flagTarget:     secretLeakBin,
			wantErr:        true,
			wantStderr:     "[WARN] bad token=",
			wantNotStderr:  rawSecret,
			wantState:      adapterkit.StateCutover,
			wantOrigExists: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var meta map[string]any
			if tc.metaTarget != "" {
				meta = map[string]any{"target": tc.metaTarget}
			}
			wsDir, store := setupCLILiftWorkspace(t, "calc", tc.cases, meta)

			args := []string{"lift", "--unit=calc", "--dir=" + wsDir, "--skip-build"}
			if tc.flagTarget != "" {
				args = append(args, "--target="+tc.flagTarget)
			}

			var stdout, stderr bytes.Buffer
			err := runCLI(args, &stdout, &stderr)

			if tc.wantErr {
				require.Error(t, err)
				if tc.wantStderr != "" {
					assert.Contains(t, stderr.String(), tc.wantStderr)
				}
				if tc.wantNotStderr != "" {
					assert.NotContains(t, stderr.String(), tc.wantNotStderr)
					assert.NotContains(t, err.Error(), tc.wantNotStderr)
				}
			} else {
				require.NoError(t, err, "stderr=%s stdout=%s", stderr.String(), stdout.String())
				assert.Contains(t, stdout.String(), "SUCCESS: Lift complete!")
			}

			origPath := filepath.Join(wsDir, "legacy", "orig.py")
			if tc.wantOrigExists {
				assert.FileExists(t, origPath)
			} else {
				assert.NoFileExists(t, origPath)
			}

			u, getErr := store.GetUnit("calc")
			require.NoError(t, getErr)
			assert.Equal(t, tc.wantState, u.State)
		})
	}
}

func TestCLI_Lift_BrokenRelativeBinaryInCopyBlocksLift(t *testing.T) {
	srcDir := t.TempDir()
	wsDir, store := setupCLILiftWorkspace(t, "calc", []*adapterkit.Case{
		{
			SchemaVersion: adapterkit.SchemaVersionV1,
			CaseID:        "case-001",
			UnitID:        "calc",
			Kind:          adapterkit.KindHappy,
			Input:         adapterkit.CaseInput{Argv: []string{"calc"}},
			ExpectedOutput: adapterkit.CaseOutput{
				Stdout:   "total=100\n",
				ExitCode: 0,
			},
		},
	}, nil)

	// Build binary directly inside workspace (simulating a port broken after verify)
	binDir := filepath.Join(wsDir, "bin")
	require.NoError(t, os.MkdirAll(binDir, 0755))
	brokenSrc := filepath.Join(srcDir, "broken.go")
	require.NoError(t, os.WriteFile(brokenSrc, []byte("package main\nimport \"fmt\"\nfunc main() { fmt.Print(\"total=999999\\n\") }\n"), 0644))
	binName := "calc"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	relTarget := filepath.ToSlash(filepath.Join("bin", binName))
	cmd := exec.Command("go", "build", "-o", filepath.Join(binDir, binName), brokenSrc)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, string(out))

	var stdout, stderr bytes.Buffer
	err = runCLI([]string{"lift", "--unit=calc", "--target=" + relTarget, "--dir=" + wsDir, "--skip-build"}, &stdout, &stderr)
	require.Error(t, err)
	assert.Contains(t, stderr.String(), "1/1 cases mismatched")
	assert.FileExists(t, filepath.Join(wsDir, "legacy", "orig.py"))

	u, getErr := store.GetUnit("calc")
	require.NoError(t, getErr)
	assert.Equal(t, adapterkit.StateCutover, u.State)
}
