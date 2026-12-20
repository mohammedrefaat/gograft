package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/mohammedrefaat/gograft/internal/audit"
	"github.com/mohammedrefaat/gograft/internal/audit/rules"
)

func runAudit(global *GlobalFlags, args []string, stdout, stderr io.Writer) error {
	if len(args) > 0 && args[0] == "secrets" {
		return runAuditSecrets(global, args[1:], stdout, stderr)
	}

	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	fs.SetOutput(stdout)
	fs.Usage = func() {
		fmt.Fprintf(stdout, `Usage:
  gograft audit [flags] [patterns...]
  gograft audit secrets [flags] [dir]

Run Go security rules (GA-SQLI, GA-CMDI, GA-WEAKRAND, GA-BODYLIMIT, GA-TLS,
GA-SERVER, GA-SECRET, GA-WEAKHASH) using the shared internal/audit engine.
Complements (does not replace) gosec, staticcheck, and govulncheck.

Flags:
  --format, -f <fmt>      Output format: console, json, or sarif (default: 'console')
  --out, -o <file>        Write report to file instead of stdout
  --min-severity <sev>    Minimum severity to report: high, medium, low, info
  --strict                Treat medium severity findings as failing (exit code 1)
  --dir, -d <path>        Directory to analyze (default: '.')
  --help, -h              Show this help message

Exit Codes:
  0   Clean (no blocking findings)
  1   Findings detected
  2   Usage error
  3   Internal error
`)
	}

	format := fs.String("format", "console", "Output format: console, json, or sarif")
	fs.StringVar(format, "f", "console", "Output format (shorthand)")

	outPath := fs.String("out", "", "Write report to file")
	fs.StringVar(outPath, "o", "", "Write report to file (shorthand)")

	minSeverity := fs.String("min-severity", "", "Minimum severity: high, medium, low, info")
	strict := fs.Bool("strict", false, "Treat medium findings as failing")

	dirFlag := fs.String("dir", ".", "Directory to analyze")
	fs.StringVar(dirFlag, "d", ".", "Directory to analyze (shorthand)")

	orderedArgs := reorderArgs(fs, args)
	if err := fs.Parse(orderedArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitErrorf(ExitCodeUsage, "%w", err)
	}

	fmtName := strings.ToLower(strings.TrimSpace(*format))
	var reporter audit.Reporter
	switch fmtName {
	case "console":
		reporter = audit.ConsoleReporter{}
	case "json":
		reporter = audit.JSONReporter{}
	case "sarif":
		reporter = audit.SARIFReporter{ToolName: "gograft", ToolVersion: Version}
	default:
		return exitErrorf(ExitCodeUsage, "invalid --format %q (expected console, json, or sarif)", *format)
	}

	var minSev audit.Severity
	if strings.TrimSpace(*minSeverity) != "" {
		parsed, err := audit.ParseSeverity(*minSeverity)
		if err != nil {
			return exitErrorf(ExitCodeUsage, "%w", err)
		}
		minSev = parsed
	}

	absDir, err := filepath.Abs(*dirFlag)
	if err != nil {
		return exitErrorf(ExitCodeUsage, "resolve directory %q: %w", *dirFlag, err)
	}

	patterns := fs.Args()
	if len(patterns) == 0 {
		patterns = []string{"./..."}
	}

	provider := rules.Provider()
	report, err := audit.Run(context.Background(), audit.RunConfig{
		Dir:       absDir,
		Patterns:  patterns,
		Analyzers: provider.Analyzers,
		Metadata:  provider.Metadata,
		SkipTests: true,
	})
	if err != nil {
		return exitErrorf(ExitCodeInternal, "audit failed: %w", err)
	}
	report.ToolVersion = Version

	if minSev != "" {
		report = audit.FilterByMinSeverity(report, minSev)
	}

	var buf bytes.Buffer
	if err := reporter.Report(&buf, report); err != nil {
		return exitErrorf(ExitCodeInternal, "render audit report: %w", err)
	}

	if *outPath != "" {
		if err := os.WriteFile(*outPath, buf.Bytes(), 0644); err != nil {
			return exitErrorf(ExitCodeInternal, "write audit output to %s: %w", *outPath, err)
		}
	} else {
		_, _ = io.Copy(stdout, &buf)
	}

	if len(report.Findings) > 0 && (*strict || report.HasBlockingFindings(false) || fmtName == "console") {
		return exitErrorf(ExitCodeFail, "audit found %d finding(s)", len(report.Findings))
	}
	return nil
}

func runAuditSecrets(_ *GlobalFlags, args []string, stdout, _ io.Writer) error {
	fs := flag.NewFlagSet("audit secrets", flag.ContinueOnError)
	fs.SetOutput(stdout)
	fs.Usage = func() {
		fmt.Fprintf(stdout, `Usage:
  gograft audit secrets [flags] [dir]

Scan a legacy source tree for hardcoded secrets using internal/redactor.Detect.
Reports file:line and secret kind only — never prints the secret value.

Flags:
  --dir, -d <path>     Directory to scan (default: '.')
  --json               Output report as JSON
  --fail-on-secrets    Exit with code 1 if any secret is detected
  --help, -h           Show this help message
`)
	}

	dirFlag := fs.String("dir", ".", "Directory to scan")
	fs.StringVar(dirFlag, "d", ".", "Directory to scan (shorthand)")
	jsonOutput := fs.Bool("json", false, "Output report as JSON")
	failOnSecrets := fs.Bool("fail-on-secrets", false, "Exit with code 1 if secrets are found")

	orderedArgs := reorderArgs(fs, args)
	if err := fs.Parse(orderedArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return exitErrorf(ExitCodeUsage, "%w", err)
	}

	target := *dirFlag
	if fs.NArg() > 0 {
		target = fs.Arg(0)
	}

	report, err := audit.ScanSecrets(target)
	if err != nil {
		return exitErrorf(ExitCodeInternal, "secret scan failed: %w", err)
	}

	if *jsonOutput {
		enc := json.NewEncoder(stdout)
		enc.SetEscapeHTML(false)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			return exitErrorf(ExitCodeInternal, "encode secret scan JSON: %w", err)
		}
	} else if len(report.Hits) == 0 {
		fmt.Fprintf(stdout, "audit secrets: 0 potential secrets in %d file(s)\n", report.FilesScanned)
	} else {
		audit.WriteSecretWarnings(stdout, report)
	}

	if *failOnSecrets && len(report.Hits) > 0 {
		return exitErrorf(ExitCodeFail, "detected %d potential secret(s)", len(report.Hits))
	}
	return nil
}
