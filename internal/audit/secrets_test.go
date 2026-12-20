package audit_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestScanSecrets_DetectsAndNeverPrintsValue(t *testing.T) {
	dir := t.TempDir()
	ghSecret := "ghp_" + "1234567890abcdefghijklmnopqrstuvwxyz"
	googleSecret := "AIza" + "SyDaGmWKa4JsXZ-HjGw7ISLn_3namBGewQe"
	urlSecret := "SuperSecretPass99"

	require.NoError(t, os.WriteFile(filepath.Join(dir, "app.env"), []byte(
		"GITHUB_TOKEN="+ghSecret+"\n"+
			"GOOGLE_KEY="+googleSecret+"\n"+
			"DATABASE_URL=postgres://admin:"+urlSecret+"@db.internal:5432/app\n",
	), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "clean.txt"), []byte("hello world\ncontact@example.com\n"), 0644))

	report, err := audit.ScanSecrets(dir)
	require.NoError(t, err)
	assert.Equal(t, 2, report.FilesScanned)
	require.Len(t, report.Hits, 3)

	var buf bytes.Buffer
	audit.WriteSecretWarnings(&buf, report)
	out := buf.String()
	assert.Contains(t, out, "app.env:1")
	assert.Contains(t, out, "app.env:2")
	assert.Contains(t, out, "app.env:3")
	assert.Contains(t, out, "LLM provider")
	assert.NotContains(t, out, ghSecret)
	assert.NotContains(t, out, googleSecret)
	assert.NotContains(t, out, urlSecret)
}
