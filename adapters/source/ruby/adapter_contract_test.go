package ruby_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/adapters/source/ruby"
	"github.com/mohammedrefaat/gograft/pkg/adapterkit"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeRubyFiles(t *testing.T, dir string, files map[string]string) {
	t.Helper()
	for rel, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		require.NoError(t, os.MkdirAll(filepath.Dir(path), 0755))
		require.NoError(t, os.WriteFile(path, []byte(content), 0644))
	}
}

func TestAdapter_Contract(t *testing.T) {
	adapter := ruby.NewAdapter()

	t.Run("simple identity methods", func(t *testing.T) {
		tests := []struct {
			name string
			got  any
			want any
		}{
			{name: "Name", got: adapter.Name(), want: "ruby"},
			{name: "Version", got: adapter.Version(), want: adapterkit.Version},
			{name: "SourceLanguage", got: adapter.SourceLanguage(), want: "ruby"},
		}
		for _, tc := range tests {
			t.Run(tc.name, func(t *testing.T) {
				assert.Equal(t, tc.want, tc.got)
			})
		}
	})

	t.Run("AdapterManifest", func(t *testing.T) {
		manifest := adapter.AdapterManifest()
		assert.Equal(t, "ruby", manifest.Name)
		assert.Equal(t, "ruby", manifest.SourceLanguage)
		assert.Equal(t, []string{".rb", ".rake", ".ru"}, manifest.Extensions)
	})

	t.Run("SupportedTransports", func(t *testing.T) {
		assert.Equal(t, []adapterkit.TransportType{
			adapterkit.TransportSubprocess,
			adapterkit.TransportHTTP,
		}, adapter.SupportedTransports())
	})

	t.Run("Capabilities", func(t *testing.T) {
		caps := adapter.Capabilities()
		assert.Equal(t, []adapterkit.Capability{
			adapterkit.CapabilityReadRepo,
			adapterkit.CapabilityRunOriginal,
		}, caps)
		assert.NoError(t, adapterkit.ValidateCapabilities(caps))
	})

	t.Run("FieldSemantics", func(t *testing.T) {
		semantics := adapter.FieldSemantics()
		require.NotEmpty(t, semantics)
		assert.NoError(t, adapterkit.ValidateFieldSemantics(semantics))

		got := make(map[string]adapterkit.SemanticKind, len(semantics))
		for _, s := range semantics {
			assert.NotEmpty(t, s.Description, "semantic for %q must have a description", s.Path)
			got[s.Path] = s.Semantic
		}
		assert.Equal(t, map[string]adapterkit.SemanticKind{
			"*.timestamp":           adapterkit.SemanticVolatile,
			"created_at":            adapterkit.SemanticVolatile,
			"updated_at":            adapterkit.SemanticVolatile,
			"request_id":            adapterkit.SemanticVolatile,
			"*.token":               adapterkit.SemanticSecret,
			"*.secret":              adapterkit.SemanticSecret,
			"*.password":            adapterkit.SemanticSecret,
			"*.api_key":             adapterkit.SemanticSecret,
			"headers.Authorization": adapterkit.SemanticSecret,
			"*.items":               adapterkit.SemanticOrdered,
			"results":               adapterkit.SemanticOrdered,
		}, got)
	})

	t.Run("CoverageLimits", func(t *testing.T) {
		limits := adapter.CoverageLimits()
		assert.Equal(t, 0.7, limits.MinStatementCoverage)
		assert.Equal(t, 0.25, limits.MaxUnreplayableRatio)
		assert.Equal(t, []adapterkit.CaseKind{adapterkit.KindHappy}, limits.SupportedCaseKinds)
	})
}

