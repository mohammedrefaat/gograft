package fuzz

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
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
	"github.com/mohammedrefaat/gograft/internal/redactor"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// FuzzExecutionRequest defines the parameters passed to the fuzz engine.
type FuzzExecutionRequest struct {
	UnitID        string
	Time          time.Duration
	Runs          int
	Seed          int64
	MaxInputBytes int
	Dir           string
	Target        string
	SeedCases     []*adapterkit.Case
}

// FuzzExecutionResult contains the outcomes of executing fuzzed cases across legacy and modern targets.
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

// DefaultFuzzPort implements FuzzPort using case files, replay drivers, and internal/comparator.
type DefaultFuzzPort struct{}

// NewDefaultFuzzPort creates a new DefaultFuzzPort.
func NewDefaultFuzzPort() *DefaultFuzzPort {
	return &DefaultFuzzPort{}
}

// LoadSeedCases reads existing test cases for the unit from .gograft/cases/<unit>.jsonl.
func (p *DefaultFuzzPort) LoadSeedCases(ctx context.Context, dir, unitID string) ([]*adapterkit.Case, error) {
	casesPath := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	file, err := os.Open(casesPath)
	if err != nil && os.IsNotExist(err) {
		sanitized := strings.ReplaceAll(unitID, "/", "_")
		casesPath = filepath.Join(dir, ".gograft", "cases", sanitized+".jsonl")
		file, err = os.Open(casesPath)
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
	return cases, nil
}

// ExecuteFuzz runs mutated input executions across legacy and modern targets.
func (p *DefaultFuzzPort) ExecuteFuzz(ctx context.Context, req FuzzExecutionRequest) (*FuzzExecutionResult, error) {
	seed := req.Seed
	if seed == 0 {
		seed = time.Now().UnixNano()
	}
	rnd := rand.New(rand.NewSource(seed))

	seeds := req.SeedCases
	if len(seeds) == 0 {
		seeds = []*adapterkit.Case{
			{
				CaseID: "default-seed-1",
				UnitID: req.UnitID,
				Kind:   adapterkit.KindHappy,
				Input: adapterkit.CaseInput{
					Argv: []string{req.UnitID, "run"},
					Body: "{\"test\": true}",
				},
				ExpectedOutput: adapterkit.CaseOutput{
					Stdout:   "OK\n",
					ExitCode: 0,
				},
			},
		}
	}

	comp := comparator.New()
	targetDriver, err := p.resolveDriver(req.Dir, req.UnitID, req.Target)
	if err != nil {
		return nil, err
	}
	if targetDriver == nil {
		return nil, fmt.Errorf("target is required for fuzzing (use --target)")
	}
	defer targetDriver.Close()

	compMode := comparator.ModeExact
	if strings.HasPrefix(strings.TrimSpace(req.Target), "http://") || strings.HasPrefix(strings.TrimSpace(req.Target), "https://") {
		compMode = comparator.ModeHTTPContract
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

	for i := 0; ; i++ {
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
		mutatedInput := p.mutateInput(rnd, baseSeed.Input, req.MaxInputBytes)
		totalRuns++

		testCase := &adapterkit.Case{
			CaseID:         fmt.Sprintf("fuzz-%s-%04d", req.UnitID, totalRuns),
			UnitID:         req.UnitID,
			Kind:           adapterkit.KindFuzz,
			Input:          mutatedInput,
			ExpectedOutput: baseSeed.ExpectedOutput,
		}

		modernOutput, err := targetDriver.ExecuteCase(ctx, testCase)
		if err != nil {
			errorCount++
			divergences = append(divergences, DivergenceRecord{
				CaseID:       testCase.CaseID,
				Input:        mutatedInput,
				LegacyOutput: testCase.ExpectedOutput,
				Diff:         fmt.Sprintf("execution error: %v", err),
			})
			continue
		}
		if modernOutput == nil {
			errorCount++
			divergences = append(divergences, DivergenceRecord{
				CaseID:       testCase.CaseID,
				Input:        mutatedInput,
				LegacyOutput: testCase.ExpectedOutput,
				Diff:         "execution error: target returned nil output",
			})
			continue
		}

		res, err := comp.CompareCaseOutput(compMode, &testCase.ExpectedOutput, modernOutput)
		if err != nil {
			errorCount++
			divergences = append(divergences, DivergenceRecord{
				CaseID:       testCase.CaseID,
				Input:        mutatedInput,
				LegacyOutput: testCase.ExpectedOutput,
				ModernOutput: *modernOutput,
				Diff:         fmt.Sprintf("comparison error: %v", err),
			})
			continue
		}
		comparisons++
		if !res.Passed {
			div := DivergenceRecord{
				CaseID:       testCase.CaseID,
				Input:        mutatedInput,
				LegacyOutput: testCase.ExpectedOutput,
				ModernOutput: *modernOutput,
				Diff:         res.Mismatches,
			}
			divergences = append(divergences, div)
			divergentCases = append(divergentCases, testCase)
		}
	}

Done:
	if divergences == nil {
		divergences = []DivergenceRecord{}
	}
	// Rule 2: sort divergences deterministically by case_id.
	sort.Slice(divergences, func(i, j int) bool {
		return divergences[i].CaseID < divergences[j].CaseID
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

func validateTarget(target string) error {
	if strings.TrimSpace(target) == "" {
		return fmt.Errorf("target is required for fuzzing (use --target)")
	}
	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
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

func (p *DefaultFuzzPort) resolveDriver(dir, unitID, target string) (adapterkit.Replay, error) {
	target = strings.TrimSpace(target)
	if err := validateTarget(target); err != nil {
		return nil, err
	}

	if strings.HasPrefix(target, "http://") || strings.HasPrefix(target, "https://") {
		return httpadapter.NewAdapter(httpadapter.WithBaseURL(target)), nil
	}
	return cliadapter.NewAdapter(target), nil
}

func (p *DefaultFuzzPort) mutateInput(rnd *rand.Rand, input adapterkit.CaseInput, maxBytes int) adapterkit.CaseInput {
	mutated := input

	// Mutate Argv
	if len(mutated.Argv) > 0 {
		newArgv := make([]string, len(mutated.Argv))
		copy(newArgv, mutated.Argv)
		idx := rnd.Intn(len(newArgv))
		newArgv[idx] = mutateString(rnd, newArgv[idx])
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

// PromoteCases appends divergent test cases of kind "fuzz" to .gograft/cases/<unit>.jsonl.
func (p *DefaultFuzzPort) PromoteCases(ctx context.Context, dir, unitID string, cases []*adapterkit.Case) error {
	if len(cases) == 0 {
		return nil
	}
	casesPath := filepath.Join(dir, ".gograft", "cases", filepath.FromSlash(unitID)+".jsonl")
	if err := os.MkdirAll(filepath.Dir(casesPath), 0755); err != nil {
		return fmt.Errorf("failed to create cases dir: %w", err)
	}

	file, err := os.OpenFile(casesPath, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return fmt.Errorf("failed to open cases file: %w", err)
	}
	defer file.Close()

	for _, c := range cases {
		c.Kind = adapterkit.KindFuzz
		data, err := json.Marshal(c)
		if err != nil {
			continue
		}
		if _, err := file.Write(append(data, '\n')); err != nil {
			return fmt.Errorf("failed to append case: %w", err)
		}
	}
	return nil
}

// SaveReport writes the fuzz report JSON to .gograft/reports/fuzz_<unit>.json.
func (p *DefaultFuzzPort) SaveReport(ctx context.Context, dir, unitID string, out *Output) error {
	reportsDir := filepath.Join(dir, ".gograft", "reports")
	sanitized := strings.ReplaceAll(unitID, "/", "_")
	reportPath := filepath.Join(reportsDir, fmt.Sprintf("fuzz_%s.json", sanitized))
	if err := os.MkdirAll(filepath.Dir(reportPath), 0755); err != nil {
		return fmt.Errorf("failed to create reports dir: %w", err)
	}

	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return fmt.Errorf("failed to marshal fuzz report: %w", err)
	}
	// TODO(p0-redaction): replace with shared redacting file writer once merged.
	redacted, _, err := redactor.New().RedactJSON(data)
	if err != nil {
		return fmt.Errorf("failed to redact fuzz report (write aborted): %w", err)
	}
	var pretty bytes.Buffer
	if err := json.Indent(&pretty, redacted, "", "  "); err != nil {
		return fmt.Errorf("failed to format redacted fuzz report: %w", err)
	}
	return os.WriteFile(reportPath, pretty.Bytes(), 0644)
}
