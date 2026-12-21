package gate_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/gate"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSecurityCheck_AdvisoryVsEnforce(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/sec\n\ngo 1.27\n"), 0644))
	src := `package sec

import (
	"database/sql"
	"fmt"
)

func Bad(db *sql.DB, id string) {
	_, _ = db.Query(fmt.Sprintf("SELECT * FROM users WHERE id = %s", id))
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bad.go"), []byte(src), 0644))

	// Advisory mode (v0.2.0 default): reports finding, does NOT fail gate.
	advRunner := gate.New(gate.Config{
		Dir:             dir,
		Checks:          []string{gate.CheckSecurity},
		SecurityEnforce: false,
	})
	advReport, err := advRunner.Run(context.Background())
	require.NoError(t, err)
	assert.True(t, advReport.Passed, "advisory security check must not block gate")
	assert.Equal(t, 1, advReport.AdvisoryCount)
	require.Len(t, advReport.Checks, 1)
	assert.Equal(t, gate.StatusAdvisory, advReport.Checks[0].Status)
	assert.Contains(t, advReport.Checks[0].Output, "GA-SQLI")

	// Enforce mode (--security=enforce): fails gate on high findings.
	enfRunner := gate.New(gate.Config{
		Dir:             dir,
		Checks:          []string{gate.CheckSecurity},
		SecurityEnforce: true,
	})
	enfReport, err := enfRunner.Run(context.Background())
	require.NoError(t, err)
	assert.False(t, enfReport.Passed, "enforced security check must fail on GA-SQLI")
	assert.Equal(t, 1, enfReport.FailedCount)
	require.Len(t, enfReport.Checks, 1)
	assert.Equal(t, gate.StatusFail, enfReport.Checks[0].Status)
	assert.NotEmpty(t, enfReport.Checks[0].Issues)
}

func TestSecurityCheck_CleanPasses(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/clean\n\ngo 1.27\n"), 0644))
	src := `package clean

import "database/sql"

func Good(db *sql.DB, id string) {
	_, _ = db.Query("SELECT * FROM users WHERE id = ?", id)
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "good.go"), []byte(src), 0644))

	runner := gate.New(gate.Config{
		Dir:             dir,
		Checks:          []string{gate.CheckSecurity},
		SecurityEnforce: true,
	})
	report, err := runner.Run(context.Background())
	require.NoError(t, err)
	assert.True(t, report.Passed)
	assert.Equal(t, 1, report.PassedCount)
	assert.Equal(t, gate.StatusPass, report.Checks[0].Status)
}
