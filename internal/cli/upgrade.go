package cli

import (
	"context"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	urfavecli "github.com/urfave/cli/v3"

	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/upgrade"
)

// UpgradeRequest selects one upgrade call on the configured stores.
type UpgradeRequest struct {
	// Operation is the runner request with the bound operator flags.
	Operation upgrade.Request
	// KeyReference names the configured master key, never its value.
	KeyReference string
	// Build names the upgrade build in each bundle manifest.
	Build string
}

// UpgradeInspector returns the dry-run plan of the configured stores.
type UpgradeInspector func(context.Context, *config.Config, UpgradeRequest) (upgrade.Plan, error)

// UpgradeRunner starts or resumes an upgrade, or rolls one back. On a failure
// it returns the partial result that the journal holds.
type UpgradeRunner func(context.Context, *config.Config, UpgradeRequest) (upgrade.Result, error)

// UpgradeFinisher removes the source records that a completed upgrade replaced.
type UpgradeFinisher func(context.Context, *config.Config, UpgradeRequest) (upgrade.FinishResult, error)

const (
	upgradeInspect  = "inspect"
	upgradeRun      = "run"
	upgradeRollback = "rollback"
	upgradeFinish   = "finish"

	flagUpgradeJournal      = "journal"
	flagUpgradeKeyReference = "key-reference"
	// upgradeRotationNotice is the operator step that the runner cannot check.
	upgradeRotationNotice = "Before this upgrade, rotate the PostgreSQL and Valkey credentials and stop every Starport v1.2.x process."
)

// upgradeEnvelope is the stable JSON form of every upgrade subcommand.
type upgradeEnvelope struct {
	Command string `json:"command"`
	Result  any    `json:"result"`
}

func newUpgradeCommand(deps Dependencies, usageError usageErrorHandler) *urfavecli.Command {
	inspect := &urfavecli.Command{
		Name: upgradeInspect, Usage: "Report the upgrade plan of the configured stores and write nothing", OnUsageError: usageError,
		Flags: upgradeFlags(),
		Action: upgradeAction(deps, func(ctx context.Context, cmd *urfavecli.Command, cfg *config.Config, request UpgradeRequest) error {
			if deps.InspectUpgrade == nil {
				return runtimeFailure{cause: fmt.Errorf("upgrade inspector is required")}
			}
			plan, err := deps.InspectUpgrade(ctx, cfg, request)
			if err != nil {
				return runtimeFailure{cause: err}
			}
			return writeUpgradePlan(cmd, plan)
		}),
	}
	run := &urfavecli.Command{
		Name: upgradeRun, Usage: "Start or resume an upgrade of the fenced stores", OnUsageError: usageError,
		Flags: append(upgradeFlags(), &urfavecli.StringFlag{Name: upgrade.FlagFenceEvidence, Required: true, Usage: "Statement of how every writer of the stores is stopped"}),
		Action: upgradeAction(deps, func(ctx context.Context, cmd *urfavecli.Command, cfg *config.Config, request UpgradeRequest) error {
			if deps.RunUpgrade == nil {
				return runtimeFailure{cause: fmt.Errorf("upgrade runner is required")}
			}
			if !cmd.Bool(flagStructuredJSON) {
				if _, err := fmt.Fprintln(cmd.Writer, upgradeRotationNotice); err != nil {
					return err
				}
			}
			result, err := deps.RunUpgrade(ctx, cfg, request)
			return writeUpgradeResult(cmd, result, err)
		}),
	}
	rollback := &urfavecli.Command{
		Name: upgradeRollback, Usage: "Roll back an upgrade before its commit step", OnUsageError: usageError,
		Flags: append(upgradeFlags(), &urfavecli.StringFlag{Name: upgrade.FlagFenceEvidence, Usage: "Statement of how every writer of the stores is stopped"}),
		Action: upgradeAction(deps, func(ctx context.Context, cmd *urfavecli.Command, cfg *config.Config, request UpgradeRequest) error {
			if deps.RollbackUpgrade == nil {
				return runtimeFailure{cause: fmt.Errorf("upgrade rollback is required")}
			}
			result, err := deps.RollbackUpgrade(ctx, cfg, request)
			return writeUpgradeResult(cmd, result, err)
		}),
	}
	finish := &urfavecli.Command{
		Name: upgradeFinish, Usage: "Remove the source records of a completed upgrade after the first gateway start", OnUsageError: usageError,
		Flags: upgradeFlags(),
		Action: upgradeAction(deps, func(ctx context.Context, cmd *urfavecli.Command, cfg *config.Config, request UpgradeRequest) error {
			if deps.FinishUpgrade == nil {
				return runtimeFailure{cause: fmt.Errorf("upgrade finisher is required")}
			}
			result, err := deps.FinishUpgrade(ctx, cfg, request)
			if err != nil {
				return runtimeFailure{cause: err}
			}
			if cmd.Bool(flagStructuredJSON) {
				return writeIndentedJSON(cmd.Writer, upgradeEnvelope{Command: "upgrade " + upgradeFinish, Result: result})
			}
			_, err = fmt.Fprintf(cmd.Writer, "Operation: %s\nPath: %s\nDeleted: %d\nKept: %d\nAbsent: %d\n", result.OperationID, result.PathID, result.Deleted, result.Kept, result.Absent)
			return err
		}),
	}
	return &urfavecli.Command{
		Name: "upgrade", Usage: "Upgrade a stopped shared deployment in place",
		Commands: []*urfavecli.Command{inspect, run, rollback, finish},
	}
}

