package hotpath_test

import (
	"context"
	"errors"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/app/hotpath"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type mockHotpathPort struct {
	selectedFunction string
	casesCount       int
	casesErr         error
	scaffoldFiles    []string
	isImplemented    bool
	replayPass       bool
	replayErr        error
	fuzzPass         bool
	fuzzErr          error
	gatePass         bool
	gateErr          error
	shadowErr        error
	shadowEnabled    bool
	unit             *adapterkit.Unit
	getUnitErr       error
	transitionErr    error
	pipelineState    *hotpath.PipelineState
	calls            map[string]int
	lastReplayOpts   hotpath.VerifyOptions
	lastFuzzOpts     hotpath.VerifyOptions
	lastGateOpts     hotpath.VerifyOptions
}

func newMockPort() *mockHotpathPort {
	return &mockHotpathPort{
		selectedFunction: "calculate_tax",
		casesCount:       5,
		scaffoldFiles:    []string{"main.go", "types.go", "handlers.go", "handlers_impl.go"},
		isImplemented:    false,
		replayPass:       true,
		fuzzPass:         true,
		gatePass:         true,
		unit: &adapterkit.Unit{
			ID:              "pkg/billing",
			Name:            "pkg/billing",
			State:           adapterkit.StatePlanned,
			EvidenceProfile: adapterkit.ProfileReplay,
			Metadata:        map[string]any{},
		},
		pipelineState: &hotpath.PipelineState{Steps: make(map[string]string)},
		calls:         make(map[string]int),
	}
}

func (m *mockHotpathPort) DetectOrSelectFunction(_ context.Context, _, _, requestedFn string) (string, error) {
	m.calls["DetectOrSelectFunction"]++
	if requestedFn != "" {
		return requestedFn, nil
	}
	return m.selectedFunction, nil
}

func (m *mockHotpathPort) EnsureCases(_ context.Context, _, _, _ string) (int, error) {
	m.calls["EnsureCases"]++
	if m.casesErr != nil {
		return 0, m.casesErr
	}
	return m.casesCount, nil
}

func (m *mockHotpathPort) ScaffoldBridge(_ context.Context, _, _, _ string) ([]string, error) {
	m.calls["ScaffoldBridge"]++
	return m.scaffoldFiles, nil
}

func (m *mockHotpathPort) CheckImplementation(_ context.Context, _, _ string) (bool, string, error) {
	m.calls["CheckImplementation"]++
	if !m.isImplemented {
		return false, "handlers_impl.go still returns ErrNotPorted", nil
	}
	return true, "Go implementation detected", nil
}

func (m *mockHotpathPort) ReplayAndDiff(_ context.Context, _, _ string, opts hotpath.VerifyOptions) (bool, string, error) {
	m.calls["ReplayAndDiff"]++
	m.lastReplayOpts = opts
	if m.replayErr != nil {
		return false, "", m.replayErr
	}
	if !m.replayPass {
		return false, "1 case mismatched", nil
	}
	return true, "replay verified", nil
}

func (m *mockHotpathPort) FuzzAndBench(_ context.Context, _, _ string, opts hotpath.VerifyOptions) (bool, string, error) {
	m.calls["FuzzAndBench"]++
	m.lastFuzzOpts = opts
	if m.fuzzErr != nil {
		return false, "", m.fuzzErr
	}
	if !m.fuzzPass {
		return false, "fuzz found divergence", nil
	}
	return true, "fuzz and bench clean", nil
}

func (m *mockHotpathPort) RunGate(_ context.Context, _, _ string, opts hotpath.VerifyOptions) (bool, string, error) {
	m.calls["RunGate"]++
	m.lastGateOpts = opts
	if m.gateErr != nil {
		return false, "", m.gateErr
	}
	if !m.gatePass {
		return false, "vet failed", nil
	}
	return true, "gate passed", nil
}

func (m *mockHotpathPort) EnableShadow(_ context.Context, _, _ string) error {
	m.calls["EnableShadow"]++
	if m.shadowErr != nil {
		return m.shadowErr
	}
	m.shadowEnabled = true
	return nil
}

func (m *mockHotpathPort) GetUnit(_, _ string) (*adapterkit.Unit, error) {
	m.calls["GetUnit"]++
	if m.getUnitErr != nil {
		return nil, m.getUnitErr
	}
	return m.unit, nil
}

func (m *mockHotpathPort) TransitionUnit(_, _ string, target adapterkit.UnitState, _ state.TransitionOptions) (*adapterkit.Unit, error) {
	m.calls["TransitionUnit"]++
	if m.transitionErr != nil {
		return nil, m.transitionErr
	}
	m.unit.State = target
	return m.unit, nil
}

func (m *mockHotpathPort) LoadPipelineState(_, _ string) (*hotpath.PipelineState, error) {
	m.calls["LoadPipelineState"]++
	return m.pipelineState, nil
}

func (m *mockHotpathPort) SavePipelineState(_, _ string, ps *hotpath.PipelineState) error {
	m.calls["SavePipelineState"]++
	m.pipelineState = ps
	return nil
}

