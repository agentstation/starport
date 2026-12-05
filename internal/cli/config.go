package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strconv"

	"github.com/agentstation/starport/internal/catalog"
	"github.com/agentstation/starport/internal/config"
)

const configFormatJSON = "json"

type validationResult struct {
	Valid bool   `json:"valid"`
	Error string `json:"error,omitempty"`
}

func writeConfiguration(writer io.Writer, cfg *config.Config, asJSON bool) error {
	view := config.Redacted(cfg)
	if asJSON {
		return writeIndentedJSON(writer, view)
	}
	lines := make([]string, 0)
	flattenConfiguration("", view, &lines)
	sort.Strings(lines)
	for _, line := range lines {
		if _, err := fmt.Fprintln(writer, line); err != nil {
			return err
		}
	}
	return nil
}

// SchedulerIdentityInspector reads the scheduler identity that the selected
// runtime directory retains. It creates no file and takes no lock.
type SchedulerIdentityInspector func(context.Context, *config.Config) (catalog.RetainedSchedulerIdentity, error)

// schedulerIdentityReport is the scheduler identity part of the paths report.
// An inspection failure is part of the report, not a command failure.
type schedulerIdentityReport struct {
	catalog.RetainedSchedulerIdentity
	Error string `json:"error,omitempty"`
}

type pathsReport struct {
	config.Paths
	SchedulerIdentity schedulerIdentityReport `json:"scheduler_identity"`
}

func inspectSchedulerIdentity(ctx context.Context, inspect SchedulerIdentityInspector, cfg *config.Config) schedulerIdentityReport {
	if inspect == nil {
		return schedulerIdentityReport{RetainedSchedulerIdentity: catalog.RetainedSchedulerIdentity{Status: "unavailable"}, Error: "this build cannot inspect the scheduler identity"}
	}
	retained, err := inspect(ctx, cfg)
	if err != nil {
		return schedulerIdentityReport{RetainedSchedulerIdentity: catalog.RetainedSchedulerIdentity{Status: "unavailable"}, Error: err.Error()}
	}
	return schedulerIdentityReport{RetainedSchedulerIdentity: retained}
}

func writePaths(writer io.Writer, paths config.Paths, identity schedulerIdentityReport, asJSON bool) error {
	if asJSON {
		return writeIndentedJSON(writer, pathsReport{Paths: paths, SchedulerIdentity: identity})
	}
	for _, entry := range []struct{ label, value string }{
		{"Configuration directory", paths.ConfigDir}, {"Configuration file", paths.ConfigFile},
		{"Data directory", paths.DataDir}, {"State directory", paths.StateDir}, {"Cache directory", paths.CacheDir},
		{"Catalog runtime directory", paths.RuntimeDir}, {"Embedded baseline directory", paths.BaselineDir},
		{"Badger directory", paths.BadgerDir}, {"SQLite file", paths.SQLiteFile}, {"Uploaded files directory", paths.FilesDir},
		{"Local administrator token file", paths.LocalTokenFile}, {"Welcome stamp file", paths.WelcomeStampFile},
		{"Deployment", paths.DeploymentID}, {"Instance", paths.InstanceID},
	} {
		if _, err := fmt.Fprintf(writer, "%s: %s\n", entry.label, entry.value); err != nil {
			return err
		}
	}
	// Only the status line is always present. The other lines apply to some statuses.
	for _, entry := range []struct{ label, value string }{
		{"Scheduler identity status", identity.Status}, {"Scheduler identity", identity.Identity},
		{"Scheduler identity origin", identity.Origin}, {"Scheduler identity error", identity.Error},
	} {
		if entry.value == "" {
			continue
		}
		if _, err := fmt.Fprintf(writer, "%s: %s\n", entry.label, entry.value); err != nil {
			return err
		}
	}
	return nil
}

func writeValidation(writer io.Writer, asJSON bool, validationErr error) error {
	if asJSON {
		result := validationResult{Valid: validationErr == nil}
		if validationErr != nil {
			result.Error = validationErr.Error()
		}
		return writeIndentedJSON(writer, result)
	}
	_, err := fmt.Fprintln(writer, "Configuration is valid.")
	return err
}

func writeIndentedJSON(writer io.Writer, value any) error {
	encoder := json.NewEncoder(writer)
	encoder.SetEscapeHTML(false)
	encoder.SetIndent("", "  ")
	return encoder.Encode(value)
}

func flattenConfiguration(prefix string, value any, lines *[]string) {
	object, isObject := value.(map[string]any)
	if !isObject {
		encoded, err := json.Marshal(value)
		if err != nil {
			encoded = []byte(strconv.Quote(fmt.Sprint(value)))
		}
		*lines = append(*lines, prefix+"="+string(encoded))
		return
	}
	for key, child := range object {
		name := key
		if prefix != "" {
			name = prefix + "." + key
		}
		flattenConfiguration(name, child, lines)
	}
}
