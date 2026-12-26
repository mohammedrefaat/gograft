package hotpath_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/app/hotpath"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
				p := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
				require.NoError(t, os.WriteFile(p, []byte("\n  \n"), 0644))
			},
			wantErr: "file is empty",
		},
		{
			name: "existing non-empty case succeeds",
			setup: func(t *testing.T, dir, unitID string) {
				p := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
				require.NoError(t, os.MkdirAll(filepath.Dir(p), 0755))
				require.NoError(t, os.WriteFile(p, []byte("{\"case_id\":\"c1\",\"input\":{},\"output\":{}}\n"), 0644))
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

func TestDefaultHotpathPort_UnimplementedStepsFailClosed(t *testing.T) {
	tests := []struct {
		name       string
		call       func(p *hotpath.DefaultHotpathPort, dir, unitID string) error
		wantSubstr string
	}{
		{
			name: "ReplayAndDiff returns unimplemented naming gograft replay",
			call: func(p *hotpath.DefaultHotpathPort, dir, unitID string) error {
				ok, msg, err := p.ReplayAndDiff(context.Background(), dir, unitID)
				assert.False(t, ok)
				assert.NotContains(t, msg, "0 replay mismatches")
				return err
			},
			wantSubstr: "gograft replay --unit pkg/billing",
		},
		{
			name: "FuzzAndBench returns unimplemented naming gograft fuzz",
			call: func(p *hotpath.DefaultHotpathPort, dir, unitID string) error {
				ok, msg, err := p.FuzzAndBench(context.Background(), dir, unitID)
				assert.False(t, ok)
				assert.Empty(t, msg)
				return err
			},
			wantSubstr: "gograft fuzz --unit pkg/billing",
		},
		{
			name: "RunGate returns unimplemented naming gograft gate",
			call: func(p *hotpath.DefaultHotpathPort, dir, unitID string) error {
				ok, msg, err := p.RunGate(context.Background(), dir, unitID)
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
			wantSubstr: "gograft shadow --unit pkg/billing",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			port := hotpath.NewDefaultHotpathPort()
			err := tc.call(port, t.TempDir(), "pkg/billing")
			require.Error(t, err)
			assert.ErrorIs(t, err, hotpath.ErrNotSupported)
			assert.Contains(t, err.Error(), tc.wantSubstr)
		})
	}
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
