package ruby

import (
	"bufio"
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Framework identifies detected Ruby web or worker frameworks.
type Framework string

const (
	FrameworkUnknown Framework = "unknown"
	FrameworkRails   Framework = "rails"
	FrameworkSinatra Framework = "sinatra"
	FrameworkRack    Framework = "rack"
	FrameworkSidekiq Framework = "sidekiq"
)

// RubyUnit represents a logical Ruby file/module migration unit.
type RubyUnit struct {
	ID           string
	Path         string
	Dependencies []string
	Framework    Framework
}

// Wave groups independent Ruby units by topological dependency order.
type Wave struct {
	Number int
	Units  []string
}

// Project describes the discovered Ruby codebase structure and waves.
type Project struct {
	Framework Framework
	Gems      []string
	Units     []RubyUnit
	Waves     []Wave
}

// DependencyDiscoverer inspects Bundler manifests and require/require_relative edges.
type DependencyDiscoverer struct{}

// NewDependencyDiscoverer creates a new Ruby DependencyDiscoverer.
func NewDependencyDiscoverer() *DependencyDiscoverer {
	return &DependencyDiscoverer{}
}

var (
	requireRelRe = regexp.MustCompile(`^\s*require_relative(?:\s*\(\s*|\s+)["']([^"']+)["']`)
	gemDeclRe    = regexp.MustCompile(`^\s*gem(?:\s*\(\s*|\s+)["']([^"']+)["']`)
)

// Discover walks repoPath, parses Gemfile dependencies, detects frameworks,
// extracts require_relative edges, and computes deterministic topological waves.
func (d *DependencyDiscoverer) Discover(_ context.Context, repoPath string) (*Project, error) {
	absRoot, err := filepath.Abs(repoPath)
	if err != nil {
		return nil, fmt.Errorf("resolve ruby repo path %q: %w", repoPath, err)
	}

	gems := parseGemfile(filepath.Join(absRoot, "Gemfile"))
	fw := detectFramework(absRoot, gems)

	unitsByID := make(map[string]RubyUnit)
	pathToID := make(map[string]string)

	err = filepath.WalkDir(absRoot, func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "tmp" || name == "log" || name == "spec" || name == "test" {
				if path != absRoot {
					return filepath.SkipDir
				}
			}
			return nil
		}
		if !strings.HasSuffix(entry.Name(), ".rb") {
			return nil
		}
		rel, err := filepath.Rel(absRoot, path)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		id := strings.TrimSuffix(rel, ".rb")
		pathToID[rel] = id
		unitsByID[id] = RubyUnit{
			ID:        id,
			Path:      rel,
			Framework: fw,
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("walk ruby repo %s: %w", absRoot, err)
	}

	// Parse require_relative dependencies between discovered local units.
	for id, u := range unitsByID {
		deps := parseRequireRelative(filepath.Join(absRoot, filepath.FromSlash(u.Path)), absRoot, pathToID)
		sort.Strings(deps)
		u.Dependencies = deps
		unitsByID[id] = u
	}

	ids := make([]string, 0, len(unitsByID))
	for id := range unitsByID {
		ids = append(ids, id)
	}
	sort.Strings(ids)

	units := make([]RubyUnit, 0, len(ids))
	for _, id := range ids {
		units = append(units, unitsByID[id])
	}

	waves := computeWaves(units)

	return &Project{
		Framework: fw,
		Gems:      gems,
		Units:     units,
		Waves:     waves,
	}, nil
}

func parseGemfile(gemfilePath string) []string {
	f, err := os.Open(gemfilePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	seen := make(map[string]bool)
	var gems []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := scanner.Text()
		if matches := gemDeclRe.FindStringSubmatch(line); len(matches) == 2 {
			name := strings.TrimSpace(matches[1])
			if name != "" && !seen[name] {
				seen[name] = true
				gems = append(gems, name)
			}
		}
	}
	sort.Strings(gems)
	return gems
}

func detectFramework(root string, gems []string) Framework {
	gemSet := make(map[string]bool, len(gems))
	for _, g := range gems {
		gemSet[strings.ToLower(g)] = true
	}
	switch {
	case gemSet["rails"]:
		return FrameworkRails
	case gemSet["sinatra"]:
		return FrameworkSinatra
	case gemSet["sidekiq"]:
		return FrameworkSidekiq
	case gemSet["rack"]:
		return FrameworkRack
	}
	if _, err := os.Stat(filepath.Join(root, "config.ru")); err == nil {
		return FrameworkRack
	}
	if _, err := os.Stat(filepath.Join(root, "config", "application.rb")); err == nil {
		return FrameworkRails
	}
	return FrameworkUnknown
}

func parseRequireRelative(filePath, root string, pathToID map[string]string) []string {
	f, err := os.Open(filePath)
	if err != nil {
		return nil
	}
	defer f.Close()

	dir := filepath.Dir(filePath)
	seen := make(map[string]bool)
	var deps []string
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		matches := requireRelRe.FindStringSubmatch(scanner.Text())
		if len(matches) < 2 {
			continue
		}
		target := matches[1]
		if !strings.HasSuffix(target, ".rb") {
			target += ".rb"
		}
		absTarget := filepath.Clean(filepath.Join(dir, target))
		rel, err := filepath.Rel(root, absTarget)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if depID, ok := pathToID[rel]; ok && !seen[depID] {
			seen[depID] = true
			deps = append(deps, depID)
		}
	}
	return deps
}

// computeWaves assigns units into deterministic topological waves (handling cycles gracefully).
func computeWaves(units []RubyUnit) []Wave {
	remaining := make(map[string]RubyUnit, len(units))
	for _, u := range units {
		remaining[u.ID] = u
	}

	placed := make(map[string]bool, len(units))
	var waves []Wave
	waveNum := 0

	for len(remaining) > 0 {
		var ready []string
		for id, u := range remaining {
			allDone := true
			for _, dep := range u.Dependencies {
				if dep == id {
					continue
				}
				if _, stillLeft := remaining[dep]; stillLeft && !placed[dep] {
					allDone = false
					break
				}
			}
			if allDone {
				ready = append(ready, id)
			}
		}

		// Cycle fallback: pick lexicographically smallest remaining unit.
		if len(ready) == 0 {
			for id := range remaining {
				ready = append(ready, id)
			}
			sort.Strings(ready)
			ready = ready[:1]
		} else {
			sort.Strings(ready)
		}

		for _, id := range ready {
			placed[id] = true
			delete(remaining, id)
		}
		waves = append(waves, Wave{Number: waveNum, Units: ready})
		waveNum++
	}

	return waves
}
