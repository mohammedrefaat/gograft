package origrunner_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/origrunner"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/mohammedrefaat/gograft/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildHelperCLI(t *testing.T, dir string) string {
	t.Helper()
	src := `package main

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"
)

func main() {
	time.Sleep(15 * time.Millisecond)

	exitCode := 0
	var echoArgs []string
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(a, "--exit=") {
			n, _ := strconv.Atoi(strings.TrimPrefix(a, "--exit="))
			exitCode = n
			continue
		}
		if strings.HasPrefix(a, "--sleep-ms=") {
			ms, _ := strconv.Atoi(strings.TrimPrefix(a, "--sleep-ms="))
			time.Sleep(time.Duration(ms) * time.Millisecond)
			continue
		}
		echoArgs = append(echoArgs, a)
	}

	stdinBytes, _ := io.ReadAll(os.Stdin)
	payload := map[string]any{
		"args":        echoArgs,
		"env_allowed": os.Getenv("GOGRAFT_TEST_ALLOW"),
		"env_blocked": os.Getenv("GOGRAFT_TEST_BLOCK"),
		"stdin":       string(stdinBytes),
	}
	b, _ := json.Marshal(payload)
	_, _ = os.Stdout.Write(b)
	_, _ = fmt.Fprintln(os.Stderr, "helper-stderr-line")
	os.Exit(exitCode)
}
`
	srcPath := filepath.Join(dir, "helper.go")
	require.NoError(t, os.WriteFile(srcPath, []byte(src), 0644))

	binName := "orighelper"
	if runtime.GOOS == "windows" {
		binName += ".exe"
	}
	binPath := filepath.Join(dir, binName)
	cmd := exec.Command("go", "build", "-o", binPath, srcPath)
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "build helper failed: %s", string(out))
	return binPath
}

type fakeSandbox struct {
	lastCfg sandbox.Config
	res     *sandbox.Result
	err     error
}

func (f *fakeSandbox) Run(_ context.Context, cfg sandbox.Config) (*sandbox.Result, error) {
	f.lastCfg = cfg
	return f.res, f.err
}

func TestRunner_CLI_RealHelper(t *testing.T) {
	wsDir := t.TempDir()
	bin := buildHelperCLI(t, wsDir)

	t.Setenv("GOGRAFT_TEST_ALLOW", "visible")
	t.Setenv("GOGRAFT_TEST_BLOCK", "hidden")

	runner := origrunner.New()
	spec := &adapterkit.OriginalSpec{
		Transport:    adapterkit.OriginalTransportCLI,
		Cmd:          []string{bin, "default-arg"},
		EnvAllowlist: []string{"GOGRAFT_TEST_ALLOW"},
		TimeoutMS:    5000,
	}

	res, err := runner.Run(context.Background(), spec, adapterkit.CaseInput{
		Argv: []string{bin, "hello", "world"},
		Body: "ping",
	}, origrunner.RunOptions{WorkspaceRoot: wsDir})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, res.Output)

	assert.Equal(t, 0, res.Output.ExitCode)
	assert.False(t, res.TimedOut)
	assert.Greater(t, res.Duration, time.Duration(0), "Duration must be real and non-zero")
	assert.NotContains(t, res.Output.Stderr, sandbox.BestEffortWarning, "BestEffortWarning must be stripped from stderr")
	assert.Contains(t, res.Output.Stderr, "helper-stderr-line")
	if res.IsolationMode == "best-effort" {
		assert.Equal(t, sandbox.BestEffortWarning, res.IsolationWarn)
	}

	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(res.Output.Stdout), &parsed))
	assert.Equal(t, []any{"hello", "world"}, parsed["args"])
	assert.Equal(t, "visible", parsed["env_allowed"])
	assert.Equal(t, "", parsed["env_blocked"])
	assert.Equal(t, "ping", parsed["stdin"])
	assert.NotNil(t, res.Output.Body)
}

