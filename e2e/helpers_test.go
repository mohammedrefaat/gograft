package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/require"
)

var (
	gograftBin string
	repoRoot   string
)

func TestMain(m *testing.M) {
	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e TestMain: getwd failed: %v\n", err)
		os.Exit(1)
	}
	repoRoot = filepath.Dir(cwd)

	binDir, err := os.MkdirTemp("", "gograft-e2e-bin-*")
	if err != nil {
		fmt.Fprintf(os.Stderr, "e2e TestMain: mkdirtemp failed: %v\n", err)
		os.Exit(1)
	}

	binName := "gograft"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	gograftBin = filepath.Join(binDir, binName)

	buildCmd := exec.Command("go", "build", "-o", gograftBin, "./cmd/gograft")
	buildCmd.Dir = repoRoot
	if out, err := buildCmd.CombinedOutput(); err != nil {
		_ = os.RemoveAll(binDir)
		fmt.Fprintf(os.Stderr, "e2e TestMain: failed to build gograft: %v\n%s\n", err, string(out))
		os.Exit(1)
	}

	code := m.Run()
	_ = os.RemoveAll(binDir)
	os.Exit(code)
}

// runGograft executes the pre-built gograft CLI binary in dir and returns stdout, stderr, and exit code.
func runGograft(t *testing.T, dir string, extraEnv []string, args ...string) (string, string, int) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx, gograftBin, args...)
	cmd.Dir = dir
	if len(extraEnv) > 0 {
		cmd.Env = append(os.Environ(), extraEnv...)
	}

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			t.Fatalf("failed to execute gograft %v: %v", args, err)
		}
	}
	return stdout.String(), stderr.String(), exitCode
}

// newGitWorkspace creates an isolated temp directory initialized as a git repo with an initial commit.
// It returns the workspace path and the 40-char HEAD commit SHA.
func newGitWorkspace(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()

	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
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

	runGit("init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("# e2e fixture\n"), 0644))
	runGit("add", "README.md")
	runGit("commit", "-m", "initial commit")
	headSHA := runGit("rev-parse", "HEAD")
	require.Len(t, headSHA, 40)

	return dir, headSHA
}

// buildFixtureBinary compiles a small standalone Go program in t.TempDir() for cross-platform CLI E2E tests.
func buildFixtureBinary(t *testing.T, name, goSource string) string {
	t.Helper()
	srcDir := t.TempDir()
	srcFile := filepath.Join(srcDir, "main.go")
	require.NoError(t, os.WriteFile(srcFile, []byte(goSource), 0644))

	binName := name
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(srcDir, binName)

	cmd := exec.Command("go", "build", "-o", binPath, srcFile)
	cmd.Dir = srcDir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "failed to build fixture binary %s: %s", name, string(out))
	return binPath
}

// makeValidEvidence constructs a v2 evidence record satisfying the requested profile.
func makeValidEvidence(unitID, commitSHA string, profile adapterkit.EvidenceProfile) *adapterkit.Evidence {
	now := time.Now().UTC().Format(time.RFC3339)
	if profile == adapterkit.ProfileReplay {
		return &adapterkit.Evidence{
			SchemaVersion:  adapterkit.SchemaVersionV2,
			EvidenceID:     "ev-" + unitID + "-replay",
			UnitID:         unitID,
			CommitSHA:      commitSHA,
			Profile:        adapterkit.ProfileReplay,
			ProfileVersion: adapterkit.CurrentProfileVersion,
			ProfileChecks:  []string{"replay"},
			VerifiedAt:     now,
			VerifiedBy:     "e2e-tester",
			Checks: []adapterkit.GateCheck{
				{Name: "replay", Status: adapterkit.StatusPass},
			},
			MismatchesCount: 0,
		}
	}

	required := []string{"build", "format", "vet", "staticcheck", "race", "govulncheck", "replay", "error_paths", "api_compat"}
	checks := make([]adapterkit.GateCheck, 0, len(required))
	for _, name := range required {
		checks = append(checks, adapterkit.GateCheck{Name: name, Status: adapterkit.StatusPass})
	}
	return &adapterkit.Evidence{
		SchemaVersion:   adapterkit.SchemaVersionV2,
		EvidenceID:      "ev-" + unitID + "-full",
		UnitID:          unitID,
		CommitSHA:       commitSHA,
		Profile:         adapterkit.ProfileFull,
		ProfileVersion:  adapterkit.CurrentProfileVersion,
		ProfileChecks:   required,
		VerifiedAt:      now,
		VerifiedBy:      "e2e-tester",
		Checks:          checks,
		MismatchesCount: 0,
	}
}

// loadUnitCases reads recorded cases from .gograft/cases/<unitID>.jsonl.
func loadUnitCases(t *testing.T, store *state.Store, unitID string) []*adapterkit.Case {
	t.Helper()
	p := filepath.Join(store.CasesDir(), unitID+".jsonl")
	f, err := os.Open(p)
	require.NoError(t, err)
	defer f.Close()

	var cases []*adapterkit.Case
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var c adapterkit.Case
		require.NoError(t, json.Unmarshal([]byte(line), &c))
		cases = append(cases, &c)
	}
	require.NoError(t, scanner.Err())
	return cases
}
