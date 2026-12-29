package fuzz

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"math/rand"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	cliadapter "github.com/mohammedrefaat/gograft/adapters/application/cli"
	httpadapter "github.com/mohammedrefaat/gograft/adapters/application/http"
	"github.com/mohammedrefaat/gograft/internal/comparator"
	"github.com/mohammedrefaat/gograft/internal/origrunner"
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/internal/sandbox"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// nonJSONPrefix tags malformed JSON strings inside fuzz reports after raw secret
// redaction so WriteRedactedJSONFile still applies structural JSON redaction to
// the enclosing report without aborting on mutated payloads like `{aest": true}`.
// It must NOT start with '{' or '[' (otherwise WriteRedactedJSONFile parses it as JSON).
const nonJSONPrefix = "non-json: "

// FuzzExecutionRequest defines the parameters passed to the fuzz engine.
type FuzzExecutionRequest struct {
	UnitID        string
	Time          time.Duration
	Runs          int
	Seed          int64
	MaxInputBytes int
	Dir           string
	Target        string
	OriginalSpec  *adapterkit.OriginalSpec
	AllowNetwork  bool
	SeedCases     []*adapterkit.Case
}

// FuzzExecutionResult contains the outcomes of executing fuzzed cases across original and target implementations.
type FuzzExecutionResult struct {
	TotalRuns        int
	Comparisons      int
	ErrorCount       int
	DivergencesCount int
	Divergences      []DivergenceRecord
	DivergentCases   []*adapterkit.Case
}

// FuzzPort abstracts seed loading, differential execution, case promotion, and report persistence.
type FuzzPort interface {
	LoadSeedCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error)
	ExecuteFuzz(ctx context.Context, req FuzzExecutionRequest) (*FuzzExecutionResult, error)
	PromoteCases(ctx context.Context, dir, unitID string, cases []*adapterkit.Case) error
	SaveReport(ctx context.Context, dir, unitID string, out *Output) error
}

// DefaultFuzzPort implements FuzzPort using case files, origrunner, replay drivers, and internal/comparator.
type DefaultFuzzPort struct {
	origRunner origrunner.Runner
}

// NewDefaultFuzzPort creates a new DefaultFuzzPort.
func NewDefaultFuzzPort() *DefaultFuzzPort {
	return &DefaultFuzzPort{
		origRunner: origrunner.New(),
	}
}

// NewDefaultFuzzPortWithRunner creates a DefaultFuzzPort backed by the provided origrunner.Runner.
func NewDefaultFuzzPortWithRunner(r origrunner.Runner) *DefaultFuzzPort {
	if r == nil {
		r = origrunner.New()
	}
	return &DefaultFuzzPort{
		origRunner: r,
	}
}

// LoadSeedCases reads existing test cases for the unit from .gograft/cases/<unit>.jsonl.
func (p *DefaultFuzzPort) LoadSeedCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
	casesPath, err := resolveCasesPath(dir, unitID)
	if err != nil {
		return nil, err
	}
	file, err := os.Open(casesPath)
	if err != nil && os.IsNotExist(err) {
		sanitized := strings.ReplaceAll(strings.ReplaceAll(unitID, "/", "_"), "\\", "_")
		altPath, altErr := resolveCasesPath(dir, sanitized)
		if altErr == nil {
			file, err = os.Open(altPath)
		}
	}
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to open cases file: %w", err)
	}
	defer file.Close()

	var cases []*adapterkit.Case
	scanner := bufio.NewScanner(file)
	scanner.Buffer(make([]byte, 0, 64*1024), 10*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var c adapterkit.Case
		if err := json.Unmarshal([]byte(line), &c); err == nil {
			cases = append(cases, &c)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("failed to read cases file: %w", err)
	}
	return cases, nil
}