func TestRunner_CLI_NonZeroExitAndTimeout(t *testing.T) {
	wsDir := t.TempDir()
	bin := buildHelperCLI(t, wsDir)
	runner := origrunner.New()

	t.Run("non-zero exit code captured", func(t *testing.T) {
		spec := &adapterkit.OriginalSpec{
			Transport: adapterkit.OriginalTransportCLI,
			Cmd:       []string{bin, "--exit=7"},
		}
		res, err := runner.Run(context.Background(), spec, adapterkit.CaseInput{}, origrunner.RunOptions{
			WorkspaceRoot: wsDir,
		})
		require.NoError(t, err)
		assert.Equal(t, 7, res.Output.ExitCode)
		assert.False(t, res.TimedOut)
		assert.Greater(t, res.Duration, time.Duration(0))
		assert.Contains(t, res.Output.ErrorMessage, "helper-stderr-line")
		assert.NotContains(t, res.Output.ErrorMessage, sandbox.BestEffortWarning)
	})

	t.Run("timeout sets TimedOut", func(t *testing.T) {
		spec := &adapterkit.OriginalSpec{
			Transport: adapterkit.OriginalTransportCLI,
			Cmd:       []string{bin, "--sleep-ms=5000"},
			TimeoutMS: 200,
		}
		res, err := runner.Run(context.Background(), spec, adapterkit.CaseInput{}, origrunner.RunOptions{
			WorkspaceRoot: wsDir,
		})
		require.NoError(t, err)
		assert.True(t, res.TimedOut)
		assert.Equal(t, "execution timed out", res.Output.ErrorMessage)
	})
}

func TestRunner_CLI_StripsBestEffortBanner(t *testing.T) {
	fb := &fakeSandbox{
		res: &sandbox.Result{
			ExitCode:      0,
			Stdout:        "ok",
			Stderr:        sandbox.BestEffortWarning + "\nreal error\n",
			Duration:      12 * time.Millisecond,
			IsolationMode: "best-effort",
		},
	}
	r := origrunner.NewWithSandbox(fb)
	res, err := r.Run(context.Background(), &adapterkit.OriginalSpec{
		Transport:    adapterkit.OriginalTransportCLI,
		Cmd:          []string{"echo", "hi"},
		EnvAllowlist: []string{"FOO"},
	}, adapterkit.CaseInput{}, origrunner.RunOptions{WorkspaceRoot: t.TempDir()})
	require.NoError(t, err)
	assert.Equal(t, "real error\n", res.Output.Stderr)
	assert.Equal(t, sandbox.BestEffortWarning, res.IsolationWarn)
	assert.Equal(t, 12*time.Millisecond, res.Duration)
	assert.Equal(t, []string{"FOO"}, fb.lastCfg.EnvAllowlist)
	assert.True(t, fb.lastCfg.TempWorkingCopy)
	assert.False(t, fb.lastCfg.AllowNetwork)
}

func TestRunner_HTTP_LoopbackServer(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(10 * time.Millisecond)
		body, _ := io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-Test-Header", "yes")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"method": r.Method,
			"path":   r.URL.RequestURI(),
			"header": r.Header.Get("X-Client"),
			"body":   string(body),
		})
	}))
	defer srv.Close()

	runner := origrunner.New()
	spec := &adapterkit.OriginalSpec{
		Transport: adapterkit.OriginalTransportHTTP,
		BaseURL:   srv.URL + "/api",
	}
	res, err := runner.Run(context.Background(), spec, adapterkit.CaseInput{
		Method:  http.MethodPost,
		Path:    "/items?limit=5",
		Headers: map[string]string{"X-Client": "origrunner-test"},
		Body:    map[string]any{"name": "widget"},
	}, origrunner.RunOptions{Timeout: 5 * time.Second})
	require.NoError(t, err)
	require.NotNil(t, res)

	assert.Equal(t, "http-loopback", res.IsolationMode)
	assert.False(t, res.TimedOut)
	assert.Greater(t, res.Duration, time.Duration(0))
	assert.Equal(t, http.StatusCreated, res.Output.StatusCode)
	assert.Equal(t, "yes", res.Output.Headers["X-Test-Header"])

	bodyStr, ok := res.Output.Body.(string)
	require.True(t, ok)
	var parsed map[string]any
	require.NoError(t, json.Unmarshal([]byte(bodyStr), &parsed))
	assert.Equal(t, "POST", parsed["method"])
	assert.Equal(t, "/api/items?limit=5", parsed["path"])
	assert.Equal(t, "origrunner-test", parsed["header"])
	assert.Equal(t, `{"name":"widget"}`, parsed["body"])
}

