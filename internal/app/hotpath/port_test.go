package hotpath_test

import (
	"context"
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

func initGitRepo(t *testing.T, dir string) string {
	t.Helper()
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		require.NoError(t, err, "git %v failed: %s", args, string(out))
		return string(out)
	}
	run("init")
	run("config", "user.email", "test@example.com")
	run("config", "user.name", "Test User")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "README.md"), []byte("hello\n"), 0644))
	run("add", "-A")
	run("commit", "-m", "initial commit")
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = dir
	out, err := cmd.Output()
	require.NoError(t, err)
	return string(out[:len(out)-1])
}

func buildTestCLIBinary(t *testing.T, src string) string {
	t.Helper()
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "main.go")
	require.NoError(t, os.WriteFile(srcPath, []byte(src), 0644))
	binName := "target"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "go build failed: %s", string(out))
	return binPath
}

func writeCaseFile(t *testing.T, dir, unitID, content string) {
	t.Helper()
	p := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0644))
}

func TestDefaultHotpathPort_GetUnit_FailsWhenMissing(t *testing.T) {
	dir := t.TempDir()
	_, err := state.InitializeWorkspace(dir, "test-ws", "go")
	require.NoError(t, err)

	port := hotpath.NewDefaultHotpathPort()
	unit, err := port.GetUnit(dir, "pkg/does_not_exist")
	require.Error(t, err)
	assert.ErrorIs(t, err, state.ErrUnitNotFound)
	assert.Nil(t, unit)
}

func TestDefaultHotpathPort_EnsureCases_FailClosedNoInventedCase(t *testing.T) {
	tests := []struct {
		name      string
		setup     func(t *testing.T, dir, unitID string)
		wantErr   string
		wantCount int
	}{
		{
			name:    "missing cases file fails and writes nothing",
			setup:   func(t *testing.T, dir, unitID string) {},
			wantErr: "no recorded cases found",
		},
		{
			name: "empty cases file fails",
			setup: func(t *testing.T, dir, unitID string) {
				writeCaseFile(t, dir, unitID, "\n  \n")
			},
			wantErr: "file is empty",
		},
		{
			name: "existing non-empty case succeeds",
			setup: func(t *testing.T, dir, unitID string) {
				writeCaseFile(t, dir, unitID, "{\"case_id\":\"c1\",\"input\":{},\"output\":{}}\n")
			},
			wantCount: 1,
		},
		{
			name: "path traversal unit ID rejected",
			setup: func(t *testing.T, dir, unitID string) {
				// handled by passing traversal ID below
			},
			wantErr: "escapes base directory",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			unitID := "pkg/billing"
			if tc.name == "path traversal unit ID rejected" {
				unitID = "../../escape"
			}
			tc.setup(t, dir, unitID)

			port := hotpath.NewDefaultHotpathPort()
			count, err := port.EnsureCases(context.Background(), dir, unitID, "charge")
			if tc.wantErr != "" {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tc.wantErr)
				assert.Equal(t, 0, count)
				if tc.name == "missing cases file fails and writes nothing" {
					casesPath := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
					assert.NoFileExists(t, casesPath)
				}
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.wantCount, count)
		})
	}
}

func TestDefaultHotpathPort_UnimplementedShadowAndMissingTargetFailClosed(t *testing.T) {
	tests := []struct {
		name       string
		call       func(p *hotpath.DefaultHotpathPort, dir, unitID string) error
		wantErrIs  error
		wantSubstr string
	}{
		{
			name: "ReplayAndDiff fails closed when target missing",
			call: func(p *hotpath.DefaultHotpathPort, dir, unitID string) error {
				ok, msg, err := p.ReplayAndDiff(context.Background(), dir, unitID, hotpath.VerifyOptions{})
				assert.False(t, ok)
				assert.NotContains(t, msg, "0 replay mismatches")
				return err
			},
			wantSubstr: "gograft replay --unit pkg/billing",
		},
		{
			name: "FuzzAndBench fails closed when target missing",
			call: func(p *hotpath.DefaultHotpathPort, dir, unitID string) error {
				ok, msg, err := p.FuzzAndBench(context.Background(), dir, unitID, hotpath.VerifyOptions{})
				assert.False(t, ok)
				assert.Empty(t, msg)
				return err
			},
			wantSubstr: "gograft fuzz --unit pkg/billing",
		},
		{
			name: "RunGate fails closed when target missing",
			call: func(p *hotpath.DefaultHotpathPort, dir, unitID string) error {
				ok, msg, err := p.RunGate(context.Background(), dir, unitID, hotpath.VerifyOptions{})
				assert.False(t, ok)
				assert.NotContains(t, msg, "Quality Gate passed")
				return err
			},
			wantSubstr: "gograft gate --unit pkg/billing",
		},
		{
			name: "EnableShadow returns unimplemented naming gograft shadow",
			call: func(p *hotpath.DefaultHotpathPort, dir, unitID string) error {
				return p.EnableShadow(context.Background(), dir, unitID)
			},
			wantErrIs:  hotpath.ErrNotSupported,
			wantSubstr: "gograft shadow --unit pkg/billing",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			port := hotpath.NewDefaultHotpathPort()
			err := tc.call(port, t.TempDir(), "pkg/billing")
			require.Error(t, err)
			if tc.wantErrIs != nil {
				assert.ErrorIs(t, err, tc.wantErrIs)
			}
			assert.Contains(t, err.Error(), tc.wantSubstr)
		})
	}
}

