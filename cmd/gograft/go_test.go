package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/app/hotpath"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_Go_Help(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"go", "--help"}, &stdout, &stderr)
	require.NoError(t, err)

	out := stdout.String()
	assert.Contains(t, out, "Usage:")
	assert.Contains(t, out, "gograft go")
	assert.Contains(t, out, "--unit, -u")
	assert.Contains(t, out, "--function, -f")
	assert.Contains(t, out, "--target, -t")
	assert.Contains(t, out, "--original-cmd")
	assert.Contains(t, out, "--original-url")
	assert.Contains(t, out, "--original-cwd")
	assert.Contains(t, out, "--env-allow")
	assert.Contains(t, out, "--allow-network")
	assert.Contains(t, out, "--mode")
	assert.Contains(t, out, "--dir, -d")
	assert.Contains(t, out, "--json")
	assert.Contains(t, out, "Exit Codes:")
	assert.Contains(t, out, "0   Success / paused waiting for developer implementation")
	assert.Contains(t, out, "1   Pipeline verification check failed")
	assert.Contains(t, out, "2   Usage error")
	assert.Contains(t, out, "3   Internal execution error")
}

func TestCLI_Go_FlagsValidation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"go"}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeUsage, GetExitCode(err))
	assert.Contains(t, err.Error(), "flag --unit (-u) is required")
}

func setupHotpathWorkspace(t *testing.T, unitID string) string {
	t.Helper()
	wsDir := t.TempDir()

	dirs := []string{
		filepath.Join(wsDir, ".gograft", "units"),
		filepath.Join(wsDir, ".gograft", "cases"),
		filepath.Join(wsDir, "bridges", filepath.FromSlash(unitID)),
	}
	for _, d := range dirs {
		require.NoError(t, os.MkdirAll(d, 0755))
	}

	manifestJSON := fmt.Sprintf(`{
		"schema_version": "v1alpha1",
		"project_name": "hotpath-test",
		"source_language": "python",
		"target_language": "go",
		"units": ["%s"],
		"waves": [{"wave": 1, "unit_ids": ["%s"]}]
	}`, unitID, unitID)
	require.NoError(t, os.WriteFile(filepath.Join(wsDir, ".gograft", "manifest.json"), []byte(manifestJSON), 0644))

	return wsDir
}

func seedHotpathUnit(t *testing.T, wsDir, unitID string, st adapterkit.UnitState) {
	t.Helper()
	store := state.NewStore(wsDir)
	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		ID:              unitID,
		Name:            unitID,
		State:           st,
		EvidenceProfile: adapterkit.ProfileReplay,
	}))
}

func seedHotpathCases(t *testing.T, wsDir, unitID string) {
	t.Helper()
	casesPath := filepath.Join(wsDir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(casesPath), 0755))
	caseLine := fmt.Sprintf(`{"case_id":"case-001","unit_id":"%s","input":{"x":1},"output":{"y":2}}`+"\n", unitID)
	require.NoError(t, os.WriteFile(casesPath, []byte(caseLine), 0644))
}

