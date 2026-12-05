package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeConfigFile writes the primary configuration file below home with the
// owner-only access that the loader requires.
func writeConfigFile(t *testing.T, home string, lines ...string) {
	t.Helper()
	dir := filepath.Join(home, "config")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	contents := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "config.env"), []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
}

func runStarport(t *testing.T, args ...string) (int, string, string) {
	t.Helper()
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	code := runContext(t.Context(), append([]string{"starport"}, args...), bytes.NewReader(nil), stdout, stderr,
		runServer, noopDevelopmentStarter, runInitializer)
	return code, stdout.String(), stderr.String()
}

func authStatusTokenFile(t *testing.T) string {
	t.Helper()
	code, stdout, stderr := runStarport(t, "auth", "status", "--json")
	if code != 0 {
		t.Fatalf("auth status exit code = %d; stderr = %s", code, stderr)
	}
	var status struct {
		TokenFile string `json:"token_file"`
	}
	if err := json.Unmarshal([]byte(stdout), &status); err != nil {
		t.Fatalf("decode auth status: %v; stdout = %s", err, stdout)
	}
	return status.TokenFile
}

// TestAuthReadsTheDataRootFromTheConfigurationFile covers a data root that
// only the configuration file sets. The auth commands and config paths must
// name the token file that serve writes, or an operator rotates a token that
// the gateway never reads.
func TestAuthReadsTheDataRootFromTheConfigurationFile(t *testing.T) {
	home, _ := firstRunEnvironment(t)
	dataDir := t.TempDir()
	writeConfigFile(t, home, "STARPORT_DATA_DIR="+dataDir)
	want := filepath.Join(dataDir, "local-admin-token.json")

	if got := authStatusTokenFile(t); got != want {
		t.Errorf("auth status token file = %q, want %q", got, want)
	}

	code, stdout, stderr := runStarport(t, "config", "paths", "--json")
	if code != 0 {
		t.Fatalf("config paths exit code = %d; stderr = %s", code, stderr)
	}
	var paths struct {
		LocalTokenFile string `json:"local_token_file"`
	}
	if err := json.Unmarshal([]byte(stdout), &paths); err != nil {
		t.Fatalf("decode config paths: %v; stdout = %s", err, stdout)
	}
	if paths.LocalTokenFile != want {
		t.Errorf("config paths token file = %q, want %q", paths.LocalTokenFile, want)
	}
}

// TestAuthRecoversTheTokenPastAnUnrelatedInvalidSetting keeps token recovery
// available while a setting that does not select a root is invalid. The
// operator needs the token to reach the console that reports the problem.
func TestAuthRecoversTheTokenPastAnUnrelatedInvalidSetting(t *testing.T) {
	home, _ := firstRunEnvironment(t)
	dataDir := t.TempDir()
	writeConfigFile(t, home, "STARPORT_DATA_DIR="+dataDir, "STARPORT_LOGGING_LEVEL=loud")

	if code, _, _ := runStarport(t, "config", "validate"); code == 0 {
		t.Fatal("config validate accepted an invalid log level; the test needs an invalid configuration")
	}
	if got, want := authStatusTokenFile(t), filepath.Join(dataDir, "local-admin-token.json"); got != want {
		t.Errorf("auth status token file = %q, want %q", got, want)
	}
}

// TestConfigPathsReportsAnAbsentSchedulerIdentityWithoutWrites runs the wired
// command on a new home. The report names no identity, because the first
// serve selects it, and the inspection creates no runtime directory.
func TestConfigPathsReportsAnAbsentSchedulerIdentityWithoutWrites(t *testing.T) {
	firstRunEnvironment(t)
	t.Setenv("STARPORT_SCHEDULER_IDENTITY", "")
	code, stdout, stderr := runStarport(t, "config", "paths", "--json")
	if code != 0 {
		t.Fatalf("config paths exit code = %d; stderr = %s", code, stderr)
	}
	var paths struct {
		RuntimeDir        string `json:"runtime_dir"`
		SchedulerIdentity struct {
			Status   string `json:"status"`
			Identity string `json:"identity"`
			Error    string `json:"error"`
		} `json:"scheduler_identity"`
	}
	if err := json.Unmarshal([]byte(stdout), &paths); err != nil {
		t.Fatalf("decode config paths: %v; stdout = %s", err, stdout)
	}
	if got := paths.SchedulerIdentity; got.Status != "absent" || got.Identity != "" || got.Error != "" {
		t.Errorf("scheduler identity = %+v, want absent", got)
	}
	if _, err := os.Lstat(paths.RuntimeDir); !os.IsNotExist(err) {
		t.Errorf("config paths created the runtime directory %q: %v", paths.RuntimeDir, err)
	}
}
