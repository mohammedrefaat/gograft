package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/app/profile"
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
	assert.Contains(t, out, "--cmd")
	assert.Contains(t, out, "--language")
	assert.Contains(t, out, "--cwd")
	assert.Contains(t, out, "--timeout")
	assert.Contains(t, out, "--profile-file")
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

	t.Run("negative_timeout", func(t *testing.T) {
		var stdout, stderr bytes.Buffer
		err := runCLI([]string{"profile", "--unit=pkg/test", "--timeout=-1s"}, &stdout, &stderr)
		require.Error(t, err)
		assert.Equal(t, ExitCodeUsage, GetExitCode(err))
		assert.Contains(t, err.Error(), "--timeout")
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

func TestCLI_ProfileRealPython(t *testing.T) {
	pyName := ""
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if err := exec.Command(path, "--version").Run(); err == nil {
			pyName = name
			break
		}
	}
	if pyName == "" {
		t.Skip("python runtime not installed on PATH")
	}

	tempDir := t.TempDir()
	script := `def busy_calc_target(n):
    acc = 0
    for i in range(n):
        acc += (i * 13) % 97
    return acc

if __name__ == "__main__":
    total = 0
    for _ in range(8):
        total += busy_calc_target(25000)
    print(total)
`
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "calc.py"), []byte(script), 0644))

	var stdout, stderr bytes.Buffer
	err := runCLI([]string{
		"profile",
		"--unit=py/calc",
		"--language=python",
		"--cmd=" + pyName + " calc.py",
		"--timeout=30s",
		"--top=5",
		"--dir=" + tempDir,
		"--json",
	}, &stdout, &stderr)
	require.NoError(t, err)

	var out profile.Output
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &out))
	assert.Equal(t, "python", out.Language)
	assert.Equal(t, "cProfile", out.Profiler)
	require.NotEmpty(t, out.Candidates)

	found := false
	for _, c := range out.Candidates {
		if c.FunctionName == "busy_calc_target" {
			found = true
			assert.Equal(t, "calc.py", c.File)
		}
	}
	assert.True(t, found, "expected busy_calc_target in CLI output: %s", stdout.String())
}

func TestCLI_ProfileRealNode(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node runtime not installed on PATH")
	}

	tempDir := t.TempDir()
	script := `function nodeHotLoop(n) {
  let acc = 0;
  for (let i = 0; i < n; i++) {
    acc = (acc + Math.imul(i, 37) ^ (i >>> 2)) | 0;
  }
  return acc;
}

const end = Date.now() + 180;
let total = 0;
while (Date.now() < end) {
  total = (total + nodeHotLoop(50000)) | 0;
}
console.log(total);
`
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "hot.js"), []byte(script), 0644))

	var stdout, stderr bytes.Buffer
	err := runCLI([]string{
		"profile",
		"--unit=js/hot",
		"--language=javascript",
		"--cmd=node hot.js",
		"--timeout=30s",
		"--top=5",
		"--dir=" + tempDir,
		"--json",
	}, &stdout, &stderr)
	require.NoError(t, err)

	var out profile.Output
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &out))
	assert.Equal(t, "javascript", out.Language)
	assert.Equal(t, "v8_cpuprofile", out.Profiler)
	require.NotEmpty(t, out.Candidates)

	found := false
	for _, c := range out.Candidates {
		if c.FunctionName == "nodeHotLoop" {
			found = true
			assert.Equal(t, "hot.js", c.File)
		}
	}
	assert.True(t, found, "expected nodeHotLoop in CLI output: %s", stdout.String())
}

func TestCLI_ProfileRealGo(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go runtime not installed on PATH")
	}

	tempDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "go.mod"), []byte("module example.com/cliprof\n\ngo 1.21\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "hot.go"), []byte(`package cliprof

func GoHotCalc(n int) int {
	acc := 0
	for i := 0; i < n; i++ {
		acc += (i*19 + 5) % 89
	}
	return acc
}
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(tempDir, "hot_test.go"), []byte(`package cliprof

import (
	"testing"
	"time"
)

func TestCLIHot(t *testing.T) {
	deadline := time.Now().Add(250 * time.Millisecond)
	sum := 0
	for time.Now().Before(deadline) {
		sum += GoHotCalc(50000)
	}
	if sum == 0 {
		t.Fatal("unexpected zero")
	}
}
`), 0644))

	var stdout, stderr bytes.Buffer
	err := runCLI([]string{
		"profile",
		"--unit=go/hot",
		"--language=go",
		"--cmd=go test -run TestCLIHot .",
		"--timeout=60s",
		"--top=5",
		"--dir=" + tempDir,
		"--json",
	}, &stdout, &stderr)
	require.NoError(t, err)

	var out profile.Output
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &out))
	assert.Equal(t, "go", out.Language)
	assert.Equal(t, "pprof", out.Profiler)
	require.NotEmpty(t, out.Candidates)

	found := false
	for _, c := range out.Candidates {
		if c.File == "hot.go" {
			found = true
			assert.Contains(t, c.FunctionName, "GoHotCalc")
		}
	}
	assert.True(t, found, "expected GoHotCalc in CLI output: %s", stdout.String())
}