func TestDefaultHotpathPort_ReplayAndDiff_RealUseCase(t *testing.T) {
	wrongHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":999}`))
	}))
	defer wrongHTTP.Close()

	matchHTTP := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":42}`))
	}))
	defer matchHTTP.Close()

	wrongCLI := buildTestCLIBinary(t, `package main
import "fmt"
func main() { fmt.Println("wrong") }
`)
	exitErrCLI := buildTestCLIBinary(t, `package main
import (
	"fmt"
	"os"
)
func main() {
	fmt.Fprintln(os.Stderr, "boom")
	os.Exit(1)
}
`)

	tests := []struct {
		name      string
		caseLine  string
		opts      hotpath.VerifyOptions
		wantPass  bool
		wantErrIn string
		wantMsgIn string
	}{
		{
			name:     "wrong HTTP output fails closed",
			caseLine: `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}` + "\n",
			opts: hotpath.VerifyOptions{
				Target: wrongHTTP.URL,
				Mode:   "http_contract",
			},
			wantPass:  false,
			wantErrIn: "FAIL: 1/1",
		},
		{
			name:     "matching HTTP output passes",
			caseLine: `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}` + "\n",
			opts: hotpath.VerifyOptions{
				Target: matchHTTP.URL,
				Mode:   "http_contract",
			},
			wantPass:  true,
			wantMsgIn: "PASS:",
		},
		{
			name:      "wrong CLI output fails closed",
			caseLine:  `{"case_id":"c1","unit_id":"pkg/tax","input":{"argv":[]},"expected_output":{"exit_code":0,"stdout":"42\n"}}` + "\n",
			opts:      hotpath.VerifyOptions{Target: wrongCLI},
			wantPass:  false,
			wantErrIn: "FAIL: 1/1",
		},
		{
			name:      "non-zero CLI exit fails closed",
			caseLine:  `{"case_id":"c1","unit_id":"pkg/tax","input":{"argv":[]},"expected_output":{"exit_code":0,"stdout":"42\n"}}` + "\n",
			opts:      hotpath.VerifyOptions{Target: exitErrCLI},
			wantPass:  false,
			wantErrIn: "FAIL: 1/1",
		},
		{
			name:      "missing cases file fails closed",
			caseLine:  "",
			opts:      hotpath.VerifyOptions{Target: matchHTTP.URL},
			wantPass:  false,
			wantErrIn: "failed to load cases",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if tc.caseLine != "" {
				writeCaseFile(t, dir, "pkg/tax", tc.caseLine)
			}
			port := hotpath.NewDefaultHotpathPort()
			pass, summary, err := port.ReplayAndDiff(context.Background(), dir, "pkg/tax", tc.opts)
			if tc.wantPass {
				require.NoError(t, err)
				assert.True(t, pass)
				assert.Contains(t, summary, tc.wantMsgIn)
				return
			}
			require.Error(t, err)
			assert.False(t, pass)
			assert.Contains(t, err.Error(), tc.wantErrIn)
		})
	}
}

