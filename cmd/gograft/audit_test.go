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

func TestCLI_Audit_FindingsAndFormats(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/cliaudit\n\ngo 1.27\n"), 0644))
	src := `package cliaudit

import (
	"database/sql"
	"fmt"
)

func Bad(db *sql.DB, id string) {
	_, _ = db.Query(fmt.Sprintf("SELECT * FROM u WHERE id=%s", id))
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bad.go"), []byte(src), 0644))

	// Console output exits with code 1 when findings exist.
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"audit", "--dir", dir, "--format", "console"}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))
	assert.Contains(t, stdout.String(), "GA-SQLI")

	// JSON output parses cleanly.
	stdout.Reset()
	stderr.Reset()
	err = runCLI([]string{"audit", "--dir", dir, "--format", "json"}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))
	var rep audit.Report
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &rep))
	assert.Equal(t, "v2", rep.SchemaVersion)
	assert.Equal(t, 1, rep.Summary.High)

	// SARIF output writes to --out file.
	sarifPath := filepath.Join(dir, "audit.sarif")
	stdout.Reset()
	err = runCLI([]string{"audit", "--dir", dir, "--format", "sarif", "--out", sarifPath}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))
	sarifBytes, readErr := os.ReadFile(sarifPath)
	require.NoError(t, readErr)
	assert.Contains(t, string(sarifBytes), `"version": "2.1.0"`)
}

func TestCLI_AuditSecrets_NeverPrintsValue(t *testing.T) {
	dir := t.TempDir()
	secret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.env"), []byte("TOKEN="+secret+"\n"), 0644))

	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"audit", "secrets", "--dir", dir, "--fail-on-secrets"}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeFail, GetExitCode(err))
	assert.Contains(t, stdout.String(), "config.env:1")
	assert.NotContains(t, stdout.String(), secret)
}
