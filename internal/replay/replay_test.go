package replay_test

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mohammedrefaat/gograft/internal/comparator"
	"github.com/mohammedrefaat/gograft/internal/replay"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// mockReplayDriver simulates execution with artificial delays.
type mockReplayDriver struct {
	responder func(ctx context.Context, c *adapterkit.Case) (*adapterkit.CaseOutput, error)
}

func (m *mockReplayDriver) DriverName() string {
	return "mock-driver"
}

func (m *mockReplayDriver) ExecuteCase(ctx context.Context, c *adapterkit.Case) (*adapterkit.CaseOutput, error) {
	if m.responder != nil {
		return m.responder(ctx, c)
	}
	// Default echo output
	return &c.ExpectedOutput, nil
}

func (m *mockReplayDriver) Close() error {
	return nil
}

func generateTestCases(count int) []*adapterkit.Case {
	cases := make([]*adapterkit.Case, count)
	// Create cases with unordered IDs so we can assert sorting
	r := rand.New(rand.NewSource(42))
	perm := r.Perm(count)

	for i, idx := range perm {
		caseID := fmt.Sprintf("case-%03d", idx)
		cases[i] = &adapterkit.Case{
			SchemaVersion: adapterkit.SchemaVersionV1Alpha1,
			CaseID:        caseID,
			UnitID:        "checkout",
			Kind:          adapterkit.KindHappy,
			Input: adapterkit.CaseInput{
				Method: "POST",
				Path:   fmt.Sprintf("/item/%d", idx),
			},
			ExpectedOutput: adapterkit.CaseOutput{
				StatusCode: 200,
				Body:       fmt.Sprintf(`{"item_id": %d, "status": "added"}`, idx),
			},
		}
	}
	return cases
}

func TestConcurrentDeterministicReplay_ByteIdenticalReports(t *testing.T) {
	cases := generateTestCases(30)
	ctx := context.Background()

	engine := replay.New(
		replay.WithJobs(4),
		replay.WithTimeout(5*time.Second),
	)

	// Driver introduces random jitter to ensure goroutines complete out of order
	driver := &mockReplayDriver{
		responder: func(ctx context.Context, c *adapterkit.Case) (*adapterkit.CaseOutput, error) {
			sleepMs := rand.Intn(10) + 1
			time.Sleep(time.Duration(sleepMs) * time.Millisecond)
			return &c.ExpectedOutput, nil
		},
	}

	// Run 1
	rep1, err := engine.ReplayCases(ctx, "checkout", cases, driver)
	require.NoError(t, err)
	require.True(t, rep1.PassedCases == rep1.TotalCases)

	// Run 2
	rep2, err := engine.ReplayCases(ctx, "checkout", cases, driver)
	require.NoError(t, err)

	// Run 3
	rep3, err := engine.ReplayCases(ctx, "checkout", cases, driver)
	require.NoError(t, err)

	// Verify sorting by case_id
	for i := 0; i < len(rep1.Results)-1; i++ {
		assert.True(t, rep1.Results[i].CaseID < rep1.Results[i+1].CaseID,
			"results must be strictly ordered by case_id: %s < %s",
			rep1.Results[i].CaseID, rep1.Results[i+1].CaseID)
	}

	// Normalize duration for byte-level comparison of reports
	for i := range rep1.Results {
		rep1.Results[i].DurationMS = 0
		rep2.Results[i].DurationMS = 0
		rep3.Results[i].DurationMS = 0
	}

	json1, err := rep1.ToJSON()
	require.NoError(t, err)
	json2, err := rep2.ToJSON()
	require.NoError(t, err)
	json3, err := rep3.ToJSON()
	require.NoError(t, err)

	// Assert byte-identical outputs across repeated runs (M1 Exit Gate requirement)
	assert.True(t, bytes.Equal(json1, json2), "Run 1 and Run 2 reports must be byte-identical")
	assert.True(t, bytes.Equal(json2, json3), "Run 2 and Run 3 reports must be byte-identical")

	// Verify markdown output
	md1 := rep1.ToMarkdown()
	md2 := rep2.ToMarkdown()
	assert.Equal(t, md1, md2)
	assert.Contains(t, md1, "### Replay Report: checkout")
	assert.Contains(t, md1, "case-000")
	assert.Contains(t, md1, "case-029")
}