func upgradeFlags() []urfavecli.Flag {
	return []urfavecli.Flag{
		&urfavecli.StringFlag{Name: flagBackupOperation, Required: true, Usage: "Stable operation identifier; a resume repeats it"},
		&urfavecli.StringFlag{Name: flagUpgradeJournal, Required: true, Usage: "Absolute private upgrade journal directory outside the stores"},
		&urfavecli.StringFlag{Name: flagUpgradeKeyReference, Required: true, Usage: "Recovery reference for the configured master key; never the key value"},
		&urfavecli.BoolFlag{Name: flagStructuredJSON, Usage: jsonOutputUsage},
	}
}

type upgradeCall func(context.Context, *urfavecli.Command, *config.Config, UpgradeRequest) error

// upgradeAction checks the shared flags, loads the configuration, and binds
// the operator choices of run and rollback as the request flags.
func upgradeAction(deps Dependencies, call upgradeCall) urfavecli.ActionFunc {
	return func(ctx context.Context, cmd *urfavecli.Command) error {
		if err := rejectArguments(cmd); err != nil {
			return err
		}
		journal := cmd.String(flagUpgradeJournal)
		if !filepath.IsAbs(journal) {
			return urfavecli.Exit("--"+flagUpgradeJournal+" requires an absolute path", ExitCodeUsage)
		}
		keyReference := cmd.String(flagUpgradeKeyReference)
		if strings.TrimSpace(keyReference) == "" {
			return urfavecli.Exit("--"+flagUpgradeKeyReference+" requires a value", ExitCodeUsage)
		}
		flags := map[string]string{}
		if cmd.Name == upgradeRun || cmd.Name == upgradeRollback {
			flags[flagUpgradeKeyReference] = keyReference
			if evidence := cmd.String(upgrade.FlagFenceEvidence); evidence != "" {
				flags[upgrade.FlagFenceEvidence] = evidence
			}
		}
		cfg, err := deps.LoadConfig(ctx)
		if err != nil {
			return runtimeFailure{cause: err}
		}
		return call(ctx, cmd, cfg, UpgradeRequest{
			Operation:    upgrade.Request{OperationID: cmd.String(flagBackupOperation), JournalRoot: filepath.Clean(journal), Flags: flags},
			KeyReference: keyReference,
			Build:        deps.Build.Version,
		})
	}
}

// writeUpgradeResult writes the result, partial or complete, and then returns
// the runner error unchanged.
func writeUpgradeResult(cmd *urfavecli.Command, result upgrade.Result, runErr error) error {
	if result.OperationID != "" {
		if err := writeUpgradeOperation(cmd, result); err != nil && runErr == nil {
			return err
		}
	}
	if runErr != nil {
		return runtimeFailure{cause: runErr}
	}
	return nil
}