// ExecuteFuzz runs the exact same mutated input against both the original
// implementation (via origrunner.Runner) and the target driver, comparing raw
// outputs in memory via internal/comparator.
func (p *DefaultFuzzPort) ExecuteFuzz(ctx context.Context, req FuzzExecutionRequest) (*FuzzExecutionResult, error) {
	if req.OriginalSpec == nil {
		unitID := req.UnitID
		if unitID == "" {
			unitID = "<id>"
		}
		return nil, fmt.Errorf("unit %q has no recorded original command or URL; re-run 'gograft record --unit %s --cmd ...' (or '--url ...'), or pass --original-cmd / --original-url", unitID, unitID)
	}
	if err := req.OriginalSpec.Validate(); err != nil {
		return nil, fmt.Errorf("invalid original spec: %w", err)
	}
	if err := origrunner.CheckNoSecrets(req.OriginalSpec); err != nil {
		return nil, err
	}

	target := strings.TrimSpace(req.Target)
	targetIsHTTP := isHTTPURL(target)
	switch req.OriginalSpec.Transport {
	case adapterkit.OriginalTransportHTTP:
		if !targetIsHTTP {
			return nil, fmt.Errorf("transport mismatch: original uses HTTP (%s) but target %q is not an HTTP(S) URL", req.OriginalSpec.BaseURL, target)
		}
	case adapterkit.OriginalTransportCLI:
		if targetIsHTTP {
			return nil, fmt.Errorf("transport mismatch: original uses CLI but target %q is an HTTP(S) URL", target)
		}
	default:
		return nil, fmt.Errorf("unsupported original transport %q", req.OriginalSpec.Transport)
	}

	targetDriver, err := p.resolveDriver(req.Dir, req.UnitID, target, req.AllowNetwork)
	if err != nil {
		return nil, err
	}
	if targetDriver == nil {
		return nil, fmt.Errorf("target is required for fuzzing (use --target)")
	}
	defer targetDriver.Close()

	origRunner := p.origRunner
	if origRunner == nil {
		origRunner = origrunner.New()
	}

	seed := req.Seed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	rnd := rand.New(rand.NewSource(seed))

	seeds := req.SeedCases
	if len(seeds) == 0 {
		seeds = defaultSeedsForTransport(req.UnitID, req.OriginalSpec.Transport)
	}

	compMode := comparator.ModeExact
	var compOpts []comparator.Option
	if rules := loadComparisonRules(req.Dir, req.OriginalSpec.Transport); rules != nil {
		compOpts = append(compOpts, comparator.WithRules(rules))
	}
	if req.OriginalSpec.Transport == adapterkit.OriginalTransportHTTP {
		compMode = comparator.ModeHTTPContract
	}
	comp := comparator.New(compOpts...)

	origOpts := origrunner.RunOptions{
		WorkspaceRoot: req.Dir,
		AllowNetwork:  req.AllowNetwork,
	}

	var divergences []DivergenceRecord
	var divergentCases []*adapterkit.Case
	totalRuns := 0
	comparisons := 0
	errorCount := 0

	runsLimit := req.Runs
	if runsLimit <= 0 && req.Time <= 0 {
		runsLimit = 50
	}

	var timeoutChan <-chan time.Time
	if req.Time > 0 {
		timer := time.NewTimer(req.Time)
		defer timer.Stop()
		timeoutChan = timer.C
	}

	for {
		if runsLimit > 0 && totalRuns >= runsLimit {
			break
		}
		if timeoutChan != nil {
			select {
			case <-timeoutChan:
				goto Done
			default:
			}
		}

		baseSeed := seeds[rnd.Intn(len(seeds))]
		seedInput := normalizeSeedInput(baseSeed.Input, req.OriginalSpec)
		mutatedInput := p.mutateInput(rnd, seedInput, req.MaxInputBytes)
		totalRuns++

		caseID := fmt.Sprintf("fuzz-%s-%04d", req.UnitID, totalRuns)

		// 1. Execute original implementation with exact mutated input.
		origRes, origErr := origRunner.Run(ctx, req.OriginalSpec, cloneCaseInput(mutatedInput), origOpts)
		if origErr != nil || origRes == nil || origRes.Output == nil || origRes.TimedOut {
			errorCount++
			var diffMsg string
			switch {
			case origErr != nil:
				diffMsg = fmt.Sprintf("original execution error: %v", origErr)
			case origRes == nil || origRes.Output == nil:
				diffMsg = "original execution error: original returned nil output"
			default:
				diffMsg = "original execution error: execution timed out"
			}
			rec := DivergenceRecord{
				CaseID: caseID,
				Input:  cloneCaseInput(mutatedInput),
				Diff:   diffMsg,
			}
			if origRes != nil && origRes.Output != nil {
				rec.LegacyOutput = *cloneCaseOutput(origRes.Output)
			}
			divergences = append(divergences, rec)
			continue
		}

		origOutput := *cloneCaseOutput(origRes.Output)

		// 2. Execute target implementation with the exact same mutated input.
		targetCase := &adapterkit.Case{
			CaseID: caseID,
			UnitID: req.UnitID,
			Kind:   adapterkit.KindFuzz,
			Input:  cloneCaseInput(mutatedInput),
		}
		modernOutput, targetErr := targetDriver.ExecuteCase(ctx, targetCase)
		if targetErr != nil || modernOutput == nil {
			errorCount++
			diffMsg := "target execution error: target returned nil output"
			if targetErr != nil {
				diffMsg = fmt.Sprintf("target execution error: %v", targetErr)
			}
			divergences = append(divergences, DivergenceRecord{
				CaseID:       caseID,
				Input:        cloneCaseInput(mutatedInput),
				LegacyOutput: origOutput,
				Diff:         diffMsg,
			})
			continue
		}

		// 3. Compare raw outputs in memory (normalizing adapter shape differences only).
		expCmp, actCmp := normalizeOutputsForComparison(compMode, &origOutput, modernOutput)
		res, compErr := comp.CompareCaseOutput(compMode, expCmp, actCmp)
		if compErr != nil {
			errorCount++
			divergences = append(divergences, DivergenceRecord{
				CaseID:       caseID,
				Input:        cloneCaseInput(mutatedInput),
				LegacyOutput: origOutput,
				ModernOutput: *cloneCaseOutput(modernOutput),
				Diff:         fmt.Sprintf("comparison error: %v", compErr),
			})
			continue
		}

		comparisons++
		if !res.Passed {
			divergences = append(divergences, DivergenceRecord{
				CaseID:       caseID,
				Input:        cloneCaseInput(mutatedInput),
				LegacyOutput: origOutput,
				ModernOutput: *cloneCaseOutput(actCmp),
				Diff:         res.Mismatches,
			})
			// Promoted case holds the ORIGINAL's real output, never the seed's or target's.
			divergentCases = append(divergentCases, &adapterkit.Case{
				SchemaVersion:  adapterkit.SchemaVersionV1Alpha1,
				CaseID:         caseID,
				UnitID:         req.UnitID,
				Kind:           adapterkit.KindFuzz,
				CapturedAt:     time.Now().UTC().Format(time.RFC3339),
				Input:          cloneCaseInput(mutatedInput),
				ExpectedOutput: origOutput,
			})
		}
	}

Done:
	if divergences == nil {
		divergences = []DivergenceRecord{}
	}
	// Rule 2: sort divergences and promoted cases deterministically by case_id.
	sort.Slice(divergences, func(i, j int) bool {
		return divergences[i].CaseID < divergences[j].CaseID
	})
	sort.Slice(divergentCases, func(i, j int) bool {
		return divergentCases[i].CaseID < divergentCases[j].CaseID
	})

	return &FuzzExecutionResult{
		TotalRuns:        totalRuns,
		Comparisons:      comparisons,
		ErrorCount:       errorCount,
		DivergencesCount: len(divergences),
		Divergences:      divergences,
		DivergentCases:   divergentCases,
	}, nil
}

