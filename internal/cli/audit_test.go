package cli

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/audit"
	"github.com/agentstation/starport/internal/config"
)

func TestAuditVerifyCommandIsDiscoverable(t *testing.T) {
	deps, output, _ := testDependencies()
	require.NoError(t, Run(t.Context(), []string{"starport", "audit", "verify", "--help"}, deps))
	require.Contains(t, output.String(), "--json")
}

// TestAuditVerifyCommand states each verdict's output and exit code. A broken
// chain writes the verdict, then exits with the runtime failure code.
func TestAuditVerifyCommand(t *testing.T) {
	broken := audit.Verification{Checked: 2, FirstSeq: 4, LastSeq: 5, BrokenSeq: 5,
		Reason: "prev_hash does not match the previous record", Anchor: &audit.Anchor{Seq: 3, Reason: "prune"}}
	failure := errors.New("database unavailable")
	for name, test := range map[string]struct {
		args     []string
		verdict  audit.Verification
		err      error
		missing  bool
		exitCode int
		output   string
	}{
		"verified": {
			verdict: audit.Verification{OK: true, Checked: 3, FirstSeq: 1, LastSeq: 3},
			output:  "Audit chain verified: 3 records, seq 1 to 3, after the chain origin.\n",
		},
		"empty": {
			verdict: audit.Verification{OK: true},
			output:  "Audit chain verified: no records after the chain origin.\n",
		},
		"broken": {
			verdict: broken, exitCode: ExitCodeRuntime,
			output: "Audit chain broken at seq 5: prev_hash does not match the previous record.\nChecked 2 records after the prune anchor at seq 3.\n",
		},
		"broken json": {
			args: []string{"--json"}, verdict: broken, exitCode: ExitCodeRuntime,
			output: `"broken_seq": 5`,
		},
		"unavailable":    {err: failure, exitCode: ExitCodeRuntime},
		"no verifier":    {missing: true, exitCode: ExitCodeRuntime},
		"extra argument": {args: []string{"extra"}, exitCode: ExitCodeUsage},
	} {
		t.Run(name, func(t *testing.T) {
			deps, output, _ := testDependencies()
			if !test.missing {
				deps.VerifyAudit = func(_ context.Context, cfg *config.Config) (audit.Verification, error) {
					require.NotNil(t, cfg)
					return test.verdict, test.err
				}
			}
			err := Run(t.Context(), append([]string{"starport", "audit", "verify"}, test.args...), deps)
			require.Equal(t, test.exitCode, ExitCode(err), err)
			if test.err != nil {
				require.ErrorIs(t, err, test.err)
			}
			if test.exitCode == ExitCodeRuntime && test.output != "" {
				require.ErrorIs(t, err, ErrAuditChainBroken)
			}
			require.Contains(t, output.String(), test.output)
		})
	}
}
