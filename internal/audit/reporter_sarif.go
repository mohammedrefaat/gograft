package audit

import (
	"encoding/json"
	"fmt"
	"io"
)

// SARIFReporter renders an audit Report as SARIF 2.1.0 JSON.
type SARIFReporter struct {
	ToolName    string
	ToolVersion string
}

type sarifLog struct {
	Schema  string     `json:"$schema"`
	Version string     `json:"version"`
	Runs    []sarifRun `json:"runs"`
}

type sarifRun struct {
	Tool    sarifTool     `json:"tool"`
	Results []sarifResult `json:"results"`
}

type sarifTool struct {
	Driver sarifDriver `json:"driver"`
}

type sarifDriver struct {
	Name    string      `json:"name"`
	Version string      `json:"version,omitempty"`
	Rules   []sarifRule `json:"rules,omitempty"`
}

type sarifRule struct {
	ID               string         `json:"id"`
	ShortDescription sarifMessage   `json:"shortDescription"`
	Properties       map[string]any `json:"properties,omitempty"`
}

type sarifResult struct {
	RuleID       string             `json:"ruleId"`
	Level        string             `json:"level"`
	Message      sarifMessage       `json:"message"`
	Locations    []sarifLocation    `json:"locations,omitempty"`
	Suppressions []sarifSuppression `json:"suppressions,omitempty"`
	Properties   map[string]any     `json:"properties,omitempty"`
}

type sarifMessage struct {
	Text string `json:"text"`
}

type sarifLocation struct {
	PhysicalLocation sarifPhysicalLocation `json:"physicalLocation"`
}

type sarifPhysicalLocation struct {
	ArtifactLocation sarifArtifactLocation `json:"artifactLocation"`
	Region           sarifRegion           `json:"region"`
}

type sarifArtifactLocation struct {
	URI string `json:"uri"`
}

type sarifRegion struct {
	StartLine   int `json:"startLine"`
	StartColumn int `json:"startColumn,omitempty"`
}

type sarifSuppression struct {
	Kind          string `json:"kind"`
	Justification string `json:"justification,omitempty"`
}

// Report encodes the audit Report into SARIF 2.1.0 format.
func (r SARIFReporter) Report(w io.Writer, report Report) error {
	toolName := r.ToolName
	if toolName == "" {
		toolName = "gograft"
	}
	toolVersion := r.ToolVersion
	if toolVersion == "" {
		toolVersion = report.ToolVersion
	}

	rulesSeen := make(map[string]bool)
	var rules []sarifRule
	results := make([]sarifResult, 0, len(report.Findings)+len(report.Suppressed))

	appendFinding := func(f Finding, supReason string) {
		if !rulesSeen[f.RuleID] {
			rulesSeen[f.RuleID] = true
			props := map[string]any{}
			if f.CWE != "" {
				props["cwe"] = f.CWE
			}
			rules = append(rules, sarifRule{
				ID:               f.RuleID,
				ShortDescription: sarifMessage{Text: f.Message},
				Properties:       props,
			})
		}

		res := sarifResult{
			RuleID:  f.RuleID,
			Level:   severityToSARIFLevel(f.Severity),
			Message: sarifMessage{Text: f.Message},
			Locations: []sarifLocation{
				{
					PhysicalLocation: sarifPhysicalLocation{
						ArtifactLocation: sarifArtifactLocation{URI: normalizeSlash(f.File)},
						Region: sarifRegion{
							StartLine:   max(1, f.Line),
							StartColumn: f.Col,
						},
					},
				},
			},
			Properties: map[string]any{
				"severity":   f.Severity,
				"confidence": f.Confidence,
			},
		}
		if f.FixHint != "" {
			res.Properties["fix_hint"] = f.FixHint
		}
		if f.CWE != "" {
			res.Properties["cwe"] = f.CWE
		}
		if supReason != "" {
			res.Suppressions = []sarifSuppression{
				{
					Kind:          "inSource",
					Justification: supReason,
				},
			}
		}
		results = append(results, res)
	}

	for _, f := range report.Findings {
		appendFinding(f, "")
	}
	for _, s := range report.Suppressed {
		appendFinding(s.Finding, s.Reason)
	}

	log := sarifLog{
		Schema:  "https://json.schemastore.org/sarif-2.1.0.json",
		Version: "2.1.0",
		Runs: []sarifRun{
			{
				Tool: sarifTool{
					Driver: sarifDriver{
						Name:    toolName,
						Version: toolVersion,
						Rules:   rules,
					},
				},
				Results: results,
			},
		},
	}

	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(log); err != nil {
		return fmt.Errorf("encode SARIF report: %w", err)
	}
	return nil
}

func severityToSARIFLevel(s Severity) string {
	switch s {
	case SeverityHigh:
		return "error"
	case SeverityMedium:
		return "warning"
	case SeverityLow, SeverityInfo:
		return "note"
	default:
		return "warning"
	}
}