func TestRunner_HTTP_BlocksNonLoopbackAndRedirect(t *testing.T) {
	runner := origrunner.New()

	t.Run("blocks non-loopback host by default", func(t *testing.T) {
		spec := &adapterkit.OriginalSpec{
			Transport:    adapterkit.OriginalTransportHTTP,
			BaseURL:      "https://example.com",
			AllowNetwork: false,
		}
		_, err := runner.Run(context.Background(), spec, adapterkit.CaseInput{Path: "/"}, origrunner.RunOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "non-loopback")
		assert.Contains(t, err.Error(), "--allow-network")
	})

	t.Run("blocks redirect to non-loopback host", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://example.com/evil", http.StatusFound)
		}))
		defer srv.Close()

		spec := &adapterkit.OriginalSpec{
			Transport:    adapterkit.OriginalTransportHTTP,
			BaseURL:      srv.URL,
			AllowNetwork: false,
		}
		_, err := runner.Run(context.Background(), spec, adapterkit.CaseInput{Path: "/redir"}, origrunner.RunOptions{})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "redirect to non-loopback")
	})
}

func TestResolveOriginalSpec(t *testing.T) {
	fakeSecret := "ghp_" + "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	tests := []struct {
		name        string
		unit        *adapterkit.Unit
		overrides   origrunner.OverrideOptions
		expectError bool
		errContains string
		check       func(t *testing.T, spec *adapterkit.OriginalSpec)
	}{
		{
			name:        "pre-ADR-011 unit without original fails closed",
			unit:        &adapterkit.Unit{ID: "billing", State: adapterkit.StateVerified},
			expectError: true,
			errContains: "gograft record --unit billing",
		},
		{
			name:        "nil unit without override fails closed",
			unit:        nil,
			expectError: true,
			errContains: "--original-cmd / --original-url",
		},
		{
			name: "returns unit.Original when no overrides provided",
			unit: &adapterkit.Unit{
				ID: "calc",
				Original: &adapterkit.OriginalSpec{
					Transport: adapterkit.OriginalTransportCLI,
					Cmd:       []string{"python3", "calc.py"},
				},
			},
			check: func(t *testing.T, spec *adapterkit.OriginalSpec) {
				assert.Equal(t, adapterkit.OriginalTransportCLI, spec.Transport)
				assert.Equal(t, []string{"python3", "calc.py"}, spec.Cmd)
			},
		},
		{
			name: "override cmd takes precedence over unit.Original",
			unit: &adapterkit.Unit{
				ID: "calc",
				Original: &adapterkit.OriginalSpec{
					Transport: adapterkit.OriginalTransportHTTP,
					BaseURL:   "http://127.0.0.1:8080",
				},
			},
			overrides: origrunner.OverrideOptions{
				Cmd:          "mybin --flag val",
				Cwd:          "sub",
				EnvAllowlist: []string{"MODE"},
				AllowNetwork: true,
			},
			check: func(t *testing.T, spec *adapterkit.OriginalSpec) {
				assert.Equal(t, adapterkit.OriginalTransportCLI, spec.Transport)
				assert.Equal(t, []string{"mybin", "--flag", "val"}, spec.Cmd)
				assert.Equal(t, "sub", spec.Cwd)
				assert.Equal(t, []string{"MODE"}, spec.EnvAllowlist)
				assert.True(t, spec.AllowNetwork)
			},
		},
		{
			name: "override URL sanitizes query and fragment",
			unit: &adapterkit.Unit{ID: "api"},
			overrides: origrunner.OverrideOptions{
				URL: "http://127.0.0.1:9000/v1?secret=123#frag",
			},
			check: func(t *testing.T, spec *adapterkit.OriginalSpec) {
				assert.Equal(t, adapterkit.OriginalTransportHTTP, spec.Transport)
				assert.Equal(t, "http://127.0.0.1:9000/v1", spec.BaseURL)
			},
		},
		{
			name: "rejects both cmd and url overrides",
			unit: &adapterkit.Unit{ID: "api"},
			overrides: origrunner.OverrideOptions{
				Cmd: "app",
				URL: "http://127.0.0.1:8080",
			},
			expectError: true,
			errContains: "both",
		},
		{
			name: "rejects secret literal in override cmd",
			unit: &adapterkit.Unit{ID: "api"},
			overrides: origrunner.OverrideOptions{
				Cmd: "app --token=" + fakeSecret,
			},
			expectError: true,
			errContains: "secret literal",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			spec, err := origrunner.ResolveOriginalSpec(tt.unit, tt.overrides)
			if tt.expectError {
				require.Error(t, err)
				assert.Contains(t, err.Error(), tt.errContains)
				if tt.overrides.Cmd != "" {
					assert.NotContains(t, err.Error(), fakeSecret, "error must not echo secret literal")
				}
			} else {
				require.NoError(t, err)
				if tt.check != nil {
					tt.check(t, spec)
				}
			}
		})
	}
}

