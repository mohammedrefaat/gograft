package audit

import (
	"context"
	"fmt"
	"io"
	"sort"
	"strings"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/packages"
)

// SchemaVersion is the report schema version for audit outputs.
const SchemaVersion = "v2"

// Severity classifies the impact of a security or quality finding.
type Severity string

const (
	SeverityHigh   Severity = "high"
	SeverityMedium Severity = "medium"
	SeverityLow    Severity = "low"
	SeverityInfo   Severity = "info"
)

// Rank returns a numeric ordering where higher values indicate higher severity.
func (s Severity) Rank() int {
	switch s {
	case SeverityHigh:
		return 4
	case SeverityMedium:
		return 3
	case SeverityLow:
		return 2
	case SeverityInfo:
		return 1
	default:
		return 0
	}
}

// ParseSeverity parses a severity string case-insensitively.
func ParseSeverity(raw string) (Severity, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case string(SeverityHigh):
		return SeverityHigh, nil
	case string(SeverityMedium):
		return SeverityMedium, nil
	case string(SeverityLow):
		return SeverityLow, nil
	case string(SeverityInfo):
		return SeverityInfo, nil
	default:
		return "", fmt.Errorf("invalid severity %q (expected high, medium, low, or info)", raw)
	}
}

// Confidence classifies how likely a finding is to be a true positive.
type Confidence string

const (
	ConfidenceHigh   Confidence = "high"
	ConfidenceMedium Confidence = "medium"
	ConfidenceLow    Confidence = "low"
)

// Finding represents a single deterministic diagnostic produced by internal/audit.
type Finding struct {
	RuleID     string     `json:"rule_id"`
	Severity   Severity   `json:"severity"`
	Confidence Confidence `json:"confidence"`
	File       string     `json:"file"`
	Line       int        `json:"line"`
	Col        int        `json:"col"`
	Message    string     `json:"message"`
	FixHint    string     `json:"fix_hint,omitempty"`
	CWE        string     `json:"cwe,omitempty"`
}

// Suppression represents a parsed inline //ga:ignore directive.
type Suppression struct {
	RuleID string `json:"rule_id"`
	File   string `json:"file"`
	Line   int    `json:"line"`
	Reason string `json:"reason"`
}

// SuppressedFinding records a finding suppressed by an inline //ga:ignore directive.
type SuppressedFinding struct {
	Finding Finding `json:"finding"`
	Reason  string  `json:"reason"`
}

// Summary aggregates finding counts for reporting and gating.
type Summary struct {
	Total      int            `json:"total"`
	High       int            `json:"high"`
	Medium     int            `json:"medium"`
	Low        int            `json:"low"`
	Info       int            `json:"info"`
	Suppressed int            `json:"suppressed"`
	ByRule     map[string]int `json:"by_rule,omitempty"`
}

// Report is the canonical, deterministically sorted output of an audit run.
type Report struct {
	SchemaVersion string              `json:"schema_version"`
	ToolVersion   string              `json:"tool_version,omitempty"`
	Findings      []Finding           `json:"findings"`
	Suppressed    []SuppressedFinding `json:"suppressed"`
	Summary       Summary             `json:"summary"`
	Notes         []string            `json:"notes,omitempty"`
}

// RuleMeta describes static metadata for an analyzer rule.
type RuleMeta struct {
	ID         string
	Title      string
	Severity   Severity
	Confidence Confidence
	CWE        string
	FixHint    string
	Enforce    bool
}

// Loader loads Go packages for analysis.
type Loader interface {
	Load(ctx context.Context, dir string, patterns ...string) ([]*packages.Package, error)
}

// Reporter renders an audit Report to a writer.
type Reporter interface {
	Report(w io.Writer, report Report) error
}

// AnalyzerProvider supplies a slice of analysis.Analyzer alongside rule metadata.
type AnalyzerProvider struct {
	Analyzers []*analysis.Analyzer
	Metadata  map[string]RuleMeta
}

// SortFindings sorts findings deterministically by (File, Line, RuleID, Col, Message).
func SortFindings(findings []Finding) {
	sort.SliceStable(findings, func(i, j int) bool {
		a, b := findings[i], findings[j]
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.RuleID != b.RuleID {
			return a.RuleID < b.RuleID
		}
		if a.Col != b.Col {
			return a.Col < b.Col
		}
		return a.Message < b.Message
	})
}

// SortSuppressed sorts suppressed findings deterministically by (File, Line, RuleID).
func SortSuppressed(suppressed []SuppressedFinding) {
	sort.SliceStable(suppressed, func(i, j int) bool {
		a, b := suppressed[i].Finding, suppressed[j].Finding
		if a.File != b.File {
			return a.File < b.File
		}
		if a.Line != b.Line {
			return a.Line < b.Line
		}
		if a.RuleID != b.RuleID {
			return a.RuleID < b.RuleID
		}
		return a.Message < b.Message
	})
}

// BuildSummary computes summary counts from findings and suppressed findings.
func BuildSummary(findings []Finding, suppressed []SuppressedFinding) Summary {
	s := Summary{
		Total:      len(findings),
		Suppressed: len(suppressed),
		ByRule:     make(map[string]int),
	}
	for _, f := range findings {
		switch f.Severity {
		case SeverityHigh:
			s.High++
		case SeverityMedium:
			s.Medium++
		case SeverityLow:
			s.Low++
		case SeverityInfo:
			s.Info++
		}
		s.ByRule[f.RuleID]++
	}
	if len(s.ByRule) == 0 {
		s.ByRule = nil
	}
	return s
}

// FilterByMinSeverity returns a copy of report containing only findings at or above minSev.
func FilterByMinSeverity(report Report, minSev Severity) Report {
	minRank := minSev.Rank()
	filtered := make([]Finding, 0, len(report.Findings))
	for _, f := range report.Findings {
		if f.Severity.Rank() >= minRank {
			filtered = append(filtered, f)
		}
	}
	SortFindings(filtered)
	out := report
	out.Findings = filtered
	out.Summary = BuildSummary(filtered, out.Suppressed)
	return out
}

// HasBlockingFindings returns true if any finding fails the gate under strict or standard mode.
// Standard mode blocks on high severity; strict mode blocks on high and medium severity.
func (r Report) HasBlockingFindings(strict bool) bool {
	for _, f := range r.Findings {
		if f.Severity == SeverityHigh {
			return true
		}
		if strict && f.Severity == SeverityMedium {
			return true
		}
	}
	return false
}
