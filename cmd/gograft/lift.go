package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/lift"
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/replay"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

func runLift(global *GlobalFlags, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("lift", flag.ContinueOnError)
	fs.SetOutput(stderr)

	unitIDFlag := fs.String("unit", "", "Specific migration unit to lift (default: lifts all ready units)")
	fs.StringVar(unitIDFlag, "u", "", "Migration unit identifier (shorthand)")

	profileFlag := fs.String("profile", "", "Evidence profile required for lift ('replay' or 'full')")
	fs.StringVar(profileFlag, "p", "", "Evidence profile (shorthand)")

	actorFlag := fs.String("actor", "human", "Engineer or actor performing lift")
	dirFlag := fs.String("dir", ".", "Path to workspace repository root")
	targetFlag := fs.String("target", "", "Target executable or HTTP base URL of ported Go service for verification re-run")
	fs.StringVar(targetFlag, "t", "", "Target executable or HTTP URL (shorthand)")
	modeFlag := fs.String("mode", "", "Comparator mode for verification re-run (default: auto-selected from case shape)")
	fs.StringVar(modeFlag, "m", "", "Comparator mode (shorthand)")
	skipBuildFlag := fs.Bool("skip-build", false, "Skip the go build compilation check on the copy")

	if err := fs.Parse(reorderArgs(fs, args)); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitErrorf(ExitCodeUsage, "%w", err)
	}

	unitID := *unitIDFlag
	if unitID == "" && fs.NArg() > 0 {
		unitID = fs.Arg(0)
	}

	absPath, err := filepath.Abs(*dirFlag)
	if err != nil {
		return fmt.Errorf("failed to resolve directory path: %w", err)
	}

	store := state.NewStore(absPath)
	if _, err := store.GetManifest(); err != nil {
		return fmt.Errorf("workspace not found at %s: %w", absPath, err)
	}

	profile := adapterkit.ProfileReplay
	jobs := 0
	if global != nil {
		jobs = global.Jobs
	}
	if *profileFlag != "" {
		profile = adapterkit.EvidenceProfile(*profileFlag)
	} else if global != nil && global.Profile != "" {
		profile = adapterkit.EvidenceProfile(global.Profile)
	}

	var targetUnits []string
	if unitID != "" {
		targetUnits = []string{unitID}
	}

	actor := *actorFlag
	if actor == "" {
		actor = "human"
	}

	opts := lift.Options{
		WorkspaceRoot: absPath,
		TargetUnits:   targetUnits,
		Profile:       profile,
		Actor:         actor,
		SkipBuild:     *skipBuildFlag,
		ReplayRunner:  buildLiftReplayRunner(absPath, *targetFlag, *modeFlag, jobs),
	}

	engine := lift.NewEngine(opts)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()

	res, err := engine.Run(ctx)
	if err != nil || (res != nil && !res.Success) {
		if res != nil && len(res.Blockers) > 0 {
			fmt.Fprintf(stderr, "Lift operation blocked by %d condition(s):\n", len(res.Blockers))
			for _, b := range res.Blockers {
				if redErr := redactor.WriteRedactedString(stderr, fmt.Sprintf(" - %s\n", b)); redErr != nil {
					fmt.Fprintf(stderr, " - [redaction failed: %v]\n", redErr)
					return fmt.Errorf("lift blocked: %d condition(s) not met (redaction failed: %w)", len(res.Blockers), redErr)
				}
			}
			return fmt.Errorf("lift blocked: %d condition(s) not met", len(res.Blockers))
		}
		redErrMsg, redErr := redactor.RedactString(err.Error())
		if redErr != nil {
			return fmt.Errorf("lift operation failed (redaction failed: %w)", redErr)
		}
		return fmt.Errorf("lift operation failed: %s", redErrMsg)
	}

	var outBuf strings.Builder
	fmt.Fprintf(&outBuf, "SUCCESS: Lift complete!\n")
	fmt.Fprintf(&outBuf, "Completed units (%d): %v\n", len(res.CompletedUnits), res.CompletedUnits)
	if len(res.RemovedFiles) > 0 {
		fmt.Fprintf(&outBuf, "Removed bridge and original files (%d):\n", len(res.RemovedFiles))
		for _, f := range res.RemovedFiles {
			fmt.Fprintf(&outBuf, " - %s\n", f)
		}
	}
	fmt.Fprintf(&outBuf, "Workspace is fully modernized and verified in Go.\n")
	if err := redactor.WriteRedactedString(stdout, outBuf.String()); err != nil {
		return fmt.Errorf("lift completed, but failed to redact output: %w", err)
	}
	return nil
}

