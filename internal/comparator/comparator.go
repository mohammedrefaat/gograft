package comparator

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// Supported comparison modes.
const (
	ModeExact              = "exact"
	ModeStructuralJSON     = "structural_json"
	ModeNumericTolerance   = "numeric_tolerance"
	ModeErrorEquivalence   = "error_equivalence"
	ModeHTTPContract       = "http_contract"
	ModeFilesystemSnapshot = "filesystem_snapshot"
	ModeEffectMultiset     = "effect_multiset"
)

// ComparisonResult represents the outcome of comparing behavioral outputs.
type ComparisonResult struct {
	Mode       string                `json:"mode"`
	Passed     bool                  `json:"passed"`
	Mismatches []adapterkit.Mismatch `json:"mismatches"`
	Summary    string                `json:"summary"`
}

// Option configures the Comparator.
type Option func(*Comparator)

// WithRules applies dynamic wildcard and normalizer rules to the comparator.
func WithRules(rules *adapterkit.Rules) Option {
	return func(c *Comparator) {
		c.rules = rules
		c.ruleEngine = NewRuleEngine(rules)
	}
}

// WithNumericDelta sets the default delta for numeric tolerance comparisons.
func WithNumericDelta(delta float64) Option {
	return func(c *Comparator) {
		if delta > 0 {
			c.numericDelta = delta
		}
	}
}

// Comparator performs multi-mode structural diffing and comparison.
type Comparator struct {
	rules        *adapterkit.Rules
	ruleEngine   *RuleEngine
	numericDelta float64
}

// New returns a configured Comparator instance.
func New(opts ...Option) *Comparator {
	c := &Comparator{
		numericDelta: 1e-6,
	}
	for _, opt := range opts {
		opt(c)
	}
	if c.ruleEngine == nil {
		c.ruleEngine = NewRuleEngine(c.rules)
	}
	return c
}

// Compare evaluates differences between expected and actual according to mode.
func (c *Comparator) Compare(mode string, expected, actual any) (*ComparisonResult, error) {
	if mode == "" {
		mode = ModeStructuralJSON
	}

	var mismatches []adapterkit.Mismatch

	switch mode {
	case ModeExact:
		expBytes := toBytes(expected)
		actBytes := toBytes(actual)
		mismatches = c.compareExact(expBytes, actBytes)

	case ModeStructuralJSON:
		expBytes := toBytes(expected)
		actBytes := toBytes(actual)
		jc := NewJSONComparator(c.ruleEngine, c.numericDelta)
		var err error
		mismatches, err = jc.CompareJSON(expBytes, actBytes)
		if err != nil {
			return nil, fmt.Errorf("structural_json comparison failed: %w", err)
		}

	case ModeNumericTolerance:
		expStr := fmt.Sprintf("%v", expected)
		actStr := fmt.Sprintf("%v", actual)
		mismatches = c.compareNumericTolerance(expStr, actStr, c.numericDelta)

	case ModeFilesystemSnapshot:
		expMap, ok1 := expected.(map[string]string)
		actMap, ok2 := actual.(map[string]string)
		if !ok1 || !ok2 {
			return nil, fmt.Errorf("filesystem_snapshot requires map[string]string inputs")
		}
		mismatches = c.compareFilesystemSnapshot(expMap, actMap)

	case ModeEffectMultiset:
		expEffects, err1 := toEffects(expected)
		actEffects, err2 := toEffects(actual)
		if err1 != nil || err2 != nil {
			return nil, fmt.Errorf("effect_multiset requires []adapterkit.Effect inputs: expErr=%v, actErr=%v", err1, err2)
		}
		mismatches = c.CompareEffectMultiset(expEffects, actEffects)

	default:
		return nil, fmt.Errorf("unsupported comparison mode: %q", mode)
	}

	// Deterministic ordering of mismatches (Rule 2)
	sort.Slice(mismatches, func(i, j int) bool {
		return mismatches[i].Path < mismatches[j].Path
	})

	passed := len(mismatches) == 0
	summary := "PASS: outputs are behaviorally equivalent"
	if !passed {
		summary = fmt.Sprintf("FAIL: %d mismatch(es) detected under mode %q", len(mismatches), mode)
	}

	return &ComparisonResult{
		Mode:       mode,
		Passed:     passed,
		Mismatches: mismatches,
		Summary:    summary,
	}, nil
}