func TestCLI_Go_FailClosed_F2(t *testing.T) {
	tests := []struct {
		name       string
		setup      func(t *testing.T, wsDir, unitID string)
		wantErr    string
		wantNoCase bool
		checkState func(t *testing.T, wsDir, unitID string)
	}{
		{
			name:       "non-existent unit fails and writes no case",
			setup:      func(t *testing.T, wsDir, unitID string) {},
			wantErr:    "unit not found",
			wantNoCase: true,
			checkState: func(t *testing.T, wsDir, unitID string) {
				unitPath := filepath.Join(wsDir, ".gograft", "units", filepath.FromSlash(unitID)+".json")
				assert.NoFileExists(t, unitPath)
			},
		},
		{
			name: "unit with no recorded cases fails and leaves state unchanged",
			setup: func(t *testing.T, wsDir, unitID string) {
				seedHotpathUnit(t, wsDir, unitID, adapterkit.StatePlanned)
			},
			wantErr:    "no recorded cases found",
			wantNoCase: true,
			checkState: func(t *testing.T, wsDir, unitID string) {
				u, err := state.NewStore(wsDir).GetUnit(unitID)
				require.NoError(t, err)
				assert.Equal(t, adapterkit.StatePlanned, u.State)
			},
		},
		{
			name: "implemented empty handler fails at unimplemented replay and does not reach Shadow",
			setup: func(t *testing.T, wsDir, unitID string) {
				seedHotpathUnit(t, wsDir, unitID, adapterkit.StateReady)
				seedHotpathCases(t, wsDir, unitID)
				implPath := filepath.Join(wsDir, "bridges", filepath.FromSlash(unitID), "handlers_impl.go")
				emptyImpl := `package main

type HandlersImpl struct{}
`
				require.NoError(t, os.WriteFile(implPath, []byte(emptyImpl), 0644))
			},
			wantErr: "gograft replay --unit pkg/tax",
			checkState: func(t *testing.T, wsDir, unitID string) {
				u, err := state.NewStore(wsDir).GetUnit(unitID)
				require.NoError(t, err)
				assert.Equal(t, adapterkit.StateReady, u.State)
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			unitID := "pkg/tax"
			wsDir := setupHotpathWorkspace(t, unitID)
			tc.setup(t, wsDir, unitID)

			var stdout, stderr bytes.Buffer
			err := runCLI([]string{
				"go",
				"--unit=" + unitID,
				"--function=calculate_tax",
				"--dir=" + wsDir,
			}, &stdout, &stderr)
			require.Error(t, err)
			assert.Equal(t, ExitCodeFail, GetExitCode(err))
			assert.Contains(t, err.Error(), tc.wantErr)
			assert.NotContains(t, stdout.String(), "0 replay mismatches")
			assert.NotContains(t, stdout.String(), "ready_for_approval")

			if tc.wantNoCase {
				casesPath := filepath.Join(wsDir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
				assert.NoFileExists(t, casesPath)
			}
			tc.checkState(t, wsDir, unitID)
		})
	}
}

func TestCLI_Go_PipelinePauseOnUnimplemented(t *testing.T) {
	unitID := "pkg/tax"
	wsDir := setupHotpathWorkspace(t, unitID)
	seedHotpathUnit(t, wsDir, unitID, adapterkit.StatePlanned)
	seedHotpathCases(t, wsDir, unitID)

	var stdout, stderr bytes.Buffer
	err := runCLI([]string{
		"go",
		"--unit=" + unitID,
		"--function=calculate_tax",
		"--dir=" + wsDir,
	}, &stdout, &stderr)

	require.NoError(t, err)
	out := stdout.String()

	assert.Contains(t, out, "gograft hot-path orchestrator: pkg/tax (function: calculate_tax)")
	assert.Contains(t, out, "Pipeline Status: paused_for_implementation")
	assert.Contains(t, out, "[OK]    target")
	assert.Contains(t, out, "[OK]    record")
	assert.Contains(t, out, "[OK]    bridge")
	assert.Contains(t, out, "[PAUSE] implement")
	assert.Contains(t, out, "Pipeline paused waiting for developer implementation")
	assert.Contains(t, out, "bridges/pkg/tax/handlers_impl.go")

	u, err := state.NewStore(wsDir).GetUnit(unitID)
	require.NoError(t, err)
	assert.Equal(t, adapterkit.StateReady, u.State)
}

func TestCLI_Go_PipelineStopsBeforeUnimplementedReplayWhenImplemented(t *testing.T) {
	unitID := "pkg/tax"
	wsDir := setupHotpathWorkspace(t, unitID)
	seedHotpathUnit(t, wsDir, unitID, adapterkit.StatePlanned)
	seedHotpathCases(t, wsDir, unitID)

	// Run 1: initial run scaffolds bridge and pauses
	var stdout1, stderr1 bytes.Buffer
	err := runCLI([]string{
		"go",
		"--unit=" + unitID,
		"--function=calculate_tax",
		"--dir=" + wsDir,
	}, &stdout1, &stderr1)
	require.NoError(t, err)

	// Developer provides Go implementation returning an empty response
	implPath := filepath.Join(wsDir, "bridges", filepath.FromSlash(unitID), "handlers_impl.go")
	workingImpl := `package main

import (
	"context"
	"errors"
)

var ErrNotPorted = errors.New("ErrNotPorted")

type HandlersImpl struct{}

func NewHandlers() Handlers {
	return &HandlersImpl{}
}

func (h *HandlersImpl) CalculateTax(ctx context.Context, req *CalculateTaxRequest) (*CalculateTaxResponse, error) {
	return &CalculateTaxResponse{}, nil
}
`
	require.NoError(t, os.WriteFile(implPath, []byte(workingImpl), 0644))

	// Run 2: resume pipeline must fail closed at replay_diff and leave unit in Ready.
	var stdout2, stderr2 bytes.Buffer
	err = runCLI([]string{
		"go",
		"--unit=" + unitID,
		"--dir=" + wsDir,
	}, &stdout2, &stderr2)
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))
	assert.Contains(t, err.Error(), "gograft replay --unit pkg/tax")

	out := stdout2.String()
	assert.Contains(t, out, "Pipeline Status: failed")
	assert.Contains(t, out, "[SKIP]  target")
	assert.Contains(t, out, "[SKIP]  record")
	assert.Contains(t, out, "[SKIP]  bridge")
	assert.Contains(t, out, "[OK]    implement")
	assert.Contains(t, out, "[FAIL]  replay_diff")
	assert.NotContains(t, out, "0 replay mismatches")
	assert.NotContains(t, out, "ready_for_approval")

	u, err := state.NewStore(wsDir).GetUnit(unitID)
	require.NoError(t, err)
	assert.Equal(t, adapterkit.StateReady, u.State)
}

