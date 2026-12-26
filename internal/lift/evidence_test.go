package lift

import (
	"testing"

	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
)

func TestFullProfileVulnerabilityAliases(t *testing.T) {
	for _, tc := range []struct {
		name           string
		primary, alias adapterkit.ReportStatus
		want           bool
	}{
		{"passing primary", adapterkit.StatusPass, adapterkit.StatusSkipped, true},
		{"passing alias", adapterkit.StatusSkipped, adapterkit.StatusPass, true},
		{"both skipped", adapterkit.StatusSkipped, adapterkit.StatusSkipped, false},
		{"explicit failure", adapterkit.StatusFail, adapterkit.StatusPass, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks := []adapterkit.GateCheck{
				{Name: "govulncheck", Status: tc.primary},
				{Name: "vulncheck", Status: tc.alias},
			}
			profileChecks := []string{"build", "format", "vet", "staticcheck", "race", "govulncheck", "vulncheck", "replay", "error_paths", "api_compat"}
			for _, name := range []string{"build", "format", "vet", "staticcheck", "race", "replay", "error_paths", "api_compat"} {
				checks = append(checks, adapterkit.GateCheck{Name: name, Status: adapterkit.StatusPass})
			}
			ok, reason := isEvidenceValidForProfile(&adapterkit.Evidence{
				SchemaVersion:  adapterkit.SchemaVersionV2,
				ProfileVersion: adapterkit.CurrentProfileVersion,
				ProfileChecks:  profileChecks,
				Checks:         checks,
			}, adapterkit.ProfileFull)
			assert.Equal(t, tc.want, ok, reason)
		})
	}
}

func TestProfileVersionEnforcement(t *testing.T) {
	fullChecks := []adapterkit.GateCheck{{Name: "govulncheck", Status: adapterkit.StatusPass}}
	for _, name := range []string{"build", "format", "vet", "staticcheck", "race", "replay", "error_paths", "api_compat"} {
		fullChecks = append(fullChecks, adapterkit.GateCheck{Name: name, Status: adapterkit.StatusPass})
	}
	fullProfileChecks := []string{"build", "format", "vet", "staticcheck", "race", "govulncheck", "replay", "error_paths", "api_compat"}
	replayChecks := []adapterkit.GateCheck{{Name: "replay", Status: adapterkit.StatusPass}}

	tests := []struct {
		name           string
		schemaVersion  string
		profileVersion string
		emptyChecks    bool
		wantOK         bool
		wantSubstr     string
	}{
		{
			name:           "rejects legacy 1.1.0 profile_version",
			schemaVersion:  adapterkit.SchemaVersionV2,
			profileVersion: adapterkit.FullProfileVersionV110,
			wantOK:         false,
			wantSubstr:     "re-run gate",
		},
		{
			name:           "rejects missing profile_version",
			schemaVersion:  adapterkit.SchemaVersionV2,
			profileVersion: "",
			wantOK:         false,
			wantSubstr:     "re-run gate",
		},
		{
			name:           "rejects missing profile_checks",
			schemaVersion:  adapterkit.SchemaVersionV2,
			profileVersion: adapterkit.CurrentProfileVersion,
			emptyChecks:    true,
			wantOK:         false,
			wantSubstr:     "re-run gate",
		},
		{
			name:           "rejects stale v1 schema",
			schemaVersion:  adapterkit.SchemaVersionV1,
			profileVersion: adapterkit.CurrentProfileVersion,
			wantOK:         false,
			wantSubstr:     "re-run gate",
		},
		{
			name:           "rejects stale v1alpha1 schema",
			schemaVersion:  adapterkit.SchemaVersionV1Alpha1,
			profileVersion: adapterkit.CurrentProfileVersion,
			wantOK:         false,
			wantSubstr:     "re-run gate",
		},
		{
			name:           "accepts current profile_version and v2 schema",
			schemaVersion:  adapterkit.SchemaVersionV2,
			profileVersion: adapterkit.CurrentProfileVersion,
			wantOK:         true,
		},
	}

	for _, profile := range []adapterkit.EvidenceProfile{adapterkit.ProfileReplay, adapterkit.ProfileFull} {
		for _, tc := range tests {
			t.Run(string(profile)+"/"+tc.name, func(t *testing.T) {
				ev := &adapterkit.Evidence{
					SchemaVersion:  tc.schemaVersion,
					ProfileVersion: tc.profileVersion,
					Profile:        profile,
				}
				if profile == adapterkit.ProfileFull {
					ev.ProfileChecks = fullProfileChecks
					ev.Checks = fullChecks
				} else {
					ev.ProfileChecks = []string{"replay"}
					ev.Checks = replayChecks
				}
				if tc.emptyChecks {
					ev.ProfileChecks = nil
				}
				ok, reason := isEvidenceValidForProfile(ev, profile)
				assert.Equal(t, tc.wantOK, ok, reason)
				if !tc.wantOK {
					assert.Contains(t, reason, tc.wantSubstr)
				}
			})
		}
	}
}
