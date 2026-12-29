package profile

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type recordingSandboxRunner struct {
	configs []sandbox.Config
}

func (r *recordingSandboxRunner) Run(_ context.Context, cfg sandbox.Config) (*sandbox.Result, error) {
	r.configs = append(r.configs, cfg)
	// Return a non-zero exit so profile stops cleanly right after inspecting cfg.
	return &sandbox.Result{ExitCode: 42, Stderr: "stopped by test"}, nil
}

func TestIsWithinDir(t *testing.T) {
	root := t.TempDir()
	subDir := filepath.Join(root, "real", "sub")
	require.NoError(t, os.MkdirAll(subDir, 0o755))
	filePath := filepath.Join(subDir, "hot.go")
	require.NoError(t, os.WriteFile(filePath, []byte("package sub\n"), 0o644))

	outsideDir := filepath.Join(root, "outside")
	require.NoError(t, os.MkdirAll(outsideDir, 0o755))
	outsideFile := filepath.Join(outsideDir, "other.go")
	require.NoError(t, os.WriteFile(outsideFile, []byte("package other\n"), 0o644))

	cases := []struct {
		name    string
		base    string
		target  string
		wantRel string
		wantOK  bool
	}{
		{
			name:    "empty base",
			base:    "",
			target:  filePath,
			wantRel: "",
			wantOK:  false,
		},
		{
			name:    "empty target",
			base:    subDir,
			target:  "",
			wantRel: "",
			wantOK:  false,
		},
		{
			name:    "direct child absolute",
			base:    subDir,
			target:  filePath,
			wantRel: "hot.go",
			wantOK:  true,
		},
		{
			name:    "nested child relative",
			base:    filepath.Join(root, "real"),
			target:  filepath.Join("sub", "hot.go"),
			wantRel: "sub/hot.go",
			wantOK:  true,
		},
		{
			name:    "outside directory",
			base:    subDir,
			target:  outsideFile,
			wantRel: "",
			wantOK:  false,
		},
		{
			name:    "synthetic non-existent inside",
			base:    filepath.Join(root, "missing"),
			target:  filepath.Join(root, "missing", "app.js"),
			wantRel: "app.js",
			wantOK:  true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rel, ok := isWithinDir(tc.base, tc.target)
			assert.Equal(t, tc.wantOK, ok)
			assert.Equal(t, tc.wantRel, rel)
		})
	}

	t.Run("symlinked base dir matches resolved target", func(t *testing.T) {
		linkBase := filepath.Join(root, "link")
		if err := os.Symlink(filepath.Join(root, "real"), linkBase); err != nil {
			t.Skipf("symlinks not supported in this environment: %v", err)
		}

		// Simulates macOS where t.TempDir() is /var/folders/... (symlink)
		// and Node/pprof report /private/var/folders/... (resolved).
		rel, ok := isWithinDir(linkBase, filePath)
		assert.True(t, ok)
		assert.Equal(t, "sub/hot.go", rel)

		// And the reverse direction.
		linkFile := filepath.Join(linkBase, "sub", "hot.go")
		rel, ok = isWithinDir(filepath.Join(root, "real"), linkFile)
		assert.True(t, ok)
		assert.Equal(t, "sub/hot.go", rel)
	})
}

func TestProfile_RunsThroughCoreSandboxConfig(t *testing.T) {
	t.Setenv("GOGRAFT_TEST_SECRET_ENV", "super-secret-value")

	dir := t.TempDir()
	store := state.NewStore(dir)
	require.NoError(t, store.SaveUnit(&adapterkit.Unit{
		ID:          "go/sbtest",
		PackagePath: "calc.go",
		State:       adapterkit.StateRecorded,
		Original: &adapterkit.OriginalSpec{
			Transport:    adapterkit.OriginalTransportCLI,
			Cmd:          []string{"go", "test", "."},
			EnvAllowlist: []string{"CUSTOM_ALLOWED_VAR"},
			AllowNetwork: false,
		},
	}))

	rec := &recordingSandboxRunner{}
	port := NewDefaultProfilePort(WithSandbox(rec))

	_, err := port.ProfileUnitWithOptions(context.Background(), RunOptions{
		Dir:      dir,
		UnitID:   "go/sbtest",
		Language: "go",
		Top:      5,
		Timeout:  10 * time.Second,
	})
	require.Error(t, err)
	require.Len(t, rec.configs, 1)

	cfg := rec.configs[0]
	assert.True(t, cfg.TempWorkingCopy, "profile must isolate execution in TempWorkingCopy")
	assert.True(t, cfg.RetainWorkingCopy, "profile must retain TempWorkingCopy to read output")
	assert.False(t, cfg.AllowNetwork, "AllowNetwork must default to false")
	assert.Equal(t, dir, cfg.WorkingDir)
	assert.Contains(t, cfg.EnvAllowlist, "CUSTOM_ALLOWED_VAR")
	assert.NotContains(t, cfg.EnvAllowlist, "GOGRAFT_TEST_SECRET_ENV")
	assert.Equal(t, 10*time.Second, cfg.Timeout)
}

