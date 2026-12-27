package hotpath

import (
	"context"
	"fmt"
	"path/filepath"
	"time"

	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// UseCase coordinates the end-to-end guided hot-path migration pipeline.
type UseCase struct {
	port HotpathPort
}

// New creates a new hotpath UseCase.
func New(port HotpathPort) *UseCase {
	if port == nil {
		port = NewDefaultHotpathPort()
	}
	return &UseCase{port: port}
}

// Run executes the hot-path porting pipeline up to the human boundary or implementation pause.
// It fails closed if the unit or recorded cases do not exist, or when a step is unimplemented.
// Durable unit state changes occur exclusively via the state machine (TransitionUnit).
func (uc *UseCase) Run(ctx context.Context, in Input) (*Output, error) {
	if in.UnitID == "" {
		return nil, fmt.Errorf("unit ID is required")
	}

	dir := in.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory path: %w", err)
	}

	unit, err := uc.port.GetUnit(absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load unit state: %w", err)
	}

	ps, err := uc.port.LoadPipelineState(absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load hot-path pipeline state: %w", err)
	}
	if ps == nil {
		ps = &PipelineState{Steps: make(map[string]string)}
	}
	if ps.Steps == nil {
		ps.Steps = make(map[string]string)
	}

	fn := in.Function
	if fn == "" {
		fn = ps.Function
	}

	out := &Output{
		SchemaVersion: "v2",
		UnitID:        in.UnitID,
		Function:      fn,
		UnitState:     string(unit.State),
		Status:        PipelineStatusInProgress,
		Steps:         make([]StepResult, 0, 8),
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
	}

	// Pre-flight check: require existing recorded cases before modifying anything or scaffolding bridges.
	caseCount, err := uc.port.EnsureCases(ctx, absDir, in.UnitID, fn)
	if err != nil {
		errMsg := redactText(err.Error())
		out.CurrentStep = StepRecord
		out.Status = PipelineStatusFailed
		out.Steps = append(out.Steps, StepResult{
			Name:    StepRecord,
			Status:  StepStatusFailed,
			Summary: fmt.Sprintf("Recorded behavioral cases required: %s", errMsg),
		})
		return out, fmt.Errorf("recording cases failed: %s", errMsg)
	}

	isStepDone := func(stepName string) bool {
		if in.Force {
			return false
		}
		return ps.Steps[stepName] == string(StepStatusCompleted)
	}

	markStepDone := func(stepName string, summary string, artifacts []string) {
		ps.Steps[stepName] = string(StepStatusCompleted)
		out.Steps = append(out.Steps, StepResult{
			Name:      stepName,
			Status:    StepStatusCompleted,
			Summary:   summary,
			Artifacts: artifacts,
		})
	}

	savePipeline := func() error {
		if err := uc.port.SavePipelineState(absDir, in.UnitID, ps); err != nil {
			out.Status = PipelineStatusFailed
			return fmt.Errorf("failed to persist hot-path pipeline state: %w", err)
		}
		return nil
	}

	transition := func(stepName string, target adapterkit.UnitState, opts state.TransitionOptions) error {
		updated, err := uc.port.TransitionUnit(absDir, in.UnitID, target, opts)
		if err != nil {
			out.Status = PipelineStatusFailed
			out.Steps = append(out.Steps, StepResult{
				Name:    stepName,
				Status:  StepStatusFailed,
				Summary: fmt.Sprintf("State transition %s -> %s rejected: %v", unit.State, target, err),
			})
			return fmt.Errorf("state transition %s -> %s failed: %w", unit.State, target, err)
		}
		unit = updated
		out.UnitState = string(unit.State)
		return nil
	}

	stepFailure := func(stepName, label, summary string, err error) (*Output, error) {
		safeSummary := redactText(summary)
		if safeSummary == "" && err != nil {
			safeSummary = redactText(err.Error())
		} else if err != nil {
			errMsg := redactText(err.Error())
			if errMsg != safeSummary {
				safeSummary = fmt.Sprintf("%s (%s)", safeSummary, errMsg)
			}
		}
		out.Status = PipelineStatusFailed
		out.Steps = append(out.Steps, StepResult{
			Name:    stepName,
			Status:  StepStatusFailed,
			Summary: fmt.Sprintf("%s failed: %s", label, safeSummary),
		})
		if err != nil {
			errMsg := redactText(err.Error())
			if errMsg != err.Error() {
				return out, fmt.Errorf("%s failed: %s", label, errMsg)
			}
			return out, fmt.Errorf("%s failed: %w", label, err)
		}
		return out, fmt.Errorf("%s failed: %s", label, safeSummary)
	}

	verifyOpts := VerifyOptions{
		Target:       in.Target,
		OriginalCmd:  in.OriginalCmd,
		OriginalURL:  in.OriginalURL,
		OriginalCwd:  in.OriginalCwd,
		EnvAllowlist: append([]string(nil), in.EnvAllowlist...),
		AllowNetwork: in.AllowNetwork,
		Mode:         in.Mode,
	}

	// ---------------------------------------------------------
	// Step 1: Target Identification
	// ---------------------------------------------------------
	out.CurrentStep = StepTarget
	if isStepDone(StepTarget) && fn != "" {
		out.Steps = append(out.Steps, StepResult{
			Name:    StepTarget,
			Status:  StepStatusSkipped,
			Summary: fmt.Sprintf("Target function %q already selected", fn),
		})
	} else {
		selectedFn, err := uc.port.DetectOrSelectFunction(ctx, absDir, in.UnitID, fn)
		if err != nil {
			return stepFailure(StepTarget, "target selection", "", err)
		}
		fn = selectedFn
		out.Function = fn
		ps.Function = fn
		markStepDone(StepTarget, fmt.Sprintf("Identified hot-path target function: %s", fn), nil)
		if err := savePipeline(); err != nil {
			return out, err
		}
	}

	// ---------------------------------------------------------
	// Step 2: Verify Recorded Cases
	// ---------------------------------------------------------
	out.CurrentStep = StepRecord
	if isStepDone(StepRecord) {
		out.Steps = append(out.Steps, StepResult{
			Name:    StepRecord,
			Status:  StepStatusSkipped,
			Summary: fmt.Sprintf("Behavioral test cases already recorded (%d verified)", caseCount),
		})
	} else {
		if unit.State == adapterkit.StatePlanned {
			if err := transition(StepRecord, adapterkit.StateRecorded, state.TransitionOptions{}); err != nil {
				return out, err
			}
		}
		markStepDone(StepRecord, fmt.Sprintf("Verified %d behavioral test cases", caseCount), []string{
			filepath.Join(".gograft", "cases", filepath.FromSlash(in.UnitID)+".jsonl"),
		})
		if err := savePipeline(); err != nil {
			return out, err
		}
	}

	// ---------------------------------------------------------
	// Step 3: Scaffold Bridge
	// ---------------------------------------------------------
	out.CurrentStep = StepBridge
	if isStepDone(StepBridge) {
		out.Steps = append(out.Steps, StepResult{
			Name:    StepBridge,
			Status:  StepStatusSkipped,
			Summary: "Bridge sidecar scaffold already generated",
		})
	} else {
		generated, err := uc.port.ScaffoldBridge(ctx, absDir, in.UnitID, fn)
		if err != nil {
			return stepFailure(StepBridge, "bridge scaffold", "", err)
		}
		if unit.State == adapterkit.StateRecorded {
			if err := transition(StepBridge, adapterkit.StateReady, state.TransitionOptions{}); err != nil {
				return out, err
			}
		}
		markStepDone(StepBridge, fmt.Sprintf("Scaffolded %d bridge files (sidecar + wrappers)", len(generated)), generated)
		if err := savePipeline(); err != nil {
			return out, err
		}
	}

	// ---------------------------------------------------------
	// Step 4: Check Developer Go Implementation (Rule R-2)
	// ---------------------------------------------------------
	out.CurrentStep = StepImplement
	implemented, checkSummary, err := uc.port.CheckImplementation(ctx, absDir, in.UnitID)
	if err != nil {
		return stepFailure(StepImplement, "implementation check", checkSummary, err)
	}

	if !implemented {
		// Pause pipeline cleanly for developer implementation (Rule R-2)
		out.Status = PipelineStatusPausedForImplementation
		out.Steps = append(out.Steps, StepResult{
			Name:    StepImplement,
			Status:  StepStatusWaiting,
			Summary: checkSummary,
		})
		out.HumanActionRequired = fmt.Sprintf("Implement Go port in bridges/%s/handlers_impl.go, then rerun 'gograft go --unit %s'", in.UnitID, in.UnitID)
		if err := savePipeline(); err != nil {
			return out, err
		}
		return out, nil
	}

	out.Steps = append(out.Steps, StepResult{
		Name:      StepImplement,
		Status:    StepStatusCompleted,
		Summary:   checkSummary,
		Artifacts: []string{filepath.Join("bridges", filepath.FromSlash(in.UnitID), "handlers_impl.go")},
	})

	// ---------------------------------------------------------
	// Step 5: Replay and Diff
	// ---------------------------------------------------------
	out.CurrentStep = StepReplayDiff
	pass, diffSummary, err := uc.port.ReplayAndDiff(ctx, absDir, in.UnitID, verifyOpts)
	if err != nil || !pass {
		return stepFailure(StepReplayDiff, "replay and diff", diffSummary, err)
	}
	out.Steps = append(out.Steps, StepResult{
		Name:    StepReplayDiff,
		Status:  StepStatusCompleted,
		Summary: redactText(diffSummary),
	})

	// ---------------------------------------------------------
	// Step 6: Fuzz and Bench
	// ---------------------------------------------------------
	out.CurrentStep = StepFuzzBench
	pass, fbSummary, err := uc.port.FuzzAndBench(ctx, absDir, in.UnitID, verifyOpts)
	if err != nil || !pass {
		return stepFailure(StepFuzzBench, "fuzz/bench", fbSummary, err)
	}
	out.Steps = append(out.Steps, StepResult{
		Name:    StepFuzzBench,
		Status:  StepStatusCompleted,
		Summary: redactText(fbSummary),
	})

	// ---------------------------------------------------------
	// Step 7: Quality Gate
	// ---------------------------------------------------------
	out.CurrentStep = StepGate
	pass, gateSummary, err := uc.port.RunGate(ctx, absDir, in.UnitID, verifyOpts)
	if err != nil || !pass {
		return stepFailure(StepGate, "gate", gateSummary, err)
	}
	if unit.State != adapterkit.StateVerified && unit.State != adapterkit.StateShadow {
		return stepFailure(StepGate, "gate", fmt.Sprintf("unit %q is in state %q; run 'gograft gate --unit %s' and 'gograft verify --unit %s' to record commit-tied evidence", in.UnitID, unit.State, in.UnitID, in.UnitID), nil)
	}
	out.Steps = append(out.Steps, StepResult{
		Name:    StepGate,
		Status:  StepStatusCompleted,
		Summary: redactText(gateSummary),
	})

	// ---------------------------------------------------------
	// Step 8: Shadow Mode
	// ---------------------------------------------------------
	out.CurrentStep = StepShadow
	if err := uc.port.EnableShadow(ctx, absDir, in.UnitID); err != nil {
		return stepFailure(StepShadow, "shadow activation", "", err)
	}
	if unit.State == adapterkit.StateVerified {
		if err := transition(StepShadow, adapterkit.StateShadow, state.TransitionOptions{}); err != nil {
			return out, err
		}
	}
	out.Steps = append(out.Steps, StepResult{
		Name:    StepShadow,
		Status:  StepStatusCompleted,
		Summary: "Shadow mode enabled in bridge mode (idempotent traffic)",
	})

	// ---------------------------------------------------------
	// Step 9: Human Boundary Stop (Rule R-1)
	// ---------------------------------------------------------
	out.Status = PipelineStatusReadyForApproval
	out.UnitState = string(unit.State)
	out.HumanActionRequired = fmt.Sprintf("gograft approve --unit %s", in.UnitID)

	return out, nil
}
