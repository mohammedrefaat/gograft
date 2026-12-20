package audit_test

import (
	"bytes"
	"os"
	"path/filepath"
	"sort"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanSecrets_SkipsExcludedDirectories(t *testing.T) {
	dir := t.TempDir()
	secret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"

	for _, skipped := range []string{".git", "node_modules", "vendor", ".gograft"} {
		sub := filepath.Join(dir, skipped)
		require.NoError(t, os.MkdirAll(sub, 0755))
		require.NoError(t, os.WriteFile(filepath.Join(sub, "leak.env"), []byte("TOKEN="+secret+"\n"), 0644))
	}
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clean.txt"), []byte("hello world\n"), 0644))

	report, err := audit.ScanSecrets(dir)
	require.NoError(t, err)
	assert.Equal(t, 1, report.FilesScanned)
	assert.Empty(t, report.Hits)
}

func TestScanSecrets_BinaryFileSkipped(t *testing.T) {
	dir := t.TempDir()
	secret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	binary := append([]byte("TOKEN="+secret), 0x00, 0x01, 0x02)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "blob.bin"), binary, 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "note.txt"), []byte("hello world\n"), 0644))

	report, err := audit.ScanSecrets(dir)
	require.NoError(t, err)
	assert.Equal(t, 1, report.FilesScanned)
	assert.Empty(t, report.Hits)
}

func TestScanSecrets_DeterministicSortOrder(t *testing.T) {
	dir := t.TempDir()
	ghSecret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	googleSecret := "AIza" + "SyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe"
	urlSecret := "SuperSecretPass99"

	require.NoError(t, os.WriteFile(filepath.Join(dir, "z.txt"), []byte(
		"DATABASE_URL=postgres://admin:"+urlSecret+"@db.internal:5432/app\n"+
			"GITHUB_TOKEN="+ghSecret+"\n",
	), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.txt"), []byte(
		"GITHUB_TOKEN="+ghSecret+"\n"+
			"GOOGLE_KEY="+googleSecret+"\n",
	), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "m.txt"), []byte(
		"A="+ghSecret+" B=postgres://admin:"+urlSecret+"@db.internal:5432/app\n",
	), 0644))

	report, err := audit.ScanSecrets(dir)
	require.NoError(t, err)
	require.Len(t, report.Hits, 6)

	expected := []struct {
		file string
		line int
		kind string
	}{
		{file: "a.txt", line: 1, kind: "github_token"},
		{file: "a.txt", line: 2, kind: "google_api_key"},
		{file: "m.txt", line: 1, kind: "github_token"},
		{file: "m.txt", line: 1, kind: "url_credential"},
		{file: "z.txt", line: 1, kind: "url_credential"},
		{file: "z.txt", line: 2, kind: "github_token"},
	}
	for i, want := range expected {
		assert.Equal(t, want.file, report.Hits[i].File, "hit %d file", i)
		assert.Equal(t, want.line, report.Hits[i].Line, "hit %d line", i)
		assert.Equal(t, want.kind, string(report.Hits[i].Kind), "hit %d kind", i)
	}

	assert.True(t, sort.SliceIsSorted(report.Hits, func(i, j int) bool {
		a, b := report.Hits[i], report.Hits[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		return a.Kind < b.Kind
	}), "hits must be sorted by (File, Line, Kind)")

	again, err := audit.ScanSecrets(dir)
	require.NoError(t, err)
	assert.Equal(t, report, again)
}

func TestScanSecrets_CleanTreeReturnsZeroHits(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clean.txt"), []byte("hello world\ncontact@example.com\n"), 0644))

	report, err := audit.ScanSecrets(dir)
	require.NoError(t, err)
	assert.NotNil(t, report.Hits)
	assert.Empty(t, report.Hits)
	assert.Equal(t, 1, report.FilesScanned)

	emptyDir := t.TempDir()
	emptyReport, err := audit.ScanSecrets(emptyDir)
	require.NoError(t, err)
	assert.NotNil(t, emptyReport.Hits)
	assert.Empty(t, emptyReport.Hits)
	assert.Equal(t, 0, emptyReport.FilesScanned)
}

func TestWriteSecretWarnings_NoHitsAndNoRawValues(t *testing.T) {
	var buf bytes.Buffer
	audit.WriteSecretWarnings(&buf, audit.SecretScanReport{Root: "/tmp/repo"})
	assert.Empty(t, buf.String())

	dir := t.TempDir()
	ghSecret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	stripeSecret := "sk_" + "live_" + "abcdefghijklmnopqrstuvwx"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secrets.env"), []byte(
		"GITHUB_TOKEN="+ghSecret+"\n"+
			"STRIPE_KEY="+stripeSecret+"\n",
	), 0644))

	report, err := audit.ScanSecrets(dir)
	require.NoError(t, err)
	require.NotEmpty(t, report.Hits)

	buf.Reset()
	audit.WriteSecretWarnings(&buf, report)
	out := buf.String()
	assert.Contains(t, out, "secrets.env:1")
	assert.Contains(t, out, "secrets.env:2")
	assert.NotContains(t, out, ghSecret)
	assert.NotContains(t, out, stripeSecret)
}
