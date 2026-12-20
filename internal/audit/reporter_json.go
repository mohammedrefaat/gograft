package audit

import (
	"encoding/json"
	"fmt"
	"io"
)

// JSONReporter serializes an audit Report as indented JSON.
type JSONReporter struct{}

// Report encodes the report to w as pretty-printed JSON.
func (JSONReporter) Report(w io.Writer, report Report) error {
	if report.SchemaVersion == "" {
		report.SchemaVersion = SchemaVersion
	}
	if report.Findings == nil {
		report.Findings = []Finding{}
	}
	if report.Suppressed == nil {
		report.Suppressed = []SuppressedFinding{}
	}

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(report); err != nil {
		return fmt.Errorf("encode audit report JSON: %w", err)
	}
	return nil
}
