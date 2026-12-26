package gitutil_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/gitutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %s failed: %s", strings.Join(args, " "), string(out))
	return strings.TrimSpace(string(out))
}

func initCleanRepo(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	runGit(t, dir, "init")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o600))
	runGit(t, dir, "add", "main.go")
	runGit(t, dir, "-c", "user.name=Test", "-c", "user.email=test@example.com", "commit", "-m", "initial")
	sha := runGit(t, dir, "rev-parse", "HEAD")
	return dir, sha
}

func TestIsValidCommitSHA(t *testing.T) {
	tests := []struct {
		name string
		sha  string
		want bool
	}{
		{name: "valid_lower", sha: "0123456789abcdef0123456789abcdef01234567", want: true},
		{name: "valid_upper", sha: "0123456789ABCDEF0123456789ABCDEF01234567", want: true},
		{name: "empty", sha: "", want: false},
		{name: "zero_sha", sha: gitutil.ZeroCommitSHA, want: false},
		{name: "short_sha", sha: "deadbeef", want: false},
		{name: "too_long", sha: "0123456789abcdef0123456789abcdef012345678", want: false},
		{name: "non_hex", sha: "zzzz456789abcdef0123456789abcdef01234567", want: false},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, gitutil.IsValidCommitSHA(tc.sha))
		})
	}
}

func TestResolveCommitSHA(t *testing.T) {
	ctx := context.Background()

	t.Run("non_git_dir_fails", func(t *testing.T) {
		dir := t.TempDir()
		sha, err := gitutil.ResolveCommitSHA(ctx, dir)
		require.Error(t, err)
		assert.Empty(t, sha)
		assert.Contains(t, err.Error(), "resolve HEAD")
	})

	t.Run("unborn_repo_fails", func(t *testing.T) {
		dir := t.TempDir()
		runGit(t, dir, "init")
		sha, err := gitutil.ResolveCommitSHA(ctx, dir)
		require.Error(t, err)
		assert.Empty(t, sha)
		assert.Contains(t, err.Error(), "resolve HEAD")
	})

	t.Run("valid_repo_returns_real_sha", func(t *testing.T) {
		dir, wantSHA := initCleanRepo(t)
		sha, err := gitutil.ResolveCommitSHA(ctx, dir)
		require.NoError(t, err)
		assert.Equal(t, wantSHA, sha)
		assert.NotEqual(t, gitutil.ZeroCommitSHA, sha)
	})
}

func TestRequireCleanTree(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name    string
		setup   func(t *testing.T) string
		wantErr string
	}{
		{
			name: "clean_repo_passes",
			setup: func(t *testing.T) string {
				dir, _ := initCleanRepo(t)
				return dir
			},
		},
		{
			name: "runtime_gograft_dir_ignored",
			setup: func(t *testing.T) string {
				dir, _ := initCleanRepo(t)
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".gograft", "evidence"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".gograft", "evidence", "ev.json"), []byte("{}"), 0o600))
				require.NoError(t, os.MkdirAll(filepath.Join(dir, ".gograft", "reports"), 0o755))
				require.NoError(t, os.WriteFile(filepath.Join(dir, ".gograft", "reports", "rep.json"), []byte("{}"), 0o600))
				return dir
			},
		},
		{
			name: "modified_tracked_file_refused",
			setup: func(t *testing.T) string {
				dir, _ := initCleanRepo(t)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main // edited\n"), 0o600))
				return dir
			},
			wantErr: "working tree must be clean",
		},
		{
			name: "staged_file_refused",
			setup: func(t *testing.T) string {
				dir, _ := initCleanRepo(t)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "new.go"), []byte("package main\n"), 0o600))
				runGit(t, dir, "add", "new.go")
				return dir
			},
			wantErr: "working tree must be clean",
		},
		{
			name: "untracked_non_gograft_file_refused",
			setup: func(t *testing.T) string {
				dir, _ := initCleanRepo(t)
				require.NoError(t, os.WriteFile(filepath.Join(dir, "untracked.go"), []byte("package main\n"), 0o600))
				return dir
			},
			wantErr: "working tree must be clean",
		},
		{
			name: "non_git_dir_refused",
			setup: func(t *testing.T) string {
				return t.TempDir()
			},
			wantErr: "check working tree",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := tc.setup(t)
			err := gitutil.RequireCleanTree(ctx, dir)
			if tc.wantErr != "" {
				require.ErrorContains(t, err, tc.wantErr)
				return
			}
			require.NoError(t, err)
		})
	}
}
