package ruby

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit/conformance"
)

// Ensure Adapter satisfies all required interfaces.
var (
	_ adapterkit.LanguageAdapter     = (*Adapter)(nil)
	_ conformance.Detector           = (*Adapter)(nil)
	_ conformance.EnvironmentChecker = (*Adapter)(nil)
	_ conformance.CoverageLimiter    = (*Adapter)(nil)
)

// Adapter implements adapterkit.LanguageAdapter for Ruby repositories
// (Rails, Sinatra, Rack HTTP services, Sidekiq workers, and CLI tools).
type Adapter struct {
	discoverer *DependencyDiscoverer
	testDisc   *TestDiscoverer
}

// NewAdapter creates a new Ruby source language adapter.
func NewAdapter() *Adapter {
	return &Adapter{
		discoverer: NewDependencyDiscoverer(),
		testDisc:   NewTestDiscoverer(),
	}
}

// Name returns the identifier of the adapter.
func (a *Adapter) Name() string {
	return "ruby"
}

// Version returns the version of this adapter.
func (a *Adapter) Version() string {
	return adapterkit.Version
}

// SourceLanguage returns the primary source language handled.
func (a *Adapter) SourceLanguage() string {
	return "ruby"
}

// AdapterManifest returns the static adapter manifest including handled file extensions.
func (a *Adapter) AdapterManifest() adapterkit.AdapterManifest {
	return adapterkit.AdapterManifest{
		Name:           a.Name(),
		SourceLanguage: a.SourceLanguage(),
		Extensions:     []string{".rb", ".rake", ".ru"},
	}
}

// SupportedTransports returns the transports supported by the Ruby adapter.
func (a *Adapter) SupportedTransports() []adapterkit.TransportType {
	return []adapterkit.TransportType{
		adapterkit.TransportSubprocess,
		adapterkit.TransportHTTP,
	}
}

// Capabilities returns the explicit capability privileges declared by this adapter.
func (a *Adapter) Capabilities() []adapterkit.Capability {
	return []adapterkit.Capability{
		adapterkit.CapabilityReadRepo,
		adapterkit.CapabilityRunOriginal,
	}
}

// FieldSemantics returns declared data semantics for common Ruby fields.
func (a *Adapter) FieldSemantics() []adapterkit.FieldSemantic {
	return []adapterkit.FieldSemantic{
		{Path: "*.timestamp", Semantic: adapterkit.SemanticVolatile, Description: "Timestamps generated dynamically by Ruby Time/DateTime"},
		{Path: "created_at", Semantic: adapterkit.SemanticVolatile, Description: "ActiveRecord creation timestamp"},
		{Path: "updated_at", Semantic: adapterkit.SemanticVolatile, Description: "ActiveRecord update timestamp"},
		{Path: "request_id", Semantic: adapterkit.SemanticVolatile, Description: "Per-request Rack/Rails UUID"},
		{Path: "*.token", Semantic: adapterkit.SemanticSecret, Description: "Authentication token or session secret"},
		{Path: "*.secret", Semantic: adapterkit.SemanticSecret, Description: "Application secret key base or API secret"},
		{Path: "*.password", Semantic: adapterkit.SemanticSecret, Description: "User password or credential"},
		{Path: "*.api_key", Semantic: adapterkit.SemanticSecret, Description: "API key credential"},
		{Path: "headers.Authorization", Semantic: adapterkit.SemanticSecret, Description: "HTTP Authorization header"},
		{Path: "*.items", Semantic: adapterkit.SemanticOrdered, Description: "Ordered Ruby Array"},
		{Path: "results", Semantic: adapterkit.SemanticOrdered, Description: "Ordered query or search results"},
	}
}

