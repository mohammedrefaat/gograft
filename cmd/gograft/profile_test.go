package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCLI_ProfileHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	err := runCLI([]string{"profile", "--help"}, &stdout, &stderr)
	require.NoError(t, err)

	out := stdout.String()
	assert.Contains(t, out, "Usage:")
	assert.Contains(t, out, "gograft profile")
	assert.Contains(t, out, "--unit, -u")
	assert.Contains(t, out, "--top")
	assert.Contains(t, out, "--dir, -d")
	assert.Contains(t, out, "--json")
	assert.Contains(t, out, "Exit Codes:")
}

func TestCLI_ProfileValidationErrors(t *testing.T) {
	t.Run("missing_unit", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{"profile"}, &stdout, &stderr)
		require.Error(t, err)
		assert.Equal(t, ExitCodeUsage, GetExitCode(err))
		assert.Contains(t, err.Error(), "flag --unit (-u) is required")
	})

	t.Run("invalid_flag", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{"profile", "--unit=pkg/test", "--invalid-flag"}, &stdout, &stderr)
		require.Error(t, err)
		assert.Equal(t, ExitCodeUsage, GetExitCode(err))
	})
}

func TestCLI_ProfileNotSupported(t *testing.T) {
	tests := []struct {
		name     string
		language string
		files    map[string]string
		unitID   string
	}{
		{
			name:     "empty_go_project",
			language: "go",
			unitID:   "pkg/hash",
		},
		{
			name:     "empty_typescript_project",
			language: "typescript",
			unitID:   "pkg/tokenizer",
		},
		{
			name:     "empty_python_project",
			language: "python",
			unitID:   "core/transform",
		},
		{
			name:     "python_project_with_source_file",
			language: "python",
			files:    map[string]string{"app.py": "def real_func():\n    return 42\n"},
			unitID:   "app",
		},
		{
			name:   "empty_dir_no_manifest",
			unitID: "unknown/unit",
		},
	}

	forbiddenOutputs := []string{
		"parseTokenStream",
		"src/parser.ts:88",
		"FastHash",
		"pkg/hash/hasher.go",
		"compute_metrics",
		"core/calculator.py",
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := t.TempDir()

			if tc.language != "" {
				manifestDir := filepath.Join(tempDir, ".gograft")
				require.NoError(t, os.MkdirAll(manifestDir, 0755))
				manifest := adapterkit.Manifest{
					SchemaVersion:  adapterkit.SchemaVersionV1,
					ProjectName:    tc.name,
					SourceLanguage: tc.language,
					TargetLanguage: "go",
					Units:          []string{tc.unitID},
				}
				manifestData, err := json.Marshal(manifest)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(manifestDir, "manifest.json"), manifestData, 0644))
			}

			for relPath, content := range tc.files {
				fullPath := filepath.Join(tempDir, relPath)
				require.NoError(t, os.MkdirAll(filepath.Dir(fullPath), 0755))
				require.NoError(t, os.WriteFile(fullPath, []byte(content), 0644))
			}

			var stdout, stderr bytes.Buffer
			err := runCLI([]string{
				"profile",
				"--unit=" + tc.unitID,
				"--top=5",
				"--dir=" + tempDir,
				"--json",
			}, &stdout, &stderr)
			require.Error(t, err)
			assert.Equal(t, ExitCodeInternal, GetExitCode(err))
			assert.Contains(t, err.Error(), "not supported")
			assert.Empty(t, stdout.String())

			for _, forbidden := range forbiddenOutputs {
				assert.NotContains(t, err.Error(), forbidden)
				assert.NotContains(t, stdout.String(), forbidden)
			}

			// Ensure no report file was written
			entries, _ := os.ReadDir(filepath.Join(tempDir, ".gograft", "reports"))
			assert.Empty(t, entries)
		})
	}
}

func TestCLI_ProfilePythonService(t *testing.T) {
	repoRoot, err := filepath.Abs("../..")
	require.NoError(t, err)
	pyDir := filepath.Join(repoRoot, "testdata", "python_service")

	var stdout, stderr bytes.Buffer
	err = runCLI([]string{
		"profile",
		"--unit=core/transform",
		"--top=5",
		"--dir=" + pyDir,
	}, &stdout, &stderr)
	require.Error(t, err)
	assert.Equal(t, ExitCodeInternal, GetExitCode(err))
	assert.Contains(t, err.Error(), "not supported")
	assert.Empty(t, stdout.String())
	assert.NotContains(t, err.Error(), "compute_metrics")
}
