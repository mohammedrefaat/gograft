package ruby

import (
	"context"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"
)

// TestFramework identifies the Ruby test harness discovered in a repository.
type TestFramework string

const (
	TestFrameworkUnknown  TestFramework = "unknown"
	TestFrameworkRSpec    TestFramework = "rspec"
	TestFrameworkMinitest TestFramework = "minitest"
)

// TestSuite summarizes discovered Ruby test files and the recommended runner command.
type TestSuite struct {
	Framework TestFramework
	Files     []string
	Command   []string
}

// TestDiscoverer discovers RSpec (*_spec.rb) and Minitest (*_test.rb, test_*.rb) suites.
type TestDiscoverer struct{}

// NewTestDiscoverer creates a new Ruby TestDiscoverer.
func NewTestDiscoverer() *TestDiscoverer {
	return &TestDiscoverer{}
}

// Discover walks repoPath and returns the discovered Ruby test suite.
func (d *TestDiscoverer) Discover(_ context.Context, repoPath string) (*TestSuite, error) {
	var rspecFiles []string
	var minitestFiles []string

	err := filepath.WalkDir(repoPath, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			if path == repoPath {
				return nil
			}
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "tmp" {
				return filepath.SkipDir
			}
			return nil
		}
		name := entry.Name()
		if !strings.HasSuffix(name, ".rb") {
			return nil
		}
		if strings.HasSuffix(name, "_spec.rb") {
			rspecFiles = append(rspecFiles, name)
		} else if strings.HasSuffix(name, "_test.rb") || strings.HasPrefix(name, "test_") {
			minitestFiles = append(minitestFiles, name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Strings(rspecFiles)
	sort.Strings(minitestFiles)

	suite := &TestSuite{
		Framework: TestFrameworkUnknown,
	}
	switch {
	case len(rspecFiles) > 0:
		suite.Framework = TestFrameworkRSpec
		suite.Files = rspecFiles
		suite.Command = []string{"bundle", "exec", "rspec"}
	case len(minitestFiles) > 0:
		suite.Framework = TestFrameworkMinitest
		suite.Files = minitestFiles
		suite.Command = []string{"bundle", "exec", "rake", "test"}
	}

	return suite, nil
}
