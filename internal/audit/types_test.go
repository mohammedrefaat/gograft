package audit_test

import (
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestParseSeverity(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    audit.Severity
		wantErr bool
	}{
		{name: "high lowercase", raw: "high", want: audit.SeverityHigh},
		{name: "high uppercase", raw: "HIGH", want: audit.SeverityHigh},
		{name: "medium mixed case with whitespace", raw: "  MeDiUm  ", want: audit.SeverityMedium},
		{name: "low", raw: "low", want: audit.SeverityLow},
		{name: "info", raw: "INFO", want: audit.SeverityInfo},
		{name: "empty", raw: "", wantErr: true},
		{name: "whitespace only", raw: "   ", wantErr: true},
		{name: "invalid word", raw: "critical", wantErr: true},
		{name: "warning is not a severity", raw: "warning", wantErr: true},
		{name: "trailing junk", raw: "high!", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := audit.ParseSeverity(tc.raw)
			if tc.wantErr {
				require.Error(t, err)
				assert.Contains(t, err.Error(), "invalid severity")
				assert.Empty(t, got)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tc.want, got)
		})
	}
}

func TestSeverity_Rank(t *testing.T) {
	tests := []struct {
		name string
		sev  audit.Severity
		want int
	}{
		{name: "high", sev: audit.SeverityHigh, want: 4},
		{name: "medium", sev: audit.SeverityMedium, want: 3},
		{name: "low", sev: audit.SeverityLow, want: 2},
		{name: "info", sev: audit.SeverityInfo, want: 1},
		{name: "unknown", sev: audit.Severity("bogus"), want: 0},
		{name: "empty", sev: "", want: 0},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, tc.sev.Rank())
		})
	}
}

func TestFilterByMinSeverity(t *testing.T) {
	findings := []audit.Finding{
		{RuleID: "GA-INFO", Severity: audit.SeverityInfo, File: "d.go", Line: 4},
		{RuleID: "GA-HIGH", Severity: audit.SeverityHigh, File: "a.go", Line: 1},
		{RuleID: "GA-LOW", Severity: audit.SeverityLow, File: "c.go", Line: 3},
		{RuleID: "GA-MED", Severity: audit.SeverityMedium, File: "b.go", Line: 2},
	}
	suppressed := []audit.SuppressedFinding{
		{
			Finding: audit.Finding{RuleID: "GA-HIGH", Severity: audit.SeverityHigh, File: "z.go", Line: 9},
			Reason:  "reviewed",
		},
	}
	report := audit.Report{
		SchemaVersion: audit.SchemaVersion,
		Findings:      findings,
		Suppressed:    suppressed,
		Summary:       audit.BuildSummary(findings, suppressed),
	}

	tests := []struct {
		name       string
		minSev     audit.Severity
		wantIDs    []string
		wantCounts map[string]int
	}{
		{
			name:       "info includes all sorted",
			minSev:     audit.SeverityInfo,
			wantIDs:    []string{"GA-HIGH", "GA-MED", "GA-LOW", "GA-INFO"},
			wantCounts: map[string]int{"GA-HIGH": 1, "GA-MED": 1, "GA-LOW": 1, "GA-INFO": 1},
		},
		{
			name:       "low excludes info",
			minSev:     audit.SeverityLow,
			wantIDs:    []string{"GA-HIGH", "GA-MED", "GA-LOW"},
			wantCounts: map[string]int{"GA-HIGH": 1, "GA-MED": 1, "GA-LOW": 1},
		},
		{
			name:       "medium excludes low and info",
			minSev:     audit.SeverityMedium,
			wantIDs:    []string{"GA-HIGH", "GA-MED"},
			wantCounts: map[string]int{"GA-HIGH": 1, "GA-MED": 1},
		},
		{
			name:       "high only",
			minSev:     audit.SeverityHigh,
			wantIDs:    []string{"GA-HIGH"},
			wantCounts: map[string]int{"GA-HIGH": 1},
		},
		{
			name:       "unknown min severity rank zero includes all",
			minSev:     audit.Severity("unknown"),
			wantIDs:    []string{"GA-HIGH", "GA-MED", "GA-LOW", "GA-INFO"},
			wantCounts: map[string]int{"GA-HIGH": 1, "GA-MED": 1, "GA-LOW": 1, "GA-INFO": 1},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			filtered := audit.FilterByMinSeverity(report, tc.minSev)
			gotIDs := make([]string, 0, len(filtered.Findings))
			for _, f := range filtered.Findings {
				gotIDs = append(gotIDs, f.RuleID)
			}
			assert.Equal(t, tc.wantIDs, gotIDs)
			assert.Equal(t, len(tc.wantIDs), filtered.Summary.Total)
			assert.Equal(t, tc.wantCounts, filtered.Summary.ByRule)
			assert.Equal(t, 1, filtered.Summary.Suppressed)
			assert.Equal(t, suppressed, filtered.Suppressed)
		})
	}

	// Original report must not be mutated by filtering.
	assert.Len(t, report.Findings, 4)
	assert.Equal(t, 4, report.Summary.Total)
}

