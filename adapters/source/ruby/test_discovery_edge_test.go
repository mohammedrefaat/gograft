package ruby_test

import (
	"context"
	"testing"

	"github.com/mohammedrefaat/gograft/adapters/source/ruby"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTestDiscoverer_EdgeCases(t *testing.T) {
	tests := []struct {
		name          string
		files         map[string]string
		wantFramework ruby.TestFramework
		wantFiles     []string
		wantCommand   []string
	}{
		{
			name: "minitest_test_prefix",
			files: map[string]string{
				"test/test_billing.rb": "class BillingTest; end\n",
			},
			wantFramework: ruby.TestFrameworkMinitest,
			wantFiles:     []string{"test_billing.rb"},
			wantCommand:   []string{"bundle", "exec", "rake", "test"},
		},
		{
			name: "minitest_suffix_and_prefix_sorted",
			files: map[string]string{
				"test/zeta_test.rb":   "class ZetaTest; end\n",
				"test/alpha_test.rb":  "class AlphaTest; end\n",
				"test/test_helper.rb": "# helper\n",
			},
			wantFramework: ruby.TestFrameworkMinitest,
			wantFiles:     []string{"alpha_test.rb", "test_helper.rb", "zeta_test.rb"},
			wantCommand:   []string{"bundle", "exec", "rake", "test"},
		},
		{
			name: "rspec_takes_precedence_over_minitest",
			files: map[string]string{
				"spec/billing_spec.rb": "RSpec.describe 'billing' do end\n",
				"test/billing_test.rb": "class BillingTest; end\n",
			},
			wantFramework: ruby.TestFrameworkRSpec,
			wantFiles:     []string{"billing_spec.rb"},
			wantCommand:   []string{"bundle", "exec", "rspec"},
		},
		{
			name:          "empty_directory_unknown",
			files:         nil,
			wantFramework: ruby.TestFrameworkUnknown,
		},
		{
			name: "unknown_suite_with_non_test_rb",
			files: map[string]string{
				"app.rb":    "class App; end\n",
				"README.md": "no tests here\n",
			},
			wantFramework: ruby.TestFrameworkUnknown,
		},
		{
			name: "non_rb_test_names_ignored",
			files: map[string]string{
				"test_notes.txt": "not ruby\n",
				"spec_notes.md":  "not ruby\n",
			},
			wantFramework: ruby.TestFrameworkUnknown,
		},
		{
			name: "skips_vendor_hidden_and_node_modules",
			files: map[string]string{
				"vendor/bundle/billing_test.rb":  "class VendoredTest; end\n",
				".hidden/test_hidden.rb":         "class HiddenTest; end\n",
				"node_modules/pkg/thing_test.rb": "class ThingTest; end\n",
				"tmp/test_temp.rb":               "class TempTest; end\n",
				"app_test.rb":                    "class AppTest; end\n",
			},
			wantFramework: ruby.TestFrameworkMinitest,
			wantFiles:     []string{"app_test.rb"},
			wantCommand:   []string{"bundle", "exec", "rake", "test"},
		},
	}

	discoverer := ruby.NewTestDiscoverer()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRubyFiles(t, dir, tc.files)

			suite, err := discoverer.Discover(context.Background(), dir)
			require.NoError(t, err)
			require.NotNil(t, suite)
			assert.Equal(t, tc.wantFramework, suite.Framework)
			assert.Equal(t, tc.wantFiles, suite.Files)
			assert.Equal(t, tc.wantCommand, suite.Command)
		})
	}
}
