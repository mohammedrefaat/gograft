package profile

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