func TestReplay_DetectsMismatches(t *testing.T) {
	ctx := context.Background()
	engine := replay.New(replay.WithJobs(2))

	cases := []*adapterkit.Case{
		{
			CaseID: "case-pass",
			UnitID: "auth",
			Kind:   adapterkit.KindHappy,
			ExpectedOutput: adapterkit.CaseOutput{
				StatusCode: 200,
				Body:       `{"status":"ok"}`,
			},
		},
		{
			CaseID: "case-fail",
			UnitID: "auth",
			Kind:   adapterkit.KindEdge,
			ExpectedOutput: adapterkit.CaseOutput{
				StatusCode: 200,
				Body:       `{"status":"ok"}`,
			},
		},
	}

	driver := &mockReplayDriver{
		responder: func(ctx context.Context, c *adapterkit.Case) (*adapterkit.CaseOutput, error) {
			if c.CaseID == "case-fail" {
				// Inject status code discrepancy
				return &adapterkit.CaseOutput{
					StatusCode: 500,
					Body:       `{"error":"internal"}`,
				}, nil
			}
			return &c.ExpectedOutput, nil
		},
	}

	report, err := engine.ReplayCases(ctx, "auth", cases, driver)
	require.NoError(t, err)

	assert.Equal(t, 2, report.TotalCases)
	assert.Equal(t, 1, report.PassedCases)
	assert.Equal(t, 1, report.FailedCases)
	assert.Contains(t, report.Summary, "1/2 cases failed")

	// Results must be sorted: case-fail, case-pass
	assert.Equal(t, "case-fail", report.Results[0].CaseID)
	assert.False(t, report.Results[0].Passed)
	assert.NotEmpty(t, report.Results[0].Mismatches)

	assert.Equal(t, "case-pass", report.Results[1].CaseID)
	assert.True(t, report.Results[1].Passed)
}

func TestReplaySequences_StatefulExecution(t *testing.T) {
	ctx := context.Background()
	engine := replay.New(replay.WithJobs(3))

	// Two independent stateful sequences
	seq1 := []*adapterkit.Case{
		{
			CaseID:         "seq1-step1-login",
			UnitID:         "shop",
			ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Body: `{"step": 1}`},
		},
		{
			CaseID:         "seq1-step2-checkout",
			UnitID:         "shop",
			ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Body: `{"step": 2}`},
		},
	}

	seq2 := []*adapterkit.Case{
		{
			CaseID:         "seq2-step1-login",
			UnitID:         "shop",
			ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Body: `{"step": 1}`},
		},
		{
			CaseID:         "seq2-step2-checkout",
			UnitID:         "shop",
			ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Body: `{"step": 2}`},
		},
	}

	var serverCreated atomic.Int32
	factory := func(ctx context.Context, port int, workDir string) (adapterkit.Replay, error) {
		assert.Greater(t, port, 0)
		assert.DirExists(t, workDir)
		serverCreated.Add(1)
		return &mockReplayDriver{}, nil
	}

	report, err := engine.ReplaySequences(ctx, "shop", [][]*adapterkit.Case{seq1, seq2}, factory)
	require.NoError(t, err)
	assert.Equal(t, int32(2), serverCreated.Load())

	assert.Equal(t, 4, report.TotalCases)
	assert.Equal(t, 4, report.PassedCases)
	assert.Equal(t, 0, report.FailedCases)

	// Verify all 4 results sorted by CaseID
	expectedOrder := []string{"seq1-step1-login", "seq1-step2-checkout", "seq2-step1-login", "seq2-step2-checkout"}
	for i, expectedID := range expectedOrder {
		assert.Equal(t, expectedID, report.Results[i].CaseID)
	}
}

