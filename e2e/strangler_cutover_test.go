package e2e_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	clifd "github.com/mohammedrefaat/gograft/adapters/application/cli/frontdoor"
	httpfd "github.com/mohammedrefaat/gograft/adapters/application/http/frontdoor"
	"github.com/mohammedrefaat/gograft/internal/frontdoor"
	"github.com/mohammedrefaat/gograft/internal/mcp"
	"github.com/mohammedrefaat/gograft/internal/shadow"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestE2E_Area2_HTTPFrontDoorStranglerAndKillSwitchFallback(t *testing.T) {
	wsDir := t.TempDir()
	_, err := state.InitializeWorkspace(wsDir, "strangler-http-e2e", "python")
	require.NoError(t, err)

	var legacyHits, portedHits atomic.Int32
	legacySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		legacyHits.Add(1)
		w.Header().Set("X-Served-By", "legacy")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("legacy:" + r.URL.Path))
	}))
	defer legacySrv.Close()

	targetURL, err := url.Parse(legacySrv.URL)
	require.NoError(t, err)

	mgr := frontdoor.NewManager(wsDir)
	fd, err := httpfd.NewFrontDoor(targetURL)
	require.NoError(t, err)

	// Ported Go handler wrapped with kill-switch fallback to legacy server
	portedHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		portedHits.Add(1)
		w.Header().Set("X-Served-By", "go-ported")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("go:" + r.URL.Path))
	})
	fallbackHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(legacySrv.URL + r.URL.Path)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()
		w.Header().Set("X-Served-By", resp.Header.Get("X-Served-By"))
		w.WriteHeader(resp.StatusCode)
		_, _ = io.Copy(w, resp.Body)
	})

	fd.RegisterUnitRoute("unit-ported", "/ported", mgr.WrapHTTPHandler("unit-ported", portedHandler, fallbackHandler))

	proxySrv := httptest.NewServer(fd)
	defer proxySrv.Close()

	// 1. Unported route always proxies to legacy
	resp, err := http.Get(proxySrv.URL + "/unported")
	require.NoError(t, err)
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, "legacy", resp.Header.Get("X-Served-By"))
	assert.Equal(t, "legacy:/unported", string(body))

	// 2. Ported route hits Go handler when kill switch is off
	resp, err = http.Get(proxySrv.URL + "/ported")
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, "go-ported", resp.Header.Get("X-Served-By"))
	assert.Equal(t, "go:/ported", string(body))
	assert.Equal(t, int32(1), portedHits.Load())
	assert.Equal(t, int64(0), mgr.GetFallbackCount("unit-ported"))

	// 3. Activate per-unit kill switch file -> safe fallback to legacy + fallback count recorded
	killFile := filepath.Join(wsDir, ".gograft", "local", "unit-ported.kill")
	require.NoError(t, os.WriteFile(killFile, []byte("killed"), 0644))

	resp, err = http.Get(proxySrv.URL + "/ported")
	require.NoError(t, err)
	body, _ = io.ReadAll(resp.Body)
	resp.Body.Close()
	assert.Equal(t, "legacy", resp.Header.Get("X-Served-By"))
	assert.Equal(t, "legacy:/ported", string(body))
	assert.Equal(t, int32(1), portedHits.Load(), "ported handler must not run while kill switch is active")
	assert.Equal(t, int64(1), mgr.GetFallbackCount("unit-ported"))

	// 4. Nil fallback handler with active kill switch returns 503 Service Unavailable
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/ported", nil)
	mgr.WrapHTTPHandler("unit-ported", portedHandler, nil).ServeHTTP(rec, req)
	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
}

