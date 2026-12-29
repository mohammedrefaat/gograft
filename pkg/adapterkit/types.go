package adapterkit

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"path/filepath"
	"strings"
)

// OriginalTransport identifies how the original unit implementation is invoked.
type OriginalTransport string

const (
	OriginalTransportCLI  OriginalTransport = "cli"
	OriginalTransportHTTP OriginalTransport = "http"
)

// OriginalSpec describes how to execute the original (legacy) implementation
// of a unit for baseline recording, differential fuzzing, benchmarking, and profiling.
// It never stores secret values — EnvAllowlist holds environment variable names only.
type OriginalSpec struct {
	Transport    OriginalTransport `json:"transport"`               // "cli" or "http"
	Cmd          []string          `json:"cmd,omitempty"`           // Required when transport == "cli"; argv slice (no shell wrapper)
	BaseURL      string            `json:"base_url,omitempty"`      // Required when transport == "http"; scheme + host + optional base path
	Cwd          string            `json:"cwd,omitempty"`           // Optional working directory relative to workspace root (default ".")
	EnvAllowlist []string          `json:"env_allowlist,omitempty"` // Host env var NAMES allowed through sandbox (never KEY=VALUE)
	AllowNetwork bool              `json:"allow_network,omitempty"` // Explicit opt-in for outbound/non-loopback network (default false)
	TimeoutMS    int               `json:"timeout_ms,omitempty"`    // Optional per-run timeout in milliseconds (0 = runner default, 15000)
	RecordedAt   string            `json:"recorded_at,omitempty"`   // RFC 3339 timestamp when this spec was captured or updated
}

