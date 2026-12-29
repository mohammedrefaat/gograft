package profile_test

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/app/profile"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/mohammedrefaat/gograft/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProfilePort is a fake implementation of profile.ProfilePort for testing.
type fakeProfilePort struct {
	detectLanguageFunc func(ctx context.Context, dir, unitID string) (string, error)
	profileUnitFunc    func(ctx context.Context, dir, unitID, language string, top int) (*profile.ProfileExecutionResult, error)
	saveReportFunc     func(ctx context.Context, dir, unitID string, out *profile.Output) error

	savedReport *profile.Output
}

func (f *fakeProfilePort) DetectLanguage(ctx context.Context, dir, unitID string) (string, error) {
	if f.detectLanguageFunc != nil {
		return f.detectLanguageFunc(ctx, dir, unitID)
	}
	return "python", nil
}

func (f *fakeProfilePort) ProfileUnit(ctx context.Context, dir, unitID, language string, top int) (*profile.ProfileExecutionResult, error) {
	if f.profileUnitFunc != nil {
		return f.profileUnitFunc(ctx, dir, unitID, language, top)
	}
	return &profile.ProfileExecutionResult{
		Language:        "python",
		Profiler:        "cProfile",
		TotalDurationMS: 125.5,
		Candidates: []profile.Candidate{
			{
				FunctionName:      "validate_token",
				File:              "auth/token.py",
				Line:              34,
				SelfPercent:       18.5,
				CumulativePercent: 22.0,
				CallCount:         500,
				IsPureHeuristic:   true,
				PurityReason:      "Algorithmic token computation; no external I/O (heuristic)",
			},
			{
				FunctionName:      "compute_heavy_hash",
				File:              "auth/crypto.py",
				Line:              112,
				SelfPercent:       55.0,
				CumulativePercent: 65.0,
				CallCount:         1200,
				IsPureHeuristic:   true,
				PurityReason:      "CPU-bound cryptographic math without system calls (heuristic)",
			},
			{
				FunctionName:      "fetch_remote_jwks",
				File:              "auth/remote.py",
				Line:              80,
				SelfPercent:       10.0,
				CumulativePercent: 30.0,
				CallCount:         5,
				IsPureHeuristic:   false,
				PurityReason:      "Contains external network I/O calls to remote server (heuristic)",
			},
		},
	}, nil
}

func (f *fakeProfilePort) SaveReport(ctx context.Context, dir, unitID string, out *profile.Output) error {
	f.savedReport = out
	if f.saveReportFunc != nil {
		return f.saveReportFunc(ctx, dir, unitID, out)
	}
	return nil
}

func TestProfile_Success(t *testing.T) {
	port := &fakeProfilePort{}
	uc := profile.New(port)

	out, err := uc.Run(context.Background(), profile.Input{
		UnitID: "unit-auth",
		Top:    2,
	})
	require.NoError(t, err)
	require.NotNil(t, out)

	assert.Equal(t, "unit-auth", out.UnitID)
	assert.Equal(t, "python", out.Language)
	assert.Equal(t, "cProfile", out.Profiler)
	assert.Equal(t, 2, out.Top)
	require.Len(t, out.Candidates, 2)

	// Check ranking: compute_heavy_hash (55%) must be Rank 1, validate_token (18.5%) must be Rank 2
	assert.Equal(t, 1, out.Candidates[0].Rank)
	assert.Equal(t, "compute_heavy_hash", out.Candidates[0].FunctionName)
	assert.Equal(t, 55.0, out.Candidates[0].SelfPercent)
	assert.True(t, out.Candidates[0].IsPureHeuristic)
	assert.Contains(t, out.Candidates[0].PurityReason, "heuristic")

	assert.Equal(t, 2, out.Candidates[1].Rank)
	assert.Equal(t, "validate_token", out.Candidates[1].FunctionName)
	assert.Equal(t, 18.5, out.Candidates[1].SelfPercent)

	assert.NotEmpty(t, out.Summary)
	assert.NotEmpty(t, out.Timestamp)

	// Validate against schemas/v2/profile.report.schema.json
	data, err := json.Marshal(out)
	require.NoError(t, err)
	err = schemas.ValidateV2("profile.report.schema.json", data)
	require.NoError(t, err, "profile output JSON must satisfy v2 schema: %s", string(data))
}