func TestE2E_Area2_CLIFrontDoorStranglerAndKillSwitchFallback(t *testing.T) {
	wsDir := t.TempDir()
	_, err := state.InitializeWorkspace(wsDir, "strangler-cli-e2e", "go")
	require.NoError(t, err)

	legacyBin := buildFixtureBinary(t, "legacy-strangler-cli", `package main
import (
	"fmt"
	"os"
	"strings"
)
func main() {
	fmt.Println("legacy:" + strings.Join(os.Args[1:], ","))
}
`)

	mgr := frontdoor.NewManager(wsDir)
	var stdout, stderr bytes.Buffer
	fd := clifd.New(
		legacyBin,
		clifd.WithWorkingDir(wsDir),
		clifd.WithIO(strings.NewReader(""), &stdout, &stderr),
		clifd.WithRouteOverride(mgr.CLIRouteOverrideHook()),
		clifd.WithFallbackHook(mgr.CLIFallbackHook()),
		clifd.WithPortedUnitCommand("greet", "unit-greet", func(ctx context.Context, args []string, stdin io.Reader, out, errOut io.Writer) (int, error) {
			_, _ = out.Write([]byte("go-ported:" + strings.Join(args, ",") + "\n"))
			return 0, nil
		}),
	)

	// 1. Ported subcommand runs native Go handler
	code, err := fd.Execute(context.Background(), []string{"greet", "world"})
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, "go-ported:world\n", stdout.String())

	// 2. Unported subcommand falls back to legacy binary
	stdout.Reset()
	code, err = fd.Execute(context.Background(), []string{"legacy-cmd", "arg1"})
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, "legacy:legacy-cmd,arg1\n", stdout.String())

	// 3. Per-unit env kill switch forces ported subcommand back to legacy and records fallback
	t.Setenv("GOGRAFT_UNIT_UNIT_GREET", "original")
	stdout.Reset()
	code, err = fd.Execute(context.Background(), []string{"greet", "world"})
	require.NoError(t, err)
	assert.Equal(t, 0, code)
	assert.Equal(t, "legacy:greet,world\n", stdout.String())
	assert.GreaterOrEqual(t, mgr.GetFallbackCount("unit-greet"), int64(1))
}

func TestE2E_Area2_ShadowModeSideEffectGuard(t *testing.T) {
	wsDir := t.TempDir()
	mismatchFile := filepath.Join(wsDir, "shadow_mismatches.jsonl")

	var shadowGETs, shadowPOSTs atomic.Int32
	origHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"source":"original"}`))
	})
	newHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			shadowGETs.Add(1)
		} else if r.Method == http.MethodPost {
			shadowPOSTs.Add(1)
		}
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"source":"ported-diff"}`))
	})

	var warnBuf bytes.Buffer
	eng := shadow.New(
		shadow.WithUnitID("unit-shadow"),
		shadow.WithMode(shadow.ModeShadow),
		shadow.WithSampleRate(1.0),
		shadow.WithAllowSideEffects(false), // default safe mode: idempotent only
		shadow.WithReportsPath(mismatchFile),
		shadow.WithWarningWriter(&warnBuf),
	)
	// GET (idempotent) must be shadowed
	recGet := httptest.NewRecorder()
	eng.ExecuteHTTP(recGet, httptest.NewRequest(http.MethodGet, "/items", nil), origHandler, newHandler)
	assert.Equal(t, http.StatusOK, recGet.Code)
	assert.Equal(t, `{"source":"original"}`, recGet.Body.String(), "user response must always come from original in shadow mode")

	// POST (non-idempotent) must NOT be shadowed when AllowSideEffects=false
	recPost := httptest.NewRecorder()
	eng.ExecuteHTTP(recPost, httptest.NewRequest(http.MethodPost, "/items", strings.NewReader(`{"x":1}`)), origHandler, newHandler)
	assert.Equal(t, http.StatusOK, recPost.Code)

	eng.Close()

	assert.Equal(t, int32(1), shadowGETs.Load(), "idempotent GET should be shadowed")
	assert.Equal(t, int32(0), shadowPOSTs.Load(), "non-idempotent POST must be blocked from shadowing by default")

	// Mismatch report should be written for the GET diff
	data, err := os.ReadFile(mismatchFile)
	require.NoError(t, err)
	assert.Contains(t, string(data), "unit-shadow")
}

