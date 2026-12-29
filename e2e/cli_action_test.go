package e2e_test

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.yaml.in/yaml/v3"
)

func newTestJSONServer(t *testing.T, value int) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header()["Date"] = nil
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","value":` + jsonNumber(value) + `}`))
	}))
	t.Cleanup(srv.Close)
	return srv
}

func jsonNumber(v int) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func gitCommitAll(t *testing.T, dir, msg string) string {
	t.Helper()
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
	runGit("add", "-A")
	runGit("commit", "-m", msg)
	sha := runGit("rev-parse", "HEAD")
	require.Len(t, sha, 40)
	return sha
}

func assertNoLeftoverTempFiles(t *testing.T, wsDir string) {
	t.Helper()
	gograftDir := filepath.Join(wsDir, ".gograft")
	if _, err := os.Stat(gograftDir); os.IsNotExist(err) {
		return
	}
	var leftovers []string
	err := filepath.WalkDir(gograftDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			name := d.Name()
			if strings.HasSuffix(name, ".tmp") || strings.HasSuffix(name, ".kill") {
				leftovers = append(leftovers, path)
			}
		}
		return nil
	})
	require.NoError(t, err)
	assert.Empty(t, leftovers, "expected zero leftover temp or kill-switch files in .gograft/")
}

func TestE2E_Area5_CompiledCLICoreCommands(t *testing.T) {
	wsDir, _ := newGitWorkspace(t)
	passSrv := newTestJSONServer(t, 42)
	mismatchSrv := newTestJSONServer(t, 99)

	// 1. init
	stdout, stderr, code := runGograft(t, wsDir, nil, "init", "--source=python", "--name=cli-e2e", ".")
	require.Equal(t, 0, code, "init failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, "Initialized empty gograft workspace")
	assert.Contains(t, stdout, "cli-e2e")
	assert.DirExists(t, filepath.Join(wsDir, ".gograft"))

	// 2. doctor
	stdout, stderr, code = runGograft(t, wsDir, nil, "doctor", ".")
	require.Equal(t, 0, code, "doctor failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, "[PASS] gitignore")
	assert.Contains(t, stdout, "[PASS] committed_secrets")
	assert.Contains(t, stdout, "[PASS] unsafe_flags")

	// Register a unit so status/record/gate/approve/promote exercise the full lifecycle.
	store := state.NewStore(wsDir)
	unit := &adapterkit.Unit{
		ID:              "calc",
		Wave:            1,
		State:           adapterkit.StatePlanned,
		EvidenceProfile: adapterkit.ProfileReplay,
		Metadata: map[string]any{
			"target": passSrv.URL,
		},
	}
	require.NoError(t, store.SaveUnit(unit))

	// 3. status
	stdout, stderr, code = runGograft(t, wsDir, nil, "status", ".")
	require.Equal(t, 0, code, "status failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, "gograft status")
	assert.Contains(t, stdout, "calc")

	// 4. record
	stdout, stderr, code = runGograft(t, wsDir, nil, "record", "--unit=calc", "--url="+passSrv.URL+"/api/value", "--dir=.")
	require.Equal(t, 0, code, "record failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, "Recorded 1 case(s) for unit \"calc\"")
	assert.FileExists(t, filepath.Join(wsDir, ".gograft", "cases", "calc.jsonl"))

	// 5. replay (pass + fail)
	stdout, stderr, code = runGograft(t, wsDir, nil, "replay", "--unit=calc", "--target="+passSrv.URL, "--dir=.")
	require.Equal(t, 0, code, "replay pass failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, "PASS: 100% replay matched (1/1 cases)")

	stdout, stderr, code = runGograft(t, wsDir, nil, "replay", "--unit=calc", "--target="+mismatchSrv.URL, "--dir=.")
	assert.Equal(t, 1, code, "replay mismatch should exit 1; stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stderr, "replay verification failed")

	// 6. diff (pass JSON + mismatch)
	stdout, stderr, code = runGograft(t, wsDir, nil, "diff", "--unit=calc", "--target="+passSrv.URL, "--dir=.", "--json")
	require.Equal(t, 0, code, "diff pass failed: stdout=%s stderr=%s", stdout, stderr)
	var diffPayload map[string]any
	require.NoError(t, json.Unmarshal([]byte(stdout), &diffPayload), "diff --json output must be valid JSON: %s", stdout)
	assert.Equal(t, true, diffPayload["passed"])

	stdout, stderr, code = runGograft(t, wsDir, nil, "diff", "--unit=calc", "--target="+mismatchSrv.URL, "--dir=.")
	assert.Equal(t, 1, code, "diff mismatch should exit 1; stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, "Mismatches Detected")

	// Re-run passing replay so the persisted replay report reflects 0 mismatches before gate.
	stdout, stderr, code = runGograft(t, wsDir, nil, "replay", "--unit=calc", "--target="+passSrv.URL, "--dir=.")
	require.Equal(t, 0, code, "replay refresh failed: stdout=%s stderr=%s", stdout, stderr)

	// Commit workspace state so gate's clean-tree check passes.
	headSHA := gitCommitAll(t, wsDir, "commit initialized workspace and recorded cases")

	// 7. gate (replay profile)
	stdout, stderr, code = runGograft(t, wsDir, nil, "gate", "--unit=calc", "--profile=replay", "--dir=.")
	require.Equal(t, 0, code, "gate failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, `gograft gate: unit "calc" (profile: replay) - PASSED`)
	assert.Contains(t, stdout, headSHA)

	// Advance unit to Verified using the commit-tied evidence saved by gate.
	ev, err := store.GetLatestEvidenceForUnit("calc")
	require.NoError(t, err)
	require.Equal(t, headSHA, ev.CommitSHA)

	_, err = store.Transition("calc", adapterkit.StateReady, state.TransitionOptions{})
	require.NoError(t, err)
	_, err = store.Transition("calc", adapterkit.StateInProgress, state.TransitionOptions{Actor: "e2e-agent"})
	require.NoError(t, err)
	_, err = store.Transition("calc", adapterkit.StateVerified, state.TransitionOptions{
		Actor:    "e2e-agent",
		Evidence: ev,
	})
	require.NoError(t, err)

	// 8. approve (rejected without --skip-shadow, succeeds with --skip-shadow)
	stdout, stderr, code = runGograft(t, wsDir, nil, "approve", "--unit=calc", "--dir=.")
	assert.Equal(t, 1, code, "approve without --skip-shadow should fail")
	assert.Contains(t, stderr, "--skip-shadow")

	stdout, stderr, code = runGograft(t, wsDir, nil, "approve", "--unit=calc", "--skip-shadow", "--actor=qa-lead", "--dir=.")
	require.Equal(t, 0, code, "approve failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, `Approved unit "calc" by qa-lead.`)
	assert.Contains(t, stdout, "Verified -> Approved")

	// 9. promote
	stdout, stderr, code = runGograft(t, wsDir, nil, "promote", "--unit=calc", "--actor=qa-lead", "--dir=.")
	require.Equal(t, 0, code, "promote failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, `Promoted unit "calc"`)
	assert.Contains(t, stdout, "Kill switch tested and verified operational.")
	assert.Contains(t, stdout, "Approved -> Cutover")

	// 10. mcp (stdio JSON-RPC initialize + tools/list)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	mcpCmd := exec.CommandContext(ctx, gograftBin, "mcp", "--dir=.")
	mcpCmd.Dir = wsDir
	mcpReq := strings.Join([]string{
		`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2024-11-05","capabilities":{},"clientInfo":{"name":"e2e","version":"1.0"}}}`,
		`{"jsonrpc":"2.0","id":2,"method":"tools/list","params":{}}`,
	}, "\n") + "\n"
	mcpCmd.Stdin = strings.NewReader(mcpReq)
	var mcpOut, mcpErr bytes.Buffer
	mcpCmd.Stdout = &mcpOut
	mcpCmd.Stderr = &mcpErr
	require.NoError(t, mcpCmd.Run(), "mcp command failed: stderr=%s", mcpErr.String())

	scanner := bufio.NewScanner(strings.NewReader(mcpOut.String()))
	var responses []map[string]any
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var resp map[string]any
		require.NoError(t, json.Unmarshal([]byte(line), &resp), "invalid MCP JSON-RPC line: %s", line)
		responses = append(responses, resp)
	}
	require.GreaterOrEqual(t, len(responses), 2, "expected initialize and tools/list responses")

	toolsResult, ok := responses[1]["result"].(map[string]any)
	require.True(t, ok, "tools/list result missing")
	toolsList, ok := toolsResult["tools"].([]any)
	require.True(t, ok, "tools array missing")
	assert.Len(t, toolsList, 15, "MCP server must expose exactly 15 tools")

	toolNames := make(map[string]bool, len(toolsList))
	for _, raw := range toolsList {
		tm, ok := raw.(map[string]any)
		require.True(t, ok)
		if name, ok := tm["name"].(string); ok {
			toolNames[name] = true
		}
	}
	assert.True(t, toolNames["status"])
	assert.True(t, toolNames["run_gate"])
	assert.False(t, toolNames["approve"], "human-only approve must never be exposed via MCP")
	assert.False(t, toolNames["promote"], "human-only promote must never be exposed via MCP")
	assert.False(t, toolNames["lift"], "human-only lift must never be exposed via MCP")

	// 11. CLI record --cmd -> replay --target parity (locks in pure child stderr without BestEffortWarning pollution)
	cliFixtureSrc := `package main
import (
	"fmt"
	"os"
)
func main() {
	arg := ""
	if len(os.Args) > 1 {
		arg = os.Args[1]
	}
	fmt.Printf("{\"cmd_arg\":%q,\"ok\":true}\n", arg)
}
`
	cliBin := buildFixtureBinary(t, "cli-parity", cliFixtureSrc)
	recordCmd := cliBin + " hello"
	if runtime.GOOS == "windows" {
		recordCmd = `"` + strings.ReplaceAll(cliBin, `\`, `/`) + `" hello`
	}
	stdout, stderr, code = runGograft(t, wsDir, nil, "record", "--unit=cli-unit", "--cmd="+recordCmd, "--dir=.")
	require.Equal(t, 0, code, "CLI record --cmd failed: stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, `Recorded 1 case(s) for unit "cli-unit"`)

	stdout, stderr, code = runGograft(t, wsDir, nil, "replay", "--unit=cli-unit", "--target="+cliBin, "--dir=.")
	require.Equal(t, 0, code, "CLI replay --target failed (check stderr pollution): stdout=%s stderr=%s", stdout, stderr)
	assert.Contains(t, stdout, "PASS: 100% replay matched (1/1 cases)")

	// 12. Zero leftover temp or kill-switch files
	assertNoLeftoverTempFiles(t, wsDir)
}

func TestE2E_Area5_CLIEdgeCases(t *testing.T) {
	wsDir, _ := newGitWorkspace(t)
	nonExistentDir := filepath.Join(t.TempDir(), "does-not-exist", "nested")

	tests := []struct {
		name           string
		args           []string
		wantExitCode   int // -1 means any non-zero exit code
		wantErrContain string
	}{
		{
			name:           "unknown subcommand returns usage exit code 2",
			args:           []string{"nonexistent-subcommand"},
			wantExitCode:   2,
			wantErrContain: "unknown command",
		},
		{
			name:           "invalid global --jobs non-integer returns 2",
			args:           []string{"--jobs=notanint", "version"},
			wantExitCode:   2,
			wantErrContain: "invalid value",
		},
		{
			name:           "invalid global --jobs zero returns 2",
			args:           []string{"--jobs=0", "version"},
			wantExitCode:   2,
			wantErrContain: "invalid value",
		},
		{
			name:           "missing global --jobs argument returns 2",
			args:           []string{"--jobs"},
			wantExitCode:   2,
			wantErrContain: "requires an integer argument",
		},
		{
			name:           "missing global --profile argument returns 2",
			args:           []string{"--profile"},
			wantExitCode:   2,
			wantErrContain: "requires an argument",
		},
		{
			name:           "gate unknown flag returns 2",
			args:           []string{"gate", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "gate missing required --unit returns 2",
			args:           []string{"gate", "--dir=."},
			wantExitCode:   2,
			wantErrContain: "--unit",
		},
		{
			name:           "gate invalid --security mode returns 2",
			args:           []string{"gate", "--unit=calc", "--security=invalid-mode"},
			wantExitCode:   2,
			wantErrContain: "invalid --security mode",
		},
		{
			name:           "diff unknown flag returns 2",
			args:           []string{"diff", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "diff missing required --unit returns 2",
			args:           []string{"diff", "--target=echo"},
			wantExitCode:   2,
			wantErrContain: "--unit",
		},
		{
			name:           "diff missing required --target returns 2",
			args:           []string{"diff", "--unit=calc"},
			wantExitCode:   2,
			wantErrContain: "--target",
		},
		{
			name:           "record unknown flag returns 2",
			args:           []string{"record", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "record missing required --unit returns 2",
			args:           []string{"record", "--cmd=echo hi"},
			wantExitCode:   2,
			wantErrContain: "--unit",
		},
		{
			name:           "record missing source flag returns 2",
			args:           []string{"record", "--unit=calc"},
			wantExitCode:   2,
			wantErrContain: "must specify --cmd",
		},
		{
			name:           "init unknown flag returns 2",
			args:           []string{"init", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "replay unknown flag returns 2",
			args:           []string{"replay", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "replay missing required --unit returns 2",
			args:           []string{"replay", "--target=echo"},
			wantExitCode:   2,
			wantErrContain: "--unit",
		},
		{
			name:           "approve unknown flag returns 2",
			args:           []string{"approve", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "approve missing required unit returns 2",
			args:           []string{"approve"},
			wantExitCode:   2,
			wantErrContain: "unit ID is required",
		},
		{
			name:           "promote unknown flag returns 2",
			args:           []string{"promote", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "promote missing required unit returns 2",
			args:           []string{"promote"},
			wantExitCode:   2,
			wantErrContain: "unit ID is required",
		},
		{
			name:           "mcp unknown flag returns 2",
			args:           []string{"mcp", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "lift unknown flag returns 2",
			args:           []string{"lift", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "migrate unknown flag returns 2",
			args:           []string{"migrate", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "setup unknown flag returns 2",
			args:           []string{"setup", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "template unknown flag returns 2",
			args:           []string{"template", "--bogus-flag"},
			wantExitCode:   2,
			wantErrContain: "flag provided but not defined",
		},
		{
			name:           "verify missing required unit returns 2",
			args:           []string{"verify"},
			wantExitCode:   2,
			wantErrContain: "unit ID is required",
		},
		{
			name:           "status on non-existent directory fails non-zero",
			args:           []string{"status", nonExistentDir},
			wantExitCode:   -1,
			wantErrContain: "no .gograft workspace found",
		},
		{
			name:           "record on non-existent directory returns internal exit code 3",
			args:           []string{"record", "--unit=calc", "--cmd=echo hi", "--dir=" + nonExistentDir},
			wantExitCode:   3,
			wantErrContain: "workspace not found",
		},
		{
			name:           "replay on non-existent directory fails non-zero",
			args:           []string{"replay", "--unit=calc", "--target=echo", "--dir=" + nonExistentDir},
			wantExitCode:   -1,
			wantErrContain: "workspace not found",
		},
		{
			name:           "diff on non-existent directory returns internal exit code 3",
			args:           []string{"diff", "--unit=calc", "--target=echo", "--dir=" + nonExistentDir},
			wantExitCode:   3,
			wantErrContain: "diff error",
		},
		{
			name:           "gate on non-existent directory fails non-zero",
			args:           []string{"gate", "--unit=calc", "--dir=" + nonExistentDir},
			wantExitCode:   1,
			wantErrContain: "cannot run gate without a valid git HEAD commit",
		},
		{
			name:           "approve on non-existent directory fails non-zero",
			args:           []string{"approve", "--unit=calc", "--dir=" + nonExistentDir},
			wantExitCode:   -1,
			wantErrContain: "not found",
		},
		{
			name:           "promote on non-existent directory fails non-zero",
			args:           []string{"promote", "--unit=calc", "--dir=" + nonExistentDir},
			wantExitCode:   -1,
			wantErrContain: "not found",
		},
	}

	// Ensure workspace is initialized for record missing-source test (which checks workspace before default switch)
	_, _, initCode := runGograft(t, wsDir, nil, "init", "--source=python", "--name=edge-ws", ".")
	require.Equal(t, 0, initCode)

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			stdout, stderr, code := runGograft(t, wsDir, nil, tc.args...)
			if tc.wantExitCode >= 0 {
				assert.Equal(t, tc.wantExitCode, code, "unexpected exit code; stdout=%q stderr=%q", stdout, stderr)
			} else {
				assert.NotEqual(t, 0, code, "expected non-zero exit code; stdout=%q stderr=%q", stdout, stderr)
			}
			combined := stdout + "\n" + stderr
			assert.Contains(t, combined, tc.wantErrContain)
		})
	}

	assertNoLeftoverTempFiles(t, wsDir)
}

type githubActionSpec struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
	Author      string `yaml:"author"`
	Inputs      map[string]struct {
		Description string `yaml:"description"`
		Required    bool   `yaml:"required"`
		Default     string `yaml:"default"`
	} `yaml:"inputs"`
	Outputs map[string]struct {
		Description string `yaml:"description"`
		Value       string `yaml:"value"`
	} `yaml:"outputs"`
	Runs struct {
		Using string `yaml:"using"`
		Steps []struct {
			ID    string            `yaml:"id"`
			Name  string            `yaml:"name"`
			Shell string            `yaml:"shell"`
			Env   map[string]string `yaml:"env"`
			Run   string            `yaml:"run"`
		} `yaml:"steps"`
	} `yaml:"runs"`
}

func loadActionYAML(t *testing.T) githubActionSpec {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "action.yml"))
	require.NoError(t, err, "failed to read action.yml")
	var spec githubActionSpec
	require.NoError(t, yaml.Unmarshal(raw, &spec), "action.yml must be valid YAML")
	return spec
}

func TestE2E_Area5_ActionYAMLContract(t *testing.T) {
	spec := loadActionYAML(t)

	assert.NotEmpty(t, spec.Name)
	assert.NotEmpty(t, spec.Description)
	assert.Equal(t, "composite", spec.Runs.Using)
	require.Len(t, spec.Runs.Steps, 2, "expected 2 composite steps (setup + run-gate)")

	// Verify required and optional inputs
	unitIn, ok := spec.Inputs["unit"]
	require.True(t, ok, "input 'unit' must be defined")
	assert.True(t, unitIn.Required, "input 'unit' must be required")

	profileIn, ok := spec.Inputs["profile"]
	require.True(t, ok, "input 'profile' must be defined")
	assert.False(t, profileIn.Required)
	assert.Equal(t, "full", profileIn.Default)

	dirIn, ok := spec.Inputs["dir"]
	require.True(t, ok, "input 'dir' must be defined")
	assert.Equal(t, ".", dirIn.Default)

	allowMissingIn, ok := spec.Inputs["allow-missing-tools"]
	require.True(t, ok, "input 'allow-missing-tools' must be defined")
	assert.Equal(t, "false", allowMissingIn.Default)

	versionIn, ok := spec.Inputs["version"]
	require.True(t, ok, "input 'version' must be defined")
	assert.Equal(t, "local", versionIn.Default)

	// Verify gate-status output wiring
	gateStatusOut, ok := spec.Outputs["gate-status"]
	require.True(t, ok, "output 'gate-status' must be defined")
	assert.Equal(t, "${{ steps.run-gate.outputs.gate-status }}", gateStatusOut.Value)

	// Security audit of composite steps: never interpolate ${{ ... }} directly in shell run blocks
	for i, step := range spec.Runs.Steps {
		assert.Equal(t, "bash", step.Shell, "step %d (%s) must explicitly use bash", i, step.Name)
		assert.NotContains(t, step.Run, "${{", "step %d (%s) must pass GitHub expressions via env:, never inline in run:", i, step.Name)
		assert.NotContains(t, step.Run, "eval ", "step %d (%s) must not use eval", i, step.Name)
	}

	// Verify setup step env bindings
	setupStep := spec.Runs.Steps[0]
	assert.Equal(t, "${{ inputs.version }}", setupStep.Env["INPUT_VERSION"])
	assert.Equal(t, "${{ github.action_path }}", setupStep.Env["ACTION_PATH"])
	assert.Contains(t, setupStep.Run, "set -euo pipefail")
	assert.Contains(t, setupStep.Run, `"$GITHUB_PATH"`)

	// Verify run-gate step contract (id, env bindings, quoted array args, PIPESTATUS, gate-status, cleanup, exit propagation)
	gateStep := spec.Runs.Steps[1]
	assert.Equal(t, "run-gate", gateStep.ID)
	assert.Equal(t, "${{ inputs.unit }}", gateStep.Env["INPUT_UNIT"])
	assert.Equal(t, "${{ inputs.profile }}", gateStep.Env["INPUT_PROFILE"])
	assert.Equal(t, "${{ inputs.dir }}", gateStep.Env["INPUT_DIR"])
	assert.Equal(t, "${{ inputs.allow-missing-tools }}", gateStep.Env["INPUT_ALLOW_MISSING"])

	assert.Contains(t, gateStep.Run, `ARGS=(gate "--unit=${INPUT_UNIT}" "--profile=${INPUT_PROFILE}" "--dir=${INPUT_DIR}")`)
	assert.Contains(t, gateStep.Run, `gograft "${ARGS[@]}"`)
	assert.Contains(t, gateStep.Run, `EXIT_CODE=${PIPESTATUS[0]}`)
	assert.Contains(t, gateStep.Run, `echo "gate-status=${STATUS}" >> "$GITHUB_OUTPUT"`)
	assert.Contains(t, gateStep.Run, `rm -f "$OUTPUT_FILE"`)
	assert.Contains(t, gateStep.Run, `exit "$EXIT_CODE"`)
}

func findWorkingBash(t *testing.T) string {
	t.Helper()
	var candidates []string
	if runtime.GOOS == "windows" {
		if gitPath, err := exec.LookPath("git"); err == nil {
			gitRoot := filepath.Dir(filepath.Dir(gitPath))
			candidates = append(candidates, filepath.Join(gitRoot, "bin", "bash.exe"))
		}
		candidates = append(candidates, `C:\Program Files\Git\bin\bash.exe`)
	}
	if p, err := exec.LookPath("bash"); err == nil {
		candidates = append(candidates, p)
	}
	for _, c := range candidates {
		if _, err := os.Stat(c); err != nil {
			continue
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := exec.CommandContext(ctx, c, "-c", "true").Run()
		cancel()
		if err == nil {
			return c
		}
	}
	return ""
}

func TestE2E_Area5_ActionStepExecutionAndSecurity(t *testing.T) {
	bashPath := findWorkingBash(t)
	if bashPath == "" {
		t.Skip("working bash not found; skipping live action.yml step execution")
	}

	spec := loadActionYAML(t)
	require.Len(t, spec.Runs.Steps, 2)
	gateScript := spec.Runs.Steps[1].Run

	// Prepare a clean git workspace with a passing replay-profile unit so we can test both pass & fail paths.
	wsDir, _ := newGitWorkspace(t)
	passSrv := newTestJSONServer(t, 42)
	_, _, initCode := runGograft(t, wsDir, nil, "init", "--source=python", "--name=action-e2e", ".")
	require.Equal(t, 0, initCode)

	store := state.NewStore(wsDir)
	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		ID:              "calc",
		Wave:            1,
		State:           adapterkit.StatePlanned,
		EvidenceProfile: adapterkit.ProfileReplay,
		Metadata: map[string]any{
			"target": passSrv.URL,
		},
	}))

	_, _, recCode := runGograft(t, wsDir, nil, "record", "--unit=calc", "--url="+passSrv.URL+"/api/value", "--dir=.")
	require.Equal(t, 0, recCode)
	_, _, repCode := runGograft(t, wsDir, nil, "replay", "--unit=calc", "--target="+passSrv.URL, "--dir=.")
	require.Equal(t, 0, repCode)
	gitCommitAll(t, wsDir, "ready for action gate")

	runActionGateStep := func(t *testing.T, unit, profile, dir, allowMissing string) (string, string, string, int) {
		t.Helper()
		ghOutFile := filepath.Join(t.TempDir(), "github_output.txt")
		ghSummaryFile := filepath.Join(t.TempDir(), "github_summary.md")
		require.NoError(t, os.WriteFile(ghOutFile, nil, 0644))
		require.NoError(t, os.WriteFile(ghSummaryFile, nil, 0644))

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		cmd := exec.CommandContext(ctx, bashPath, "-c", gateScript)
		cmd.Dir = wsDir
		binDir := filepath.Dir(gograftBin)
		pathEnv := binDir + string(os.PathListSeparator) + os.Getenv("PATH")
		cmd.Env = append(os.Environ(),
			"PATH="+pathEnv,
			"INPUT_UNIT="+unit,
			"INPUT_PROFILE="+profile,
			"INPUT_DIR="+dir,
			"INPUT_ALLOW_MISSING="+allowMissing,
			"GITHUB_OUTPUT="+ghOutFile,
			"GITHUB_STEP_SUMMARY="+ghSummaryFile,
		)

		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out

		err := cmd.Run()
		exitCode := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				exitCode = exitErr.ExitCode()
			} else {
				t.Fatalf("failed to run bash action step: %v", err)
			}
		}

		ghOutBytes, readErr := os.ReadFile(ghOutFile)
		require.NoError(t, readErr)
		ghSumBytes, readErr := os.ReadFile(ghSummaryFile)
		require.NoError(t, readErr)

		return out.String(), string(ghOutBytes), string(ghSumBytes), exitCode
	}

	t.Run("passing gate propagates exit 0 and gate-status=passed", func(t *testing.T) {
		out, ghOut, ghSum, code := runActionGateStep(t, "calc", "replay", ".", "false")
		require.Equal(t, 0, code, "expected exit 0; output:\n%s", out)
		assert.Contains(t, ghOut, "gate-status=passed")
		assert.Contains(t, ghSum, "gograft Quality Gate (`calc`)")
		assert.Contains(t, ghSum, "**passed** (exit code `0`)")
	})

	t.Run("failing gate propagates non-zero exit code and gate-status=failed", func(t *testing.T) {
		// Compare against direct CLI exit code for nonexistent unit
		_, _, directCode := runGograft(t, wsDir, nil, "gate", "--unit=missing-unit", "--profile=replay", "--dir=.")
		require.NotEqual(t, 0, directCode)

		out, ghOut, ghSum, code := runActionGateStep(t, "missing-unit", "replay", ".", "false")
		assert.Equal(t, directCode, code, "action step must propagate exact gograft exit code; output:\n%s", out)
		assert.Contains(t, ghOut, "gate-status=failed")
		assert.Contains(t, ghSum, "**failed**")
	})

	t.Run("shell metacharacters in action inputs do not execute commands", func(t *testing.T) {
		markerDir := t.TempDir()
		markerPath := filepath.ToSlash(filepath.Join(markerDir, "pwned"))

		payloads := []struct {
			name string
			unit string
			dir  string
		}{
			{
				name: "semicolon and command substitution in unit",
				unit: "calc; touch " + markerPath + " $(touch " + markerPath + ") `touch " + markerPath + "`",
				dir:  ".",
			},
			{
				name: "command substitution in dir",
				unit: "calc",
				dir:  ".; touch " + markerPath + " $(touch " + markerPath + ") `touch " + markerPath + "`",
			},
			{
				name: "backtick and pipe injection in unit",
				unit: "calc`whoami`|touch " + markerPath,
				dir:  ".",
			},
		}

		for _, tc := range payloads {
			t.Run(tc.name, func(t *testing.T) {
				_, ghOut, _, code := runActionGateStep(t, tc.unit, "replay", tc.dir, "false")
				assert.NotEqual(t, 0, code)
				assert.Contains(t, ghOut, "gate-status=failed")
				_, statErr := os.Stat(markerPath)
				assert.True(t, os.IsNotExist(statErr), "command injection executed: marker file %s was created", markerPath)
			})
		}
	})
}

func TestE2E_Area5_CLIUntrustedInputSanitization(t *testing.T) {
	wsDir, _ := newGitWorkspace(t)
	_, _, initCode := runGograft(t, wsDir, nil, "init", "--source=python", "--name=sec-e2e", ".")
	require.Equal(t, 0, initCode)

	markerDir := t.TempDir()
	markerFile := filepath.ToSlash(filepath.Join(markerDir, "injected"))

	shellPayloads := []string{
		"; $(id) `whoami`",
		"unit; touch " + markerFile,
		"$(touch " + markerFile + ")",
		"`touch " + markerFile + "`",
	}

	for _, payload := range shellPayloads {
		t.Run("metacharacters_"+payload, func(t *testing.T) {
			cmds := [][]string{
				{"gate", "--unit=" + payload, "--dir=."},
				{"gate", "--unit=calc", "--dir=" + payload},
				{"diff", "--unit=" + payload, "--target=echo", "--dir=."},
				{"replay", "--unit=" + payload, "--target=echo", "--dir=."},
				{"approve", "--unit=" + payload, "--actor=" + payload, "--dir=."},
				{"promote", "--unit=" + payload, "--actor=" + payload, "--dir=."},
				{"status", payload},
			}
			for _, args := range cmds {
				_, _, code := runGograft(t, wsDir, nil, args...)
				assert.NotEqual(t, 0, code, "untrusted payload args %v should not succeed", args)
				_, statErr := os.Stat(markerFile)
				assert.True(t, os.IsNotExist(statErr), "command injection triggered by %v", args)
			}
		})
	}

	assertNoLeftoverTempFiles(t, wsDir)
}