func defaultSeedsForTransport(unitID string, transport adapterkit.OriginalTransport) []*adapterkit.Case {
	if transport == adapterkit.OriginalTransportHTTP {
		return []*adapterkit.Case{
			{
				CaseID: "default-seed-1",
				UnitID: unitID,
				Kind:   adapterkit.KindHappy,
				Input: adapterkit.CaseInput{
					Method: "GET",
					Path:   "/",
				},
			},
		}
	}
	return []*adapterkit.Case{
		{
			CaseID: "default-seed-1",
			UnitID: unitID,
			Kind:   adapterkit.KindHappy,
			Input: adapterkit.CaseInput{
				Argv: []string{"run"},
				Body: "{\"test\": true}",
			},
		},
	}
}

func loadComparisonRules(dir string, transport adapterkit.OriginalTransport) *adapterkit.Rules {
	var rules *adapterkit.Rules
	if dir != "" {
		if loaded, err := state.NewStore(dir).GetRules(); err == nil && loaded != nil {
			rules = loaded
		}
	}
	if transport == adapterkit.OriginalTransportHTTP {
		if rules == nil {
			rules = &adapterkit.Rules{}
		}
		hasDate := false
		for _, w := range rules.Wildcards {
			if strings.EqualFold(w.Path, "headers.date") {
				hasDate = true
				break
			}
		}
		if !hasDate {
			rules.Wildcards = append(rules.Wildcards, adapterkit.WildcardRule{
				Path: "headers.Date",
				Type: "timestamp",
			})
		}
	}
	return rules
}

