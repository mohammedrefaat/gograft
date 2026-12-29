package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_DiffZeroCasesFails(t *testing.T) {
	tempDir := t.TempDir()
	casesDir := filepath.Join(tempDir, ".gograft", "cases")
	require.NoError(t, os.MkdirAll(casesDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(casesDir, "empty-unit.jsonl"), []byte(""), 0644))

	tests := []struct {
		name string
		json bool
	}{
		{name: "table_output", json: false},
		{name: "json_output", json: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			args := []string{
				"diff",
				"--unit=empty-unit",
				"--target=http://127.0.0.1:1",
				"--dir=" + tempDir,
			}
			if tc.json {
				args = append(args, "--json")
			}

			var stdout, stderr bytes.Buffer
			err := runCLI(args, &stdout, &stderr)
			require.Error(t, err)
			assert.Equal(t, ExitCodeFail, GetExitCode(err))
			assert.Contains(t, err.Error(), "0/0")

			if tc.json {
				data := stdout.Bytes()
				require.NoError(t, schemas.ValidateV2("diff.output.schema.json", data))
				var report map[string]any
				require.NoError(t, json.Unmarshal(data, &report))
				assert.Equal(t, false, report["passed"])
				assert.Equal(t, float64(0), report["total_cases"])
			} else {
				assert.Contains(t, stdout.String(), "FAIL: 0/0")
			}
		})
	}
}
