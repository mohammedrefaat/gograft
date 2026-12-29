package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/mohammedrefaat/gograft/internal/app/hotpath"
	"github.com/mohammedrefaat/gograft/internal/redactor"
)

func runGo(global *GlobalFlags, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("go", flag.ContinueOnError)
	fs.SetOutput(stdout)
	fs.Usage = func() {
		fmt.Fprintf(stdout, `Usage:
  gograft go [flags]

Execute the end-to-end hot-path porting pipeline for a specific function or candidate.
Orchestrates: profile -> record -> bridge -> [pause for implementation] -> replay/diff -> fuzz/bench -> gate -> shadow -> prompt for human approve.

Flags:
  --unit, -u <id>          Migration unit identifier (required)
  --function, -f <name>    Function name to port (optional; auto-detected from profile if omitted)
  --target, -t <url|bin>   Target executable or service base URL of ported implementation
  --original-cmd <cmd>     Original CLI command to execute (overrides recorded unit.original)
  --original-url <url>     Original HTTP base URL to execute (overrides recorded unit.original)
  --original-cwd <path>    Working directory relative to workspace root for original command
  --env-allow <name>       Host env var name allowed through sandbox (repeatable or comma-separated)
  --allow-network          Allow network access when executing original and target
  --mode <mode>            Comparator mode for replay/diff (e.g. exact, structural_json, http_contract)
  --dir, -d <path>         Path to workspace repository root (default: '.')
  --step <name>            Resume from or execute specific step
  --force                  Re-run completed pipeline steps
  --json                   Output pipeline execution report as JSON
  --help, -h               Show this help message

Exit Codes:
  0   Success / paused waiting for developer implementation / ready for approval
  1   Pipeline verification check failed (diff divergence, fuzz mismatch, gate failure)
  2   Usage error (invalid flags or missing required arguments)
  3   Internal execution error
`)
	}

	unitID := fs.String("unit", "", "Migration unit identifier (required)")
	fs.StringVar(unitID, "u", "", "Migration unit identifier (shorthand)")

	functionName := fs.String("function", "", "Function name to port")
	fs.StringVar(functionName, "f", "", "Function name (shorthand)")

	target := fs.String("target", "", "Target executable or service base URL")
	fs.StringVar(target, "t", "", "Target executable or service base URL (shorthand)")

	originalCmd := fs.String("original-cmd", "", "Original CLI command to execute (overrides recorded unit.original)")
	originalURL := fs.String("original-url", "", "Original HTTP base URL to execute (overrides recorded unit.original)")
	originalCwd := fs.String("original-cwd", "", "Working directory relative to workspace root for original command")

	var envAllow stringSliceFlag
	fs.Var(&envAllow, "env-allow", "Host env var name allowed through sandbox (repeatable or comma-separated)")

	allowNetwork := fs.Bool("allow-network", false, "Allow network access when executing original and target")
	mode := fs.String("mode", "", "Comparator mode for replay/diff")

	dirPath := fs.String("dir", ".", "Path to workspace repository root")
	fs.StringVar(dirPath, "d", ".", "Path to workspace repository root (shorthand)")

	stepName := fs.String("step", "", "Resume from or execute specific step")

	forceFlag := fs.Bool("force", false, "Re-run completed pipeline steps")

	jsonOutput := fs.Bool("json", false, "Output results as JSON")

	orderedArgs := reorderArgs(fs, args)
	if err := fs.Parse(orderedArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitErrorf(ExitCodeUsage, "%w", err)
	}

	if strings.TrimSpace(*unitID) == "" {
		return exitErrorf(ExitCodeUsage, "flag --unit (-u) is required")
	}

	ctx := context.Background()
	uc := hotpath.New(nil)

	out, err := uc.Run(ctx, hotpath.Input{
		UnitID:       *unitID,
		Function:     *functionName,
		Dir:          *dirPath,
		Step:         *stepName,
		Force:        *forceFlag,
		Target:       *target,
		OriginalCmd:  *originalCmd,
		OriginalURL:  *originalURL,
		OriginalCwd:  *originalCwd,
		EnvAllowlist: []string(envAllow),
		AllowNetwork: *allowNetwork,
		Mode:         *mode,
	})

	redactMsg := func(msg string) string {
		if msg == "" {
			return ""
		}
		red, _, redErr := redactor.New().RedactString(msg)
		if redErr != nil {
			return "[redacted: redaction error]"
		}
		return red
	}

	if *jsonOutput {
		if out != nil {
			data, marshalErr := json.MarshalIndent(out, "", "  ")
			if marshalErr == nil {
				fmt.Fprintln(stdout, redactMsg(string(data)))
			}
		}
		if err != nil {
			return exitErrorf(ExitCodeFail, "%s", redactMsg(err.Error()))
		}
		return nil
	}

	if out != nil {
		fmt.Fprintf(stdout, "gograft hot-path orchestrator: %s (function: %s)\n", out.UnitID, out.Function)
		fmt.Fprintf(stdout, "Lifecycle State: %s | Pipeline Status: %s\n\n", out.UnitState, out.Status)

		for _, s := range out.Steps {
			var badge string
			switch s.Status {
			case hotpath.StepStatusCompleted:
				badge = "[OK]"
			case hotpath.StepStatusSkipped:
				badge = "[SKIP]"
			case hotpath.StepStatusWaiting:
				badge = "[PAUSE]"
			case hotpath.StepStatusFailed:
				badge = "[FAIL]"
			default:
				badge = "[....]"
			}
			fmt.Fprintf(stdout, "  %-7s %-12s - %s\n", badge, s.Name, redactMsg(s.Summary))
		}

		fmt.Fprintln(stdout)
		if err != nil {
			return exitErrorf(ExitCodeFail, "hot-path pipeline failed: %s", redactMsg(err.Error()))
		}

		if out.Status == hotpath.PipelineStatusPausedForImplementation {
			fmt.Fprintf(stdout, "-> Pipeline paused waiting for developer implementation:\n")
			fmt.Fprintf(stdout, "   %s\n", out.HumanActionRequired)
			return nil
		}

		if out.Status == hotpath.PipelineStatusReadyForApproval {
			fmt.Fprintf(stdout, "-> Pipeline completed through Shadow verification!\n")
			fmt.Fprintf(stdout, "-> Human sign-off required (Rule R-1):\n")
			fmt.Fprintf(stdout, "   Run: %s\n", out.HumanActionRequired)
			return nil
		}
	}

	if err != nil {
		return exitErrorf(ExitCodeFail, "hot-path pipeline failed: %s", redactMsg(err.Error()))
	}

	return nil
}
