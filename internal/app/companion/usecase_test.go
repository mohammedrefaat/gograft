package companion_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/app/bench"
	"github.com/mohammedrefaat/gograft/internal/app/companion"
	"github.com/mohammedrefaat/gograft/internal/replay"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCompanion_ToggleEnableDisable(t *testing.T) {
	tempDir := t.TempDir()
	uc := companion.New()

	// 1. Enable unit
	out1, err := uc.Toggle(context.Background(), companion.ToggleInput{
		UnitID: "pkg/auth",
		Dir:    tempDir,
		Enable: true,
	})
	require.NoError(t, err)
	assert.Equal(t, "go", out1.Routing)
	assert.Contains(t, out1.Message, "enabled")

	// 2. Disable unit
	out2, err := uc.Toggle(context.Background(), companion.ToggleInput{
		UnitID: "pkg/auth",
		Dir:    tempDir,
		Enable: false,
	})
	require.NoError(t, err)
	assert.Equal(t, "original", out2.Routing)
	assert.Contains(t, out2.Message, "disabled")

	// 3. Enable specific function
	out3, err := uc.Toggle(context.Background(), companion.ToggleInput{
		UnitID:   "pkg/auth",
		Function: "verify_token",
		Dir:      tempDir,
		Enable:   true,
	})
	require.NoError(t, err)
	assert.Equal(t, "go", out3.Routing)
	assert.Contains(t, out3.Message, "verify_token")
}

func TestCompanion_Refresh(t *testing.T) {
	tests := []struct {
		name         string
		unitID       string
		seedCases    bool
		wantContains []string
	}{
		{
			name:         "empty unit ID fails",
			unitID:       "",
			wantContains: []string{"unit ID is required"},
		},
		{
			name:         "fails closed with not supported and names real commands",
			unitID:       "pkg/crypto",
			seedCases:    true,
			wantContains: []string{"not supported", "gograft record", "gograft replay", "gograft diff", "gograft gate"},
		},
		{
			name:         "fails closed without cases too",
			unitID:       "broken-unit",
			seedCases:    false,
			wantContains: []string{"not supported", "gograft record", "gograft replay", "gograft diff", "gograft gate"},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := t.TempDir()
			if tc.seedCases {
				casesDir := filepath.Join(tempDir, ".gograft", "cases")
				require.NoError(t, os.MkdirAll(casesDir, 0755))
				casesFile := filepath.Join(casesDir, "pkg-crypto.jsonl")
				require.NoError(t, os.WriteFile(casesFile, []byte("{\"id\":\"c1\"}\n{\"id\":\"c2\"}\n"), 0644))
			}

			uc := companion.New()
			out, err := uc.Refresh(context.Background(), companion.RefreshInput{
				UnitID: tc.unitID,
				Dir:    tempDir,
			})
			require.Error(t, err)
			assert.Nil(t, out)
			for _, sub := range tc.wantContains {
				assert.Contains(t, err.Error(), sub)
			}
			assert.NotContains(t, err.Error(), "clean")
		})
	}
}

func TestCompanion_Clean(t *testing.T) {
	tempDir := t.TempDir()
	bridgeDir := filepath.Join(tempDir, "bridges", "pkg", "billing")
	require.NoError(t, os.MkdirAll(bridgeDir, 0755))

	mainPath := filepath.Join(bridgeDir, "main.go")
	implPath := filepath.Join(bridgeDir, "handlers_impl.go")
	require.NoError(t, os.WriteFile(mainPath, []byte("package main"), 0644))
	require.NoError(t, os.WriteFile(implPath, []byte("package main\n// custom logic"), 0644))

	uc := companion.New()

	// Default clean preserves handlers_impl.go
	out1, err := uc.Clean(context.Background(), companion.CleanInput{
		UnitID: "pkg/billing",
		Dir:    tempDir,
		Force:  false,
	})
	require.NoError(t, err)
	assert.Len(t, out1.FilesRemoved, 1)
	assert.Len(t, out1.PreservedFiles, 1)
	assert.FileExists(t, implPath)
	assert.NoFileExists(t, mainPath)
}

