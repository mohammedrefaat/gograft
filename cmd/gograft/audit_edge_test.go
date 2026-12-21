package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_Audit_InvalidFlagExitCodes(t *testing.T) {
	dir := t.TempDir()

	tests := []struct {
		name    string
		args    []string
		wantMsg string
	}{
		{
			name:    "invalid_format",
			args:    []string{"audit", "--dir", dir, "--format", "xml"},
			wantMsg: "invalid --format",
		},
		{
			name:    "invalid_min_severity",
			args:    []string{"audit", "--dir", dir, "--min-severity", "critical"},
			wantMsg: "invalid severity",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			err := runCLI(tc.args, &stdout, &stderr)
			require.Error(t, err)
			assert.Equal(t, ExitCodeUsage, GetExitCode(err))
			assert.Contains(t, err.Error(), tc.wantMsg)
		})
	}
}

func TestCLI_Audit_CleanPackageExitsZero(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/cliclean\n\ngo 1.27\n"), 0644))
	src := `package cliclean

import "database/sql"

func Good(db *sql.DB, id string) {
	_, _ = db.Query("SELECT * FROM users WHERE id = ?", id)
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "good.go"), []byte(src), 0644))

	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"audit", "--dir", dir, "--format", "json"}, &stdout, &stderr)
	require.NoError(t, err)
	assert.Equal(t, ExitCodeOK, GetExitCode(err))

	var report audit.Report
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
	assert.Equal(t, "v2", report.SchemaVersion)
	assert.Equal(t, 0, report.Summary.Total)
	assert.Empty(t, report.Findings)
}

func TestCLI_AuditSecrets_JSONAndDefaultExitZero(t *testing.T) {
	dir := t.TempDir()
	secret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.env"), []byte("TOKEN="+secret+"\n"), 0644))

	t.Run("json output is valid and contains no raw secret", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{"audit", "secrets", "--dir", dir, "--json"}, &stdout, &stderr)
		require.NoError(t, err)
		assert.Equal(t, ExitCodeOK, GetExitCode(err))
		assert.NotContains(t, stdout.String(), secret)

		var report audit.SecretScanReport
		require.NoError(t, json.Unmarshal(stdout.Bytes(), &report))
		assert.Equal(t, 1, report.FilesScanned)
		require.Len(t, report.Hits, 1)
		assert.Equal(t, "config.env", report.Hits[0].File)
		assert.Equal(t, 1, report.Hits[0].Line)
		assert.Equal(t, "github_token", string(report.Hits[0].Kind))
	})

	t.Run("console output exits zero without fail-on-secrets", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{"audit", "secrets", "--dir", dir}, &stdout, &stderr)
		require.NoError(t, err)
		assert.Equal(t, ExitCodeOK, GetExitCode(err))
		assert.Contains(t, stdout.String(), "config.env:1")
		assert.NotContains(t, stdout.String(), secret)
	})
}