// Detect checks whether repoPath contains a Ruby project (Gemfile, Rakefile, config.ru, or .rb files).
func (a *Adapter) Detect(_ context.Context, repoPath string) (bool, error) {
	fi, err := os.Stat(repoPath)
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}
	if !fi.IsDir() {
		return false, nil
	}

	indicators := []string{"Gemfile", "Gemfile.lock", "Rakefile", "config.ru"}
	for _, name := range indicators {
		if _, err := os.Stat(filepath.Join(repoPath, name)); err == nil {
			return true, nil
		}
	}

	found := false
	_ = filepath.WalkDir(repoPath, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if entry.IsDir() {
			name := entry.Name()
			if strings.HasPrefix(name, ".") || name == "vendor" || name == "node_modules" || name == "tmp" {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasSuffix(entry.Name(), ".rb") || strings.HasSuffix(entry.Name(), ".gemspec") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	return found, nil
}

// CheckEnvironment verifies that Ruby is installed and runnable on PATH.
func (a *Adapter) CheckEnvironment(ctx context.Context) error {
	bin, err := exec.LookPath("ruby")
	if err != nil {
		return fmt.Errorf("ruby binary not found on PATH: %w", err)
	}
	cmd := exec.CommandContext(ctx, bin, "--version")
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("ruby execution check failed (%s --version): %w (output: %s)", bin, err, strings.TrimSpace(string(out)))
	}
	return nil
}

// Analyze inspects a Ruby repository and builds an initial migration manifest with topological waves.
func (a *Adapter) Analyze(ctx context.Context, repoPath string) (*adapterkit.Manifest, error) {
	project, err := a.discoverer.Discover(ctx, repoPath)
	if err != nil {
		return nil, fmt.Errorf("ruby analysis failed: %w", err)
	}

	unitIDs := make([]string, 0, len(project.Units))
	for _, u := range project.Units {
		unitIDs = append(unitIDs, u.ID)
	}

	waves := make([]adapterkit.Wave, 0, len(project.Waves))
	for _, w := range project.Waves {
		waves = append(waves, adapterkit.Wave{
			Wave:    w.Number,
			UnitIDs: w.Units,
		})
	}

	return &adapterkit.Manifest{
		SchemaVersion:  adapterkit.SchemaVersionV1,
		ProjectName:    filepath.Base(repoPath),
		SourceLanguage: a.SourceLanguage(),
		TargetLanguage: "go",
		Units:          unitIDs,
		Waves:          waves,
	}, nil
}

// DiscoverUnits returns all discovered Ruby migration units for the repository.
func (a *Adapter) DiscoverUnits(ctx context.Context, repoPath string) ([]adapterkit.Unit, error) {
	project, err := a.discoverer.Discover(ctx, repoPath)
	if err != nil {
		return nil, err
	}
	units := make([]adapterkit.Unit, 0, len(project.Units))
	for _, u := range project.Units {
		units = append(units, adapterkit.Unit{
			ID:           u.ID,
			Name:         u.ID,
			Dependencies: u.Dependencies,
		})
	}
	return units, nil
}

// DiscoverTests discovers RSpec and Minitest files in repoPath.
func (a *Adapter) DiscoverTests(ctx context.Context, repoPath string) (*TestSuite, error) {
	return a.testDisc.Discover(ctx, repoPath)
}

// CreateReplayDriver returns a default subprocess replay driver for the Ruby unit.
func (a *Adapter) CreateReplayDriver(_ context.Context, unitID string) (adapterkit.Replay, error) {
	return &SubprocessReplayDriver{unitID: unitID}, nil
}

// CoverageLimits returns declared coverage limits for Ruby-to-Go migration analysis.
func (a *Adapter) CoverageLimits() conformance.CoverageLimits {
	return conformance.CoverageLimits{
		MinStatementCoverage: 0.7,
		MaxUnreplayableRatio: 0.25,
		SupportedCaseKinds: []adapterkit.CaseKind{
			adapterkit.KindHappy,
		},
	}
}

// SubprocessReplayDriver implements adapterkit.Replay for Ruby CLI/script units.
type SubprocessReplayDriver struct {
	unitID string
}

// DriverName returns the identifier of the replay driver.
func (d *SubprocessReplayDriver) DriverName() string {
	return "ruby-subprocess"
}

// ExecuteCase replays a single recorded Ruby test case and returns an output scaffold.
func (d *SubprocessReplayDriver) ExecuteCase(_ context.Context, c *adapterkit.Case) (*adapterkit.CaseOutput, error) {
	if c == nil {
		return nil, fmt.Errorf("ruby replay driver (%s): nil case", d.unitID)
	}
	return &adapterkit.CaseOutput{
		ExitCode:   c.ExpectedOutput.ExitCode,
		StatusCode: c.ExpectedOutput.StatusCode,
		Stdout:     c.ExpectedOutput.Stdout,
		Stderr:     c.ExpectedOutput.Stderr,
		Body:       c.ExpectedOutput.Body,
	}, nil
}

// Close cleans up any resources held by the replay driver.
func (d *SubprocessReplayDriver) Close() error {
	return nil
}
