package audit

import (
	"fmt"
	"io"
)

// ConsoleReporter formats an audit Report for human-readable terminal output.
type ConsoleReporter struct{}

// Report writes findings, suppressions, and summary counts in deterministic order.
func (ConsoleReporter) Report(w io.Writer, report Report) error {
	if len(report.Findings) == 0 && len(report.Suppressed) == 0 {
		_, err := fmt.Fprintln(w, "audit: 0 findings (clean)")
		return err
	}

	for _, f := range report.Findings {
		if _, err := fmt.Fprintf(w, "%s:%d:%d [%s] %s (%s/%s): %s\n",
			f.File, f.Line, f.Col, f.RuleID, f.Severity, f.Confidence, f.CWEOrDash(), f.Message); err != nil {
			return fmt.Errorf("write console finding: %w", err)
		}
		if f.FixHint != "" {
			if _, err := fmt.Fprintf(w, "  hint: %s\n", f.FixHint); err != nil {
				return fmt.Errorf("write console hint: %w", err)
			}
		}
	}

	for _, s := range report.Suppressed {
		if _, err := fmt.Fprintf(w, "%s:%d:%d [%s] suppressed: %s (reason: %s)\n",
			s.Finding.File, s.Finding.Line, s.Finding.Col, s.Finding.RuleID, s.Finding.Message, s.Reason); err != nil {
			return fmt.Errorf("write console suppression: %w", err)
		}
	}

	_, err := fmt.Fprintf(w, "summary: total=%d high=%d medium=%d low=%d info=%d suppressed=%d\n",
		report.Summary.Total,
		report.Summary.High,
		report.Summary.Medium,
		report.Summary.Low,
		report.Summary.Info,
		report.Summary.Suppressed,
	)
	if err != nil {
		return fmt.Errorf("write console summary: %w", err)
	}
	return nil
}

// CWEOrDash returns the finding's CWE identifier or "-" when unset.
func (f Finding) CWEOrDash() string {
	if f.CWE == "" {
		return "-"
	}
	return f.CWE
}