func normalizeSeedInput(input adapterkit.CaseInput, spec *adapterkit.OriginalSpec) adapterkit.CaseInput {
	cp := cloneCaseInput(input)
	// When a CLI unit uses a single binary and the recorded seed includes the
	// original executable name in Argv[0], strip it so both origrunner and
	// targetDriver receive the exact same argument vector.
	if spec != nil && spec.Transport == adapterkit.OriginalTransportCLI && len(spec.Cmd) == 1 && len(cp.Argv) > 0 {
		origBin := spec.Cmd[0]
		if cp.Argv[0] == origBin || filepath.Base(cp.Argv[0]) == filepath.Base(origBin) {
			cp.Argv = cp.Argv[1:]
		}
	}
	return cp
}

func normalizeOutputsForComparison(mode string, origOut, targetOut *adapterkit.CaseOutput) (*adapterkit.CaseOutput, *adapterkit.CaseOutput) {
	exp := cloneCaseOutput(origOut)
	act := cloneCaseOutput(targetOut)

	switch mode {
	case comparator.ModeHTTPContract:
		// origrunner.runHTTP stores raw response bytes in Body, while
		// httpadapter.Execute stores them in Stdout and only sets Body for JSON.
		if act != nil && act.Body == nil && act.Stdout != "" {
			act.Body = act.Stdout
		}
	case comparator.ModeExact:
		// origrunner.runCLI strips sandbox.BestEffortWarning from stderr;
		// cliadapter.Execute does not.
		if act != nil {
			act.Stderr = stripBestEffortBanner(act.Stderr)
			act.ErrorMessage = stripBestEffortBanner(act.ErrorMessage)
		}
		// origrunner.runCLI parses any valid JSON stdout (including numbers/strings)
		// into Body, while cliadapter.Execute only parses objects/arrays. Since
		// ModeExact already compares Stdout byte-for-byte, clear Body on the
		// comparison copies to avoid spurious mismatches on scalar JSON stdout.
		if exp != nil {
			exp.Body = nil
		}
		if act != nil {
			act.Body = nil
		}
	}

	return exp, act
}

func stripBestEffortBanner(stderr string) string {
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\r\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\r\n")
	}
	if strings.HasPrefix(stderr, sandbox.BestEffortWarning+"\n") {
		return strings.TrimPrefix(stderr, sandbox.BestEffortWarning+"\n")
	}
	if stderr == sandbox.BestEffortWarning {
		return ""
	}
	return stderr
}

func cloneCaseInput(in adapterkit.CaseInput) adapterkit.CaseInput {
	cp := in
	if in.Argv != nil {
		cp.Argv = append([]string(nil), in.Argv...)
	}
	if in.Headers != nil {
		cp.Headers = make(map[string]string, len(in.Headers))
		for k, v := range in.Headers {
			cp.Headers[k] = v
		}
	}
	if in.Env != nil {
		cp.Env = make(map[string]string, len(in.Env))
		for k, v := range in.Env {
			cp.Env[k] = v
		}
	}
	if b, ok := in.Body.([]byte); ok && b != nil {
		cp.Body = append([]byte(nil), b...)
	}
	return cp
}

func cloneCaseOutput(out *adapterkit.CaseOutput) *adapterkit.CaseOutput {
	if out == nil {
		return nil
	}
	cp := *out
	if out.Headers != nil {
		cp.Headers = make(map[string]string, len(out.Headers))
		for k, v := range out.Headers {
			cp.Headers[k] = v
		}
	}
	if out.Effects != nil {
		cp.Effects = make([]adapterkit.Effect, len(out.Effects))
		for i, eff := range out.Effects {
			ec := eff
			if eff.Headers != nil {
				ec.Headers = make(map[string]string, len(eff.Headers))
				for k, v := range eff.Headers {
					ec.Headers[k] = v
				}
			}
			if eff.EnvelopeTo != nil {
				ec.EnvelopeTo = append([]string(nil), eff.EnvelopeTo...)
			}
			cp.Effects[i] = ec
		}
	}
	return &cp
}

