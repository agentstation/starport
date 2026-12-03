package sourcecache

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/agentstation/starmap/acquisition"
	"github.com/agentstation/starmap/pkg/catalogs"
	"github.com/agentstation/starmap/pkg/productpaths"
	"github.com/agentstation/starmap/pkg/sources"
	pkgsync "github.com/agentstation/starmap/pkg/sync"
	starmapruntime "github.com/agentstation/starmap/runtime"
	"github.com/stretchr/testify/require"
)

func TestPlanFollowsCanonicalSelection(t *testing.T) {
	root := t.TempDir()
	for _, test := range []struct {
		name      string
		value     string
		present   bool
		http, git bool
	}{
		{"default", "", false, true, false},
		{"disabled", "", true, false, false},
		{"git", string(sources.ModelsDevGitID), true, false, true},
		{"http", string(sources.ModelsDevHTTPID), true, true, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			layout, err := Plan(root, test.value, test.present)
			require.NoError(t, err)
			require.Equal(t, filepath.Join(root, "models.dev"), layout.HTTP.Path)
			require.Equal(t, filepath.Join(root, "sources", "models.dev-git"), layout.Checkout.Path)
			require.Equal(t, test.http, layout.HTTP.Selected)
			require.Equal(t, test.git, layout.Checkout.Selected)
			require.NoDirExists(t, layout.HTTP.Path)
		})
	}
}

func TestPlanWithoutCacheRootPlacesNoTree(t *testing.T) {
	layout, err := Plan("", "", false)
	require.NoError(t, err)
	require.Zero(t, layout)
}

func TestPlanRefusesInvalidSelection(t *testing.T) {
	_, err := Plan(t.TempDir(), "not-a-source", true)
	require.Error(t, err)
}

func TestDefaultSourcesMatchTheAcquirerConstructor(t *testing.T) {
	ids, err := defaultSources()
	require.NoError(t, err)
	require.Equal(t, []sources.ID{sources.LocalCatalogID, sources.ModelsDevHTTPID}, ids)
}

// TestCheckoutLeafMatchesStarmapGitClient fails when Starmap moves the models.dev checkout.
func TestCheckoutLeafMatchesStarmapGitClient(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the fake git command is a shell script")
	}
	// Fake git and bun pass the Starmap dependency check. Git records its arguments and fails.
	bin := t.TempDir()
	record := filepath.Join(t.TempDir(), "git-args")
	version := "if [ \"$1\" = --version ]; then echo 'version 9.0.0'; exit 0; fi\n"
	scripts := map[string]string{
		"git": "#!/bin/sh\n" + version + "printf '%s\\n' \"$@\" >> '" + record + "'\nexit 1\n",
		"bun": "#!/bin/sh\n" + version + "exit 1\n",
	}
	for name, script := range scripts {
		require.NoError(t, os.WriteFile(filepath.Join(bin, name), []byte(script), 0o700))
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin:/bin")

	root := t.TempDir()
	directories, err := productpaths.SourceDirectoriesAt(root)
	require.NoError(t, err)
	acquirer, err := acquisition.NewSourceAcquirer(
		pkgsync.WithSourceDirectories(directories),
		pkgsync.WithSources(sources.ModelsDevGitID),
		pkgsync.WithSkipDepPrompts(true),
	)
	require.NoError(t, err)
	current, err := catalogs.NewEmpty().Build()
	require.NoError(t, err)
	pin := strings.Repeat("a", 40)
	// The fake git fails, so acquisition fails after it records the checkout path.
	_, _ = acquirer.AcquireSources(t.Context(), starmapruntime.SourceAcquisitionRequest{
		Current: current, Sources: []sources.ID{sources.ModelsDevGitID}, ModelsDevGitCommit: &pin,
	})
	layout, err := Plan(root, string(sources.ModelsDevGitID), true)
	require.NoError(t, err)
	recorded, err := os.ReadFile(record)
	require.NoError(t, err, "Starmap did not run git for the selected checkout")
	require.Contains(t, strings.Split(string(recorded), "\n"), layout.Checkout.Path)
}
