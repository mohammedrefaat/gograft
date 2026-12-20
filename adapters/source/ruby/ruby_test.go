package ruby_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/mohammedrefaat/gograft/adapters/source/ruby"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdapter_DetectAndAnalyzeWaves(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Gemfile"), []byte(`
source "https://rubygems.org"
gem "rails", "~> 7.1"
gem "sidekiq"
`), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "lib"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "math_util.rb"), []byte("module MathUtil\nend\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "lib", "billing.rb"), []byte("require_relative 'math_util'\nclass Billing\nend\n"), 0644))

	adapter := ruby.NewAdapter()
	ok, err := adapter.Detect(context.Background(), dir)
	require.NoError(t, err)
	assert.True(t, ok)

	manifest, err := adapter.Analyze(context.Background(), dir)
	require.NoError(t, err)
	assert.Equal(t, "ruby", manifest.SourceLanguage)
	assert.Equal(t, "go", manifest.TargetLanguage)
	require.Len(t, manifest.Waves, 2)
	assert.Equal(t, []string{"lib/math_util"}, manifest.Waves[0].UnitIDs)
	assert.Equal(t, []string{"lib/billing"}, manifest.Waves[1].UnitIDs)
}

func TestAdapter_DiscoverTests_RSpecAndMinitest(t *testing.T) {
	adapter := ruby.NewAdapter()

	rspecDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(rspecDir, "spec"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(rspecDir, "spec", "billing_spec.rb"), []byte("RSpec.describe 'billing' do end\n"), 0644))
	suite, err := adapter.DiscoverTests(context.Background(), rspecDir)
	require.NoError(t, err)
	assert.Equal(t, ruby.TestFrameworkRSpec, suite.Framework)
	assert.Equal(t, []string{"bundle", "exec", "rspec"}, suite.Command)

	minitestDir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(minitestDir, "test"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(minitestDir, "test", "billing_test.rb"), []byte("class BillingTest; end\n"), 0644))
	suite, err = adapter.DiscoverTests(context.Background(), minitestDir)
	require.NoError(t, err)
	assert.Equal(t, ruby.TestFrameworkMinitest, suite.Framework)
	assert.Equal(t, []string{"bundle", "exec", "rake", "test"}, suite.Command)
}

func TestAdapter_BridgeClientFallback(t *testing.T) {
	code := ruby.RenderBridgeClient("billing-calc", "./#{1+1}/sidecar's")
	assert.Contains(t, code, `ENV["GOGRAFT_BRIDGE"] == "off"`)
	assert.Contains(t, code, `ENV['GOGRAFT_UNIT_BILLING_CALC'] == "original"`)
	assert.Contains(t, code, `'./#{1+1}/sidecar\'s'`)
	assert.Contains(t, code, `Content-Length:`)
}

func TestAdapter_ParenthesizedCallsAndRootDotDiscovery(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "Gemfile"), []byte("gem(\"rails\")\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "z.rb"), []byte("class Z; end\n"), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "a.rb"), []byte("require_relative(\"z.rb\")\n"), 0644))
	require.NoError(t, os.MkdirAll(filepath.Join(dir, "spec"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "spec", "a_spec.rb"), []byte("RSpec.describe 'a' do end\n"), 0644))

	manifest, err := ruby.NewAdapter().Analyze(context.Background(), dir)
	require.NoError(t, err)
	require.Len(t, manifest.Waves, 2)
	assert.Equal(t, []string{"z"}, manifest.Waves[0].UnitIDs)
	assert.Equal(t, []string{"a"}, manifest.Waves[1].UnitIDs)

	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dir))
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	suite, err := ruby.NewAdapter().DiscoverTests(context.Background(), ".")
	require.NoError(t, err)
	assert.Equal(t, ruby.TestFrameworkRSpec, suite.Framework)
	assert.Equal(t, []string{"a_spec.rb"}, suite.Files)
}

func TestAdapter_DetectNegative(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0644))
	ok, err := ruby.NewAdapter().Detect(context.Background(), dir)
	require.NoError(t, err)
	assert.False(t, ok)

	// Detection root "." containing only a .rb file must still be detected.
	dotDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dotDir, "main.rb"), []byte("puts 'hi'\n"), 0644))
	origWD, err := os.Getwd()
	require.NoError(t, err)
	require.NoError(t, os.Chdir(dotDir))
	t.Cleanup(func() { _ = os.Chdir(origWD) })

	okDot, err := ruby.NewAdapter().Detect(context.Background(), ".")
	require.NoError(t, err)
	assert.True(t, okDot)
}
