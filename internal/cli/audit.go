package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/config"
	urfavecli "github.com/urfave/cli/v3"
)

// AuditVerifier walks the audit hash chain in the configured relational store.
type AuditVerifier func(context.Context, *config.Config) (audit.Verification, error)

// ErrAuditChainBroken reports a chain that failed verification. The command
// writes the verdict first, then exits with the runtime failure code.
var ErrAuditChainBroken = errors.New("audit chain broken")

func newAuditCommand(deps Dependencies, usageError usageErrorHandler) *urfavecli.Command {
	verify := &urfavecli.Command{
		Name:         "verify",
		Usage:        "Check the audit trail's hash chain and report the first broken seq",
		OnUsageError: usageError,
		Flags:        []urfavecli.Flag{&urfavecli.BoolFlag{Name: flagStructuredJSON, Usage: jsonOutputUsage}},
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if err := rejectArguments(cmd); err != nil {
				return err
			}
			if deps.VerifyAudit == nil {
				return runtimeFailure{cause: errors.New("audit verifier is required")}
			}
			cfg, err := deps.LoadConfig(ctx)
			if err != nil {
				return runtimeFailure{cause: fmt.Errorf("load configuration: %w", config.OperatorError(err))}
			}
			result, err := deps.VerifyAudit(ctx, cfg)
			if err != nil {
				return runtimeFailure{cause: err}
			}
			if cmd.Bool(flagStructuredJSON) {
				err = writeIndentedJSON(cmd.Writer, result)
			} else {
				err = writeAuditVerification(cmd.Writer, result)
			}
			if err != nil {
				return runtimeFailure{cause: err}
			}
			if !result.OK {
				return runtimeFailure{cause: fmt.Errorf("%w at seq %d", ErrAuditChainBroken, result.BrokenSeq)}
			}
			return nil
		},
	}
	return &urfavecli.Command{Name: "audit", Usage: "Check the tamper-evident audit trail", Commands: []*urfavecli.Command{verify}}
}

func writeAuditVerification(writer io.Writer, result audit.Verification) error {
	start := "the chain origin"
	if result.Anchor != nil && result.Anchor.Seq > 0 {
		start = fmt.Sprintf("the %s anchor at seq %d", result.Anchor.Reason, result.Anchor.Seq)
	}
	if !result.OK {
		_, err := fmt.Fprintf(writer, "Audit chain broken at seq %d: %s.\nChecked %d records after %s.\n",
			result.BrokenSeq, result.Reason, result.Checked, start)
		return err
	}
	if result.Checked == 0 {
		_, err := fmt.Fprintf(writer, "Audit chain verified: no records after %s.\n", start)
		return err
	}
	_, err := fmt.Fprintf(writer, "Audit chain verified: %d records, seq %d to %d, after %s.\n",
		result.Checked, result.FirstSeq, result.LastSeq, start)
	return err
}
