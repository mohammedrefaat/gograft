package gate_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/gate"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeSecurityWorkspace(t *testing.T, module, filename, src string) string {
	t.Helper()
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module "+module+"\n\ngo 1.27\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, filename), []byte(src), 0644))
	return dir
}

const mediumFindingSrc = `package medium

import "net/http"

var srv = &http.Server{}
`

func TestNewSecurityExecutor_MediumFindingModes(t *testing.T) {
	dir := writeSecurityWorkspace(t, "example.com/securitymodes", "medium.go", mediumFindingSrc)

	tests := []struct {
		name         string
		enforce      bool
		strict       bool
		wantAdvisory bool
		wantPassed   bool
	}{
		{
			name:         "advisory_mode_medium_is_advisory",
			enforce:      false,
			strict:       false,
			wantAdvisory: true,
			wantPassed:   true,
		},
		{
			name:         "strict_without_enforce_is_advisory",
			enforce:      false,
			strict:       true,
			wantAdvisory: true,
			wantPassed:   true,
		},
		{
			name:         "enforce_standard_medium_is_advisory",
			enforce:      true,
			strict:       false,
			wantAdvisory: true,
			wantPassed:   true,
		},
		{
			name:         "enforce_strict_medium_fails",
			enforce:      true,
			strict:       true,
			wantAdvisory: false,
			wantPassed:   false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			executor := gate.NewSecurityExecutor(tc.enforce, tc.strict)
			out, issues, passed, err := executor(context.Background(), dir, nil)

			assert.Contains(t, out, "GA-SERVER")
			require.NotEmpty(t, issues)
			assert.Contains(t, issues[0], "GA-SERVER")
			assert.Equal(t, tc.wantPassed, passed)
			if tc.wantAdvisory {
				assert.ErrorIs(t, err, gate.ErrAdvisory)
			} else {
				require.NoError(t, err)
			}
		})
	}
}

func TestGateRunner_MediumFindingAdvisoryStatusAndToGateChecks(t *testing.T) {
	dir := writeSecurityWorkspace(t, "example.com/securityrunner", "medium.go", mediumFindingSrc)

	tests := []struct {
		name            string
		enforce         bool
		strict          bool
		wantStatus      gate.CheckStatus
		wantPassed      bool
		wantAdvisoryCnt int
		wantFailedCnt   int
		wantGateStatus  adapterkit.ReportStatus
	}{
		{
			name:            "advisory_mode",
			enforce:         false,
			strict:          false,
			wantStatus:      gate.StatusAdvisory,
			wantPassed:      true,
			wantAdvisoryCnt: 1,
			wantFailedCnt:   0,
			wantGateStatus:  adapterkit.StatusPass,
		},
		{
			name:            "enforce_standard_keeps_advisory",
			enforce:         true,
			strict:          false,
			wantStatus:      gate.StatusAdvisory,
			wantPassed:      true,
			wantAdvisoryCnt: 1,
			wantFailedCnt:   0,
			wantGateStatus:  adapterkit.StatusPass,
		},
		{
			name:            "enforce_strict_fails",
			enforce:         true,
			strict:          true,
			wantStatus:      gate.StatusFail,
			wantPassed:      false,
			wantAdvisoryCnt: 0,
			wantFailedCnt:   1,
			wantGateStatus:  adapterkit.StatusFail,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			runner := gate.New(gate.Config{
				Dir:             dir,
				Checks:          []string{gate.CheckSecurity},
				SecurityEnforce: tc.enforce,
				SecurityStrict:  tc.strict,
			})
			report, err := runner.Run(context.Background())
			require.NoError(t, err)
			require.NotNil(t, report)

			assert.Equal(t, tc.wantPassed, report.Passed)
			assert.Equal(t, tc.wantAdvisoryCnt, report.AdvisoryCount)
			assert.Equal(t, tc.wantFailedCnt, report.FailedCount)
			require.Len(t, report.Checks, 1)
			assert.Equal(t, tc.wantStatus, report.Checks[0].Status)

			gateChecks := report.ToGateChecks()
			require.Len(t, gateChecks, 1)
			assert.Equal(t, gate.CheckSecurity, gateChecks[0].Name)
			assert.Equal(t, tc.wantGateStatus, gateChecks[0].Status)
		})
	}
}

func TestGateReport_ToGateChecks_AllStatuses(t *testing.T) {
	report := &gate.GateReport{
		Checks: []gate.CheckReport{
			{Name: "pass", Status: gate.StatusPass, Output: "ok", DurationMS: 1.5},
			{Name: "fail", Status: gate.StatusFail, Output: "bad", DurationMS: 2.5},
			{Name: "skipped", Status: gate.StatusSkipped, Output: "skip", DurationMS: 0.5},
			{Name: "advisory", Status: gate.StatusAdvisory, Output: "warn", DurationMS: 3.5},
			{Name: "unknown-passed", Status: gate.CheckStatus("custom"), Passed: true},
			{Name: "unknown-failed", Status: gate.CheckStatus("custom"), Passed: false},
		},
	}

	tests := []struct {
		index      int
		name       string
		wantStatus adapterkit.ReportStatus
		wantOutput string
		wantMS     float64
	}{
		{index: 0, name: "pass", wantStatus: adapterkit.StatusPass, wantOutput: "ok", wantMS: 1.5},
		{index: 1, name: "fail", wantStatus: adapterkit.StatusFail, wantOutput: "bad", wantMS: 2.5},
		{index: 2, name: "skipped", wantStatus: adapterkit.StatusSkipped, wantOutput: "skip", wantMS: 0.5},
		{index: 3, name: "advisory", wantStatus: adapterkit.StatusPass, wantOutput: "warn", wantMS: 3.5},
		{index: 4, name: "unknown-passed", wantStatus: adapterkit.StatusPass},
		{index: 5, name: "unknown-failed", wantStatus: adapterkit.StatusFail},
	}

	got := report.ToGateChecks()
	require.Len(t, got, len(tests))
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			gc := got[tc.index]
			assert.Equal(t, tc.name, gc.Name)
			assert.Equal(t, tc.wantStatus, gc.Status)
			assert.Equal(t, tc.wantOutput, gc.Output)
			assert.Equal(t, tc.wantMS, gc.DurationMS)
		})
	}
}