// IsHTTPOutput reports whether the output pair carries HTTP response fields.
// Any non-zero status code or recorded response header marks an HTTP contract output.
func IsHTTPOutput(expected, actual *adapterkit.CaseOutput) bool {
	if expected != nil && (expected.StatusCode != 0 || len(expected.Headers) > 0) {
		return true
	}
	if actual != nil && (actual.StatusCode != 0 || len(actual.Headers) > 0) {
		return true
	}
	return false
}

// DefaultModeForOutput chooses the default comparison mode from the output shape.
// HTTP outputs keep http_contract; CLI/subprocess outputs use exact (comparing stdout,
// stderr, exit_code, and body when present).
func DefaultModeForOutput(expected, actual *adapterkit.CaseOutput) string {
	if IsHTTPOutput(expected, actual) {
		return ModeHTTPContract
	}
	return ModeExact
}

// CompareCaseOutput evaluates full case output structures (HTTP or CLI execution).
//
// When mode is empty, the default mode is selected from the output shape via
// DefaultModeForOutput: HTTP outputs use http_contract and CLI/subprocess outputs
// use exact.
//
// Stderr policy: under exact mode, stderr is compared byte-for-byte (exact match),
// so unexpected stderr output or missing expected stderr both fail closed.
//
// Exit-code invariant: no comparison mode may ignore a mismatched or non-zero
// exit_code on a CLI/subprocess output.
func (c *Comparator) CompareCaseOutput(mode string, expected, actual *adapterkit.CaseOutput) (*ComparisonResult, error) {
	isCLI := !IsHTTPOutput(expected, actual)
	if mode == "" {
		mode = DefaultModeForOutput(expected, actual)
	}

	var mismatches []adapterkit.Mismatch

	switch mode {
	case ModeHTTPContract:
		mismatches = c.compareHTTPContract(expected, actual)

	case ModeErrorEquivalence:
		if expected == nil || actual == nil {
			mismatches = append(mismatches, adapterkit.Mismatch{
				Path:    "$",
				Message: "missing CaseOutput payload for error equivalence comparison",
			})
		} else {
			mismatches = c.compareErrorEquivalence(expected.ErrorMessage, actual.ErrorMessage, expected.ExitCode, actual.ExitCode)
		}

	case ModeExact:
		if expected == nil || actual == nil {
			mismatches = append(mismatches, adapterkit.Mismatch{
				Path:    "$",
				Message: "missing CaseOutput payload for exact comparison",
			})
		} else {
			// Exact comparison of body (when present), stdout, stderr, and exit_code.
			if expected.Body != nil || actual.Body != nil {
				mismatches = append(mismatches, c.compareExact(toBytes(expected.Body), toBytes(actual.Body))...)
			}
			if expected.Stdout != actual.Stdout {
				mismatches = append(mismatches, adapterkit.Mismatch{
					Path:     "stdout",
					Expected: expected.Stdout,
					Actual:   actual.Stdout,
					Message:  "stdout mismatch",
				})
			}
			// Stderr policy: compare stderr strictly (exact byte-for-byte match) so
			// unexpected warnings/errors on stderr fail closed.
			if expected.Stderr != actual.Stderr {
				mismatches = append(mismatches, adapterkit.Mismatch{
					Path:     "stderr",
					Expected: expected.Stderr,
					Actual:   actual.Stderr,
					Message:  "stderr mismatch",
				})
			}
			if expected.ExitCode != actual.ExitCode {
				mismatches = append(mismatches, adapterkit.Mismatch{
					Path:     "exit_code",
					Expected: expected.ExitCode,
					Actual:   actual.ExitCode,
					Message:  fmt.Sprintf("exit code mismatch: %d != %d", expected.ExitCode, actual.ExitCode),
				})
			}
		}

	case ModeStructuralJSON:
		if expected == nil || actual == nil {
			mismatches = append(mismatches, adapterkit.Mismatch{
				Path:    "$",
				Message: "missing CaseOutput payload for structural_json comparison",
			})
		} else {
			jc := NewJSONComparator(c.ruleEngine, c.numericDelta)
			diffs, err := jc.CompareJSON(toBytes(expected.Body), toBytes(actual.Body))
			if err != nil {
				return nil, err
			}
			mismatches = append(mismatches, diffs...)
			if expected.StatusCode != actual.StatusCode {
				mismatches = append(mismatches, adapterkit.Mismatch{
					Path:     "status_code",
					Expected: expected.StatusCode,
					Actual:   actual.StatusCode,
					Message:  fmt.Sprintf("status code mismatch: %d != %d", expected.StatusCode, actual.StatusCode),
				})
			}
		}

	case ModeEffectMultiset:
		if expected != nil && actual != nil {
			mismatches = c.CompareEffectMultiset(expected.Effects, actual.Effects)
		} else if expected != nil || actual != nil {
			mismatches = append(mismatches, adapterkit.Mismatch{
				Path:    "effects",
				Message: "missing CaseOutput payload for effect comparison",
			})
		}

	default:
		return nil, fmt.Errorf("unsupported mode for CaseOutput: %q", mode)
	}

	// Exit-code invariant: no mode may ignore a mismatched exit code on a CLI case.
	if isCLI && expected != nil && actual != nil && expected.ExitCode != actual.ExitCode && !hasMismatchPath(mismatches, "exit_code") {
		mismatches = append(mismatches, adapterkit.Mismatch{
			Path:     "exit_code",
			Expected: expected.ExitCode,
			Actual:   actual.ExitCode,
			Message:  fmt.Sprintf("exit code mismatch: %d != %d", expected.ExitCode, actual.ExitCode),
		})
	}

	// When not in ModeEffectMultiset, if either expected or actual produced side effects,
	// also validate effect equivalence to ensure no unexpected or missing side effects.
	if mode != ModeEffectMultiset && expected != nil && actual != nil && (len(expected.Effects) > 0 || len(actual.Effects) > 0) {
		mismatches = append(mismatches, c.CompareEffectMultiset(expected.Effects, actual.Effects)...)
	}

	// Deterministic sorting (Rule 2)
	sort.Slice(mismatches, func(i, j int) bool {
		if mismatches[i].Path == mismatches[j].Path {
			return mismatches[i].Message < mismatches[j].Message
		}
		return mismatches[i].Path < mismatches[j].Path
	})

	passed := len(mismatches) == 0
	summary := "PASS"
	if !passed {
		summary = fmt.Sprintf("FAIL: %d mismatch(es) detected", len(mismatches))
	}

	return &ComparisonResult{
		Mode:       mode,
		Passed:     passed,
		Mismatches: mismatches,
		Summary:    summary,
	}, nil
}