func TestDefaultHotpathPort_ReplayAndDiff_AllowNetworkForwarded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	netCLI := buildTestCLIBinary(t, fmt.Sprintf(`package main
import (
	"fmt"
	"net/http"
	"os"
)
func main() {
	if os.Getenv("HTTP_PROXY") == "http://127.0.0.1:0" {
		fmt.Fprintln(os.Stderr, "network blocked by proxy sink")
		os.Exit(1)
	}
	resp, err := http.Get(%q)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	resp.Body.Close()
	fmt.Println("ok")
}
`, srv.URL))

	dir := t.TempDir()
	writeCaseFile(t, dir, "pkg/netcli", `{"case_id":"c1","unit_id":"pkg/netcli","input":{"argv":[]},"expected_output":{"exit_code":0,"stdout":"ok\n"}}`+"\n")

	port := hotpath.NewDefaultHotpathPort()

	// Default (AllowNetwork=false) must keep network disabled for CLI target.
	pass, _, err := port.ReplayAndDiff(context.Background(), dir, "pkg/netcli", hotpath.VerifyOptions{
		Target: netCLI,
	})
	require.Error(t, err)
	assert.False(t, pass)

	// Explicit AllowNetwork=true must reach the CLI adapter and allow execution.
	pass, summary, err := port.ReplayAndDiff(context.Background(), dir, "pkg/netcli", hotpath.VerifyOptions{
		Target:       netCLI,
		AllowNetwork: true,
	})
	require.NoError(t, err)
	assert.True(t, pass)
	assert.Contains(t, summary, "PASS:")
}

func TestDefaultHotpathPort_FuzzAndBench_RealUseCase(t *testing.T) {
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

	divergeSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":0}`))
	}))
	defer divergeSrv.Close()

	tests := []struct {
		name      string
		opts      hotpath.VerifyOptions
		wantPass  bool
		wantErrIn string
	}{
		{
			name:      "missing original spec fails closed",
			opts:      hotpath.VerifyOptions{Target: matchSrv.URL},
			wantPass:  false,
			wantErrIn: "no recorded original command or URL",
		},
		{
			name: "divergent target fails closed",
			opts: hotpath.VerifyOptions{
				Target:      divergeSrv.URL,
				OriginalURL: origSrv.URL,
			},
			wantPass:  false,
			wantErrIn: "divergence",
		},
		{
			name: "matching original and target pass fuzz and bench",
			opts: hotpath.VerifyOptions{
				Target:      matchSrv.URL,
				OriginalURL: origSrv.URL,
			},
			wantPass: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			store, err := state.InitializeWorkspace(dir, "test-ws", "go")
			require.NoError(t, err)
			require.NoError(t, store.SaveUnit(&adapterkit.Unit{
				ID:              "pkg/tax",
				Name:            "pkg/tax",
				State:           adapterkit.StateReady,
				EvidenceProfile: adapterkit.ProfileReplay,
			}))
			writeCaseFile(t, dir, "pkg/tax", `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}`+"\n")

			port := hotpath.NewDefaultHotpathPort()
			pass, summary, err := port.FuzzAndBench(context.Background(), dir, "pkg/tax", tc.opts)
			if tc.wantPass {
				require.NoError(t, err)
				assert.True(t, pass)
				assert.Contains(t, summary, "PASS: differential fuzzing")
				assert.Contains(t, summary, "Comparative benchmark completed")
				return
			}
			require.Error(t, err)
			assert.False(t, pass)
			assert.Contains(t, err.Error(), tc.wantErrIn)
		})
	}
}