func TestStore_SetOriginalSpec(t *testing.T) {
	wsDir := t.TempDir()
	store, err := state.InitializeWorkspace(wsDir, "orig-test", "go")
	require.NoError(t, err)

	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		SchemaVersion:   adapterkit.SchemaVersionV1,
		ID:              "calc",
		Name:            "Calculator",
		State:           adapterkit.StatePlanned,
		EvidenceProfile: adapterkit.ProfileFull,
	}))

	spec := &adapterkit.OriginalSpec{
		Transport:    adapterkit.OriginalTransportCLI,
		Cmd:          []string{"python3", "calc.py", "alice@example.com"},
		Cwd:          "legacy",
		EnvAllowlist: []string{"CALC_MODE"},
	}
	require.NoError(t, store.SetOriginalSpec("calc", spec))

	// Mutating caller slice must not affect persisted data.
	spec.Cmd[0] = "mutated"

	u, err := store.GetUnit("calc")
	require.NoError(t, err)
	assert.Equal(t, adapterkit.SchemaVersionV2, u.SchemaVersion)
	assert.Equal(t, adapterkit.StatePlanned, u.State, "SetOriginalSpec must never change u.State")
	require.NotNil(t, u.Original)
	assert.Equal(t, []string{"python3", "calc.py", "alice@example.com"}, u.Original.Cmd)
	assert.NotEmpty(t, u.Original.RecordedAt)

	raw, err := os.ReadFile(filepath.Join(store.UnitsDir(), "calc.json"))
	require.NoError(t, err)
	assert.NoError(t, schemas.ValidateV2("units.schema.json", raw))

	t.Run("rejects secret literal in cmd without mutating unit", func(t *testing.T) {
		fakeKey := "sk-ant-api03-1234567890abcdefghijklmnop"
		err := store.SetOriginalSpec("calc", &adapterkit.OriginalSpec{
			Transport: adapterkit.OriginalTransportCLI,
			Cmd:       []string{"app", fakeKey},
		})
		require.Error(t, err)
		assert.Contains(t, err.Error(), "secret literal")
		assert.NotContains(t, err.Error(), fakeKey)

		uAfter, err := store.GetUnit("calc")
		require.NoError(t, err)
		assert.Equal(t, []string{"python3", "calc.py", "alice@example.com"}, uAfter.Original.Cmd)
	})

	t.Run("missing unit returns ErrUnitNotFound", func(t *testing.T) {
		err := store.SetOriginalSpec("missing", &adapterkit.OriginalSpec{
			Transport: adapterkit.OriginalTransportHTTP,
			BaseURL:   "http://127.0.0.1:8080",
		})
		assert.ErrorIs(t, err, state.ErrUnitNotFound)
	})

	t.Run("concurrent updates stay valid JSON", func(t *testing.T) {
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func(n int) {
				defer wg.Done()
				_ = store.SetOriginalSpec("calc", &adapterkit.OriginalSpec{
					Transport: adapterkit.OriginalTransportCLI,
					Cmd:       []string{"python3", "calc.py"},
					TimeoutMS: 1000 + n,
				})
			}(i)
		}
		wg.Wait()

		rawAfter, err := os.ReadFile(filepath.Join(store.UnitsDir(), "calc.json"))
		require.NoError(t, err)
		assert.NoError(t, schemas.ValidateV2("units.schema.json", rawAfter))
	})
}