func isHTTPURL(target string) bool {
	return strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://")
}

func validateTarget(target string) error {
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("target is required for fuzzing (use --target)")
	}
	if isHTTPURL(target) {
		u, err := url.Parse(target)
		if err != nil || u.Host == "" {
			return fmt.Errorf("invalid target URL %q", target)
		}
		return nil
	}
	info, err := os.Stat(target)
	if err != nil {
		// Only search PATH for bare command names without separators.
		if filepath.Base(target) == target {
			if _, lookErr := exec.LookPath(target); lookErr == nil {
				return nil
			}
		}
		return fmt.Errorf("target %q does not exist or is not executable: %w", target, err)
	}
	if info.IsDir() {
		return fmt.Errorf("target %q is a directory, not an executable", target)
	}
	if runtime.GOOS == "windows" {
		if !hasWindowsExecutableExt(target) {
			return fmt.Errorf("target %q is not executable", target)
		}
		if _, lookErr := exec.LookPath(target); lookErr != nil {
			return fmt.Errorf("target %q is not executable: %w", target, lookErr)
		}
	} else if info.Mode()&0o111 == 0 {
		return fmt.Errorf("target %q is not executable", target)
	}
	return nil
}

func hasWindowsExecutableExt(path string) bool {
	ext := strings.ToLower(filepath.Ext(path))
	if ext == "" {
		return false
	}
	pathExt := os.Getenv("PATHEXT")
	if pathExt == "" {
		pathExt = ".COM;.EXE;.BAT;.CMD"
	}
	for _, allowed := range strings.Split(pathExt, ";") {
		if ext == strings.ToLower(strings.TrimSpace(allowed)) {
			return true
		}
	}
	return false
}

func (p *DefaultFuzzPort) resolveDriver(dir, unitID, target string, allowNetwork bool) (adapterkit.Replay, error) {
	target = strings.TrimSpace(target)
	if err := validateTarget(target); err != nil {
		return nil, err
	}

	if isHTTPURL(target) {
		return httpadapter.NewAdapter(httpadapter.WithBaseURL(target)), nil
	}
	var opts []cliadapter.Option
	if dir != "" {
		opts = append(opts, cliadapter.WithWorkingDir(dir))
	}
	if allowNetwork {
		opts = append(opts, cliadapter.WithAllowNetwork(true))
	}
	return cliadapter.NewAdapter(target, opts...), nil
}

func (p *DefaultFuzzPort) mutateInput(rnd *rand.Rand, input adapterkit.CaseInput, maxBytes int) adapterkit.CaseInput {
	mutated := cloneCaseInput(input)

	// Mutate Argv without injecting NUL bytes (rejected by OS execve/CreateProcess).
	if len(mutated.Argv) > 0 {
		newArgv := make([]string, len(mutated.Argv))
		copy(newArgv, mutated.Argv)
		idx := rnd.Intn(len(newArgv))
		newArgv[idx] = mutateArgvString(rnd, newArgv[idx])
		mutated.Argv = newArgv
	}

	// Mutate Body if string
	if strBody, ok := mutated.Body.(string); ok && len(strBody) > 0 {
		mutated.Body = mutateString(rnd, strBody)
	}

	// Truncate if maxBytes specified
	if maxBytes > 0 {
		if strBody, ok := mutated.Body.(string); ok && len(strBody) > maxBytes {
			mutated.Body = strBody[:maxBytes]
		}
	}

	return mutated
}

func mutateArgvString(rnd *rand.Rand, s string) string {
	strategy := rnd.Intn(6)
	switch strategy {
	case 0:
		return ""
	case 1:
		return "--"
	case 2:
		return "%s%d%v%x"
	case 3:
		return "日本語🚀🔥"
	case 4:
		return s + strings.Repeat("A", 64)
	default:
		if len(s) > 0 {
			idx := rnd.Intn(len(s))
			return s[:idx] + string(rune('a'+rnd.Intn(26))) + s[idx+1:]
		}
		return "fuzzed"
	}
}