func TestDefaultHotpathPort_RunGate_RealUseCase(t *testing.T) {
	matchSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":42}`))
	}))
	defer matchSrv.Close()

	wrongSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"tax":99}`))
	}))
	defer wrongSrv.Close()

	t.Run("fails closed on non-git directory", func(t *testing.T) {
		dir := t.TempDir()
		store, err := state.InitializeWorkspace(dir, "test-ws", "go")
		require.NoError(t, err)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			ID:              "pkg/tax",
			Name:            "pkg/tax",
			State:           adapterkit.StateReady,
			EvidenceProfile: adapterkit.ProfileReplay,
		}))
		writeCaseFile(t, dir, "pkg/tax", `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}`+"\n")

		port := hotpath.NewDefaultHotpathPort()
		pass, _, err := port.RunGate(context.Background(), dir, "pkg/tax", hotpath.VerifyOptions{
			Target: matchSrv.URL,
			Mode:   "http_contract",
		})
		require.Error(t, err)
		assert.False(t, pass)
		u, getErr := store.GetUnit("pkg/tax")
		require.NoError(t, getErr)
		assert.Equal(t, adapterkit.StateReady, u.State)
	})

	t.Run("fails closed on dirty working tree", func(t *testing.T) {
		dir := t.TempDir()
		initGitRepo(t, dir)
		store, err := state.InitializeWorkspace(dir, "test-ws", "go")
		require.NoError(t, err)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			ID:              "pkg/tax",
			Name:            "pkg/tax",
			State:           adapterkit.StateReady,
			EvidenceProfile: adapterkit.ProfileReplay,
		}))
		writeCaseFile(t, dir, "pkg/tax", `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}`+"\n")
		require.NoError(t, os.WriteFile(filepath.Join(dir, "dirty.go"), []byte("package main\n"), 0644))

		port := hotpath.NewDefaultHotpathPort()
		pass, _, err := port.RunGate(context.Background(), dir, "pkg/tax", hotpath.VerifyOptions{
			Target: matchSrv.URL,
			Mode:   "http_contract",
		})
		require.Error(t, err)
		assert.False(t, pass)
		assert.Contains(t, err.Error(), "clean")
	})

	t.Run("fails closed on gate replay failure and leaves metadata unchanged", func(t *testing.T) {
		dir := t.TempDir()
		store, err := state.InitializeWorkspace(dir, "test-ws", "go")
		require.NoError(t, err)
		initGitRepo(t, dir)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			ID:              "pkg/tax",
			Name:            "pkg/tax",
			State:           adapterkit.StateReady,
			EvidenceProfile: adapterkit.ProfileReplay,
		}))
		writeCaseFile(t, dir, "pkg/tax", `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}`+"\n")

		port := hotpath.NewDefaultHotpathPort()
		pass, _, err := port.RunGate(context.Background(), dir, "pkg/tax", hotpath.VerifyOptions{
			Target: wrongSrv.URL,
			Mode:   "http_contract",
		})
		require.Error(t, err)
		assert.False(t, pass)
		assert.NotContains(t, err.Error(), "clean")
		assert.Contains(t, err.Error(), "FAIL:")
		u, getErr := store.GetUnit("pkg/tax")
		require.NoError(t, getErr)
		assert.Equal(t, adapterkit.StateReady, u.State)
		assert.NotContains(t, u.Metadata, "target")
	})

	t.Run("passes on clean git repo with profile_version 1.2.0", func(t *testing.T) {
		dir := t.TempDir()
		store, err := state.InitializeWorkspace(dir, "test-ws", "go")
		require.NoError(t, err)
		headSHA := initGitRepo(t, dir)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			ID:              "pkg/tax",
			Name:            "pkg/tax",
			State:           adapterkit.StateReady,
			EvidenceProfile: adapterkit.ProfileReplay,
		}))
		writeCaseFile(t, dir, "pkg/tax", `{"case_id":"c1","unit_id":"pkg/tax","input":{"method":"GET","path":"/tax"},"expected_output":{"status_code":200,"body":"{\"tax\":42}"}}`+"\n")

		port := hotpath.NewDefaultHotpathPort()
		pass, summary, err := port.RunGate(context.Background(), dir, "pkg/tax", hotpath.VerifyOptions{
			Target: matchSrv.URL,
			Mode:   "http_contract",
		})
		require.NoError(t, err)
		assert.True(t, pass)
		assert.Contains(t, summary, fmt.Sprintf("profile_version %s", adapterkit.ProfileVersionV120))
		assert.Contains(t, summary, headSHA[:12])

		evList, err := store.ListEvidenceForUnit("pkg/tax")
		require.NoError(t, err)
		require.NotEmpty(t, evList)
		assert.Equal(t, headSHA, evList[0].CommitSHA)
		assert.Equal(t, adapterkit.ProfileVersionV120, evList[0].ProfileVersion)

		// Unit state must NOT have been transitioned directly by RunGate.
		u, getErr := store.GetUnit("pkg/tax")
		require.NoError(t, getErr)
		assert.Equal(t, adapterkit.StateReady, u.State)
	})
}

func TestDefaultHotpathPort_TransitionUnit_UsesStateMachine(t *testing.T) {
	dir := t.TempDir()
	store, err := state.InitializeWorkspace(dir, "test-ws", "go")
	require.NoError(t, err)

	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		ID:              "pkg/billing",
		Name:            "pkg/billing",
		State:           adapterkit.StatePlanned,
		EvidenceProfile: adapterkit.ProfileReplay,
	}))

	port := hotpath.NewDefaultHotpathPort()

	// Invalid skip Planned -> Shadow must be rejected by state machine.
	_, err = port.TransitionUnit(dir, "pkg/billing", adapterkit.StateShadow, state.TransitionOptions{})
	require.Error(t, err)
	assert.ErrorIs(t, err, state.ErrInvalidTransition)

	// Unit remains Planned.
	u, err := store.GetUnit("pkg/billing")
	require.NoError(t, err)
	assert.Equal(t, adapterkit.StatePlanned, u.State)

	// Valid transition Planned -> Recorded succeeds.
	u, err = port.TransitionUnit(dir, "pkg/billing", adapterkit.StateRecorded, state.TransitionOptions{})
	require.NoError(t, err)
	assert.Equal(t, adapterkit.StateRecorded, u.State)
}