func TestProfile_PurityHeuristic(t *testing.T) {
	port := &fakeProfilePort{}
	uc := profile.New(port)

	out, err := uc.Run(context.Background(), profile.Input{
		UnitID: "unit-auth",
		Top:    5,
	})
	require.NoError(t, err)
	require.Len(t, out.Candidates, 3)

	// Find impure candidate
	var impureCandidate *profile.Candidate
	for i := range out.Candidates {
		if !out.Candidates[i].IsPureHeuristic {
			impureCandidate = &out.Candidates[i]
			break
		}
	}
	require.NotNil(t, impureCandidate)
	assert.Equal(t, "fetch_remote_jwks", impureCandidate.FunctionName)
	assert.False(t, impureCandidate.IsPureHeuristic)
	assert.Contains(t, impureCandidate.PurityReason, "heuristic")
}

func TestProfile_ValidationErrors(t *testing.T) {
	uc := profile.New(&fakeProfilePort{})

	_, err := uc.Run(context.Background(), profile.Input{})
	assert.ErrorContains(t, err, "unit ID is required")
}

func TestProfile_LargeInt64CallCount(t *testing.T) {
	port := &fakeProfilePort{
		profileUnitFunc: func(ctx context.Context, dir, unitID, language string, top int) (*profile.ProfileExecutionResult, error) {
			return &profile.ProfileExecutionResult{
				Language:        "python",
				Profiler:        "cProfile",
				TotalDurationMS: 42.0,
				Candidates: []profile.Candidate{
					{
						FunctionName:      "hot_loop",
						File:              "loop.py",
						Line:              10,
						SelfPercent:       90.0,
						CumulativePercent: 95.0,
						CallCount:         5_000_000_000,
						IsPureHeuristic:   true,
						PurityReason:      "pure loop (heuristic)",
					},
				},
			}, nil
		},
	}

	out, err := profile.New(port).Run(context.Background(), profile.Input{UnitID: "unit-loop", Top: 5})
	require.NoError(t, err)
	require.Len(t, out.Candidates, 1)
	assert.Equal(t, int64(5_000_000_000), out.Candidates[0].CallCount)

	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, schemas.ValidateV2("profile.report.schema.json", data))
}

func TestProfile_DefaultPortNotSupported(t *testing.T) {
	tests := []struct {
		name     string
		language string
		files    map[string]string
		unitID   string
	}{
		{
			name:     "empty_go_manifest",
			language: "go",
			unitID:   "pkg/hash",
		},
		{
			name:   "go_file_only",
			files:  map[string]string{"main.go": "package main\nfunc main() {}\n"},
			unitID: "main",
		},
		{
			name:     "empty_typescript_manifest",
			language: "typescript",
			unitID:   "pkg/tokenizer",
		},
		{
			name:   "typescript_file_only",
			files:  map[string]string{"src/index.ts": "export const x = 1;\n"},
			unitID: "src/index",
		},
		{
			name:     "empty_python_manifest",
			language: "python",
			unitID:   "core/transform",
		},
		{
			name:   "python_file_with_def",
			files:  map[string]string{"calc.py": "def compute():\n    return 1\n"},
			unitID: "calc",
		},
		{
			name:   "empty_dir_unknown_language",
			unitID: "unit-empty",
		},
		{
			name:     "unsupported_ruby",
			language: "ruby",
			unitID:   "lib/foo",
		},
	}

	forbidden := []string{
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
				data, err := json.Marshal(manifest)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(manifestDir, "manifest.json"), data, 0644))
			}
			for rel, content := range tc.files {
				full := filepath.Join(tempDir, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0755))
				require.NoError(t, os.WriteFile(full, []byte(content), 0644))
			}

			out, err := profile.Run(context.Background(), profile.Input{
				UnitID: tc.unitID,
				Top:    5,
				Dir:    tempDir,
			})
			require.Error(t, err)
			assert.Nil(t, out)
			assert.Contains(t, err.Error(), "not supported")
			for _, f := range forbidden {
				assert.NotContains(t, err.Error(), f)
			}
		})
	}
}

func findWorkingPython(t *testing.T) string {
	t.Helper()
	for _, name := range []string{"python3", "python"} {
		path, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if err := exec.Command(path, "--version").Run(); err == nil {
			return name
		}
	}
	t.Skip("python runtime not installed on PATH")
	return ""
}

