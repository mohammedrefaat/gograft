package ruby_test

import (
	"context"
	"testing"

	"github.com/mohammedrefaat/gograft/adapters/source/ruby"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDependencyDiscoverer_CyclicRequireRelativeDeterministic(t *testing.T) {
	tests := []struct {
		name      string
		files     map[string]string
		wantWaves [][]string
	}{
		{
			name: "three_node_cycle",
			files: map[string]string{
				"a.rb": "require_relative 'b'\n",
				"b.rb": "require_relative 'c'\n",
				"c.rb": "require_relative 'a'\n",
			},
			wantWaves: [][]string{{"a"}, {"c"}, {"b"}},
		},
		{
			name: "two_node_cycle",
			files: map[string]string{
				"a.rb": "require_relative 'b'\n",
				"b.rb": "require_relative 'a'\n",
			},
			wantWaves: [][]string{{"a"}, {"b"}},
		},
		{
			name: "self_cycle",
			files: map[string]string{
				"a.rb": "require_relative 'a'\n",
			},
			wantWaves: [][]string{{"a"}},
		},
		{
			name: "cycle_with_independent_unit",
			files: map[string]string{
				"a.rb":    "require_relative 'b'\n",
				"b.rb":    "require_relative 'a'\n",
				"solo.rb": "class Solo\nend\n",
			},
			wantWaves: [][]string{{"solo"}, {"a"}, {"b"}},
		},
	}

	discoverer := ruby.NewDependencyDiscoverer()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRubyFiles(t, dir, tc.files)

			var first *ruby.Project
			for run := 0; run < 5; run++ {
				project, err := discoverer.Discover(context.Background(), dir)
				require.NoError(t, err)
				require.NotNil(t, project)

				waves := make([][]string, 0, len(project.Waves))
				seen := make(map[string]int)
				for i, w := range project.Waves {
					assert.Equal(t, i, w.Number)
					waves = append(waves, w.Units)
					for _, id := range w.Units {
						seen[id]++
					}
				}
				assert.Equal(t, tc.wantWaves, waves, "run %d", run)
				assert.Len(t, seen, len(project.Units), "every unit must be placed exactly once")
				for id, count := range seen {
					assert.Equal(t, 1, count, "unit %s placed %d times", id, count)
				}

				if first == nil {
					first = project
				} else {
					assert.Equal(t, first, project, "discovery must be deterministic across runs")
				}
			}
		})
	}
}

func TestDependencyDiscoverer_FrameworkDetection(t *testing.T) {
	tests := []struct {
		name  string
		files map[string]string
		want  ruby.Framework
	}{
		{
			name:  "rails_gem",
			files: map[string]string{"Gemfile": "gem \"rails\", \"~> 7.1\"\n"},
			want:  ruby.FrameworkRails,
		},
		{
			name:  "sinatra_gem",
			files: map[string]string{"Gemfile": "gem \"sinatra\"\n"},
			want:  ruby.FrameworkSinatra,
		},
		{
			name:  "sidekiq_gem",
			files: map[string]string{"Gemfile": "gem \"sidekiq\"\n"},
			want:  ruby.FrameworkSidekiq,
		},
		{
			name:  "rack_gem",
			files: map[string]string{"Gemfile": "gem \"rack\"\n"},
			want:  ruby.FrameworkRack,
		},
		{
			name:  "rack_via_config_ru",
			files: map[string]string{"config.ru": "run App\n"},
			want:  ruby.FrameworkRack,
		},
		{
			name:  "rails_via_config_application_rb",
			files: map[string]string{"config/application.rb": "module App; end\n"},
			want:  ruby.FrameworkRails,
		},
		{
			name: "rails_gem_takes_priority",
			files: map[string]string{
				"Gemfile":   "gem \"sinatra\"\ngem \"sidekiq\"\ngem \"rack\"\ngem \"rails\"\n",
				"config.ru": "run App\n",
			},
			want: ruby.FrameworkRails,
		},
		{
			name: "sinatra_gem_takes_priority_over_sidekiq_and_rack",
			files: map[string]string{
				"Gemfile": "gem \"rack\"\ngem \"sidekiq\"\ngem \"sinatra\"\n",
			},
			want: ruby.FrameworkSinatra,
		},
		{
			name: "sidekiq_gem_takes_priority_over_rack",
			files: map[string]string{
				"Gemfile": "gem \"rack\"\ngem \"sidekiq\"\n",
			},
			want: ruby.FrameworkSidekiq,
		},
		{
			name: "config_ru_takes_priority_over_application_rb",
			files: map[string]string{
				"config.ru":             "run App\n",
				"config/application.rb": "module App; end\n",
			},
			want: ruby.FrameworkRack,
		},
		{
			name:  "empty_repo_unknown",
			files: nil,
			want:  ruby.FrameworkUnknown,
		},
		{
			name:  "commented_gem_ignored",
			files: map[string]string{"Gemfile": "# gem \"rails\"\n# gem \"sinatra\"\n"},
			want:  ruby.FrameworkUnknown,
		},
	}

	discoverer := ruby.NewDependencyDiscoverer()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			writeRubyFiles(t, dir, tc.files)

			project, err := discoverer.Discover(context.Background(), dir)
			require.NoError(t, err)
			require.NotNil(t, project)
			assert.Equal(t, tc.want, project.Framework)
		})
	}
}