func mutateString(rnd *rand.Rand, s string) string {
	strategy := rnd.Intn(6)
	switch strategy {
	case 0:
		return ""
	case 1:
		return "\x00\x00\x00"
	case 2:
		return "%s%d%v%x"
	case 3:
		return "日本語🚀🔥\r\n\t"
	case 4:
		return s + strings.Repeat("A", 64)
	default:
		if len(s) > 0 {
			idx := rnd.Intn(len(s))
			return s[:idx] + string(rune('a'+rnd.Intn(26))) + s[idx+1:]
		}
		return "fuzzed"
	}
}

// PromoteCases redacts every divergent case (via redactor.New().RedactCase) and
// appends them as JSONL to .gograft/cases/<unit>.jsonl. Fails closed on any
// redaction, path traversal, or marshaling error without creating directories or
// writing partial output.
func (p *DefaultFuzzPort) PromoteCases(ctx context.Context, dir, unitID string, cases []*adapterkit.Case) error {
	if len(cases) == 0 {
		return nil
	}
	casesPath, err := resolveCasesPath(dir, unitID)
	if err != nil {
		return err
	}

	r := redactor.New()
	var buf bytes.Buffer
	for _, c := range cases {
		if c == nil {
			continue
		}
		cp := *c
		cp.Kind = adapterkit.KindFuzz
		cp.Input = cloneCaseInput(c.Input)
		cp.ExpectedOutput = *cloneCaseOutput(&c.ExpectedOutput)
		if c.Metadata != nil {
			cp.Metadata = make(map[string]any, len(c.Metadata))
			for k, v := range c.Metadata {
				cp.Metadata[k] = v
			}
		}

		redacted, err := r.RedactCase(&cp)
		if err != nil {
			return fmt.Errorf("failed to redact case %q: %w", c.CaseID, err)
		}
		// Ensure ErrorMessage is also scrubbed (RedactCase covers Stdout/Stderr/Body/Headers).
		if redacted.ExpectedOutput.ErrorMessage != "" {
			redErr, _, err := r.RedactString(redacted.ExpectedOutput.ErrorMessage)
			if err != nil {
				return fmt.Errorf("failed to redact case %q error_message: %w", c.CaseID, err)
			}
			redacted.ExpectedOutput.ErrorMessage = redErr
		}

		data, err := json.Marshal(redacted)
		if err != nil {
			return fmt.Errorf("failed to marshal promoted case %q: %w", c.CaseID, err)
		}
		buf.Write(data)
		buf.WriteByte('\n')
	}

	if buf.Len() == 0 {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(casesPath), 0o755); err != nil {
		return fmt.Errorf("failed to create cases dir: %w", err)
	}

	file, err := os.OpenFile(casesPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("failed to open cases file: %w", err)
	}
	if _, err := file.Write(buf.Bytes()); err != nil {
		_ = file.Close()
		return fmt.Errorf("failed to append cases: %w", err)
	}
	if err := file.Sync(); err != nil {
		_ = file.Close()
		return fmt.Errorf("failed to sync cases file: %w", err)
	}
	if err := file.Close(); err != nil {
		return fmt.Errorf("failed to close cases file: %w", err)
	}
	return nil
}

// SaveReport writes the redacted fuzz report JSON to .gograft/reports/fuzz_<unit>.json.
// Parent directories are created by redactor.WriteRedactedJSONFile only after
// redaction succeeds, so redaction failures leave no empty directories behind.
func (p *DefaultFuzzPort) SaveReport(ctx context.Context, dir, unitID string, out *Output) error {
	reportPath, err := resolveReportPath(dir, unitID)
	if err != nil {
		return err
	}

	data, err := prepareReportJSON(out)
	if err != nil {
		return err
	}
	return redactor.WriteRedactedJSONFile(reportPath, data, 0o644)
}

// MarshalRedactedReportJSON prepares and redacts a fuzz report as pretty-printed JSON.
// Mutated malformed JSON strings inside divergence records are scrubbed via
// RedactString so normal fuzz mutations do not break report serialization while
// secrets remain redacted and structured JSON still passes through RedactJSONBytes.
func MarshalRedactedReportJSON(out *Output) ([]byte, error) {
	data, err := prepareReportJSON(out)
	if err != nil {
		return nil, err
	}
	return redactor.RedactJSONBytes(data, "  ")
}