func TestProfile_RealPythonCProfile(t *testing.T) {
	pyName := findWorkingPython(t)
	dir := t.TempDir()

	script := `def busy_calc_target(n):
    acc = 0
    for i in range(n):
        acc += (i * 17) % 97
    return acc

def main():
    total = 0
    for _ in range(10):
        total += busy_calc_target(30000)
    print(total)

if __name__ == "__main__":
    main()
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "work.py"), []byte(script), 0644))

	out, err := profile.Run(context.Background(), profile.Input{
		UnitID:   "py/work",
		Language: "python",
		Dir:      dir,
		Cmd:      pyName + " work.py",
		Top:      10,
		Timeout:  30 * time.Second,
	})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "python", out.Language)
	assert.Equal(t, "cProfile", out.Profiler)
	assert.Greater(t, out.TotalDurationMS, 0.0)
	require.NotEmpty(t, out.Candidates)

	found := false
	for _, c := range out.Candidates {
		if c.FunctionName == "busy_calc_target" {
			found = true
			assert.Equal(t, "work.py", c.File)
			assert.Greater(t, c.Line, 0)
			assert.Greater(t, c.CallCount, int64(0))
			assert.Greater(t, c.CumulativePercent, 0.0)
		}
		assert.NotEqual(t, "compute_metrics", c.FunctionName)
	}
	assert.True(t, found, "expected busy_calc_target in candidates: %+v", out.Candidates)

	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, schemas.ValidateV2("profile.report.schema.json", data))

	// Saved report should exist under .gograft/reports/
	reportBytes, err := os.ReadFile(filepath.Join(dir, ".gograft", "reports", "profile_py_work.json"))
	require.NoError(t, err)
	assert.Contains(t, string(reportBytes), "busy_calc_target")
}

func TestProfile_RealPythonFromUnitOriginal(t *testing.T) {
	pyName := findWorkingPython(t)
	dir := t.TempDir()

	script := `def orig_spec_hot(n):
    s = 0
    for i in range(n):
        s += i * i
    return s

if __name__ == "__main__":
    print(orig_spec_hot(100000))
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "orig.py"), []byte(script), 0644))

	store := state.NewStore(dir)
	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		ID:          "py/orig",
		PackagePath: "orig.py",
		State:       adapterkit.StateRecorded,
		Original: &adapterkit.OriginalSpec{
			Transport: adapterkit.OriginalTransportCLI,
			Cmd:       []string{pyName, "orig.py"},
		},
	}))

	out, err := profile.Run(context.Background(), profile.Input{
		UnitID: "py/orig",
		Dir:    dir,
		Top:    5,
	})
	require.NoError(t, err)
	require.NotEmpty(t, out.Candidates)

	found := false
	for _, c := range out.Candidates {
		if c.FunctionName == "orig_spec_hot" {
			found = true
			assert.Equal(t, "orig.py", c.File)
		}
	}
	assert.True(t, found, "expected orig_spec_hot in candidates: %+v", out.Candidates)
}

func TestProfile_RealNodeCPUProfile(t *testing.T) {
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node runtime not installed on PATH")
	}

	dir := t.TempDir()
	script := `function nodeHotLoop(iterations) {
  let acc = 0;
  for (let i = 0; i < iterations; i++) {
    acc = (acc + Math.imul(i, 31) ^ (i >>> 3)) | 0;
  }
  return acc;
}

let total = 0;
const end = Date.now() + 180;
while (Date.now() < end) {
  total = (total + nodeHotLoop(50000)) | 0;
}
console.log(total);
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "bench.js"), []byte(script), 0644))

	out, err := profile.Run(context.Background(), profile.Input{
		UnitID:   "js/bench",
		Language: "javascript",
		Dir:      dir,
		Cmd:      "node bench.js",
		Top:      10,
		Timeout:  30 * time.Second,
	})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "javascript", out.Language)
	assert.Equal(t, "v8_cpuprofile", out.Profiler)
	assert.Greater(t, out.TotalDurationMS, 0.0)
	require.NotEmpty(t, out.Candidates)

	found := false
	for _, c := range out.Candidates {
		if c.FunctionName == "nodeHotLoop" {
			found = true
			assert.Equal(t, "bench.js", c.File)
			assert.Greater(t, c.Line, 0)
			assert.Greater(t, c.CumulativePercent, 0.0)
		}
		assert.NotEqual(t, "parseTokenStream", c.FunctionName)
	}
	assert.True(t, found, "expected nodeHotLoop in candidates: %+v", out.Candidates)

	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, schemas.ValidateV2("profile.report.schema.json", data))
}

func TestProfile_RealGoPprof(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("go runtime not installed on PATH")
	}

	dir := t.TempDir()
	goMod := "module example.com/profcalc\n\ngo 1.21\n"
	src := `package profcalc

func GoHotCalc(n int) int {
	acc := 0
	for i := 0; i < n; i++ {
		acc += (i*17 + 3) % 97
	}
	return acc
}
`
	testSrc := `package profcalc

import (
	"testing"
	"time"
)