// buildLiftReplayRunner returns a ReplayRunnerFunc that re-runs recorded cases
// from the isolated copy against the unit's ported target (ADR-010 / F8).
func buildLiftReplayRunner(wsRoot, flagTarget, mode string, jobs int) lift.ReplayRunnerFunc {
	return func(ctx context.Context, copyDir string, units []*adapterkit.Unit) error {
		if len(units) == 0 {
			return fmt.Errorf("no target units provided for verification re-run")
		}

		copyStore := state.NewStore(copyDir)
		rules, _ := copyStore.GetRules()

		for _, unit := range units {
			rawTarget := strings.TrimSpace(flagTarget)
			if rawTarget == "" && unit.Metadata != nil {
				if metaTarget, ok := unit.Metadata["target"].(string); ok {
					rawTarget = strings.TrimSpace(metaTarget)
				}
			}
			if rawTarget == "" {
				return fmt.Errorf("unit %q has no replay target configured; pass --target or set metadata.target", unit.ID)
			}

			cases, err := loadCasesForUnit(copyDir, unit.ID)
			if err != nil {
				return fmt.Errorf("unit %q: %w", unit.ID, err)
			}
			if len(cases) == 0 {
				return fmt.Errorf("no recorded cases found for unit %q: run 'gograft record' first", unit.ID)
			}

			resolvedTarget := resolveLiftTarget(wsRoot, copyDir, rawTarget)
			driver, err := buildTargetReplayDriver(resolvedTarget)
			if err != nil {
				return fmt.Errorf("unit %q: failed to build replay driver for target: %w", unit.ID, err)
			}
			if strings.HasPrefix(driver.DriverName(), "cli") {
				driver = &liftCLISandboxDriver{inner: driver}
			}

			engineOpts := []replay.Option{
				replay.WithRules(rules),
			}
			if jobs > 0 {
				engineOpts = append(engineOpts, replay.WithJobs(jobs))
			}
			if mode != "" {
				engineOpts = append(engineOpts, replay.WithMode(mode))
			}

			report, err := replay.New(engineOpts...).ReplayCases(ctx, unit.ID, cases, driver)
			_ = driver.Close()
			if err != nil {
				return fmt.Errorf("unit %q: replay execution error: %w", unit.ID, err)
			}
			if report == nil || report.TotalCases == 0 {
				return fmt.Errorf("unit %q: zero cases evaluated during lift verification re-run", unit.ID)
			}
			if report.FailedCases > 0 {
				details, redErr := formatRedactedLiftReplayFailures(report)
				if redErr != nil {
					return fmt.Errorf("unit %q: replay verification failed: %d/%d cases mismatched (redaction failed: %w)", unit.ID, report.FailedCases, report.TotalCases, redErr)
				}
				return fmt.Errorf("unit %q: replay verification failed: %d/%d cases mismatched%s", unit.ID, report.FailedCases, report.TotalCases, details)
			}
		}

		return nil
	}
}