func TestGetFreePort(t *testing.T) {
	port, err := replay.GetFreePort()
	require.NoError(t, err)
	assert.Greater(t, port, 1024)
	assert.Less(t, port, 65536)
}

func TestIsCLICase(t *testing.T) {
	tests := []struct {
		name   string
		c      *adapterkit.Case
		actual *adapterkit.CaseOutput
		want   bool
	}{
		{
			name: "argv without method/path is CLI even if status_code set",
			c: &adapterkit.Case{
				Input:          adapterkit.CaseInput{Argv: []string{"node", "app.js"}},
				ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Stdout: "ok", ExitCode: 0},
			},
			want: true,
		},
		{
			name: "method marks HTTP case",
			c: &adapterkit.Case{
				Input:          adapterkit.CaseInput{Method: "GET", Path: "/health"},
				ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Body: `{"ok":true}`},
			},
			want: false,
		},
		{
			name: "empty input with stdout/exit_code is CLI",
			c: &adapterkit.Case{
				Input:          adapterkit.CaseInput{},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: "total=100\n", ExitCode: 0},
			},
			want: true,
		},
		{
			name: "empty input with status_code is HTTP",
			c: &adapterkit.Case{
				Input:          adapterkit.CaseInput{},
				ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Body: `{"ok":true}`},
			},
			want: false,
		},
		{
			name: "empty input and empty outputs default to CLI",
			c: &adapterkit.Case{
				Input:          adapterkit.CaseInput{},
				ExpectedOutput: adapterkit.CaseOutput{},
			},
			actual: &adapterkit.CaseOutput{},
			want:   true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, replay.IsCLICase(tt.c, tt.actual))
		})
	}
}