func TestHotpath_PauseWhenUnimplemented(t *testing.T) {
	port := newMockPort()
	port.isImplemented = false

	uc := hotpath.New(port)
	out, err := uc.Run(context.Background(), hotpath.Input{
		UnitID: "pkg/billing",
	})
	require.NoError(t, err)

	assert.Equal(t, hotpath.PipelineStatusPausedForImplementation, out.Status)
	assert.Equal(t, hotpath.StepImplement, out.CurrentStep)
	assert.Equal(t, "calculate_tax", out.Function)
	assert.Equal(t, string(adapterkit.StateReady), out.UnitState)
	assert.Contains(t, out.HumanActionRequired, "Implement Go port in bridges/pkg/billing/handlers_impl.go")

	// Planned -> Recorded -> Ready via TransitionUnit only.
	assert.Equal(t, 2, port.calls["TransitionUnit"])
	// Ensure later steps were NOT executed
	assert.Equal(t, 0, port.calls["ReplayAndDiff"])
	assert.Equal(t, 0, port.calls["RunGate"])
}

func TestHotpath_FailClosed_F2NegativeCases(t *testing.T) {
	tests := []struct {
		name           string
		setup          func(p *mockHotpathPort)
		wantErrContain string
		wantState      adapterkit.UnitState
		wantStep       string
		wantNoBridge   bool
		wantNoGate     bool
		wantNoShadow   bool
		wantOutNil     bool
	}{
		{
			name: "missing unit fails immediately",
			setup: func(p *mockHotpathPort) {
				p.getUnitErr = state.ErrUnitNotFound
			},
			wantErrContain: "unit not found",
			wantState:      adapterkit.StatePlanned,
			wantNoBridge:   true,
			wantNoGate:     true,
			wantNoShadow:   true,
			wantOutNil:     true,
		},
		{
			name: "missing recorded cases fails before bridge scaffold",
			setup: func(p *mockHotpathPort) {
				p.casesErr = errors.New("no recorded cases found for unit")
			},
			wantErrContain: "no recorded cases found",
			wantState:      adapterkit.StatePlanned,
			wantStep:       hotpath.StepRecord,
			wantNoBridge:   true,
			wantNoGate:     true,
			wantNoShadow:   true,
		},
		{
			name: "unimplemented replay stops pipeline without state change",
			setup: func(p *mockHotpathPort) {
				p.unit.State = adapterkit.StateReady
				p.isImplemented = true
				p.replayErr = hotpath.ErrNotSupported
			},
			wantErrContain: "not supported",
			wantState:      adapterkit.StateReady,
			wantStep:       hotpath.StepReplayDiff,
			wantNoGate:     true,
			wantNoShadow:   true,
		},
		{
			name: "unimplemented fuzz stops pipeline without state change",
			setup: func(p *mockHotpathPort) {
				p.unit.State = adapterkit.StateReady
				p.isImplemented = true
				p.fuzzErr = hotpath.ErrNotSupported
			},
			wantErrContain: "not supported",
			wantState:      adapterkit.StateReady,
			wantStep:       hotpath.StepFuzzBench,
			wantNoGate:     true,
			wantNoShadow:   true,
		},
		{
			name: "unimplemented gate stops pipeline without state change",
			setup: func(p *mockHotpathPort) {
				p.unit.State = adapterkit.StateReady
				p.isImplemented = true
				p.gateErr = hotpath.ErrNotSupported
			},
			wantErrContain: "not supported",
			wantState:      adapterkit.StateReady,
			wantStep:       hotpath.StepGate,
			wantNoShadow:   true,
		},
		{
			name: "gate pass cannot fake Verified when unit lacks evidence",
			setup: func(p *mockHotpathPort) {
				p.unit.State = adapterkit.StateReady
				p.isImplemented = true
			},
			wantErrContain: "gograft gate --unit pkg/billing",
			wantState:      adapterkit.StateReady,
			wantStep:       hotpath.StepGate,
			wantNoShadow:   true,
		},
		{
			name: "unimplemented shadow stops pipeline without entering Shadow",
			setup: func(p *mockHotpathPort) {
				p.unit.State = adapterkit.StateVerified
				p.isImplemented = true
				p.shadowErr = hotpath.ErrNotSupported
			},
			wantErrContain: "not supported",
			wantState:      adapterkit.StateVerified,
			wantStep:       hotpath.StepShadow,
		},
		{
			name: "transition error fails closed",
			setup: func(p *mockHotpathPort) {
				p.transitionErr = state.ErrDependencyNotMet
			},
			wantErrContain: "dependency",
			wantState:      adapterkit.StatePlanned,
			wantStep:       hotpath.StepRecord,
			wantNoBridge:   true,
			wantNoGate:     true,
			wantNoShadow:   true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			port := newMockPort()
			tc.setup(port)

			uc := hotpath.New(port)
			out, err := uc.Run(context.Background(), hotpath.Input{UnitID: "pkg/billing"})
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErrContain)
			assert.Equal(t, tc.wantState, port.unit.State, "unit state must remain unchanged on failure")
			assert.False(t, port.shadowEnabled)

			if tc.wantOutNil {
				assert.Nil(t, out)
			} else {
				require.NotNil(t, out)
				assert.Equal(t, hotpath.PipelineStatusFailed, out.Status)
				assert.Equal(t, tc.wantStep, out.CurrentStep)
			}
			if tc.wantNoBridge {
				assert.Equal(t, 0, port.calls["ScaffoldBridge"])
			}
			if tc.wantNoGate {
				assert.Equal(t, 0, port.calls["RunGate"])
			}
			if tc.wantNoShadow {
				assert.Equal(t, 0, port.calls["EnableShadow"])
			}
		})
	}
}

