package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mohammedrefaat/gograft/internal/app/fuzz"
	"github.com/mohammedrefaat/gograft/internal/redactor"
)

type stringSliceFlag []string

func (s *stringSliceFlag) String() string {
	return strings.Join(*s, ",")
}

func (s *stringSliceFlag) Set(val string) error {
	for _, part := range strings.Split(val, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			*s = append(*s, trimmed)
		}
	}
	return nil
}

func runFuzz(global *GlobalFlags, args []string, stdout, stderr io.Writer) error {
	fs := flag.NewFlagSet("fuzz", flag.ContinueOnError)
	fs.SetOutput(stdout)
	fs.Usage = func() {
		fmt.Fprintf(stdout, `Usage:
  gograft fuzz [flags]

Execute differential fuzzing by sending each mutated input to both the original
and target implementations and comparing raw outputs.

Flags:
  --unit, -u <id>        Migration unit identifier (required)
  --time, -t <duration>  Maximum fuzzing duration (e.g. 10s, 1m)
  --runs, -r <N>         Maximum fuzzing runs/iterations (default: 100)
  --seed <int64>         Random seed for deterministic fuzz mutations
  --max-input-bytes <N>  Maximum mutated payload size in bytes (default: 4096)
  --promote-findings     Append divergent cases (with real original output, redacted) to .gograft/cases/<unit>.jsonl
  --target <url|bin>     Target executable or service base URL (required)
  --original-cmd <cmd>   Original CLI command to execute (overrides recorded unit.original)
  --original-url <url>   Original HTTP base URL to execute (overrides recorded unit.original)
  --original-cwd <path>  Working directory relative to workspace root for original command
  --env-allow <name>     Host env var name allowed through sandbox (repeatable or comma-separated)
  --allow-network        Allow network access when executing original and target
  --dir, -d <path>       Path to workspace repository root (default: '.')
  --json                 Output fuzz report as JSON
  --help, -h             Show this help message

Exit Codes:
  0   Success / 0 divergences discovered
  1   Divergence detected (Rule R-3: divergence blocks gate)
  2   Usage error (invalid flags or missing required arguments)
  3   Internal fuzzing error
`)
	}

	unitID := fs.String("unit", "", "Migration unit identifier (required)")
	fs.StringVar(unitID, "u", "", "Migration unit identifier (shorthand)")

	fuzzTime := fs.Duration("time", 0, "Maximum fuzzing duration")
	fs.DurationVar(fuzzTime, "t", 0, "Maximum fuzzing duration (shorthand)")

	runs := fs.Int("runs", 100, "Maximum fuzzing runs")
	fs.IntVar(runs, "r", 100, "Maximum fuzzing runs (shorthand)")

	seed := fs.Int64("seed", 0, "Random seed for mutations")

	maxBytes := fs.Int("max-input-bytes", 4096, "Maximum mutated input payload size in bytes")

	promoteFindings := fs.Bool("promote-findings", false, "Promote divergent cases with original output (redacted) to .gograft/cases/<unit>.jsonl")

	target := fs.String("target", "", "Target executable or service base URL (required)")

	originalCmd := fs.String("original-cmd", "", "Original CLI command to execute (overrides recorded unit.original)")
	originalURL := fs.String("original-url", "", "Original HTTP base URL to execute (overrides recorded unit.original)")
	originalCwd := fs.String("original-cwd", "", "Working directory relative to workspace root for original command")

	var envAllow stringSliceFlag
	fs.Var(&envAllow, "env-allow", "Host env var name allowed through sandbox (repeatable or comma-separated)")

	allowNetwork := fs.Bool("allow-network", false, "Allow network access when executing original and target")

	dirFlag := fs.String("dir", ".", "Path to workspace repository root")
	fs.StringVar(dirFlag, "d", ".", "Path to workspace repository root (shorthand)")

	jsonOutput := fs.Bool("json", false, "Output results as JSON")

	orderedArgs := reorderArgs(fs, args)
	if err := fs.Parse(orderedArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitErrorf(ExitCodeUsage, "%w", err)
	}

	// Positional arguments fallback: [unit]
	if *unitID == "" && fs.NArg() > 0 {
		*unitID = fs.Arg(0)
	}

	if *unitID == "" {
		return exitErrorf(ExitCodeUsage, "flag --unit (-u) is required")
	}
	if strings.TrimSpace(*target) == "" {
		return exitErrorf(ExitCodeUsage, "flag --target is required")
	}

	absDir, err := filepath.Abs(*dirFlag)
	if err != nil {
		return exitErrorf(ExitCodeUsage, "failed to resolve directory path: %w", err)
	}

	ctx := context.Background()
	in := fuzz.Input{
		UnitID:          *unitID,
		Time:            *fuzzTime,
		Runs:            *runs,
		Seed:            *seed,
		MaxInputBytes:   *maxBytes,
		PromoteFindings: *promoteFindings,
		Dir:             absDir,
		Target:          *target,
		OriginalCmd:     normalizeOriginalCmd(*originalCmd),
		OriginalURL:     *originalURL,
		OriginalCwd:     *originalCwd,
		EnvAllowlist:    []string(envAllow),
		AllowNetwork:    *allowNetwork,
	}

	out, err := fuzz.Run(ctx, in)
	if err != nil {
		return exitErrorf(ExitCodeInternal, "fuzz error: %w", err)
	}

	if *jsonOutput {
		redacted, err := fuzz.MarshalRedactedReportJSON(out)
		if err != nil {
			return exitErrorf(ExitCodeInternal, "failed to redact json output: %w", err)
		}
		_, _ = stdout.Write(redacted)
		fmt.Fprintln(stdout)
	} else {
		var raw bytes.Buffer
		formatFuzzTable(&raw, out)
		if err := redactor.WriteRedactedString(stdout, raw.String()); err != nil {
			return exitErrorf(ExitCodeInternal, "failed to redact fuzz output: %w", err)
		}
	}

	if !out.Passed || out.DivergencesCount > 0 {
		return exitErrorf(ExitCodeFail, "%s", out.Summary)
	}

	return nil
}