func TestProfile_SandboxIsolatesEnvAndWorkspace(t *testing.T) {
	pyBin, err := findPythonBinary()
	if err != nil {
		t.Skipf("python runtime not installed on PATH: %v", err)
	}

	const secretEnv = "GOGRAFT_PROFILE_LEAK_CHECK"
	t.Setenv(secretEnv, "do-not-leak")

	dir := t.TempDir()
	script := `import os

def work():
    s = 0
    for i in range(50000):
        s += i
    return s

if os.environ.get("` + secretEnv + `"):
    raise RuntimeError("secret env leaked into profiled workload")

with open("mutated.txt", "w") as f:
    f.write("should not touch live workspace")

print(work())
`
	require.NoError(t, os.WriteFile(filepath.Join(dir, "iso.py"), []byte(script), 0o644))

	port := NewDefaultProfilePort()
	res, err := port.ProfileUnitWithOptions(context.Background(), RunOptions{
		Dir:      dir,
		UnitID:   "py/iso",
		Language: "python",
		Cmd:      filepath.ToSlash(pyBin) + " iso.py",
		Top:      5,
		Timeout:  30 * time.Second,
	})
	require.NoError(t, err)
	require.NotEmpty(t, res.Candidates)

	// Live workspace must remain untouched.
	_, statErr := os.Stat(filepath.Join(dir, "mutated.txt"))
	assert.True(t, os.IsNotExist(statErr), "profiled workload must not modify live workspace")
}

func TestPrepareGoProfileCommand_RejectsOutsideCPUProfile(t *testing.T) {
	workDir := t.TempDir()
	outsideDir := t.TempDir()
	outsideProf := filepath.Join(outsideDir, "escape.pprof")

	_, _, _, _, err := prepareGoProfileCommand([]string{"go", "test", "-cpuprofile=" + outsideProf, "."}, workDir, ".gograft-profile-default.pprof")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "must be within working directory")

	// Relative path inside workDir succeeds.
	_, args, rel, usedDefault, err := prepareGoProfileCommand([]string{"go", "test", "-cpuprofile=out.pprof", "."}, workDir, ".gograft-profile-default.pprof")
	require.NoError(t, err)
	assert.Equal(t, "out.pprof", rel)
	assert.False(t, usedDefault)
	assert.Contains(t, args, "-cpuprofile=out.pprof")

	// On Windows, verify volume mismatch is also rejected.
	if runtime.GOOS == "windows" {
		_, _, _, _, err = prepareGoProfileCommand([]string{"go", "test", "-cpuprofile", outsideProf, "."}, workDir, ".gograft-profile-default.pprof")
		require.Error(t, err)
	}
}

