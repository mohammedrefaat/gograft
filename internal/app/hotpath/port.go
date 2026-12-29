package hotpath

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mohammedrefaat/gograft/internal/app/bench"
	"github.com/mohammedrefaat/gograft/internal/app/diff"
	"github.com/mohammedrefaat/gograft/internal/app/fuzz"
	"github.com/mohammedrefaat/gograft/internal/app/gate"
	"github.com/mohammedrefaat/gograft/internal/app/profile"
	"github.com/mohammedrefaat/gograft/internal/bridge"
	"github.com/mohammedrefaat/gograft/internal/gitutil"
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// ErrNotSupported indicates a hot-path pipeline step is not implemented in `gograft go`.
var ErrNotSupported = errors.New("not supported in 'gograft go'")

// PipelineState stores hot-path resumability metadata separately from durable unit state.
type PipelineState struct {
	Function string            `json:"function,omitempty"`
	Steps    map[string]string `json:"steps,omitempty"`
}

// HotpathPort abstracts environmental interactions for the hot-path porting pipeline.
type HotpathPort interface {
	DetectOrSelectFunction(ctx context.Context, dir, unitID, requestedFn string) (string, error)
	EnsureCases(ctx context.Context, dir, unitID, function string) (int, error)
	ScaffoldBridge(ctx context.Context, dir, unitID, function string) ([]string, error)
	CheckImplementation(ctx context.Context, dir, unitID string) (bool, string, error)
	ReplayAndDiff(ctx context.Context, dir, unitID string, opts VerifyOptions) (bool, string, error)
	FuzzAndBench(ctx context.Context, dir, unitID string, opts VerifyOptions) (bool, string, error)
	RunGate(ctx context.Context, dir, unitID string, opts VerifyOptions) (bool, string, error)
	EnableShadow(ctx context.Context, dir, unitID string) error
	GetUnit(dir, unitID string) (*adapterkit.Unit, error)
	TransitionUnit(dir, unitID string, target adapterkit.UnitState, opts state.TransitionOptions) (*adapterkit.Unit, error)
	LoadPipelineState(dir, unitID string) (*PipelineState, error)
	SavePipelineState(dir, unitID string, ps *PipelineState) error
}

// DefaultHotpathPort implements HotpathPort using the workspace filesystem and state machine.
type DefaultHotpathPort struct{}

// NewDefaultHotpathPort creates a new DefaultHotpathPort.
func NewDefaultHotpathPort() *DefaultHotpathPort {
	return &DefaultHotpathPort{}
}

// NewDefaultHotpathPortWithSandbox creates a DefaultHotpathPort.
// Retained for signature compatibility while verification steps fail closed.
func NewDefaultHotpathPortWithSandbox(_ sandbox.Runner) *DefaultHotpathPort {
	return &DefaultHotpathPort{}
}

func (p *DefaultHotpathPort) DetectOrSelectFunction(ctx context.Context, dir, unitID, requestedFn string) (string, error) {
	if requestedFn != "" {
		return requestedFn, nil
	}

	profileUC := profile.New(nil)
	out, err := profileUC.Run(ctx, profile.Input{
		UnitID: unitID,
		Dir:    dir,
		Top:    5,
	})
	if err == nil && len(out.Candidates) > 0 {
		return out.Candidates[0].FunctionName, nil
	}

	// Fallback to function named after last segment of unit ID
	parts := strings.Split(unitID, "/")
	return parts[len(parts)-1], nil
}

func ensureContainedPath(baseDir, targetPath string) error {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return err
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return err
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil {
		return err
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("path %q escapes base directory %q", targetPath, baseDir)
	}
	return nil
}

func (p *DefaultHotpathPort) EnsureCases(_ context.Context, dir, unitID, _ string) (int, error) {
	casesDir := filepath.Join(dir, ".gograft", "cases")
	casesPath := filepath.Join(casesDir, filepath.FromSlash(unitID)+".jsonl")
	if err := ensureContainedPath(casesDir, casesPath); err != nil {
		return 0, fmt.Errorf("invalid unit ID %q for cases path: %w", unitID, err)
	}

	f, err := os.Open(casesPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return 0, fmt.Errorf("no recorded cases found for unit %q at %s; run 'gograft record --unit %s' first", unitID, casesPath, unitID)
		}
		return 0, fmt.Errorf("failed to open recorded cases for unit %q at %s: %w", unitID, casesPath, err)
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	count := 0
	for scanner.Scan() {
		if strings.TrimSpace(scanner.Text()) != "" {
			count++
		}
	}
	if err := scanner.Err(); err != nil {
		return 0, fmt.Errorf("failed to read recorded cases for unit %q: %w", unitID, err)
	}
	if count == 0 {
		return 0, fmt.Errorf("no recorded cases found for unit %q in %s (file is empty); run 'gograft record --unit %s' first", unitID, casesPath, unitID)
	}
	return count, nil
}

