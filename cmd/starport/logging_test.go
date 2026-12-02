package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/config"
)

// keepProcessLogger restores the global logger that a test reconfigures.
func keepProcessLogger(t *testing.T) {
	t.Helper()
	previous := log.Logger
	t.Cleanup(func() { log.Logger = previous })
}

// loggingGateway writes one line at each of two levels when it opens.
func loggingGateway(cfg *config.Config, listener net.Listener) (gatewayRuntime, error) {
	if err := listener.Close(); err != nil {
		return nil, err
	}
	log.Info().Msg("info-marker")
	log.Error().Msg("error-marker")
	return &recordingGateway{cfg: cfg}, nil
}

// TestServeAppliesTheLoggingLevelAndFile proves that serve applies the level
// and the file target of the logging settings. Before the fix, every line
// went to standard error at the info level and no file existed.
func TestServeAppliesTheLoggingLevelAndFile(t *testing.T) {
	keepProcessLogger(t)
	firstRunEnvironment(t)
	logFile := filepath.Join(t.TempDir(), "logs", "starport.log")
	t.Setenv("STARPORT_LOGGING_LEVEL", "error")
	t.Setenv("STARPORT_LOGGING_OUTPUT", "file")
	t.Setenv("STARPORT_LOGGING_FILE_PATH", logFile)

	if code, stderr := serveWith(t, io.Discard, loggingGateway); code != 0 {
		t.Fatalf("serve exit code = %d; stderr = %s", code, stderr)
	}
	contents, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read the log file: %v", err)
	}
	if !strings.Contains(string(contents), "error-marker") {
		t.Errorf("log file has no error line:\n%s", contents)
	}
	if strings.Contains(string(contents), "info-marker") {
		t.Errorf("log file has an info line below the error level:\n%s", contents)
	}
	if runtime.GOOS == "windows" {
		return // Windows does not carry Unix file modes.
	}
	info, err := os.Stat(logFile)
	if err != nil {
		t.Fatal(err)
	}
	if mode := info.Mode().Perm(); mode != 0o600 {
		t.Errorf("log file mode = %o, want 600", mode)
	}
}

func TestConfigureLoggingSelectsTheStream(t *testing.T) {
	for _, output := range []string{"stdout", "stderr"} {
		t.Run(output, func(t *testing.T) {
			keepProcessLogger(t)
			stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
			release := configureLogging(config.LoggingConfig{Level: "info", Format: "json", Output: output},
				logStreams{stdout: stdout, stderr: stderr})
			defer release()
			log.Debug().Msg("debug-marker")
			log.Info().Msg("info-marker")

			selected, other := stdout, stderr
			if output == "stderr" {
				selected, other = stderr, stdout
			}
			var line struct {
				Level   string `json:"level"`
				Message string `json:"message"`
			}
			if err := json.Unmarshal(selected.Bytes(), &line); err != nil {
				t.Fatalf("decode %s line: %v; output = %q", output, err, selected.String())
			}
			if line.Level != "info" || line.Message != "info-marker" {
				t.Errorf("%s line = %+v", output, line)
			}
			if other.Len() != 0 {
				t.Errorf("the stream that the settings did not select has output: %q", other.String())
			}
		})
	}
}

func TestConfigureLoggingWritesText(t *testing.T) {
	keepProcessLogger(t)
	stderr := &bytes.Buffer{}
	release := configureLogging(config.LoggingConfig{Level: "info", Format: "text", Output: "stderr"},
		logStreams{stdout: io.Discard, stderr: stderr})
	defer release()
	log.Info().Msg("text-marker")

	if json.Valid(bytes.TrimSpace(stderr.Bytes())) {
		t.Fatalf("text format wrote JSON: %q", stderr.String())
	}
	if !strings.Contains(stderr.String(), "INF") || !strings.Contains(stderr.String(), "text-marker") {
		t.Errorf("text line = %q", stderr.String())
	}
}

// TestConfigureLoggingWarnsThatRotationHasNoEffect names each rotation
// setting that the gateway decodes but does not apply.
func TestConfigureLoggingWarnsThatRotationHasNoEffect(t *testing.T) {
	keepProcessLogger(t)
	logFile := filepath.Join(t.TempDir(), "starport.log")
	release := configureLogging(config.LoggingConfig{Level: "info", Format: "json", Output: "file", FilePath: logFile},
		logStreams{stdout: io.Discard, stderr: io.Discard})
	release()

	contents, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range unappliedLogRotationSettings {
		if !strings.Contains(string(contents), name) {
			t.Errorf("startup warning does not name %s:\n%s", name, contents)
		}
	}
}

// TestConfigureLoggingFallsBackWhenTheFileDoesNotOpen keeps a configuration
// that validated able to start.
func TestConfigureLoggingFallsBackWhenTheFileDoesNotOpen(t *testing.T) {
	keepProcessLogger(t)
	blocker := filepath.Join(t.TempDir(), "not-a-directory")
	if err := os.WriteFile(blocker, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	stderr := &bytes.Buffer{}
	release := configureLogging(
		config.LoggingConfig{Level: "info", Format: "json", Output: "file", FilePath: filepath.Join(blocker, "starport.log")},
		logStreams{stdout: io.Discard, stderr: stderr})
	defer release()

	if !strings.Contains(stderr.String(), "STARPORT_LOGGING_FILE_PATH") {
		t.Errorf("fallback warning does not name the setting: %q", stderr.String())
	}
	log.Info().Msg("after-fallback")
	if !strings.Contains(stderr.String(), "after-fallback") {
		t.Errorf("logger did not fall back to standard error: %q", stderr.String())
	}
}
