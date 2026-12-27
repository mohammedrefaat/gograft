package fuzz

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/origrunner"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// UseCase coordinates differential fuzzing execution, divergence logging, and case promotion.
type UseCase struct {
	port FuzzPort
}

// New creates a new differential fuzz UseCase.
func New(port FuzzPort) *UseCase {
	if port == nil {
		port = NewDefaultFuzzPort()
	}
	return &UseCase{port: port}
}

// Run executes the differential fuzzing use-case.
func (uc *UseCase) Run(ctx context.Context, in Input) (*Output, error) {
	if in.UnitID == "" {
		return nil, fmt.Errorf("unit ID is required")
	}
	if strings.TrimSpace(in.Target) == "" {
		return nil, fmt.Errorf("target is required for fuzzing (use --target)")
	}

	dir := in.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory path: %w", err)
	}

	unit, err := loadUnitOrStub(absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load unit %q: %w", in.UnitID, err)
	}

	origSpec, err := origrunner.ResolveOriginalSpec(unit, origrunner.OverrideOptions{
		Cmd:          in.OriginalCmd,
		URL:          in.OriginalURL,
		Cwd:          in.OriginalCwd,
		EnvAllowlist: in.EnvAllowlist,
		AllowNetwork: in.AllowNetwork,
	})
	if err != nil {
		return nil, err
	}

	runs := in.Runs
	if runs <= 0 && in.Time <= 0 {
		runs = 100
	}

	seed := in.Seed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}

	maxBytes := in.MaxInputBytes
	if maxBytes <= 0 {
		maxBytes = 4096
	}

	seedCases, err := uc.port.LoadSeedCases(ctx, absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load seed cases for unit %q: %w", in.UnitID, err)
	}

	corpusPath := filepath.Join(absDir, ".gograft", "cases", filepath.FromSlash(in.UnitID)+".jsonl")

	start := time.Now()
	fuzzReq := FuzzExecutionRequest{
		UnitID:        in.UnitID,
		Time:          in.Time,
		Runs:          runs,
		Seed:          seed,
		MaxInputBytes: maxBytes,
		Dir:           absDir,
		Target:        in.Target,
		OriginalSpec:  origSpec,
		AllowNetwork:  in.AllowNetwork,
		SeedCases:     seedCases,
	}

	result, err := uc.port.ExecuteFuzz(ctx, fuzzReq)
	if err != nil {
		return nil, fmt.Errorf("differential fuzzing failed: %w", err)
	}
	durationMS := float64(time.Since(start).Milliseconds())

	promotedCount := 0
	var promotedCases []string
	if in.PromoteFindings && len(result.DivergentCases) > 0 {
		if err := uc.port.PromoteCases(ctx, absDir, in.UnitID, result.DivergentCases); err != nil {
			return nil, fmt.Errorf("failed to promote divergent cases: %w", err)
		}
		promotedCount = len(result.DivergentCases)
		for _, c := range result.DivergentCases {
			promotedCases = append(promotedCases, c.CaseID)
		}
	}
	if promotedCases == nil {
		promotedCases = []string{}
	}

	divergences := result.Divergences
	if divergences == nil {
		divergences = []DivergenceRecord{}
	}

	passed := result.Comparisons > 0 && result.ErrorCount == 0 && result.DivergencesCount == 0

	var summary string
	switch {
	case result.ErrorCount > 0 && result.Comparisons == 0:
		summary = fmt.Sprintf("FAIL: 0 comparisons completed; %d execution/comparison error(s) across %d run(s)",
			result.ErrorCount, result.TotalRuns)
	case result.Comparisons == 0:
		summary = fmt.Sprintf("FAIL: 0/0 comparisons completed across %d run(s)", result.TotalRuns)
	case result.ErrorCount > 0:
		summary = fmt.Sprintf("FAIL: %d execution/comparison error(s) and %d divergence(s) across %d run(s) (%d compared)",
			result.ErrorCount, result.DivergencesCount, result.TotalRuns, result.Comparisons)
	case result.DivergencesCount > 0:
		summary = fmt.Sprintf("FAIL: detected %d divergence(s) across %d run(s) (%d promoted to corpus)",
			result.DivergencesCount, result.TotalRuns, promotedCount)
	default:
		summary = fmt.Sprintf("PASS: differential fuzzing completed with 0 divergences across %d comparisons (%d runs)",
			result.Comparisons, result.TotalRuns)
	}

	output := &Output{
		SchemaVersion:    "v2",
		UnitID:           in.UnitID,
		DurationMS:       durationMS,
		TotalRuns:        result.TotalRuns,
		DivergencesCount: result.DivergencesCount,
		Divergences:      divergences,
		PromotedCount:    promotedCount,
		PromotedCases:    promotedCases,
		CorpusPath:       corpusPath,
		Passed:           passed,
		Summary:          summary,
	}

	// Persist redacted fuzz report; fail closed if redaction or write fails.
	if err := uc.port.SaveReport(ctx, absDir, in.UnitID, output); err != nil {
		return nil, fmt.Errorf("failed to save fuzz report: %w", err)
	}

	return output, nil
}

func loadUnitOrStub(dir, unitID string) (*adapterkit.Unit, error) {
	store := state.NewStore(dir)
	u, err := store.GetUnit(unitID)
	if err != nil {
		if errors.Is(err, state.ErrUnitNotFound) || os.IsNotExist(err) {
			return &adapterkit.Unit{ID: unitID}, nil
		}
		return nil, err
	}
	return u, nil
}

// Run is a convenience function.
func Run(ctx context.Context, in Input, port ...FuzzPort) (*Output, error) {
	var p FuzzPort
	if len(port) > 0 {
		p = port[0]
	}
	return New(p).Run(ctx, in)
}