func TestReplay_CLICaseShapeAndF1Regression(t *testing.T) {
	ctx := context.Background()

	tests := []struct {
		name     string
		mode     string
		testCase *adapterkit.Case
		actual   *adapterkit.CaseOutput
		wantPass bool
		wantPath string
	}{
		{
			name: "F1 reproduction: CLI port prints total=999999 instead of total=100",
			testCase: &adapterkit.Case{
				CaseID:         "cli-f1-stdout",
				UnitID:         "calc",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Argv: []string{"calc", "sum"}},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: "total=100\n", ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{Stdout: "total=999999\n", ExitCode: 0},
			wantPass: false,
			wantPath: "stdout",
		},
		{
			name: "F1 reproduction: CLI port exits with code 7 instead of 0",
			testCase: &adapterkit.Case{
				CaseID:         "cli-f1-exit",
				UnitID:         "calc",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Argv: []string{"calc", "sum"}},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: "total=100\n", ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{Stdout: "total=100\n", ExitCode: 7},
			wantPass: false,
			wantPath: "exit_code",
		},
		{
			name: "extra stdout where none was expected fails",
			testCase: &adapterkit.Case{
				CaseID:         "cli-extra-stdout",
				UnitID:         "calc",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Argv: []string{"calc", "noop"}},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: "", ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{Stdout: "unexpected output\n", ExitCode: 0},
			wantPass: false,
			wantPath: "stdout",
		},
		{
			name: "extra stderr where none was expected fails",
			testCase: &adapterkit.Case{
				CaseID:         "cli-extra-stderr",
				UnitID:         "calc",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Argv: []string{"calc", "sum"}},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: "total=100\n", Stderr: "", ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{Stdout: "total=100\n", Stderr: "warning\n", ExitCode: 0},
			wantPass: false,
			wantPath: "stderr",
		},
		{
			name: "correct CLI port passes",
			testCase: &adapterkit.Case{
				CaseID:         "cli-pass",
				UnitID:         "calc",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Argv: []string{"calc", "sum"}},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: "total=100\n", Stderr: "", ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{Stdout: "total=100\n", Stderr: "", ExitCode: 0},
			wantPass: true,
		},
		{
			name: "plain-text CLI trap case compares stdout and exit_code instead of JSON error",
			testCase: &adapterkit.Case{
				CaseID:         "cli-trap-plain",
				UnitID:         "calc",
				Kind:           adapterkit.KindTrap,
				TrapType:       "numeric",
				Input:          adapterkit.CaseInput{Argv: []string{"calc", "-0"}},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: "total=0\n", ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{Stdout: "total=-0\n", ExitCode: 0},
			wantPass: false,
			wantPath: "stdout",
		},
		{
			name: "subprocess case with non-zero status_code still fails on wrong exit code under explicit http_contract",
			mode: comparator.ModeHTTPContract,
			testCase: &adapterkit.Case{
				CaseID:         "cli-ts-exit",
				UnitID:         "calc",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Argv: []string{"node", "calc.js"}},
				ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Stdout: "total=100\n", ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{StatusCode: 200, Stdout: "total=100\n", ExitCode: 7},
			wantPass: false,
			wantPath: "exit_code",
		},
		{
			name: "CLI case with explicit structural_json mode still fails on wrong exit code",
			mode: comparator.ModeStructuralJSON,
			testCase: &adapterkit.Case{
				CaseID:         "cli-json-exit",
				UnitID:         "calc",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Argv: []string{"calc", "--json"}},
				ExpectedOutput: adapterkit.CaseOutput{Stdout: `{"total":100}`, Body: map[string]any{"total": 100}, ExitCode: 0},
			},
			actual:   &adapterkit.CaseOutput{Stdout: `{"total":100}`, Body: map[string]any{"total": 100}, ExitCode: 7},
			wantPass: false,
			wantPath: "exit_code",
		},
		{
			name: "HTTP case unchanged under default mode",
			testCase: &adapterkit.Case{
				CaseID:         "http-pass",
				UnitID:         "api",
				Kind:           adapterkit.KindHappy,
				Input:          adapterkit.CaseInput{Method: "GET", Path: "/total"},
				ExpectedOutput: adapterkit.CaseOutput{StatusCode: 200, Headers: map[string]string{"Content-Type": "application/json"}, Body: `{"a":1,"b":2}`, Stdout: `{"a":1,"b":2}`},
			},
			actual:   &adapterkit.CaseOutput{StatusCode: 200, Headers: map[string]string{"content-type": "application/json"}, Body: `{"b":2,"a":1}`, Stdout: `{"b":2,"a":1}`},
			wantPass: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var opts []replay.Option
			if tt.mode != "" {
				opts = append(opts, replay.WithMode(tt.mode))
			}
			engine := replay.New(opts...)
			driver := &mockReplayDriver{
				responder: func(ctx context.Context, c *adapterkit.Case) (*adapterkit.CaseOutput, error) {
					return tt.actual, nil
				},
			}

			report, err := engine.ReplayCases(ctx, tt.testCase.UnitID, []*adapterkit.Case{tt.testCase}, driver)
			require.NoError(t, err)
			require.Len(t, report.Results, 1)

			res := report.Results[0]
			assert.Equal(t, tt.wantPass, res.Passed, "error=%q mismatches=%+v", res.Error, res.Mismatches)
			assert.Empty(t, res.Error)
			if tt.wantPass {
				assert.Equal(t, 1, report.PassedCases)
				assert.Equal(t, 0, report.FailedCases)
				return
			}
			assert.Equal(t, 0, report.PassedCases)
			assert.Equal(t, 1, report.FailedCases)
			require.NotEmpty(t, res.Mismatches)
			var paths []string
			for _, m := range res.Mismatches {
				paths = append(paths, m.Path)
			}
			assert.Contains(t, paths, tt.wantPath)
		})
	}
}