// resolveLiftTarget prefers the copy's binary when rawTarget points inside wsRoot
// (either as a relative path or an absolute path under wsRoot).
func resolveLiftTarget(wsRoot, copyDir, rawTarget string) string {
	if strings.HasPrefix(rawTarget, "http://") || strings.HasPrefix(rawTarget, "https://") {
		return rawTarget
	}

	if !filepath.IsAbs(rawTarget) {
		copyCandidate := filepath.Join(copyDir, rawTarget)
		if _, err := os.Stat(copyCandidate); err == nil {
			return copyCandidate
		}
		wsCandidate := filepath.Join(wsRoot, rawTarget)
		if _, err := os.Stat(wsCandidate); err == nil {
			return wsCandidate
		}
		return rawTarget
	}

	rel, err := filepath.Rel(wsRoot, rawTarget)
	if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		copyCandidate := filepath.Join(copyDir, rel)
		if _, err := os.Stat(copyCandidate); err == nil {
			return copyCandidate
		}
	}
	return rawTarget
}

// liftCLISandboxDriver strips sandbox.BestEffortWarning from actual stderr when the
// recorded case does not expect it, preventing false stderr mismatches on Windows/macOS.
type liftCLISandboxDriver struct {
	inner adapterkit.Replay
}

func (d *liftCLISandboxDriver) DriverName() string {
	return d.inner.DriverName()
}

func (d *liftCLISandboxDriver) ExecuteCase(ctx context.Context, c *adapterkit.Case) (*adapterkit.CaseOutput, error) {
	out, err := d.inner.ExecuteCase(ctx, c)
	if err != nil || out == nil {
		return out, err
	}
	if c != nil && strings.HasPrefix(c.ExpectedOutput.Stderr, sandbox.BestEffortWarning) {
		return out, nil
	}
	if strings.HasPrefix(out.Stderr, sandbox.BestEffortWarning+"\n") {
		out.Stderr = strings.TrimPrefix(out.Stderr, sandbox.BestEffortWarning+"\n")
	} else if strings.HasPrefix(out.Stderr, sandbox.BestEffortWarning+"\r\n") {
		out.Stderr = strings.TrimPrefix(out.Stderr, sandbox.BestEffortWarning+"\r\n")
	} else if out.Stderr == sandbox.BestEffortWarning {
		out.Stderr = ""
	}
	return out, nil
}

func (d *liftCLISandboxDriver) Close() error {
	return d.inner.Close()
}

func formatRedactedLiftReplayFailures(report *replay.ReplayReport) (string, error) {
	red := redactor.New()
	var details strings.Builder

	for _, res := range report.Results {
		if res.Passed {
			continue
		}
		for _, m := range res.Mismatches {
			expStr, err := redactMismatchField(red, m.Path, m.Expected)
			if err != nil {
				return "", err
			}
			actStr, err := redactMismatchField(red, m.Path, m.Actual)
			if err != nil {
				return "", err
			}
			msgStr, _, err := red.RedactString(m.Message)
			if err != nil {
				return "", err
			}
			details.WriteString(fmt.Sprintf("\n  [%s] path=%s: exp=%s act=%s (%s)", res.CaseID, m.Path, expStr, actStr, msgStr))
		}
		if res.Error != "" {
			errStr, _, err := red.RedactString(res.Error)
			if err != nil {
				return "", err
			}
			details.WriteString(fmt.Sprintf("\n  [%s] error: %s", res.CaseID, errStr))
		}
	}

	return details.String(), nil
}

func redactMismatchField(red *redactor.Redactor, path string, val any) (string, error) {
	if redactor.IsSecretFieldPath(path) {
		return "[redacted]", nil
	}
	if s, ok := val.(string); ok {
		trimmed := strings.TrimSpace(s)
		if len(trimmed) > 0 && (trimmed[0] == '{' || trimmed[0] == '[') {
			var parsed, extra any
			dec := json.NewDecoder(strings.NewReader(trimmed))
			dec.UseNumber()
			if dec.Decode(&parsed) == nil && dec.Decode(&extra) == io.EOF {
				redacted, _, err := red.RedactValue(parsed, path)
				if err != nil {
					return "", err
				}
				out, err := json.Marshal(redacted)
				if err != nil {
					return "", err
				}
				return string(out), nil
			}
		}
		redacted, _, err := red.RedactString(s)
		if err != nil {
			return "", err
		}
		return redacted, nil
	}
	redacted, _, err := red.RedactValue(val, path)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%v", redacted), nil
}
