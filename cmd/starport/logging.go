package main

import (
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/agentstation/starport/internal/config"
)

// Log output targets. The configuration validates the same values.
const (
	logOutputStdout = "stdout"
	logOutputFile   = "file"
)

// unappliedLogRotationSettings names the settings that the gateway decodes
// and validates but does not apply. No writer rotates the log file yet.
var unappliedLogRotationSettings = []string{
	"STARPORT_LOGGING_MAX_SIZE",
	"STARPORT_LOGGING_MAX_BACKUPS",
	"STARPORT_LOGGING_MAX_AGE",
	"STARPORT_LOGGING_COMPRESS",
}

// logStreams holds the process streams that a stream output selects.
type logStreams struct {
	stdout io.Writer
	stderr io.Writer
}

func processLogStreams() logStreams {
	return logStreams{stdout: os.Stdout, stderr: os.Stderr}
}

// configureLogging makes the global process logger apply the level, format,
// and output of settings. Gateway startup calls it once, after the
// configuration loads and before the gateway opens. The returned function
// moves the logger back to standard error and closes a log file.
//
// A log file that does not open does not stop the gateway. The logger writes
// to standard error and records why, so a configuration that validated still
// starts.
func configureLogging(settings config.LoggingConfig, streams logStreams) func() {
	level, err := zerolog.ParseLevel(settings.Level)
	if err != nil {
		// Validation accepts only levels that zerolog parses.
		level = zerolog.InfoLevel
	}
	logger := func(target io.Writer) zerolog.Logger {
		if settings.Format == "text" {
			target = zerolog.ConsoleWriter{Out: target, NoColor: true, TimeFormat: time.RFC3339}
		}
		return zerolog.New(target).Level(level).With().Timestamp().Logger()
	}

	switch settings.Output {
	case logOutputStdout:
		log.Logger = logger(streams.stdout)
		return func() {}
	case logOutputFile:
		file, openErr := openLogFile(settings.FilePath)
		if openErr != nil {
			log.Logger = logger(streams.stderr)
			log.Warn().Err(openErr).Str("setting", "STARPORT_LOGGING_FILE_PATH").
				Msg("Could not open the log file. Logs go to standard error.")
			return func() {}
		}
		log.Logger = logger(file)
		log.Warn().Strs("settings", unappliedLogRotationSettings).
			Msg("Starport does not rotate the log file. These settings have no effect.")
		return func() {
			log.Logger = logger(streams.stderr)
			_ = file.Close()
		}
	default:
		log.Logger = logger(streams.stderr)
		return func() {}
	}
}

// openLogFile opens path for append and creates it with owner-only access.
func openLogFile(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// #nosec G304 -- The path is the operator's configured log file, not
	// caller input.
	return os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
}
