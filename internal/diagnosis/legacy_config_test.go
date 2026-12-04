package diagnosis

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/config"
)

// TestDiagnosisNamesTheLegacyConfigurationThatServeReads holds the file that
// diagnosis names to the file that serve reads. After a macOS upgrade, serve
// keeps reading the configuration at the previous default location until it
// migrates the setup. Diagnosis named the new default, a file that did not
// exist, so an operator edited a file that the gateway never read.
func TestDiagnosisNamesTheLegacyConfigurationThatServeReads(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("the native configuration file moved on macOS")
	}
	isolatedHome(t)
	current, err := config.PlatformPaths()
	require.NoError(t, err)
	previousRoot, err := os.UserConfigDir()
	require.NoError(t, err)
	previous := filepath.Join(previousRoot, "starport", "config.env")
	require.NotEqual(t, current.ConfigFile, previous)
	require.NoError(t, os.MkdirAll(filepath.Dir(previous), 0o700))
	require.NoError(t, os.WriteFile(previous,
		[]byte("STARPORT_SECURITY_MASTER_KEY="+strings.Repeat("m", 32)+"\n"), 0o600))
	require.NoError(t, os.MkdirAll(current.BadgerDir, 0o700))
	require.NoError(t, os.WriteFile(filepath.Join(current.BadgerDir, "MANIFEST"), []byte("records"), 0o600))

	served, err := config.LoadWithDefaults(t.Context())
	require.NoError(t, err)
	require.Equal(t, previous, served.EffectivePaths().ConfigFile)

	report := Run(t.Context(), Options{})
	check := assertCheck(t, report, "paths", StatusPass)
	require.Equal(t, "configuration file: "+previous, check.Message)
	require.NoDirExists(t, current.ConfigDir)

	// The file that does not parse is the file the operator must correct.
	require.NoError(t, os.WriteFile(previous, []byte("'unterminated\n"), 0o600))
	report = Run(t.Context(), Options{})
	check = assertCheck(t, report, "paths", StatusPass)
	require.Equal(t, "configuration file: "+previous, check.Message)
	assertCheck(t, report, "configuration", StatusFail)
}

// isolatedHome points every platform root at a new temporary home and clears
// each product setting, so the platform defaults are the only selection.
func isolatedHome(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, "STARPORT_") || strings.HasPrefix(name, "STARMAP_") {
			t.Setenv(name, "")
			require.NoError(t, os.Unsetenv(name))
		}
	}
	home := t.TempDir()
	for name, path := range map[string]string{
		"HOME": home, "USERPROFILE": home,
		"XDG_CONFIG_HOME": filepath.Join(home, "config"), "XDG_DATA_HOME": filepath.Join(home, "data"),
		"XDG_STATE_HOME": filepath.Join(home, "state"), "XDG_CACHE_HOME": filepath.Join(home, "cache"),
		"APPDATA": filepath.Join(home, "roaming"), "LOCALAPPDATA": filepath.Join(home, "local"),
	} {
		t.Setenv(name, path)
	}
}