func (p *DefaultHotpathPort) ScaffoldBridge(ctx context.Context, dir, unitID, function string) ([]string, error) {
	outDir := filepath.Join(dir, "bridges", filepath.FromSlash(unitID))
	manifestPath := filepath.Join(outDir, "bridge.yaml")

	var m *bridge.Manifest
	if _, err := os.Stat(manifestPath); err == nil {
		m, _ = bridge.LoadManifest(manifestPath)
	}

	if m == nil {
		cleanService := strings.ReplaceAll(strings.ReplaceAll(unitID, "/", "-"), "_", "-")
		m = &bridge.Manifest{
			Version: "v1alpha1",
			Unit:    unitID,
			Service: cleanService + "-bridge",
			Transport: bridge.TransportConfig{
				Default: "stdio",
			},
			Functions: []bridge.Function{
				{
					Name:        function,
					Description: fmt.Sprintf("Hot-path ported function %s", function),
					Idempotent:  true,
					TimeoutMS:   2000,
					Params: []bridge.Param{
						{Name: "input", Type: "object", Required: true},
					},
					Returns: bridge.ReturnsConfig{
						Type: "object",
					},
				},
			},
		}
		if err := os.MkdirAll(outDir, 0755); err != nil {
			return nil, err
		}
		if err := bridge.SaveManifest(manifestPath, m); err != nil {
			return nil, err
		}
	}

	gen := bridge.NewGenerator()
	res, err := gen.Generate(m, outDir)
	if err != nil {
		return nil, err
	}
	return res.GeneratedFiles, nil
}

func (p *DefaultHotpathPort) CheckImplementation(_ context.Context, dir, unitID string) (bool, string, error) {
	implPath := filepath.Join(dir, "bridges", filepath.FromSlash(unitID), "handlers_impl.go")
	data, err := os.ReadFile(implPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, fmt.Sprintf("%s not found", implPath), nil
		}
		return false, "", err
	}

	content := string(data)
	// If any handler still returns ErrNotPorted or contains the TODO(port) stub, implementation is pending
	if strings.Contains(content, "return nil, ErrNotPorted") || strings.Contains(content, "TODO(port)") {
		return false, "handlers_impl.go still returns ErrNotPorted; developer Go implementation needed", nil
	}

	return true, "developer Go implementation detected", nil
}

// redactText redacts any detected secrets before summaries or errors leave hotpath.
// Fails closed if redaction returns an error.
func redactText(s string) string {
	if s == "" {
		return ""
	}
	redacted, _, err := redactor.New().RedactString(s)
	if err != nil {
		return "[redacted: redaction error]"
	}
	return redacted
}

func (p *DefaultHotpathPort) ReplayAndDiff(ctx context.Context, dir, unitID string, opts VerifyOptions) (bool, string, error) {
	if strings.TrimSpace(opts.Target) == "" {
		return false, "", fmt.Errorf("target is required for replay/diff (pass --target <url|bin>, or run 'gograft replay --unit %s')", unitID)
	}

	out, err := diff.New(nil).Run(ctx, diff.Input{
		UnitID:       unitID,
		Target:       opts.Target,
		Mode:         opts.Mode,
		Dir:          dir,
		AllowNetwork: opts.AllowNetwork,
	})
	if err != nil {
		msg := redactText(err.Error())
		return false, "", fmt.Errorf("%s", msg)
	}
	if out == nil {
		return false, "", fmt.Errorf("replay/diff returned empty result for unit %q", unitID)
	}

	summary := redactText(out.Summary)
	if out.TotalCases == 0 {
		if summary == "" {
			summary = fmt.Sprintf("FAIL: 0/0 cases evaluated for unit %q (zero cases is a failure)", unitID)
		}
		return false, summary, fmt.Errorf("%s", summary)
	}
	if !out.Passed || out.MismatchedCases > 0 || len(out.Mismatches) > 0 {
		if summary == "" {
			summary = fmt.Sprintf("FAIL: %d/%d cases mismatched for unit %q", out.MismatchedCases, out.TotalCases, unitID)
		}
		if len(out.Mismatches) > 0 {
			first := out.Mismatches[0]
			detail := redactText(first.Message)
			if detail == "" {
				detail = redactText(first.Error)
			}
			if detail != "" {
				summary = fmt.Sprintf("%s (first mismatch %s: %s)", summary, first.CaseID, detail)
			} else {
				summary = fmt.Sprintf("%s (first mismatch %s)", summary, first.CaseID)
			}
		}
		return false, summary, fmt.Errorf("%s", summary)
	}

	return true, summary, nil
}