func TestHot(t *testing.T) {
	deadline := time.Now().Add(250 * time.Millisecond)
	sum := 0
	for time.Now().Before(deadline) {
		sum += GoHotCalc(50000)
	}
	if sum == 0 {
		t.Fatal("unexpected zero")
	}
}
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "calc.go"), []byte(src), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "calc_test.go"), []byte(testSrc), 0644))

	out, err := profile.Run(context.Background(), profile.Input{
		UnitID:   "go/profcalc",
		Language: "go",
		Dir:      dir,
		Cmd:      "go test -run TestHot .",
		Top:      10,
		Timeout:  60 * time.Second,
	})
	require.NoError(t, err)
	require.NotNil(t, out)
	assert.Equal(t, "go", out.Language)
	assert.Equal(t, "pprof", out.Profiler)
	assert.Greater(t, out.TotalDurationMS, 0.0)
	require.NotEmpty(t, out.Candidates)

	found := false
	for _, c := range out.Candidates {
		if strings.Contains(c.FunctionName, "GoHotCalc") {
			found = true
			assert.Equal(t, "calc.go", c.File)
			assert.Greater(t, c.Line, 0)
			assert.Greater(t, c.CumulativePercent, 0.0)
		}
		assert.NotContains(t, c.FunctionName, "FastHash")
	}
	assert.True(t, found, "expected GoHotCalc in candidates: %+v", out.Candidates)

	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, schemas.ValidateV2("profile.report.schema.json", data))

	// Also verify --profile-file mode with a real .pprof file.
	profFile := filepath.Join(dir, "saved.pprof")
	cmd := exec.Command("go", "test", "-cpuprofile="+profFile, "-run", "TestHot", ".")
	cmd.Dir = dir
	require.NoError(t, cmd.Run())

	fileOut, err := profile.Run(context.Background(), profile.Input{
		UnitID:      "go/profcalc-file",
		Language:    "go",
		Dir:         dir,
		ProfileFile: profFile,
		Top:         10,
		Timeout:     30 * time.Second,
	})
	require.NoError(t, err)
	assert.Equal(t, "pprof", fileOut.Profiler)
	require.NotEmpty(t, fileOut.Candidates)
	foundInFile := false
	for _, c := range fileOut.Candidates {
		if strings.Contains(c.FunctionName, "GoHotCalc") {
			foundInFile = true
		}
	}
	assert.True(t, foundInFile, "expected GoHotCalc in --profile-file candidates: %+v", fileOut.Candidates)
}

func TestProfile_FailureCases(t *testing.T) {
	t.Run("unsupported_language_override", func(t *testing.T) {
		dir := t.TempDir()
		out, err := profile.Run(context.Background(), profile.Input{
			UnitID:   "unit/rust",
			Language: "rust",
			Dir:      dir,
			Cmd:      "cargo test",
		})
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "not supported")
	})

	t.Run("profile_file_non_go_rejected", func(t *testing.T) {
		dir := t.TempDir()
		out, err := profile.Run(context.Background(), profile.Input{
			UnitID:      "py/unit",
			Language:    "python",
			Dir:         dir,
			ProfileFile: "foo.pprof",
		})
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "only supported for go")
	})

	t.Run("unit_original_http_rejected", func(t *testing.T) {
		dir := t.TempDir()
		store := state.NewStore(dir)
		require.NoError(t, store.SaveUnit(&adapterkit.Unit{
			ID:    "svc/http",
			State: adapterkit.StateRecorded,
			Original: &adapterkit.OriginalSpec{
				Transport: adapterkit.OriginalTransportHTTP,
				BaseURL:   "http://127.0.0.1:8080",
			},
		}))
		out, err := profile.Run(context.Background(), profile.Input{
			UnitID:   "svc/http",
			Language: "python",
			Dir:      dir,
		})
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "http")
	})

	t.Run("secret_in_cmd_rejected", func(t *testing.T) {
		dir := t.TempDir()
		// Build synthetic AWS-style key prefix at runtime so static secret scanners stay clean.
		fakeKey := "AKIA" + "IOSFODNN7EXAMPLE"
		out, err := profile.Run(context.Background(), profile.Input{
			UnitID:   "py/sec",
			Language: "python",
			Dir:      dir,
			Cmd:      "python app.py --key=" + fakeKey,
		})
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "secret literal")
	})

	t.Run("python_nonzero_exit_fails_closed", func(t *testing.T) {
		pyName := findWorkingPython(t)
		dir := t.TempDir()
		require.NoError(t, os.WriteFile(filepath.Join(dir, "fail.py"), []byte("import sys\nsys.exit(7)\n"), 0644))
		out, err := profile.Run(context.Background(), profile.Input{
			UnitID:   "py/fail",
			Language: "python",
			Dir:      dir,
			Cmd:      pyName + " fail.py",
		})
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "failed")
	})

	t.Run("cwd_escape_rejected", func(t *testing.T) {
		dir := t.TempDir()
		out, err := profile.Run(context.Background(), profile.Input{
			UnitID:   "py/esc",
			Language: "python",
			Dir:      dir,
			Cmd:      "python app.py",
			Cwd:      "../../outside",
		})
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "..")
	})
}