func TestHotpath_CompletesOnlyFromVerified_ReachesShadowViaTransition(t *testing.T) {
	port := newMockPort()
	port.unit.State = adapterkit.StateVerified
	port.isImplemented = true

	uc := hotpath.New(port)
	out, err := uc.Run(context.Background(), hotpath.Input{
		UnitID:   "pkg/billing",
		Function: "calculate_tax",
	})
	require.NoError(t, err)

	assert.Equal(t, hotpath.PipelineStatusReadyForApproval, out.Status)
	assert.Equal(t, "Shadow", out.UnitState)
	assert.Equal(t, "gograft approve --unit pkg/billing", out.HumanActionRequired)
	assert.True(t, port.shadowEnabled)
	assert.Equal(t, 1, port.calls["TransitionUnit"])
}

func TestHotpath_Resumable_SkipsSetupStepsOnly(t *testing.T) {
	port := newMockPort()
	port.unit.State = adapterkit.StateVerified
	port.isImplemented = true

	uc := hotpath.New(port)
	out1, err := uc.Run(context.Background(), hotpath.Input{UnitID: "pkg/billing"})
	require.NoError(t, err)
	assert.Equal(t, hotpath.PipelineStatusReadyForApproval, out1.Status)

	out2, err := uc.Run(context.Background(), hotpath.Input{UnitID: "pkg/billing"})
	require.NoError(t, err)
	assert.Equal(t, hotpath.PipelineStatusReadyForApproval, out2.Status)

	// Setup steps skipped on resume, while EnsureCases and verification steps re-run.
	assert.Equal(t, 1, port.calls["DetectOrSelectFunction"])
	assert.Equal(t, 1, port.calls["ScaffoldBridge"])
	assert.Equal(t, 2, port.calls["EnsureCases"])
	assert.Equal(t, 2, port.calls["ReplayAndDiff"])
}

func TestHotpath_DiffFailureStopsPipeline(t *testing.T) {
	port := newMockPort()
	port.unit.State = adapterkit.StateReady
	port.isImplemented = true
	port.replayPass = false

	uc := hotpath.New(port)
	out, err := uc.Run(context.Background(), hotpath.Input{UnitID: "pkg/billing"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "replay and diff failed")
	assert.Equal(t, hotpath.PipelineStatusFailed, out.Status)
	assert.Equal(t, hotpath.StepReplayDiff, out.CurrentStep)
	assert.Equal(t, adapterkit.StateReady, port.unit.State)
	assert.Equal(t, 0, port.calls["RunGate"])
}

func TestHotpath_ForwardsVerifyOptionsAndRedactsSecrets(t *testing.T) {
	port := newMockPort()
	port.unit.State = adapterkit.StateVerified
	port.isImplemented = true

	uc := hotpath.New(port)
	_, err := uc.Run(context.Background(), hotpath.Input{
		UnitID:       "pkg/billing",
		Target:       "http://127.0.0.1:8081",
		OriginalCmd:  "python legacy.py",
		OriginalURL:  "http://127.0.0.1:8080",
		OriginalCwd:  "legacy",
		EnvAllowlist: []string{"APP_MODE"},
		AllowNetwork: true,
		Mode:         "http_contract",
	})
	require.NoError(t, err)

	expected := hotpath.VerifyOptions{
		Target:       "http://127.0.0.1:8081",
		OriginalCmd:  "python legacy.py",
		OriginalURL:  "http://127.0.0.1:8080",
		OriginalCwd:  "legacy",
		EnvAllowlist: []string{"APP_MODE"},
		AllowNetwork: true,
		Mode:         "http_contract",
	}
	assert.Equal(t, expected, port.lastReplayOpts)
	assert.Equal(t, expected, port.lastFuzzOpts)
	assert.Equal(t, expected, port.lastGateOpts)

	// Redact secrets in step failures before returning.
	secretPort := newMockPort()
	secretPort.unit.State = adapterkit.StateReady
	secretPort.isImplemented = true
	rawSecret := "ghp_1234567890abcdefghijklmnopqrstuvwxyz"
	secretPort.replayErr = errors.New("upstream leaked " + rawSecret)

	out, err := hotpath.New(secretPort).Run(context.Background(), hotpath.Input{
		UnitID: "pkg/billing",
		Target: "http://127.0.0.1:8081",
	})
	require.Error(t, err)
	require.NotNil(t, out)
	assert.NotContains(t, err.Error(), rawSecret)
	for _, st := range out.Steps {
		assert.NotContains(t, st.Summary, rawSecret)
	}
}