func TestLocateAndReadProfileFile_RejectsUnsafeFiles(t *testing.T) {
	workCopy := t.TempDir()
	outside := t.TempDir()

	// Valid regular file.
	validPath := filepath.Join(workCopy, "valid.cpuprofile")
	require.NoError(t, os.WriteFile(validPath, []byte(`{"nodes":[]}`), 0o600))
	found, err := locateProfileFile(workCopy, "valid.cpuprofile", false)
	require.NoError(t, err)
	assert.Equal(t, validPath, found)
	data, err := readRegularProfileFile(workCopy, found, 1024)
	require.NoError(t, err)
	assert.Equal(t, `{"nodes":[]}`, string(data))

	// Empty file rejected.
	emptyPath := filepath.Join(workCopy, "empty.pstats")
	require.NoError(t, os.WriteFile(emptyPath, nil, 0o600))
	_, err = locateProfileFile(workCopy, "empty.pstats", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "empty")

	// Oversized file rejected by read and copy helpers.
	bigPath := filepath.Join(workCopy, "big.pprof")
	require.NoError(t, os.WriteFile(bigPath, []byte("0123456789abcdef"), 0o600))
	_, err = readRegularProfileFile(workCopy, bigPath, 8)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maximum allowed size")
	err = copyFileTo(bigPath, filepath.Join(outside, "dst.pprof"), true, 8)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "maximum allowed size")

	// Symlink file pointing outside working copy rejected (direct lookup, walk, and copy).
	secretTarget := filepath.Join(outside, "secret.txt")
	require.NoError(t, os.WriteFile(secretTarget, []byte("TOP-SECRET"), 0o600))
	linkPath := filepath.Join(workCopy, "link.pstats")
	if err := os.Symlink(secretTarget, linkPath); err != nil {
		t.Skipf("symlinks not supported in this environment: %v", err)
	}

	_, err = locateProfileFile(workCopy, "link.pstats", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a regular file")

	_, err = locateProfileFile(workCopy, "link.pstats", true)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a regular file")

	_, err = readRegularProfileFile(workCopy, linkPath, 1024)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a regular file")

	err = copyFileTo(linkPath, filepath.Join(outside, "copied.pstats"), true, 1024)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not a regular file")

	// Symlinked intermediate directory escaping working copy rejected.
	linkDir := filepath.Join(workCopy, "escape_dir")
	require.NoError(t, os.Symlink(outside, linkDir))
	_, err = locateProfileFile(workCopy, "escape_dir/secret.txt", false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "escapes working copy")
}

type warningSandboxRunner struct{}

func (warningSandboxRunner) Run(_ context.Context, _ sandbox.Config) (*sandbox.Result, error) {
	return &sandbox.Result{
		ExitCode:      1,
		Stderr:        sandbox.BestEffortWarning + "\nboom details",
		IsolationMode: "best-effort",
		IsolationWarn: sandbox.BestEffortWarning,
	}, nil
}

func TestRunSandboxed_EmitsBestEffortWarningOnceAndStripsFromError(t *testing.T) {
	var warnBuf bytes.Buffer
	_, err := runSandboxed(context.Background(), warningSandboxRunner{}, &warnBuf, true, profilerExecOptions{
		workDir:      t.TempDir(),
		workspaceDir: t.TempDir(),
		allowNetwork: false,
		timeout:      5 * time.Second,
	}, "tool", nil, nil, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom details")
	assert.NotContains(t, err.Error(), sandbox.BestEffortWarning)
	assert.Equal(t, 1, strings.Count(warnBuf.String(), sandbox.BestEffortWarning))
}

func TestProfile_CwdSubdirFindsProfileAndMapsRelativePath(t *testing.T) {
	pyBin, err := findPythonBinary()
	if err != nil {
		t.Skipf("python runtime not installed on PATH: %v", err)
	}

	root := t.TempDir()
	subDir := filepath.Join(root, "sub")
	require.NoError(t, os.MkdirAll(subDir, 0o755))

	script := `def sub_hot_target(n):
    acc = 0
    for i in range(n):
        acc += (i * 13) % 89
    return acc

total = 0
for _ in range(10):
    total += sub_hot_target(30000)
print(total)
`
	require.NoError(t, os.WriteFile(filepath.Join(subDir, "subwork.py"), []byte(script), 0o644))

	var warnBuf bytes.Buffer
	port := NewDefaultProfilePort(WithWarningWriter(&warnBuf))
	res, err := port.ProfileUnitWithOptions(context.Background(), RunOptions{
		Dir:      root,
		UnitID:   "py/sub",
		Language: "python",
		Cmd:      filepath.ToSlash(pyBin) + " subwork.py",
		Cwd:      "sub",
		Top:      10,
		Timeout:  30 * time.Second,
	})
	require.NoError(t, err)
	require.NotEmpty(t, res.Candidates)

	found := false
	for _, c := range res.Candidates {
		if c.FunctionName == "sub_hot_target" {
			found = true
			assert.Equal(t, "sub/subwork.py", c.File)
		}
	}
	assert.True(t, found, "expected sub_hot_target in candidates: %+v", res.Candidates)
}
