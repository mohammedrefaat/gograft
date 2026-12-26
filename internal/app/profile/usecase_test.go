package profile_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/internal/app/profile"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/mohammedrefaat/gograft/schemas"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeProfilePort is a fake implementation of profile.ProfilePort for testing.
type fakeProfilePort struct {
	detectLanguageFunc func(ctx context.Context, dir, unitID string) (string, error)
	profileUnitFunc    func(ctx context.Context, dir, unitID, language string, top int) (*profile.ProfileExecutionResult, error)
	saveReportFunc     func(ctx context.Context, dir, unitID string, out *profile.Output) error

	savedReport *profile.Output
}

func (f *fakeProfilePort) DetectLanguage(ctx context.Context, dir, unitID string) (string, error) {
	if f.detectLanguageFunc != nil {
		return f.detectLanguageFunc(ctx, dir, unitID)
	}
	return "python", nil
}

func (f *fakeProfilePort) ProfileUnit(ctx context.Context, dir, unitID, language string, top int) (*profile.ProfileExecutionResult, error) {
	if f.profileUnitFunc != nil {
		return f.profileUnitFunc(ctx, dir, unitID, language, top)
	}
	return &profile.ProfileExecutionResult{
		Language:        "python",
		Profiler:        "cProfile",
		TotalDurationMS: 125.5,
		Candidates: []profile.Candidate{
			{
				FunctionName:      "validate_token",
				File:              "auth/token.py",
				Line:              34,
				SelfPercent:       18.5,
				CumulativePercent: 22.0,
				CallCount:         500,
				IsPureHeuristic:   true,
				PurityReason:      "Algorithmic token computation; no external I/O (heuristic)",
			},
			{
				FunctionName:      "compute_heavy_hash",
				File:              "auth/crypto.py",
				Line:              112,
				SelfPercent:       55.0,
				CumulativePercent: 65.0,
				CallCount:         1200,
				IsPureHeuristic:   true,
				PurityReason:      "CPU-bound cryptographic math without system calls (heuristic)",
			},
			{
				FunctionName:      "fetch_remote_jwks",
				File:              "auth/remote.py",
				Line:              80,
				SelfPercent:       10.0,
				CumulativePercent: 30.0,
				CallCount:         5,
				IsPureHeuristic:   false,
				PurityReason:      "Contains external network I/O calls to remote server (heuristic)",
			},
		},
	}, nil
}

func (f *fakeProfilePort) SaveReport(ctx context.Context, dir, unitID string, out *profile.Output) error {
	f.savedReport = out
	if f.saveReportFunc != nil {
		return f.saveReportFunc(ctx, dir, unitID, out)
	}
	return nil
}

func TestProfile_Success(t *testing.T) {
	port := &fakeProfilePort{}
	uc := profile.New(port)

	out, err := uc.Run(context.Background(), profile.Input{
		UnitID: "unit-auth",
		Top:    2,
	})
	require.NoError(t, err)
	require.NotNil(t, out)

	assert.Equal(t, "unit-auth", out.UnitID)
	assert.Equal(t, "python", out.Language)
	assert.Equal(t, "cProfile", out.Profiler)
	assert.Equal(t, 2, out.Top)
	require.Len(t, out.Candidates, 2)

	// Check ranking: compute_heavy_hash (55%) must be Rank 1, validate_token (18.5%) must be Rank 2
	assert.Equal(t, 1, out.Candidates[0].Rank)
	assert.Equal(t, "compute_heavy_hash", out.Candidates[0].FunctionName)
	assert.Equal(t, 55.0, out.Candidates[0].SelfPercent)
	assert.True(t, out.Candidates[0].IsPureHeuristic)
	assert.Contains(t, out.Candidates[0].PurityReason, "heuristic")

	assert.Equal(t, 2, out.Candidates[1].Rank)
	assert.Equal(t, "validate_token", out.Candidates[1].FunctionName)
	assert.Equal(t, 18.5, out.Candidates[1].SelfPercent)

	assert.NotEmpty(t, out.Summary)
	assert.NotEmpty(t, out.Timestamp)

	// Validate against schemas/v2/profile.report.schema.json
	data, err := json.Marshal(out)
	require.NoError(t, err)
	err = schemas.ValidateV2("profile.report.schema.json", data)
	require.NoError(t, err, "profile output JSON must satisfy v2 schema: %s", string(data))
}