func (p *DefaultHotpathPort) FuzzAndBench(ctx context.Context, dir, unitID string, opts VerifyOptions) (bool, string, error) {
	if strings.TrimSpace(opts.Target) == "" {
		return false, "", fmt.Errorf("target is required for fuzz/bench (pass --target <url|bin>, or run 'gograft fuzz --unit %s' and 'gograft bench --unit %s')", unitID, unitID)
	}

	fuzzOut, err := fuzz.New(nil).Run(ctx, fuzz.Input{
		UnitID:       unitID,
		Target:       opts.Target,
		Dir:          dir,
		OriginalCmd:  opts.OriginalCmd,
		OriginalURL:  opts.OriginalURL,
		OriginalCwd:  opts.OriginalCwd,
		EnvAllowlist: append([]string(nil), opts.EnvAllowlist...),
		AllowNetwork: opts.AllowNetwork,
	})
	if err != nil {
		msg := redactText(err.Error())
		return false, "", fmt.Errorf("differential fuzz failed: %s", msg)
	}
	if fuzzOut == nil {
		return false, "", fmt.Errorf("differential fuzz returned empty result for unit %q", unitID)
	}
	fuzzSummary := redactText(fuzzOut.Summary)
	if !fuzzOut.Passed || fuzzOut.DivergencesCount > 0 {
		if fuzzSummary == "" {
			fuzzSummary = fmt.Sprintf("FAIL: differential fuzz detected %d divergence(s) for unit %q", fuzzOut.DivergencesCount, unitID)
		}
		return false, fuzzSummary, fmt.Errorf("%s", fuzzSummary)
	}

	benchOut, err := bench.New(nil).Run(ctx, bench.Input{
		UnitID:       unitID,
		Target:       opts.Target,
		Dir:          dir,
		OriginalCmd:  opts.OriginalCmd,
		OriginalURL:  opts.OriginalURL,
		OriginalCwd:  opts.OriginalCwd,
		EnvAllowlist: append([]string(nil), opts.EnvAllowlist...),
		AllowNetwork: opts.AllowNetwork,
	})
	if err != nil {
		msg := redactText(err.Error())
		return false, fuzzSummary, fmt.Errorf("benchmark failed: %s", msg)
	}
	if benchOut == nil {
		return false, fuzzSummary, fmt.Errorf("benchmark returned empty result for unit %q", unitID)
	}
	benchSummary := redactText(benchOut.Summary)
	return true, redactText(fmt.Sprintf("%s; %s", fuzzSummary, benchSummary)), nil
}

