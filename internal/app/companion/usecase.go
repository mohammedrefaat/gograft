package companion

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/mohammedrefaat/gograft/internal/app/bench"
	"github.com/mohammedrefaat/gograft/internal/bridge"
	"github.com/mohammedrefaat/gograft/internal/replay"
	"github.com/mohammedrefaat/gograft/internal/state"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
)

// UseCase coordinates companion commands for managing unit and bridge lifecycle.
type UseCase struct{}

// New creates a new companion UseCase.
func New() *UseCase {
	return &UseCase{}
}

// Toggle enables or disables Go bridge routing for a unit or specific function.
func (uc *UseCase) Toggle(ctx context.Context, in ToggleInput) (*ToggleOutput, error) {
	if in.UnitID == "" {
		return nil, fmt.Errorf("unit ID is required")
	}

	dir := in.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory path: %w", err)
	}

	unit, err := loadUnit(absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load unit %q: %w", in.UnitID, err)
	}

	routing := "go"
	action := "enabled"
	if !in.Enable {
		routing = "original"
		action = "disabled"
	}

	if unit.Metadata == nil {
		unit.Metadata = make(map[string]any)
	}

	if in.Function != "" {
		fnRouting, _ := unit.Metadata["function_routing"].(map[string]any)
		if fnRouting == nil {
			fnRouting = make(map[string]any)
			unit.Metadata["function_routing"] = fnRouting
		}
		fnRouting[in.Function] = routing
	} else {
		unit.Metadata["routing"] = routing
	}

	if err := saveUnit(absDir, unit); err != nil {
		return nil, fmt.Errorf("failed to save unit configuration: %w", err)
	}

	var msg string
	if in.Function != "" {
		msg = fmt.Sprintf("Go bridge %s for function %q in unit %q (routing: %s)", action, in.Function, in.UnitID, routing)
	} else {
		msg = fmt.Sprintf("Go bridge %s for unit %q (routing: %s)", action, in.UnitID, routing)
	}

	return &ToggleOutput{
		SchemaVersion: "v2",
		UnitID:        in.UnitID,
		Function:      in.Function,
		Routing:       routing,
		Message:       msg,
		Timestamp:     time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// Refresh is not supported because companion cannot re-record or replay cases directly.
// It fails closed and directs callers to run the real CLI commands.
func (uc *UseCase) Refresh(ctx context.Context, in RefreshInput) (*RefreshOutput, error) {
	if in.UnitID == "" {
		return nil, fmt.Errorf("unit ID is required")
	}

	return nil, fmt.Errorf(
		"refresh is not supported for unit %q: companion cannot re-record or diff cases directly; run `gograft record`, `gograft replay`, `gograft diff`, and `gograft gate`",
		in.UnitID,
	)
}

// Clean removes generated bridge artifacts while preserving developer implementation.
func (uc *UseCase) Clean(ctx context.Context, in CleanInput) (*CleanOutput, error) {
	if in.UnitID == "" && !in.All {
		return nil, fmt.Errorf("unit ID or --all is required")
	}

	dir := in.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory path: %w", err)
	}

	bridgeDir := filepath.Join(absDir, "bridges", filepath.FromSlash(in.UnitID))
	var removed []string
	var preserved []string

	if entries, err := os.ReadDir(bridgeDir); err == nil {
		for _, e := range entries {
			name := e.Name()
			path := filepath.Join(bridgeDir, name)

			if name == "handlers_impl.go" && !in.Force {
				preserved = append(preserved, path)
				continue
			}

			if err := os.RemoveAll(path); err == nil {
				removed = append(removed, path)
			}
		}
	}

	return &CleanOutput{
		SchemaVersion:  "v2",
		UnitID:         in.UnitID,
		FilesRemoved:   removed,
		PreservedFiles: preserved,
		Message:        fmt.Sprintf("Cleaned %d bridge artifacts for unit %q (%d user files preserved)", len(removed), in.UnitID, len(preserved)),
		Timestamp:      time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// Report produces a migration report built strictly from persisted workspace evidence and reports.
// Missing artifacts are reported as "unknown", "not run", 0, or nil rather than fabricated values.
func (uc *UseCase) Report(ctx context.Context, in ReportInput) (*ReportOutput, error) {
	if in.UnitID == "" {
		return nil, fmt.Errorf("unit ID is required")
	}

	dir := in.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory path: %w", err)
	}

	store := state.NewStore(absDir)
	unit, unitErr := store.GetUnit(in.UnitID)
	stateName := "unknown"
	profileName := "unknown"
	if unitErr == nil && unit != nil {
		if unit.State != "" {
			stateName = string(unit.State)
		}
		if unit.EvidenceProfile != "" {
			profileName = string(unit.EvidenceProfile)
		}
	}

	casesCount := countCases(absDir, in.UnitID)

	hasReplay, replayRate, diffStatus, err := loadReplayReport(absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load replay report for unit %q: %w", in.UnitID, err)
	}

	gateStatus, err := loadGateStatus(store, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load gate evidence for unit %q: %w", in.UnitID, err)
	}

	benchSummary, err := loadBenchmarkSummary(absDir, in.UnitID)
	if err != nil {
		return nil, fmt.Errorf("failed to load benchmark report for unit %q: %w", in.UnitID, err)
	}

	var mdBuf bytes.Buffer
	mdBuf.WriteString(fmt.Sprintf("# Migration Report: %s\n\n", in.UnitID))
	mdBuf.WriteString(fmt.Sprintf("- **Lifecycle State:** `%s`\n", stateName))
	mdBuf.WriteString(fmt.Sprintf("- **Evidence Profile:** `%s`\n", profileName))
	if hasReplay {
		mdBuf.WriteString(fmt.Sprintf("- **Recorded Cases:** %d (Replay Pass Rate: %.1f%%)\n", casesCount, replayRate))
	} else {
		mdBuf.WriteString(fmt.Sprintf("- **Recorded Cases:** %d (Replay Pass Rate: not run)\n", casesCount))
	}
	mdBuf.WriteString(fmt.Sprintf("- **Diff Verification:** `%s`\n", diffStatus))
	mdBuf.WriteString(fmt.Sprintf("- **Quality Gate:** `%s`\n\n", gateStatus))
	mdBuf.WriteString("## Benchmark Comparison\n\n")
	if benchSummary == nil {
		mdBuf.WriteString("Not run — no persisted benchmark report found in `.gograft/reports/`.\n")
	} else {
		mdBuf.WriteString("| Metric | Original | Go Target | Improvement |\n")
		mdBuf.WriteString("| :--- | :--- | :--- | :--- |\n")
		origP50 := "not measured"
		if benchSummary.OriginalP50MS > 0 {
			origP50 = fmt.Sprintf("%.4fms", benchSummary.OriginalP50MS)
		}
		speedup := "not measured"
		if benchSummary.SpeedupRatio > 0 {
			speedup = fmt.Sprintf("%.2fx faster", benchSummary.SpeedupRatio)
		}
		mdBuf.WriteString(fmt.Sprintf("| Latency (p50) | %s | %.4fms | %s |\n", origP50, benchSummary.GoP50MS, speedup))
		mdBuf.WriteString(fmt.Sprintf("| Memory Allocs | not measured | %d allocs/op | not measured |\n", benchSummary.AllocsPerOp))
	}

	return &ReportOutput{
		SchemaVersion:   "v2",
		UnitID:          in.UnitID,
		State:           stateName,
		EvidenceProfile: profileName,
		CasesCount:      casesCount,
		ReplayPassRate:  replayRate,
		DiffStatus:      diffStatus,
		GateStatus:      gateStatus,
		Benchmark:       benchSummary,
		Markdown:        mdBuf.String(),
		GeneratedAt:     time.Now().UTC().Format(time.RFC3339),
	}, nil
}

// Map discovers all declared functions and evaluates their porting status.
func (uc *UseCase) Map(ctx context.Context, in MapInput) (*MapOutput, error) {
	if in.UnitID == "" {
		return nil, fmt.Errorf("unit ID is required")
	}

	dir := in.Dir
	if dir == "" {
		dir = "."
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return nil, fmt.Errorf("failed to resolve directory path: %w", err)
	}

	unit, _ := loadUnit(absDir, in.UnitID)
	unitRouting := "unknown"
	if unit != nil && unit.Metadata != nil {
		if r, ok := unit.Metadata["routing"].(string); ok {
			unitRouting = r
		}
	}

	bridgeDir := filepath.Join(absDir, "bridges", filepath.FromSlash(in.UnitID))
	manifestPath := filepath.Join(bridgeDir, "bridge.yaml")

	functions := make([]FunctionEntry, 0)

	if m, err := bridge.LoadManifest(manifestPath); err == nil && m != nil {
		for _, fn := range m.Functions {
			fnStatus := "scaffolded"
			implPath := filepath.Join(bridgeDir, "handlers_impl.go")
			if data, err := os.ReadFile(implPath); err == nil {
				if !strings.Contains(string(data), "return nil, ErrNotPorted") && !strings.Contains(string(data), "TODO(port)") {
					fnStatus = "implemented"
					if unit != nil {
						switch unit.State {
						case adapterkit.StateVerified:
							fnStatus = "verified"
						case adapterkit.StateShadow:
							fnStatus = "shadow"
						case adapterkit.StateCutover, adapterkit.StateCompleted:
							fnStatus = "cutover"
						}
					}
				}
			}

			routing := unitRouting
			if unit != nil && unit.Metadata != nil {
				if fnRoutingMap, ok := unit.Metadata["function_routing"].(map[string]any); ok {
					if r, ok := fnRoutingMap[fn.Name].(string); ok {
						routing = r
					}
				}
			}
			if routing == "unknown" {
				routing = "go"
			}

			functions = append(functions, FunctionEntry{
				Name:       fn.Name,
				Status:     fnStatus,
				Routing:    routing,
				Idempotent: fn.Idempotent,
				CasesCount: countCases(absDir, in.UnitID),
			})
		}
	} else {
		// Default single function entry from unit name
		parts := strings.Split(in.UnitID, "/")
		defaultName := parts[len(parts)-1]
		functions = append(functions, FunctionEntry{
			Name:       defaultName,
			Status:     "original",
			Routing:    "original",
			Idempotent: true,
			CasesCount: countCases(absDir, in.UnitID),
		})
	}

	return &MapOutput{
		SchemaVersion:  "v2",
		UnitID:         in.UnitID,
		TotalFunctions: len(functions),
		Functions:      functions,
		Timestamp:      time.Now().UTC().Format(time.RFC3339),
	}, nil
}

func loadUnit(dir, unitID string) (*adapterkit.Unit, error) {
	store := state.NewStore(dir)
	unit, err := store.GetUnit(unitID)
	if err != nil {
		return &adapterkit.Unit{
			SchemaVersion:   "v1alpha1",
			ID:              unitID,
			Name:            unitID,
			State:           adapterkit.StatePlanned,
			EvidenceProfile: adapterkit.ProfileReplay,
			Metadata:        make(map[string]any),
		}, nil
	}
	return unit, nil
}

func saveUnit(dir string, unit *adapterkit.Unit) error {
	unitPath := filepath.Join(dir, ".gograft", "units", unit.ID+".json")
	if err := os.MkdirAll(filepath.Dir(unitPath), 0755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(unit, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(unitPath, data, 0644)
}

func isContainedPath(baseDir, candidate string) bool {
	rel, err := filepath.Rel(baseDir, candidate)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func loadReplayReport(dir, unitID string) (hasReplay bool, passRate float64, diffStatus string, err error) {
	reportsDir := filepath.Join(dir, ".gograft", "reports")
	candidates := []string{
		filepath.Join(reportsDir, fmt.Sprintf("rep-%s-replay.json", filepath.FromSlash(unitID))),
		filepath.Join(reportsDir, fmt.Sprintf("rep-%s-replay.json", strings.ReplaceAll(unitID, "/", "-"))),
		filepath.Join(reportsDir, fmt.Sprintf("rep-%s-replay.json", strings.ReplaceAll(unitID, "/", "_"))),
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, p := range candidates {
		cleaned := filepath.Clean(p)
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		if !isContainedPath(reportsDir, cleaned) {
			continue
		}
		data, readErr := os.ReadFile(cleaned)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			return false, 0, "unknown", readErr
		}
		var rep replay.ReplayReport
		if uErr := json.Unmarshal(data, &rep); uErr != nil {
			return false, 0, "unknown", fmt.Errorf("malformed replay report %s: %w", cleaned, uErr)
		}
		if rep.TotalCases > 0 {
			passRate = float64(rep.PassedCases) / float64(rep.TotalCases) * 100.0
		}
		switch {
		case rep.FailedCases > 0:
			diffStatus = "fail"
		case rep.TotalCases > 0 && rep.PassedCases == rep.TotalCases:
			diffStatus = "pass"
		default:
			diffStatus = "unknown"
		}
		return true, passRate, diffStatus, nil
	}
	return false, 0, "not run", nil
}

func loadGateStatus(store *state.Store, unitID string) (string, error) {
	list, err := store.ListEvidenceForUnit(unitID)
	if err != nil {
		return "unknown", err
	}
	if len(list) == 0 {
		return "not run", nil
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].VerifiedAt > list[j].VerifiedAt
	})
	latest := list[0]
	if latest.MismatchesCount > 0 {
		return "fail", nil
	}
	hasPass := false
	hasSkipped := false
	for _, chk := range latest.Checks {
		switch chk.Status {
		case adapterkit.StatusFail:
			return "fail", nil
		case adapterkit.StatusPass:
			hasPass = true
		case adapterkit.StatusSkipped:
			hasSkipped = true
		}
	}
	switch {
	case hasPass:
		return "pass", nil
	case hasSkipped:
		return "skipped", nil
	default:
		return "unknown", nil
	}
}

func loadBenchmarkSummary(dir, unitID string) (*BenchmarkSummary, error) {
	reportsDir := filepath.Join(dir, ".gograft", "reports")
	sanitized := strings.ReplaceAll(unitID, "/", "_")
	candidates := []string{
		filepath.Join(reportsDir, fmt.Sprintf("bench_%s.json", sanitized)),
		filepath.Join(reportsDir, fmt.Sprintf("bench_%s.json", strings.ReplaceAll(unitID, "/", "-"))),
	}

	seen := make(map[string]struct{}, len(candidates))
	for _, p := range candidates {
		cleaned := filepath.Clean(p)
		if _, dup := seen[cleaned]; dup {
			continue
		}
		seen[cleaned] = struct{}{}
		if !isContainedPath(reportsDir, cleaned) {
			continue
		}
		data, readErr := os.ReadFile(cleaned)
		if readErr != nil {
			if errors.Is(readErr, os.ErrNotExist) {
				continue
			}
			return nil, readErr
		}
		var out bench.Output
		if uErr := json.Unmarshal(data, &out); uErr != nil {
			return nil, fmt.Errorf("malformed benchmark report %s: %w", cleaned, uErr)
		}
		return &BenchmarkSummary{
			GoP50MS:     out.Go.P50NS / 1e6,
			AllocsPerOp: int(out.Go.AllocsPerOp),
		}, nil
	}
	return nil, nil
}

func countCases(dir, unitID string) int {
	casesDir := filepath.Join(dir, ".gograft", "cases")
	candidates := []string{
		filepath.Join(casesDir, unitID+".jsonl"),
		filepath.Join(casesDir, filepath.FromSlash(unitID)+".jsonl"),
		filepath.Join(casesDir, strings.ReplaceAll(unitID, "/", "-")+".jsonl"),
		filepath.Join(casesDir, strings.ReplaceAll(unitID, "/", "_")+".jsonl"),
	}

	for _, p := range candidates {
		cleaned := filepath.Clean(p)
		if !isContainedPath(casesDir, cleaned) {
			continue
		}
		f, err := os.Open(cleaned)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 64*1024), 10*1024*1024)
		count := 0
		for scanner.Scan() {
			if strings.TrimSpace(scanner.Text()) != "" {
				count++
			}
		}
		_ = f.Close()
		return count
	}
	return 0
}