// Validate checks structural and safety invariants on OriginalSpec without inspecting secrets.
// Secret literal scanning is performed by internal/redactor in core packages (Rule 8).
func (s *OriginalSpec) Validate() error {
	if s == nil {
		return errors.New("original spec cannot be nil")
	}

	switch s.Transport {
	case OriginalTransportCLI:
		if len(s.Cmd) == 0 || strings.TrimSpace(s.Cmd[0]) == "" {
			return errors.New(`original spec with transport "cli" requires a non-empty cmd argv slice`)
		}
		if s.BaseURL != "" {
			return errors.New(`original spec with transport "cli" must not set base_url`)
		}
		base := strings.ToLower(path.Base(strings.ReplaceAll(s.Cmd[0], `\`, `/`)))
		if (base == "sh" || base == "bash" || base == "dash" || base == "zsh") && len(s.Cmd) >= 2 && s.Cmd[1] == "-c" {
			return errors.New("original spec cmd must be a direct argv slice, not a shell wrapper")
		}
		if (base == "cmd" || base == "cmd.exe") && len(s.Cmd) >= 2 && strings.EqualFold(s.Cmd[1], "/c") {
			return errors.New("original spec cmd must be a direct argv slice, not a shell wrapper")
		}

	case OriginalTransportHTTP:
		if strings.TrimSpace(s.BaseURL) == "" {
			return errors.New(`original spec with transport "http" requires a non-empty base_url`)
		}
		if len(s.Cmd) > 0 {
			return errors.New(`original spec with transport "http" must not set cmd`)
		}
		u, err := url.Parse(s.BaseURL)
		if err != nil {
			return fmt.Errorf("invalid original spec base_url: %w", err)
		}
		scheme := strings.ToLower(u.Scheme)
		if scheme != "http" && scheme != "https" {
			return fmt.Errorf("original spec base_url scheme must be http or https, got %q", u.Scheme)
		}
		if u.Host == "" {
			return errors.New("original spec base_url must include a host")
		}
		if u.User != nil {
			return errors.New("original spec base_url must not contain embedded userinfo")
		}
		if u.RawQuery != "" || u.ForceQuery || strings.Contains(s.BaseURL, "?") {
			return errors.New("original spec base_url must not contain a query string")
		}
		if u.Fragment != "" || strings.Contains(s.BaseURL, "#") {
			return errors.New("original spec base_url must not contain a fragment")
		}

	default:
		return fmt.Errorf("invalid original spec transport %q: must be %q or %q", s.Transport, OriginalTransportCLI, OriginalTransportHTTP)
	}

	if s.Cwd != "" {
		if filepath.IsAbs(s.Cwd) || strings.HasPrefix(s.Cwd, "/") || strings.HasPrefix(s.Cwd, `\`) {
			return fmt.Errorf("original spec cwd %q must be relative to workspace root", s.Cwd)
		}
		if len(s.Cwd) >= 2 && s.Cwd[1] == ':' && ((s.Cwd[0] >= 'a' && s.Cwd[0] <= 'z') || (s.Cwd[0] >= 'A' && s.Cwd[0] <= 'Z')) {
			return fmt.Errorf("original spec cwd %q must be relative to workspace root", s.Cwd)
		}
		cleaned := path.Clean(strings.ReplaceAll(s.Cwd, `\`, `/`))
		if cleaned == ".." || strings.HasPrefix(cleaned, "../") {
			return fmt.Errorf("original spec cwd %q must not escape workspace root", s.Cwd)
		}
	}

	for _, name := range s.EnvAllowlist {
		if strings.TrimSpace(name) == "" {
			return errors.New("original spec env_allowlist entries must not be empty")
		}
		if strings.Contains(name, "=") {
			return fmt.Errorf("original spec env_allowlist entry %q must be a variable name only (must not contain '=')", name)
		}
	}

	if s.TimeoutMS < 0 {
		return fmt.Errorf("original spec timeout_ms must be non-negative, got %d", s.TimeoutMS)
	}

	return nil
}

// UnitState defines the 10 lifecycle states of a migration unit.
type UnitState string

const (
	StatePlanned    UnitState = "Planned"
	StateRecorded   UnitState = "Recorded"
	StateReady      UnitState = "Ready"
	StateInProgress UnitState = "In progress"
	StateVerified   UnitState = "Verified"
	StateShadow     UnitState = "Shadow"
	StateApproved   UnitState = "Approved"
	StateCutover    UnitState = "Cutover"
	StateCompleted  UnitState = "Completed"
	StateBlocked    UnitState = "Blocked"
)

// EvidenceProfile specifies the evidence verification depth required for a unit.
type EvidenceProfile string

const (
	// ProfileReplay requires zero mismatches on recorded test cases (M0 through M4.2).
	ProfileReplay EvidenceProfile = "replay"
	// ProfileFull requires all Quality Gate checks and zero mismatches (M4.3 onwards).
	ProfileFull EvidenceProfile = "full"
)

// Manifest represents .gograft/manifest.json indexing discovered units and waves.
type Manifest struct {
	SchemaVersion  string         `json:"schema_version"`
	ProjectName    string         `json:"project_name,omitempty"`
	SourceLanguage string         `json:"source_language,omitempty"`
	TargetLanguage string         `json:"target_language,omitempty"`
	Units          []string       `json:"units"`
	Waves          []Wave         `json:"waves"`
	Metadata       map[string]any `json:"metadata,omitempty"`
}

// Wave represents a group of units that can be migrated concurrently.
type Wave struct {
	Wave    int      `json:"wave"`
	UnitIDs []string `json:"unit_ids"`
}

// Unit represents a durable unit state file under .gograft/units/<id>.json.
type Unit struct {
	SchemaVersion      string          `json:"schema_version"`
	ID                 string          `json:"id"`
	Name               string          `json:"name"`
	PackagePath        string          `json:"package_path,omitempty"`
	Wave               int             `json:"wave,omitempty"`
	State              UnitState       `json:"state"`
	Dependencies       []string        `json:"dependencies,omitempty"`
	Risk               string          `json:"risk,omitempty"`
	EvidenceProfile    EvidenceProfile `json:"evidence_profile"`
	UnreplayableFields []string        `json:"unreplayable_fields,omitempty"`
	FallbackCount      int             `json:"fallback_count,omitempty"`
	LastUpdated        string          `json:"last_updated,omitempty"`
	Original           *OriginalSpec   `json:"original,omitempty"`
	Metadata           map[string]any  `json:"metadata,omitempty"`
}

// Rules represents .gograft/rules.json containing wildcards and normalizers.
type Rules struct {
	SchemaVersion  string           `json:"schema_version"`
	Wildcards      []WildcardRule   `json:"wildcards"`
	Normalizers    []NormalizerRule `json:"normalizers"`
	FieldSemantics []FieldSemantic  `json:"field_semantics,omitempty"`
	Metadata       map[string]any   `json:"metadata,omitempty"`
}

// WildcardRule identifies dynamic fields excluded or generalized during comparison.
type WildcardRule struct {
	Path        string `json:"path"`
	Type        string `json:"type"`
	Pattern     string `json:"pattern,omitempty"`
	Description string `json:"description,omitempty"`
}

// NormalizerRule identifies transformations applied prior to comparison.
type NormalizerRule struct {
	Path   string         `json:"path"`
	Type   string         `json:"type"`
	Params map[string]any `json:"params,omitempty"`
}

// CaseKind categorizes recorded behavioral cases.
type CaseKind string

const (
	KindHappy    CaseKind = "happy"
	KindEdge     CaseKind = "edge"
	KindTrap     CaseKind = "trap"
	KindFuzz     CaseKind = "fuzz"
	KindCaptured CaseKind = "captured"
	KindFromTest CaseKind = "from-test"
)

// CaseInput defines the input payload delivered to the unit.
type CaseInput struct {
	Method  string            `json:"method,omitempty"`
	Path    string            `json:"path,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
	Body    any               `json:"body,omitempty"`
	Argv    []string          `json:"argv,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
	Files   map[string]string `json:"files,omitempty"`
}

// Effect captures an observed outbound side effect (HTTP request, SMTP email, etc.).
type Effect struct {
	Type         string            `json:"type"` // "http", "smtp", "generic"
	Order        int               `json:"order"`
	Target       string            `json:"target"`
	Method       string            `json:"method,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	BodyHash     string            `json:"body_hash,omitempty"`
	EnvelopeFrom string            `json:"envelope_from,omitempty"`
	EnvelopeTo   []string          `json:"envelope_to,omitempty"`
	Subject      string            `json:"subject,omitempty"`
	Count        int               `json:"count,omitempty"`
}

// CaseOutput defines the recorded output observed from execution.
type CaseOutput struct {
	StatusCode   int               `json:"status_code,omitempty"`
	Headers      map[string]string `json:"headers,omitempty"`
	Body         any               `json:"body,omitempty"`
	Stdout       string            `json:"stdout,omitempty"`
	Stderr       string            `json:"stderr,omitempty"`
	ExitCode     int               `json:"exit_code,omitempty"`
	ErrorMessage string            `json:"error_message,omitempty"`
	Effects      []Effect          `json:"effects,omitempty"`
}

// Case represents a recorded behavioral case stored in .gograft/cases/<unit>.jsonl.
type Case struct {
	SchemaVersion      string         `json:"schema_version"`
	CaseID             string         `json:"case_id"`
	UnitID             string         `json:"unit_id"`
	Kind               CaseKind       `json:"kind"`
	SourceRevision     string         `json:"source_revision"`
	Runtime            string         `json:"runtime"`
	CapturedAt         string         `json:"captured_at"`
	TrapType           string         `json:"trap_type,omitempty"`
	Input              CaseInput      `json:"input"`
	ExpectedOutput     CaseOutput     `json:"expected_output"`
	Effects            []Effect       `json:"effects,omitempty"`
	Wildcards          []string       `json:"wildcards,omitempty"`
	UnreplayableFields []string       `json:"unreplayable_fields,omitempty"`
	Metadata           map[string]any `json:"metadata,omitempty"`
}

// ReportType specifies the kind of evaluation report.
type ReportType string

const (
	ReportTypeDiff      ReportType = "diff"
	ReportTypeReplay    ReportType = "replay"
	ReportTypeBench     ReportType = "bench"
	ReportTypeGate      ReportType = "gate"
	ReportTypeScorecard ReportType = "scorecard"
)

// ReportStatus indicates the outcome of a report or check.
type ReportStatus string

const (
	StatusPass    ReportStatus = "pass"
	StatusFail    ReportStatus = "fail"
	StatusSkipped ReportStatus = "skipped"
)

// Mismatch details a single field discrepancy between original and ported output.
type Mismatch struct {
	Path     string `json:"path"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
	Message  string `json:"message"`
}

// Report represents comparison, diff, and benchmark reports under .gograft/reports/.
type Report struct {
	SchemaVersion string         `json:"schema_version"`
	ReportID      string         `json:"report_id"`
	UnitID        string         `json:"unit_id"`
	CaseID        string         `json:"case_id,omitempty"`
	ReportType    ReportType     `json:"report_type"`
	Mode          string         `json:"mode,omitempty"`
	Status        ReportStatus   `json:"status"`
	Mismatches    []Mismatch     `json:"mismatches,omitempty"`
	CreatedAt     string         `json:"created_at"`
	DurationMS    float64        `json:"duration_ms,omitempty"`
	Summary       string         `json:"summary,omitempty"`
	Details       map[string]any `json:"details,omitempty"`
}

// GateCheck represents an individual check executed as part of the Quality Gate.
type GateCheck struct {
	Name       string       `json:"name"`
	Status     ReportStatus `json:"status"`
	Output     string       `json:"output,omitempty"`
	DurationMS float64      `json:"duration_ms,omitempty"`
}

// Evidence represents cryptographic verification records stored under .gograft/evidence/.
type Evidence struct {
	SchemaVersion      string          `json:"schema_version"`
	EvidenceID         string          `json:"evidence_id"`
	UnitID             string          `json:"unit_id"`
	CommitSHA          string          `json:"commit_sha"`
	Profile            EvidenceProfile `json:"profile"`
	ProfileVersion     string          `json:"profile_version,omitempty"`
	ProfileChecks      []string        `json:"profile_checks,omitempty"`
	VerifiedAt         string          `json:"verified_at"`
	VerifiedBy         string          `json:"verified_by"`
	Checks             []GateCheck     `json:"checks"`
	MismatchesCount    int             `json:"mismatches_count"`
	UnreplayableFields []string        `json:"unreplayable_fields,omitempty"`
	Metadata           map[string]any  `json:"metadata,omitempty"`
}

// AdapterManifest describes static metadata declared by a language adapter,
// including the source language and file extensions it handles.
type AdapterManifest struct {
	Name           string   `json:"name"`
	SourceLanguage string   `json:"source_language"`
	Extensions     []string `json:"extensions"`
}
