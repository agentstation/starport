package cli

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/config"
	"github.com/stretchr/testify/require"
)

func TestConfigPathsUsesEffectivePrimaryFileWithoutCreatingState(t *testing.T) {
	paths := config.PathsForConfigDir(t.TempDir())
	selected := filepath.Join(t.TempDir(), "selected-data")
	require.NoError(t, os.WriteFile(paths.ConfigFile, []byte("STARPORT_DATA_DIR="+selected+"\nSTARPORT_SECURITY_MASTER_KEY=do-not-print-this-key-with-32-bytes\n"), 0o600))
	loader := config.NewLoader().WithEnvironment(map[string]string{"STARPORT_CONFIG_DIR": paths.ConfigDir})
	deps, stdout, _ := testDependencies()
	deps.LoadConfig = func(ctx context.Context) (*config.Config, error) { return loader.Load(ctx) }
	deps.ResolvePaths = func(context.Context) (config.Paths, error) { return paths, nil }
	require.NoError(t, Run(t.Context(), []string{"starport", "config", "paths", "--json"}, deps))
	var got config.Paths
	require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
	require.Equal(t, selected, got.DataDir)
	require.NotContains(t, stdout.String(), "do-not-print-this-key-with-32-bytes")
	require.NoDirExists(t, selected)
}

func TestConfigPathsTextIncludesRuntimeAndStorageLocations(t *testing.T) {
	paths := config.PathsForConfigDir(t.TempDir())
	loader := config.NewLoader().WithPaths(paths).WithEnvironment(nil).WithEnvFiles()
	cfg, err := loader.Load(t.Context())
	require.NoError(t, err)
	deps, stdout, _ := testDependencies()
	deps.LoadConfig = func(context.Context) (*config.Config, error) { return cfg, nil }
	require.NoError(t, Run(t.Context(), []string{"starport", "config", "paths"}, deps))
	for _, location := range []string{paths.ConfigFile, paths.StateDir, paths.CacheDir, paths.RuntimeDir, paths.BaselineDir, paths.BadgerDir, paths.SQLiteFile, paths.FilesDir, paths.LocalTokenFile} {
		require.Contains(t, stdout.String(), location)
	}
}

func TestConfigPathsReportsRetainedSchedulerIdentity(t *testing.T) {
	paths := config.PathsForConfigDir(t.TempDir())
	cfg, err := config.NewLoader().WithPaths(paths).WithEnvironment(nil).WithEnvFiles().Load(t.Context())
	require.NoError(t, err)
	for _, test := range []struct {
		name     string
		inspect  SchedulerIdentityInspector
		want     schedulerIdentityReport
		text     []string
		withheld []string
	}{
		{
			name: "retained",
			inspect: func(_ context.Context, got *config.Config) (catalog.RetainedSchedulerIdentity, error) {
				require.Same(t, cfg, got)
				return catalog.RetainedSchedulerIdentity{Status: "retained", Identity: "c0ffee", Origin: "instance_seed"}, nil
			},
			want:     schedulerIdentityReport{RetainedSchedulerIdentity: catalog.RetainedSchedulerIdentity{Status: "retained", Identity: "c0ffee", Origin: "instance_seed"}},
			text:     []string{"Scheduler identity status: retained\n", "Scheduler identity: c0ffee\n", "Scheduler identity origin: instance_seed\n"},
			withheld: []string{"Scheduler identity error"},
		},
		{
			name: "absent",
			inspect: func(context.Context, *config.Config) (catalog.RetainedSchedulerIdentity, error) {
				return catalog.RetainedSchedulerIdentity{Status: "absent"}, nil
			},
			want:     schedulerIdentityReport{RetainedSchedulerIdentity: catalog.RetainedSchedulerIdentity{Status: "absent"}},
			text:     []string{"Scheduler identity status: absent\n"},
			withheld: []string{"Scheduler identity:", "Scheduler identity origin", "Scheduler identity error"},
		},
		{
			name: "inspection failure",
			inspect: func(context.Context, *config.Config) (catalog.RetainedSchedulerIdentity, error) {
				return catalog.RetainedSchedulerIdentity{Status: "unavailable"}, errors.New("owner record unreadable")
			},
			want:     schedulerIdentityReport{RetainedSchedulerIdentity: catalog.RetainedSchedulerIdentity{Status: "unavailable"}, Error: "owner record unreadable"},
			text:     []string{"Scheduler identity status: unavailable\n", "Scheduler identity error: owner record unreadable\n"},
			withheld: []string{"Scheduler identity:", "Scheduler identity origin"},
		},
		{
			name:     "no inspector",
			want:     schedulerIdentityReport{RetainedSchedulerIdentity: catalog.RetainedSchedulerIdentity{Status: "unavailable"}, Error: "this build cannot inspect the scheduler identity"},
			text:     []string{"Scheduler identity status: unavailable\n"},
			withheld: []string{"Scheduler identity:", "Scheduler identity origin"},
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			deps, stdout, _ := testDependencies()
			deps.LoadConfig = func(context.Context) (*config.Config, error) { return cfg, nil }
			deps.InspectSchedulerIdentity = test.inspect
			require.NoError(t, Run(t.Context(), []string{"starport", "config", "paths", "--json"}, deps))
			var got pathsReport
			require.NoError(t, json.Unmarshal(stdout.Bytes(), &got))
			require.Equal(t, cfg.EffectivePaths().RuntimeDir, got.RuntimeDir)
			require.Equal(t, cfg.EffectivePaths().InstanceID, got.InstanceID)
			require.Equal(t, test.want, got.SchedulerIdentity)

			stdout.Reset()
			require.NoError(t, Run(t.Context(), []string{"starport", "config", "paths"}, deps))
			require.Contains(t, stdout.String(), "Instance: default\nScheduler identity status: ")
			for _, line := range test.text {
				require.Contains(t, stdout.String(), line)
			}
			for _, line := range test.withheld {
				require.NotContains(t, stdout.String(), line)
			}
		})
	}
}

func TestConfigPathsFileReportsOmitSchedulerIdentity(t *testing.T) {
	paths := config.PathsForConfigDir(t.TempDir())
	cfg, err := config.NewLoader().WithPaths(paths).WithEnvironment(nil).WithEnvFiles().Load(t.Context())
	require.NoError(t, err)
	deps, stdout, _ := testDependencies()
	deps.LoadConfig = func(context.Context) (*config.Config, error) { return cfg, nil }
	deps.InspectSchedulerIdentity = func(context.Context, *config.Config) (catalog.RetainedSchedulerIdentity, error) {
		t.Fatal("the file report must not inspect the scheduler identity")
		return catalog.RetainedSchedulerIdentity{}, nil
	}
	require.NoError(t, Run(t.Context(), []string{"starport", "config", "paths", "--files"}, deps))
	require.NotContains(t, stdout.String(), "Scheduler identity")
}