func TestReport_HasBlockingFindings(t *testing.T) {
	tests := []struct {
		name       string
		report     audit.Report
		wantStrict bool
		wantNormal bool
	}{
		{
			name:   "empty report",
			report: audit.Report{},
		},
		{
			name: "high blocks both modes",
			report: audit.Report{Findings: []audit.Finding{
				{RuleID: "GA-SQLI", Severity: audit.SeverityHigh},
			}},
			wantStrict: true,
			wantNormal: true,
		},
		{
			name: "medium blocks only strict mode",
			report: audit.Report{Findings: []audit.Finding{
				{RuleID: "GA-SERVER", Severity: audit.SeverityMedium},
			}},
			wantStrict: true,
			wantNormal: false,
		},
		{
			name: "low and info never block",
			report: audit.Report{Findings: []audit.Finding{
				{RuleID: "GA-LOW", Severity: audit.SeverityLow},
				{RuleID: "GA-INFO", Severity: audit.SeverityInfo},
			}},
			wantStrict: false,
			wantNormal: false,
		},
		{
			name: "mixed medium and low blocks strict only",
			report: audit.Report{Findings: []audit.Finding{
				{RuleID: "GA-SERVER", Severity: audit.SeverityMedium},
				{RuleID: "GA-LOW", Severity: audit.SeverityLow},
			}},
			wantStrict: true,
			wantNormal: false,
		},
		{
			name: "suppressed high finding does not block",
			report: audit.Report{Suppressed: []audit.SuppressedFinding{
				{Finding: audit.Finding{RuleID: "GA-SQLI", Severity: audit.SeverityHigh}, Reason: "reviewed"},
			}},
			wantStrict: false,
			wantNormal: false,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.wantNormal, tc.report.HasBlockingFindings(false))
			assert.Equal(t, tc.wantStrict, tc.report.HasBlockingFindings(true))
		})
	}
}

func TestBuildSummary(t *testing.T) {
	t.Run("empty findings yields nil ByRule", func(t *testing.T) {
		summary := audit.BuildSummary(nil, nil)
		assert.Equal(t, 0, summary.Total)
		assert.Equal(t, 0, summary.High)
		assert.Equal(t, 0, summary.Medium)
		assert.Equal(t, 0, summary.Low)
		assert.Equal(t, 0, summary.Info)
		assert.Equal(t, 0, summary.Suppressed)
		assert.Nil(t, summary.ByRule)
	})

	t.Run("all severities and rule counts", func(t *testing.T) {
		findings := []audit.Finding{
			{RuleID: "GA-SQLI", Severity: audit.SeverityHigh},
			{RuleID: "GA-SQLI", Severity: audit.SeverityHigh},
			{RuleID: "GA-SERVER", Severity: audit.SeverityMedium},
			{RuleID: "GA-LOW", Severity: audit.SeverityLow},
			{RuleID: "GA-INFO", Severity: audit.SeverityInfo},
			{RuleID: "GA-UNKNOWN-SEV", Severity: audit.Severity("custom")},
		}
		suppressed := []audit.SuppressedFinding{
			{Finding: audit.Finding{RuleID: "GA-TLS"}, Reason: "one"},
			{Finding: audit.Finding{RuleID: "GA-TLS"}, Reason: "two"},
		}

		summary := audit.BuildSummary(findings, suppressed)
		assert.Equal(t, 6, summary.Total)
		assert.Equal(t, 2, summary.High)
		assert.Equal(t, 1, summary.Medium)
		assert.Equal(t, 1, summary.Low)
		assert.Equal(t, 1, summary.Info)
		assert.Equal(t, 2, summary.Suppressed)
		assert.Equal(t, map[string]int{
			"GA-SQLI":        2,
			"GA-SERVER":      1,
			"GA-LOW":         1,
			"GA-INFO":        1,
			"GA-UNKNOWN-SEV": 1,
		}, summary.ByRule)
	})
}