func prepareReportJSON(out *Output) ([]byte, error) {
	raw, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to marshal fuzz report: %w", err)
	}
	var parsed any
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	if err := dec.Decode(&parsed); err != nil {
		return nil, fmt.Errorf("failed to decode fuzz report for sanitization: %w", err)
	}

	r := redactor.New()
	sanitized, err := sanitizeReportValue(r, parsed, "")
	if err != nil {
		return nil, fmt.Errorf("failed to redact fuzz report: %w", err)
	}
	outBytes, err := json.MarshalIndent(sanitized, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("failed to marshal sanitized fuzz report: %w", err)
	}
	return outBytes, nil
}

func sanitizeReportValue(r *redactor.Redactor, val any, fieldName string) (any, error) {
	switch v := val.(type) {
	case map[string]any:
		res := make(map[string]any, len(v))
		for k, item := range v {
			sanitized, err := sanitizeReportValue(r, item, k)
			if err != nil {
				return nil, err
			}
			res[k] = sanitized
		}
		return res, nil
	case []any:
		res := make([]any, len(v))
		for i, item := range v {
			sanitized, err := sanitizeReportValue(r, item, "")
			if err != nil {
				return nil, err
			}
			res[i] = sanitized
		}
		return res, nil
	case string:
		trimmed := strings.TrimSpace(v)
		if strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[") {
			var probe, extra any
			dec := json.NewDecoder(strings.NewReader(trimmed))
			dec.UseNumber()
			if dec.Decode(&probe) != nil || dec.Decode(&extra) != io.EOF {
				if fieldName != "" && redactor.IsSecretFieldName(fieldName) {
					return redactor.SubstituteToken("sec_"+v, "sec_")[4:], nil
				}
				redacted, _, err := r.RedactString(v)
				if err != nil {
					return nil, err
				}
				return nonJSONPrefix + redacted, nil
			}
		}
		return v, nil
	default:
		return val, nil
	}
}

func resolveCasesPath(dir, unitID string) (string, error) {
	if strings.TrimSpace(unitID) == "" || strings.ContainsRune(unitID, 0) {
		return "", fmt.Errorf("invalid unit ID %q", unitID)
	}
	if filepath.IsAbs(unitID) || strings.HasPrefix(unitID, "/") || strings.HasPrefix(unitID, "\\") {
		return "", fmt.Errorf("invalid unit ID %q: must be relative", unitID)
	}
	baseDir := filepath.Join(dir, ".gograft", "cases")
	target := filepath.Join(baseDir, filepath.FromSlash(unitID)+".jsonl")
	return ensureWithinBase(baseDir, target, unitID)
}

func resolveReportPath(dir, unitID string) (string, error) {
	if strings.TrimSpace(unitID) == "" || strings.ContainsRune(unitID, 0) {
		return "", fmt.Errorf("invalid unit ID %q", unitID)
	}
	for _, seg := range strings.FieldsFunc(unitID, func(r rune) bool { return r == '/' || r == '\\' }) {
		if seg == ".." {
			return "", fmt.Errorf("invalid unit ID %q: path traversal not allowed", unitID)
		}
	}
	sanitized := strings.ReplaceAll(strings.ReplaceAll(unitID, "/", "_"), "\\", "_")
	baseDir := filepath.Join(dir, ".gograft", "reports")
	target := filepath.Join(baseDir, fmt.Sprintf("fuzz_%s.json", sanitized))
	return ensureWithinBase(baseDir, target, unitID)
}

func ensureWithinBase(baseDir, targetPath, unitID string) (string, error) {
	absBase, err := filepath.Abs(baseDir)
	if err != nil {
		return "", fmt.Errorf("failed to resolve base dir: %w", err)
	}
	absTarget, err := filepath.Abs(targetPath)
	if err != nil {
		return "", fmt.Errorf("failed to resolve target path for unit %q: %w", unitID, err)
	}
	rel, err := filepath.Rel(absBase, absTarget)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid unit ID %q: escapes workspace directory", unitID)
	}
	return absTarget, nil
}