func TestProfile_PurityHeuristic(t *testing.T) {
	port := &fakeProfilePort{}
	uc := profile.New(port)

	out, err := uc.Run(context.Background(), profile.Input{
		UnitID: "unit-auth",
		Top:    5,
	})
	require.NoError(t, err)
	require.Len(t, out.Candidates, 3)

	// Find impure candidate
	var impureCandidate *profile.Candidate
	for i := range out.Candidates {
		if !out.Candidates[i].IsPureHeuristic {
			impureCandidate = &out.Candidates[i]
			break
		}
	}
	require.NotNil(t, impureCandidate)
	assert.Equal(t, "fetch_remote_jwks", impureCandidate.FunctionName)
	assert.False(t, impureCandidate.IsPureHeuristic)
	assert.Contains(t, impureCandidate.PurityReason, "heuristic")
}

func TestProfile_ValidationErrors(t *testing.T) {
	uc := profile.New(&fakeProfilePort{})

	_, err := uc.Run(context.Background(), profile.Input{})
	assert.ErrorContains(t, err, "unit ID is required")
}

func TestProfile_LargeInt64CallCount(t *testing.T) {
	port := &fakeProfilePort{
		profileUnitFunc: func(ctx context.Context, dir, unitID, language string, top int) (*profile.ProfileExecutionResult, error) {
			return &profile.ProfileExecutionResult{
				Language:        "python",
				Profiler:        "cProfile",
				TotalDurationMS: 42.0,
				Candidates: []profile.Candidate{
					{
						FunctionName:      "hot_loop",
						File:              "loop.py",
						Line:              10,
						SelfPercent:       90.0,
						CumulativePercent: 95.0,
						CallCount:         5_000_000_000,
						IsPureHeuristic:   true,
						PurityReason:      "pure loop (heuristic)",
					},
				},
			}, nil
		},
	}

	out, err := profile.New(port).Run(context.Background(), profile.Input{UnitID: "unit-loop", Top: 5})
	require.NoError(t, err)
	require.Len(t, out.Candidates, 1)
	assert.Equal(t, int64(5_000_000_000), out.Candidates[0].CallCount)

	data, err := json.Marshal(out)
	require.NoError(t, err)
	require.NoError(t, schemas.ValidateV2("profile.report.schema.json", data))
}

func TestProfile_DefaultPortNotSupported(t *testing.T) {
	tests := []struct {
		name     string
		language string
		files    map[string]string
		unitID   string
	}{
		{
			name:     "empty_go_manifest",
			language: "go",
			unitID:   "pkg/hash",
		},
		{
			name:   "go_file_only",
			files:  map[string]string{"main.go": "package main\nfunc main() {}\n"},
			unitID: "main",
		},
		{
			name:     "empty_typescript_manifest",
			language: "typescript",
			unitID:   "pkg/tokenizer",
		},
		{
			name:   "typescript_file_only",
			files:  map[string]string{"src/index.ts": "export const x = 1;\n"},
			unitID: "src/index",
		},
		{
			name:     "empty_python_manifest",
			language: "python",
			unitID:   "core/transform",
		},
		{
			name:   "python_file_with_def",
			files:  map[string]string{"calc.py": "def compute():\n    return 1\n"},
			unitID: "calc",
		},
		{
			name:   "empty_dir_unknown_language",
			unitID: "unit-empty",
		},
		{
			name:     "unsupported_ruby",
			language: "ruby",
			unitID:   "lib/foo",
		},
	}

	forbidden := []string{
		"parseTokenStream",
		"src/parser.ts:88",
		"FastHash",
		"pkg/hash/hasher.go",
		"compute_metrics",
		"core/calculator.py",
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			tempDir := t.TempDir()
			if tc.language != "" {
				manifestDir := filepath.Join(tempDir, ".gograft")
				require.NoError(t, os.MkdirAll(manifestDir, 0755))
				manifest := adapterkit.Manifest{
					SchemaVersion:  adapterkit.SchemaVersionV1,
					ProjectName:    tc.name,
					SourceLanguage: tc.language,
					TargetLanguage: "go",
					Units:          []string{tc.unitID},
				}
				data, err := json.Marshal(manifest)
				require.NoError(t, err)
				require.NoError(t, os.WriteFile(filepath.Join(manifestDir, "manifest.json"), data, 0644))
			}
			for rel, content := range tc.files {
				full := filepath.Join(tempDir, rel)
				require.NoError(t, os.MkdirAll(filepath.Dir(full), 0755))
				require.NoError(t, os.WriteFile(full, []byte(content), 0644))
			}

			out, err := profile.Run(context.Background(), profile.Input{
				UnitID: tc.unitID,
				Top:    5,
				Dir:    tempDir,
			})
			require.Error(t, err)
			assert.Nil(t, out)
			assert.Contains(t, err.Error(), "not supported")
			for _, f := range forbidden {
				assert.NotContains(t, err.Error(), f)
			}
		})
	}
}