func hasMismatchPath(mismatches []adapterkit.Mismatch, path string) bool {
	for _, m := range mismatches {
		if m.Path == path {
			return true
		}
	}
	return false
}

// BuildReport constructs an adapterkit.Report from the comparison result.
func (c *Comparator) BuildReport(unitID, caseID, mode string, result *ComparisonResult) *adapterkit.Report {
	status := adapterkit.StatusPass
	if !result.Passed {
		status = adapterkit.StatusFail
	}

	return &adapterkit.Report{
		SchemaVersion: adapterkit.SchemaVersionV1Alpha1,
		ReportID:      fmt.Sprintf("rep-%s-%d", caseID, time.Now().UnixNano()),
		UnitID:        unitID,
		CaseID:        caseID,
		ReportType:    adapterkit.ReportTypeDiff,
		Mode:          mode,
		Status:        status,
		Mismatches:    result.Mismatches,
		CreatedAt:     time.Now().UTC().Format(time.RFC3339),
		Summary:       result.Summary,
	}
}

// SaveMismatchCase saves a reproducible mismatch artifact to disk for debugging.
func (c *Comparator) SaveMismatchCase(targetDir, unitID, caseID string, input *adapterkit.CaseInput, exp, act *adapterkit.CaseOutput, mismatches []adapterkit.Mismatch) (string, error) {
	if err := os.MkdirAll(targetDir, 0755); err != nil {
		return "", err
	}

	mismatchRecord := map[string]any{
		"schema_version": adapterkit.SchemaVersionV1Alpha1,
		"case_id":        caseID,
		"unit_id":        unitID,
		"timestamp":      time.Now().UTC().Format(time.RFC3339),
		"input":          input,
		"expected":       exp,
		"actual":         act,
		"mismatches":     mismatches,
	}

	data, err := json.MarshalIndent(mismatchRecord, "", "  ")
	if err != nil {
		return "", err
	}

	filename := fmt.Sprintf("mismatch_%s_%s.json", unitID, caseID)
	fullPath := filepath.Join(targetDir, filename)
	if err := redactor.WriteRedactedJSONFile(fullPath, data, 0644); err != nil {
		return "", err
	}

	return fullPath, nil
}

func toEffects(v any) ([]adapterkit.Effect, error) {
	if v == nil {
		return nil, nil
	}
	switch val := v.(type) {
	case []adapterkit.Effect:
		return val, nil
	case adapterkit.Effect:
		return []adapterkit.Effect{val}, nil
	default:
		data, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		var effs []adapterkit.Effect
		if err := json.Unmarshal(data, &effs); err != nil {
			return nil, err
		}
		return effs, nil
	}
}