func TestCompanion_Report(t *testing.T) {
	tests := []struct {
		name           string
		unitID         string
		setup          func(t *testing.T, dir string)
		wantState      string
		wantProfile    string
		wantCases      int
		wantReplayRate float64
		wantDiffStatus string
		wantGateStatus string
		wantBenchNil   bool
		wantGoP50MS    float64
		wantAllocs     int
		wantErr        bool
	}{
		{
			name:           "fresh workspace invents no metrics or passing statuses",
			unitID:         "broken-unit",
			wantState:      "unknown",
			wantProfile:    "unknown",
			wantCases:      0,
			wantReplayRate: 0,
			wantDiffStatus: "not run",
			wantGateStatus: "not run",
			wantBenchNil:   true,
		},
		{
			name:   "reads real replay, evidence, and benchmark reports",
			unitID: "pkg/pricing",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				store := state.NewStore(dir)
				require.NoError(t, store.SaveUnit(&adapterkit.Unit{
					ID:              "pkg/pricing",
					Name:            "pricing",
					State:           adapterkit.StateVerified,
					EvidenceProfile: adapterkit.ProfileFull,
				}))

				casesDir := filepath.Join(dir, ".gograft", "cases")
				require.NoError(t, os.MkdirAll(casesDir, 0755))
				require.NoError(t, os.WriteFile(filepath.Join(casesDir, "pkg-pricing.jsonl"), []byte("{\"case_id\":\"c1\"}\n{\"case_id\":\"c2\"}\n{\"case_id\":\"c3\"}\n{\"case_id\":\"c4\"}\n"), 0644))

				reportsDir := filepath.Join(dir, ".gograft", "reports")
				require.NoError(t, os.MkdirAll(filepath.Join(reportsDir, "rep-pkg"), 0755))
				repBytes, err := json.Marshal(replay.ReplayReport{
					SchemaVersion: "v2",
					UnitID:        "pkg/pricing",
					TotalCases:    4,
					PassedCases:   3,
					FailedCases:   1,
				})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(reportsDir, "rep-pkg-pricing-replay.json"), repBytes, 0644))

				benchBytes, err := json.Marshal(bench.Output{
					SchemaVersion: "v2",
					UnitID:        "pkg/pricing",
					Go: bench.GoBenchmarkMetrics{
						P50NS:       250000,
						AllocsPerOp: 7,
					},
				})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(reportsDir, "bench_pkg_pricing.json"), benchBytes, 0644))

				require.NoError(t, store.SaveEvidence(&adapterkit.Evidence{
					SchemaVersion:   "v2",
					EvidenceID:      "ev-pricing-1",
					UnitID:          "pkg/pricing",
					CommitSHA:       "deadbeef00000000000000000000000000000001",
					Profile:         adapterkit.ProfileFull,
					VerifiedAt:      "2026-12-26T10:00:00Z",
					MismatchesCount: 1,
					Checks: []adapterkit.GateCheck{
						{Name: "replay", Status: adapterkit.StatusFail},
					},
				}))
			},
			wantState:      "Verified",
			wantProfile:    "full",
			wantCases:      4,
			wantReplayRate: 75.0,
			wantDiffStatus: "fail",
			wantGateStatus: "fail",
			wantBenchNil:   false,
			wantGoP50MS:    0.25,
			wantAllocs:     7,
		},
		{
			name:   "all-pass evidence and replay reports pass",
			unitID: "pkg/ok",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				store := state.NewStore(dir)
				reportsDir := filepath.Join(dir, ".gograft", "reports")
				require.NoError(t, os.MkdirAll(reportsDir, 0755))
				repBytes, err := json.Marshal(replay.ReplayReport{
					SchemaVersion: "v2",
					UnitID:        "pkg/ok",
					TotalCases:    2,
					PassedCases:   2,
					FailedCases:   0,
				})
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(reportsDir, "rep-pkg-ok-replay.json"), repBytes, 0644))
				require.NoError(t, store.SaveEvidence(&adapterkit.Evidence{
					SchemaVersion: "v2",
					EvidenceID:    "ev-ok-1",
					UnitID:        "pkg/ok",
					CommitSHA:     "cafebabe00000000000000000000000000000002",
					Profile:       adapterkit.ProfileReplay,
					VerifiedAt:    "2026-12-26T11:00:00Z",
					Checks: []adapterkit.GateCheck{
						{Name: "replay", Status: adapterkit.StatusPass},
					},
				}))
			},
			wantState:      "unknown",
			wantProfile:    "unknown",
			wantCases:      0,
			wantReplayRate: 100.0,
			wantDiffStatus: "pass",
			wantGateStatus: "pass",
			wantBenchNil:   true,
		},
		{
			name:   "malformed replay report fails closed",
			unitID: "pkg/bad",
			setup: func(t *testing.T, dir string) {
				t.Helper()
				reportsDir := filepath.Join(dir, ".gograft", "reports")
				require.NoError(t, os.MkdirAll(reportsDir, 0755))
				require.NoError(t, os.WriteFile(filepath.Join(reportsDir, "rep-pkg-bad-replay.json"), []byte("{not json"), 0644))
			},
			wantErr: true,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := t.TempDir()
			if tc.setup != nil {
				tc.setup(t, tempDir)
			}

			uc := companion.New()
			out, err := uc.Report(context.Background(), companion.ReportInput{
				UnitID: tc.unitID,
				Dir:    tempDir,
			})
			if tc.wantErr {
				require.Error(t, err)
				assert.Nil(t, out)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.unitID, out.UnitID)
			assert.Equal(t, tc.wantState, out.State)
			assert.Equal(t, tc.wantProfile, out.EvidenceProfile)
			assert.Equal(t, tc.wantCases, out.CasesCount)
			assert.InDelta(t, tc.wantReplayRate, out.ReplayPassRate, 0.001)
			assert.Equal(t, tc.wantDiffStatus, out.DiffStatus)
			assert.Equal(t, tc.wantGateStatus, out.GateStatus)
			assert.Contains(t, out.Markdown, "# Migration Report: "+tc.unitID)
			assert.Contains(t, out.Markdown, "Benchmark Comparison")

			if tc.wantBenchNil {
				assert.Nil(t, out.Benchmark)
				assert.Contains(t, out.Markdown, "Not run")
			} else {
				require.NotNil(t, out.Benchmark)
				assert.InDelta(t, tc.wantGoP50MS, out.Benchmark.GoP50MS, 0.0001)
				assert.Equal(t, tc.wantAllocs, out.Benchmark.AllocsPerOp)
				assert.Zero(t, out.Benchmark.OriginalP50MS)
				assert.Zero(t, out.Benchmark.SpeedupRatio)
			}

			// Negative check for A-01: fresh workspace must never contain fabricated numbers/statuses.
			if tc.name == "fresh workspace invents no metrics or passing statuses" {
				rawJSON, mErr := json.Marshal(out)
				require.NoError(t, mErr)
				for _, forbidden := range []string{"3.4", "4.2", "1.2", "100.0", "clean", "passed"} {
					assert.NotContains(t, string(rawJSON), forbidden)
					assert.NotContains(t, out.Markdown, forbidden)
				}
			}
		})
	}
}

func TestCompanion_Map(t *testing.T) {
	tempDir := t.TempDir()
	bridgeDir := filepath.Join(tempDir, "bridges", "pkg", "pricing")
	require.NoError(t, os.MkdirAll(bridgeDir, 0755))

	manifestContent := `
version: "v1alpha1"
unit: "pkg/pricing"
service: "pricing-bridge"
functions:
  - name: "calculate_discount"
    idempotent: true
    returns:
      type: "object"
`
	require.NoError(t, os.WriteFile(filepath.Join(bridgeDir, "bridge.yaml"), []byte(manifestContent), 0644))

	uc := companion.New()
	out, err := uc.Map(context.Background(), companion.MapInput{
		UnitID: "pkg/pricing",
		Dir:    tempDir,
	})
	require.NoError(t, err)
	assert.Equal(t, 1, out.TotalFunctions)
	assert.Equal(t, "calculate_discount", out.Functions[0].Name)
	assert.Equal(t, "scaffolded", out.Functions[0].Status)
}