func normalizeOriginalCmd(raw string) string {
	if raw == "" {
		return ""
	}
	// If --original-cmd is literally an existing file path (e.g. Windows
	// C:\path\to\orig.exe), convert separators to '/' so recorder.SplitTokens
	// does not consume backslashes as escape characters.
	if info, err := os.Stat(raw); err == nil && !info.IsDir() {
		slashed := filepath.ToSlash(raw)
		if strings.ContainsAny(slashed, " \t") {
			return `"` + slashed + `"`
		}
		return slashed
	}
	return raw
}

func formatFuzzTable(w io.Writer, out *fuzz.Output) {
	fmt.Fprintf(w, "gograft fuzz: unit %q\n", out.UnitID)
	fmt.Fprintf(w, "Total Runs:        %d\n", out.TotalRuns)
	fmt.Fprintf(w, "Duration:          %.2fms\n", out.DurationMS)
	fmt.Fprintf(w, "Divergences:       %d\n", out.DivergencesCount)
	fmt.Fprintf(w, "Promoted Cases:    %d\n", out.PromotedCount)
	if out.Passed {
		fmt.Fprintf(w, "Status:            PASS\n")
	} else {
		fmt.Fprintf(w, "Status:            FAIL (%s)\n", out.Summary)
	}

	if out.DivergencesCount > 0 {
		fmt.Fprintf(w, "\nDiscovered Divergences (%d):\n", out.DivergencesCount)
		for _, d := range out.Divergences {
			fmt.Fprintf(w, "  [DIVERGENCE] Case %s:\n", d.CaseID)
			fmt.Fprintf(w, "    - Input:         %v\n", d.Input)
			fmt.Fprintf(w, "    - Legacy Output: %v\n", d.LegacyOutput)
			fmt.Fprintf(w, "    - Modern Output: %v\n", d.ModernOutput)
			if d.Diff != nil {
				fmt.Fprintf(w, "    - Diff:          %v\n", d.Diff)
			}
		}
	}

	if out.PromotedCount > 0 {
		fmt.Fprintf(w, "\nPromoted Findings to Corpus (%s):\n", out.CorpusPath)
		for _, c := range out.PromotedCases {
			fmt.Fprintf(w, "  + %s\n", c)
		}
	}
	fmt.Fprintln(w)
}