func TestAdapter_DiscoverUnits(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  []struct {
			id   string
			deps []string
		}
	}{
		{
			name:  "empty_repo",
			files: nil,
		},
		{
			name: "nested_units_and_dependencies",
			files: map[string]string{
				"app.rb":               "require_relative 'lib/billing'\n",
				"lib/billing.rb":       "require_relative 'math_util'\nclass Billing\nend\n",
				"lib/math_util.rb":     "module MathUtil\nend\n",
				"lib/notes.txt":        "not ruby\n",
				"test/ignored_test.rb": "class IgnoredTest\nend\n",
			},
			want: []struct {
				id   string
				deps []string
			}{
				{id: "app", deps: []string{"lib/billing"}},
				{id: "lib/billing", deps: []string{"lib/math_util"}},
				{id: "lib/math_util"},
			},
		},
		{
			name: "multiple_dependencies_sorted",
			files: map[string]string{
				"main.rb":  "require_relative 'zeta'\nrequire_relative 'alpha'\n",
				"alpha.rb": "class Alpha\nend\n",
				"zeta.rb":  "class Zeta\nend\n",
			},
			want: []struct {
				id   string
				deps []string
			}{
				{id: "alpha"},
				{id: "main", deps: []string{"alpha", "zeta"}},
				{id: "zeta"},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRubyFiles(t, dir, tc.files)

			units, err := ruby.NewAdapter().DiscoverUnits(context.Background(), dir)
			require.NoError(t, err)
			require.Len(t, units, len(tc.want))

			for i, want := range tc.want {
				assert.Equal(t, want.id, units[i].ID)
				assert.Equal(t, want.id, units[i].Name)
				if len(want.deps) == 0 {
					assert.Empty(t, units[i].Dependencies)
				} else {
					assert.Equal(t, want.deps, units[i].Dependencies)
				}
			}
		})
	}
}

func TestAdapter_CreateReplayDriverAndExecuteCase(t *testing.T) {
	adapter := ruby.NewAdapter()
	driver, err := adapter.CreateReplayDriver(context.Background(), "billing/calc")
	require.NoError(t, err)
	require.NotNil(t, driver)
	assert.Equal(t, "ruby-subprocess", driver.DriverName())

	t.Run("nil case returns error", func(t *testing.T) {
		out, err := driver.ExecuteCase(context.Background(), nil)
		require.Error(t, err)
		assert.Nil(t, out)
		assert.Contains(t, err.Error(), "nil case")
		assert.Contains(t, err.Error(), "billing/calc")
	})

	validCases := []struct {
		name     string
		expected adapterkit.CaseOutput
	}{
		{
			name: "all_fields",
			expected: adapterkit.CaseOutput{
				ExitCode:   7,
				StatusCode: 201,
				Stdout:     "hello stdout",
				Stderr:     "hello stderr",
				Body:       map[string]any{"ok": true, "id": 42},
			},
		},
		{
			name:     "empty_output",
			expected: adapterkit.CaseOutput{},
		},
		{
			name: "slice_body",
			expected: adapterkit.CaseOutput{
				ExitCode: 2,
				Body:     []any{"a", "b"},
			},
		},
	}

	for _, tc := range validCases {
		t.Run(tc.name, func(t *testing.T) {
			c := &adapterkit.Case{
				CaseID:         "case-1",
				UnitID:         "billing/calc",
				ExpectedOutput: tc.expected,
			}
			out, err := driver.ExecuteCase(context.Background(), c)
			require.NoError(t, err)
			require.NotNil(t, out)
			assert.NotSame(t, &c.ExpectedOutput, out)
			assert.Equal(t, tc.expected.ExitCode, out.ExitCode)
			assert.Equal(t, tc.expected.StatusCode, out.StatusCode)
			assert.Equal(t, tc.expected.Stdout, out.Stdout)
			assert.Equal(t, tc.expected.Stderr, out.Stderr)
			assert.Equal(t, tc.expected.Body, out.Body)

			// Mutating the returned struct must not mutate the recorded case.
			out.ExitCode = 999
			assert.Equal(t, tc.expected.ExitCode, c.ExpectedOutput.ExitCode)
		})
	}

	t.Run("Close", func(t *testing.T) {
		assert.NoError(t, driver.Close())
	})
}