func TestE2E_Area2_StateMachineCutoverGatesAndHumanOnlyEnforcement(t *testing.T) {
	t.Run("strict 10-state lifecycle guards and no unintended auto-cutover", func(t *testing.T) {
		wsDir, headSHA := newGitWorkspace(t)
		store, err := state.InitializeWorkspace(wsDir, "lifecycle-e2e", "go")
		require.NoError(t, err)

		// Create dependency unit (Planned) and main unit (Planned)
		depUnit := &adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV2,
			ID:              "dep-core",
			Name:            "dep-core",
			State:           adapterkit.StatePlanned,
			EvidenceProfile: adapterkit.ProfileReplay,
		}
		mainUnit := &adapterkit.Unit{
			SchemaVersion:   adapterkit.SchemaVersionV2,
			ID:              "svc-api",
			Name:            "svc-api",
			State:           adapterkit.StatePlanned,
			Dependencies:    []string{"dep-core"},
			EvidenceProfile: adapterkit.ProfileFull,
		}
		require.NoError(t, store.SaveUnit(depUnit))
		require.NoError(t, store.SaveUnit(mainUnit))

		// Illegal jump Planned -> Cutover must fail
		_, err = store.Transition("svc-api", adapterkit.StateCutover, state.TransitionOptions{Actor: "agent"})
		require.ErrorIs(t, err, state.ErrInvalidTransition)

		// Illegal jump Planned -> Approved must fail
		_, err = store.Transition("svc-api", adapterkit.StateApproved, state.TransitionOptions{Actor: "human"})
		require.ErrorIs(t, err, state.ErrInvalidTransition)

		// Move svc-api Planned -> Recorded
		_, err = store.Transition("svc-api", adapterkit.StateRecorded, state.TransitionOptions{})
		require.NoError(t, err)

		// Recorded -> Ready must fail while dep-core is still Planned
		_, err = store.Transition("svc-api", adapterkit.StateReady, state.TransitionOptions{})
		require.ErrorIs(t, err, state.ErrDependencyNotMet)

		// Advance dep-core to Verified
		_, err = store.Transition("dep-core", adapterkit.StateRecorded, state.TransitionOptions{})
		require.NoError(t, err)
		_, err = store.Transition("dep-core", adapterkit.StateReady, state.TransitionOptions{})
		require.NoError(t, err)
		_, err = store.Transition("dep-core", adapterkit.StateInProgress, state.TransitionOptions{Actor: "agent-1", LeaseTTL: time.Minute})
		require.NoError(t, err)
		_, err = store.Transition("dep-core", adapterkit.StateVerified, state.TransitionOptions{
			Actor:    "agent-1",
			Evidence: makeValidEvidence("dep-core", headSHA, adapterkit.ProfileReplay),
		})
		require.NoError(t, err)

		// Now svc-api can move Recorded -> Ready -> In progress
		_, err = store.Transition("svc-api", adapterkit.StateReady, state.TransitionOptions{})
		require.NoError(t, err)
		_, err = store.Transition("svc-api", adapterkit.StateInProgress, state.TransitionOptions{Actor: "agent-1", LeaseTTL: time.Minute})
		require.NoError(t, err)

		// Conflicting lease acquisition by another actor must fail
		_, err = store.AcquireLease("svc-api", "agent-2", time.Minute)
		require.Error(t, err, "second actor must not steal active lease")

		// In progress -> Approved (skipping Verified) must fail
		_, err = store.Transition("svc-api", adapterkit.StateApproved, state.TransitionOptions{Actor: "human", SkipShadow: true})
		require.ErrorIs(t, err, state.ErrInvalidTransition)

		// In progress -> Verified with replay-only evidence must fail for full-profile unit
		_, err = store.Transition("svc-api", adapterkit.StateVerified, state.TransitionOptions{
			Actor:    "agent-1",
			Evidence: makeValidEvidence("svc-api", headSHA, adapterkit.ProfileReplay),
		})
		require.ErrorIs(t, err, state.ErrEvidenceProfileUnsatisfied)

		// In progress -> Verified with full evidence succeeds
		fullEv := makeValidEvidence("svc-api", headSHA, adapterkit.ProfileFull)
		_, err = store.Transition("svc-api", adapterkit.StateVerified, state.TransitionOptions{
			Actor:    "agent-1",
			Evidence: fullEv,
		})
		require.NoError(t, err)

		// Verified -> Approved without SkipShadow must fail
		_, err = store.Transition("svc-api", adapterkit.StateApproved, state.TransitionOptions{
			Actor:      "human-reviewer",
			SkipShadow: false,
			Evidence:   fullEv,
		})
		require.ErrorIs(t, err, state.ErrInvalidTransition)

		// Verified -> Shadow -> Approved -> Cutover
		_, err = store.Transition("svc-api", adapterkit.StateShadow, state.TransitionOptions{})
		require.NoError(t, err)
		_, err = store.Transition("svc-api", adapterkit.StateApproved, state.TransitionOptions{
			Actor:    "human-reviewer",
			Evidence: fullEv,
		})
		require.NoError(t, err)
		_, err = store.Transition("svc-api", adapterkit.StateCutover, state.TransitionOptions{Actor: "human-operator"})
		require.NoError(t, err)

		// Cutover -> Completed must fail if FallbackCount > 0
		u, err := store.GetUnit("svc-api")
		require.NoError(t, err)
		u.FallbackCount = 3
		require.NoError(t, store.SaveUnit(u))

		_, err = store.Transition("svc-api", adapterkit.StateCompleted, state.TransitionOptions{})
		require.ErrorIs(t, err, state.ErrFallbackCountNonZero)

		// Reset FallbackCount to 0 -> Completed succeeds
		u.FallbackCount = 0
		require.NoError(t, store.SaveUnit(u))
		finalUnit, err := store.Transition("svc-api", adapterkit.StateCompleted, state.TransitionOptions{})
		require.NoError(t, err)
		assert.Equal(t, adapterkit.StateCompleted, finalUnit.State)
	})

	t.Run("human-only cutover controls are strictly excluded from MCP server (Rule 4)", func(t *testing.T) {
		srv := mcp.NewServer()
		registered := make(map[string]bool)
		for _, name := range srv.RegisteredToolNames() {
			registered[name] = true
		}

		forbidden := []string{"approve", "promote", "lift", "routing", "toggle_shadow", "kill_switch"}
		for _, tool := range forbidden {
			assert.False(t, registered[tool], "human-only control %q must NEVER be exposed as an MCP tool", tool)

			// Also verify direct JSON-RPC tools/call attempt is rejected
			req := mcp.JSONRPCRequest{
				JSONRPC: "2.0",
				ID:      1,
				Method:  "tools/call",
				Params:  json.RawMessage(`{"name":"` + tool + `","arguments":{}}`),
			}
			reqBytes, err := json.Marshal(req)
			require.NoError(t, err)

			var out bytes.Buffer
			err = srv.Serve(context.Background(), bytes.NewReader(append(reqBytes, '\n')), &out)
			require.NoError(t, err)

			var resp struct {
				JSONRPC string              `json:"jsonrpc"`
				ID      any                 `json:"id"`
				Result  *mcp.ToolCallResult `json:"result,omitempty"`
				Error   *mcp.JSONRPCError   `json:"error,omitempty"`
			}
			require.NoError(t, json.Unmarshal(out.Bytes(), &resp))
			if resp.Error == nil {
				require.NotNil(t, resp.Result, "JSON-RPC call to forbidden tool %q must return error or isError result", tool)
				assert.True(t, resp.Result.IsError, "forbidden tool %q must set isError=true", tool)
				require.NotEmpty(t, resp.Result.Content)
				assert.Contains(t, resp.Result.Content[0].Text, "FORBIDDEN")
			}
		}
	})
}