func writeUpgradeOperation(cmd *urfavecli.Command, result upgrade.Result) error {
	if result.Steps == nil {
		result.Steps = []upgrade.StepResult{}
	}
	if cmd.Bool(flagStructuredJSON) {
		return writeIndentedJSON(cmd.Writer, upgradeEnvelope{Command: "upgrade " + cmd.Name, Result: result})
	}
	if _, err := fmt.Fprintf(cmd.Writer, "Operation: %s\nPath: %s\nJournal: %s\nStatus: %s\nSteps:\n", result.OperationID, result.PathID, result.JournalDirectory, result.Status); err != nil {
		return err
	}
	for _, step := range result.Steps {
		if err := writeUpgradeLine(cmd.Writer, step.Name, string(step.State), step.Reason); err != nil {
			return err
		}
	}
	return nil
}

func writeUpgradePlan(cmd *urfavecli.Command, plan upgrade.Plan) error {
	plan = normalizedUpgradePlan(plan)
	if cmd.Bool(flagStructuredJSON) {
		return writeIndentedJSON(cmd.Writer, upgradeEnvelope{Command: "upgrade " + upgradeInspect, Result: plan})
	}
	writer := cmd.Writer
	if _, err := fmt.Fprintf(writer, "Operation: %s\nPath: %s\nSource recovery: %s\nSource migrations: %d\nJournal bytes: %d\nSteps:\n", plan.OperationID, plan.PathID, plan.Source.Recovery, len(plan.Source.Migrations), plan.JournalBytes); err != nil {
		return err
	}
	for _, step := range plan.Steps {
		if _, err := fmt.Fprintf(writer, "  %s\n", step); err != nil {
			return err
		}
	}
	for _, section := range []struct {
		title  string
		counts []upgrade.PrefixCount
	}{{"Sources", plan.Sources}, {"Outputs", plan.Outputs}} {
		if _, err := fmt.Fprintf(writer, "%s:\n", section.title); err != nil {
			return err
		}
		for _, count := range section.counts {
			if err := writeUpgradeLine(writer, count.Prefix, fmt.Sprintf("%d", count.Records), string(count.Action)); err != nil {
				return err
			}
		}
	}
	if _, err := fmt.Fprintln(writer, "Writes:"); err != nil {
		return err
	}
	for _, write := range plan.Writes {
		if _, err := fmt.Fprintf(writer, "  %s: %s %s %d\n", write.Step, write.Store, write.Action, write.Records); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintf(writer, "Refusals: %d\n", len(plan.Refusals)); err != nil {
		return err
	}
	for _, refusal := range plan.Refusals {
		if _, err := fmt.Fprintf(writer, "  key %s: %s\n", refusal.KeySHA256, refusal.Reason); err != nil {
			return err
		}
	}
	if len(plan.Unchecked) > 0 {
		_, err := fmt.Fprintf(writer, "Checked only by run: %s\n", strings.Join(plan.Unchecked, ", "))
		return err
	}
	return nil
}

// writeUpgradeLine writes one indented name and value, with a detail when
// the detail is not empty.
func writeUpgradeLine(writer io.Writer, name, value, detail string) error {
	if detail == "" {
		_, err := fmt.Fprintf(writer, "  %s: %s\n", name, value)
		return err
	}
	_, err := fmt.Fprintf(writer, "  %s: %s (%s)\n", name, value, detail)
	return err
}

// normalizedUpgradePlan writes each absent list as an empty list, so the JSON
// schema holds one type for each field.
func normalizedUpgradePlan(plan upgrade.Plan) upgrade.Plan {
	if plan.Source.Migrations == nil {
		plan.Source.Migrations = []string{}
	}
	if plan.Steps == nil {
		plan.Steps = []string{}
	}
	if plan.Sources == nil {
		plan.Sources = []upgrade.PrefixCount{}
	}
	if plan.Outputs == nil {
		plan.Outputs = []upgrade.PrefixCount{}
	}
	if plan.Refusals == nil {
		plan.Refusals = []upgrade.Refusal{}
	}
	if plan.Writes == nil {
		plan.Writes = []upgrade.PlannedWrite{}
	}
	if plan.Unchecked == nil {
		plan.Unchecked = []string{}
	}
	return plan
}