func TestCLI_Go_JSONOutput(t *testing.T) {
	unitID := "pkg/pricing"
	wsDir := setupHotpathWorkspace(t, unitID)
	seedHotpathUnit(t, wsDir, unitID, adapterkit.StatePlanned)
	seedHotpathCases(t, wsDir, unitID)

	var stdout, stderr bytes.Buffer
	err := runCLI([]string{
		"go",
		"--unit=" + unitID,
		"--function=calculate_price",
		"--dir=" + wsDir,
		"--json",
	}, &stdout, &stderr)

	require.NoError(t, err)

	var report hotpath.Output
	err = json.Unmarshal(stdout.Bytes(), &report)
	require.NoError(t, err, "stdout must be valid JSON: %s", stdout.String())

	assert.Equal(t, "v2", report.SchemaVersion)
	assert.Equal(t, unitID, report.UnitID)
	assert.Equal(t, "calculate_price", report.Function)
	assert.Equal(t, hotpath.PipelineStatusPausedForImplementation, report.Status)
	assert.NotEmpty(t, report.Steps)
	assert.Contains(t, report.HumanActionRequired, "bridges/pkg/pricing/handlers_impl.go")
}

func TestCLI_Go_RealVerificationPipeline(t *testing.T) {
	origSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":42}`))
	}))
	defer origSrv.Close()

	matchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":42}`))
	}))
	defer matchSrv.Close()

	wrongSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":999}`))
	}))
	defer wrongSrv.Close()

	// Build a deliberately failing CLI target.
	binDir := t.TempDir()
	srcPath := filepath.Join(binDir, "main.go")
	require.NoError(t, os.WriteFile(srcPath, []byte("package main\nimport \"os\"\nfunc main() { os.Exit(2) }\n"), 0644))
	binPath := filepath.Join(binDir, "wrong")
	if runtime.GOOS == "windows" {
		binPath += ".exe"
	}
	buildCmd := exec.Command("go", "build", "-o", binPath, srcPath)
	buildOut, err := buildCmd.CombinedOutput()
	require.NoError(t, err, "go build failed: %s", string(buildOut))

	tests := []struct {
		name         string
		caseLine     string
		extraFlags   []string
		wantStepFail string
		wantErrIn    string
		wantStepOK   string
	}{
		{
			name:         "wrong HTTP target stops at replay_diff and leaves unit Ready",
			caseLine:     `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}` + "\n",
			extraFlags:   []string{"--target=" + wrongSrv.URL, "--mode=http_contract"},
			wantStepFail: "[FAIL]  replay_diff",
			wantErrIn:    "FAIL: 1/1",
		},
		{
			name:         "non-zero exit CLI target stops at replay_diff and leaves unit Ready",
			caseLine:     `{"case_id":"c1","unit_id":"pkg/tax","input":{"argv":[]},"expected_output":{"exit_code":0,"stdout":"42\n"}}` + "\n",
			extraFlags:   []string{"--target=" + binPath},
			wantStepFail: "[FAIL]  replay_diff",
			wantErrIn:    "FAIL: 1/1",
		},
		{
			name:         "matching HTTP target without original spec passes replay_diff and stops at fuzz_bench",
			caseLine:     `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}` + "\n",
			extraFlags:   []string{"--target=" + matchSrv.URL, "--mode=http_contract"},
			wantStepOK:   "[OK]    replay_diff",
			wantStepFail: "[FAIL]  fuzz_bench",
			wantErrIn:    "no recorded original command or URL",
		},
		{
			name:         "matching original and target pass replay_diff and fuzz_bench and stop at gate on non-git dir",
			caseLine:     `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}` + "\n",
			extraFlags:   []string{"--target=" + matchSrv.URL, "--original-url=" + origSrv.URL, "--mode=http_contract"},
			wantStepOK:   "[OK]    fuzz_bench",
			wantStepFail: "[FAIL]  gate",
			wantErrIn:    "check working tree",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			unitID := "pkg/tax"
			wsDir := setupHotpathWorkspace(t, unitID)
			seedHotpathUnit(t, wsDir, unitID, adapterkit.StateReady)

			casesPath := filepath.Join(wsDir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
			require.NoError(t, os.MkdirAll(filepath.Dir(casesPath), 0755))
			require.NoError(t, os.WriteFile(casesPath, []byte(tc.caseLine), 0644))

			implPath := filepath.Join(wsDir, "bridges", filepath.FromSlash(unitID), "handlers_impl.go")
			require.NoError(t, os.WriteFile(implPath, []byte("package main\ntype HandlersImpl struct{}\n"), 0644))

			args := append([]string{"go", "--unit=" + unitID, "--dir=" + wsDir}, tc.extraFlags...)
			var stdout, stderr bytes.Buffer
			err := runCLI(args, &stdout, &stderr)
			require.Error(t, err)
			assert.Equal(t, ExitCodeFail, GetExitCode(err))
			assert.Contains(t, err.Error(), tc.wantErrIn)

			out := stdout.String()
			assert.Contains(t, out, tc.wantStepFail)
			if tc.wantStepOK != "" {
				assert.Contains(t, out, tc.wantStepOK)
			}
			assert.NotContains(t, out, "0 replay mismatches")
			assert.NotContains(t, out, "ready_for_approval")

			u, getErr := state.NewStore(wsDir).GetUnit(unitID)
			require.NoError(t, getErr)
			assert.Equal(t, adapterkit.StateReady, u.State)
		})
	}
}