func (p *DefaultHotpathPort) RunGate(ctx context.Context, dir, unitID string, opts VerifyOptions) (gatePassed bool, summary string, err error) {
	if strings.TrimSpace(opts.Target) == "" {
		return false, "", fmt.Errorf("target is required for quality gate (pass --target <url|bin>, or run 'gograft gate --unit %s')", unitID)
	}

	if err := gitutil.RequireCleanTree(ctx, dir); err != nil {
		return false, "", fmt.Errorf("%s", redactText(err.Error()))
	}
	commitSHA, err := gitutil.ResolveCommitSHA(ctx, dir)
	if err != nil {
		return false, "", fmt.Errorf("%s", redactText(err.Error()))
	}

	store := state.NewStore(dir)
	unit, err := store.GetUnit(unitID)
	if err != nil {
		return false, "", fmt.Errorf("failed to load unit %q for gate: %s", unitID, redactText(err.Error()))
	}

	if unit.Metadata == nil {
		unit.Metadata = make(map[string]any)
	}
	prevTarget, hadPrevTarget := unit.Metadata["target"]
	prevMode, hadPrevMode := unit.Metadata["comparison_mode"]
	unit.Metadata["target"] = opts.Target
	if opts.Mode != "" {
		unit.Metadata["comparison_mode"] = opts.Mode
	}
	if err := store.SaveUnit(unit); err != nil {
		return false, "", fmt.Errorf("failed to persist target metadata for gate: %s", redactText(err.Error()))
	}
	defer func() {
		if gatePassed {
			return
		}
		if hadPrevTarget {
			unit.Metadata["target"] = prevTarget
		} else {
			delete(unit.Metadata, "target")
		}
		if opts.Mode != "" {
			if hadPrevMode {
				unit.Metadata["comparison_mode"] = prevMode
			} else {
				delete(unit.Metadata, "comparison_mode")
			}
		}
		_ = store.SaveUnit(unit)
	}()

	profileName := string(adapterkit.ProfileFull)
	if unit.EvidenceProfile != "" {
		profileName = string(unit.EvidenceProfile)
	}

	gateOut, err := gate.New(gate.NewDefaultGatePort(unitID)).Run(ctx, gate.Input{
		UnitID:  unitID,
		Profile: profileName,
		Dir:     dir,
	})
	if err != nil {
		return false, "", fmt.Errorf("%s", redactText(err.Error()))
	}
	if gateOut == nil {
		return false, "", fmt.Errorf("quality gate returned empty result for unit %q", unitID)
	}

	summary = redactText(gateOut.Summary)
	if !gateOut.Passed {
		if summary == "" {
			summary = fmt.Sprintf("quality gate failed for unit %q", unitID)
		}
		return false, summary, fmt.Errorf("%s", summary)
	}
	if !gitutil.IsValidCommitSHA(gateOut.CommitSHA) {
		return false, summary, fmt.Errorf("quality gate returned invalid commit SHA %q", gateOut.CommitSHA)
	}
	if gateOut.CommitSHA != commitSHA {
		return false, summary, fmt.Errorf("quality gate commit SHA %q does not match HEAD %q", gateOut.CommitSHA, commitSHA)
	}
	if !gateOut.EvidenceSaved {
		return false, summary, fmt.Errorf("quality gate passed checks but failed to save commit-tied evidence for unit %q", unitID)
	}

	shortSHA := gateOut.CommitSHA
	if len(shortSHA) > 12 {
		shortSHA = shortSHA[:12]
	}
	summary = redactText(fmt.Sprintf("%s (commit %s, profile %s, profile_version %s)", gateOut.Summary, shortSHA, gateOut.Profile, adapterkit.CurrentProfileVersion))
	return true, summary, nil
}

func (p *DefaultHotpathPort) EnableShadow(_ context.Context, _, unitID string) error {
	return fmt.Errorf("%w: shadow activation step is unimplemented; run 'gograft shadow --unit %s' instead", ErrNotSupported, unitID)
}

func (p *DefaultHotpathPort) GetUnit(dir, unitID string) (*adapterkit.Unit, error) {
	store := state.NewStore(dir)
	unit, err := store.GetUnit(unitID)
	if err != nil {
		return nil, fmt.Errorf("unit %q not found or unreadable: %w", unitID, err)
	}
	return unit, nil
}

func (p *DefaultHotpathPort) TransitionUnit(dir, unitID string, target adapterkit.UnitState, opts state.TransitionOptions) (*adapterkit.Unit, error) {
	store := state.NewStore(dir)
	return store.Transition(unitID, target, opts)
}

func pipelineStatePath(dir, unitID string) (string, error) {
	baseDir := filepath.Join(dir, ".gograft", "local", "hotpath")
	target := filepath.Join(baseDir, filepath.FromSlash(unitID)+".json")
	if err := ensureContainedPath(baseDir, target); err != nil {
		return "", fmt.Errorf("invalid unit ID %q for pipeline state path: %w", unitID, err)
	}
	return target, nil
}

func (p *DefaultHotpathPort) LoadPipelineState(dir, unitID string) (*PipelineState, error) {
	path, err := pipelineStatePath(dir, unitID)
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return &PipelineState{Steps: make(map[string]string)}, nil
		}
		return nil, err
	}
	var ps PipelineState
	if err := json.Unmarshal(data, &ps); err != nil {
		return nil, fmt.Errorf("failed to parse hot-path pipeline state %s: %w", path, err)
	}
	if ps.Steps == nil {
		ps.Steps = make(map[string]string)
	}
	return &ps, nil
}

func (p *DefaultHotpathPort) SavePipelineState(dir, unitID string, ps *PipelineState) error {
	path, err := pipelineStatePath(dir, unitID)
	if err != nil {
		return err
	}
	targetDir := filepath.Dir(path)
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(targetDir, "."+filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() {
		_ = os.Remove(tmpName)
	}()
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, path); err != nil {
		_ = os.Remove(path)
		if err := os.Rename(tmpName, path); err != nil {
			return err
		}
	}
	return nil
}
