package cli

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/upgrade"
)

var updateUpgradeGolden = flag.Bool("update-upgrade-golden", false, "rewrite the upgrade JSON golden files")

// upgradeTestJournal is the journal directory that the fake runner reports.
// The command prints it as given, so the golden files hold one form on all
// systems.
const upgradeTestJournal = "/var/lib/starport-upgrade"

// upgradeTestJournalRoot is the --journal value. The command refuses a path
// that is not absolute on the host, and a Windows path needs a volume.
var upgradeTestJournalRoot = upgradeTestAbsolute("var", "lib", "starport-upgrade")

// upgradeTestAbsolute returns an absolute path on the host system.
func upgradeTestAbsolute(elem ...string) string {
	root := string(filepath.Separator)
	if runtime.GOOS == "windows" {
		root = `C:\`
	}
	return filepath.Join(append([]string{root}, elem...)...)
}

// upgradeTestResult holds a done step with a two-key evidence map and a
// refused step with a reason, so the golden file pins every field.
func upgradeTestResult(status upgrade.Status) upgrade.Result {
	return upgrade.Result{
		OperationID: "upgrade-1", PathID: "v1.2-to-v1.3", JournalDirectory: upgradeTestJournal + "/starport-upgrade/abc", Status: status,
		Steps: []upgrade.StepResult{
			{Name: "fence", State: upgrade.StepDone, Evidence: map[string]string{"sql_database": "starport", "valkey_database": "0"}},
			{Name: "sql-schema", State: upgrade.StepRefused, Reason: "schema_migrations has an unknown name"},
		},
	}
}

func upgradeTestPlan() upgrade.Plan {
	return upgrade.Plan{
		OperationID: "upgrade-1", PathID: "v1.2-to-v1.3",
		Source:       upgrade.Fingerprint{Migrations: []string{"0001_initial.sql"}, Recovery: upgrade.RecoveryAbsent},
		Steps:        []string{"fence", "sql-schema"},
		Sources:      []upgrade.PrefixCount{{Prefix: "starport:apikey:", Action: "convert", Records: 2}},
		Outputs:      []upgrade.PrefixCount{{Prefix: "{starport:su9}:apikey:", Records: 2}},
		Refusals:     []upgrade.Refusal{{KeySHA256: "aa", RecordSHA256: "bb", Reason: "unknown prefix"}},
		Writes:       []upgrade.PlannedWrite{{Step: "install-kv", Store: "valkey", Action: "write", Records: 2}},
		JournalBytes: 4096, Unchecked: []string{"fence"},
	}
}

func upgradeTestDependencies(t *testing.T) (Dependencies, *bytes.Buffer, *[]UpgradeRequest) {
	t.Helper()
	deps, output, _ := testDependencies()
	requests := &[]UpgradeRequest{}
	deps.InspectUpgrade = func(_ context.Context, cfg *config.Config, request UpgradeRequest) (upgrade.Plan, error) {
		require.NotNil(t, cfg)
		*requests = append(*requests, request)
		return upgradeTestPlan(), nil
	}
	deps.RunUpgrade = func(_ context.Context, _ *config.Config, request UpgradeRequest) (upgrade.Result, error) {
		*requests = append(*requests, request)
		return upgradeTestResult(upgrade.StatusRunning), nil
	}
	deps.RollbackUpgrade = func(_ context.Context, _ *config.Config, request UpgradeRequest) (upgrade.Result, error) {
		*requests = append(*requests, request)
		return upgradeTestResult(upgrade.StatusRolledBack), nil
	}
	deps.FinishUpgrade = func(_ context.Context, _ *config.Config, request UpgradeRequest) (upgrade.FinishResult, error) {
		*requests = append(*requests, request)
		return upgrade.FinishResult{OperationID: "upgrade-1", PathID: "v1.2-to-v1.3", Deleted: 3, Kept: 1, Absent: 2}, nil
	}
	return deps, output, requests
}

func upgradeTestArgs(subcommand string, extra ...string) []string {
	args := []string{"starport", "upgrade", subcommand, "--operation", "upgrade-1", "--journal", upgradeTestJournalRoot + string(filepath.Separator), "--key-reference", "vault:starport/master"}
	if subcommand == "run" {
		args = append(args, "--fence-evidence", "replicas at zero")
	}
	return append(args, extra...)
}

// TestUpgradeCommandJSONGolden pins the JSON envelope of each subcommand.
func TestUpgradeCommandJSONGolden(t *testing.T) {
	for _, subcommand := range []string{"inspect", "run", "rollback", "finish"} {
		t.Run(subcommand, func(t *testing.T) {
			deps, output, _ := upgradeTestDependencies(t)
			require.NoError(t, Run(t.Context(), upgradeTestArgs(subcommand, "--json"), deps))
			path := filepath.Join("testdata", "upgrade", subcommand+".json")
			if *updateUpgradeGolden {
				require.NoError(t, os.MkdirAll(filepath.Dir(path), 0o755))
				require.NoError(t, os.WriteFile(path, []byte(output.String()), 0o644))
			}
			golden, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Equal(t, string(golden), output.String())
		})
	}
}

// TestUpgradeCommandJSONEmptyLists writes an absent list as an empty list.
func TestUpgradeCommandJSONEmptyLists(t *testing.T) {
	deps, output, _ := upgradeTestDependencies(t)
	deps.InspectUpgrade = func(context.Context, *config.Config, UpgradeRequest) (upgrade.Plan, error) {
		return upgrade.Plan{OperationID: "upgrade-1", PathID: "v1.2-to-v1.3", Source: upgrade.Fingerprint{Recovery: upgrade.RecoveryAbsent}}, nil
	}
	deps.RunUpgrade = func(context.Context, *config.Config, UpgradeRequest) (upgrade.Result, error) {
		return upgrade.Result{OperationID: "upgrade-1", Status: upgrade.StatusRunning}, nil
	}
	require.NoError(t, Run(t.Context(), upgradeTestArgs("inspect", "--json"), deps))
	require.NoError(t, Run(t.Context(), upgradeTestArgs("run", "--json"), deps))
	require.NotContains(t, output.String(), "null")
	require.Contains(t, output.String(), `"steps": []`)
	require.Contains(t, output.String(), `"migrations": []`)
}

// TestUpgradeCommandBindsOperatorFlags checks the request of each subcommand.
// Run and rollback bind the operator choices, so a resume with other values
// refuses in the runner.
func TestUpgradeCommandBindsOperatorFlags(t *testing.T) {
	deps, _, requests := upgradeTestDependencies(t)
	for _, args := range [][]string{
		upgradeTestArgs("inspect"), upgradeTestArgs("run"),
		upgradeTestArgs("rollback"), upgradeTestArgs("rollback", "--fence-evidence", "replicas at zero"),
		upgradeTestArgs("finish"),
	} {
		require.NoError(t, Run(t.Context(), args, deps))
	}
	require.Len(t, *requests, 5)
	for _, request := range *requests {
		require.Equal(t, "upgrade-1", request.Operation.OperationID)
		require.Equal(t, upgradeTestJournalRoot, request.Operation.JournalRoot)
		require.Equal(t, "vault:starport/master", request.KeyReference)
		require.Equal(t, "v1.0.0-test", request.Build)
	}
	bound := map[string]string{"key-reference": "vault:starport/master", upgrade.FlagFenceEvidence: "replicas at zero"}
	require.Empty(t, (*requests)[0].Operation.Flags)
	require.Equal(t, bound, (*requests)[1].Operation.Flags)
	require.Equal(t, map[string]string{"key-reference": "vault:starport/master"}, (*requests)[2].Operation.Flags)
	require.Equal(t, bound, (*requests)[3].Operation.Flags)
	require.Empty(t, (*requests)[4].Operation.Flags)
}

// TestUpgradeCommandText checks the text form and the rotation notice that
// run prints before its first step.
func TestUpgradeCommandText(t *testing.T) {
	deps, output, _ := upgradeTestDependencies(t)
	require.NoError(t, Run(t.Context(), upgradeTestArgs("run"), deps))
	require.Equal(t, upgradeRotationNotice+"\n"+
		"Operation: upgrade-1\nPath: v1.2-to-v1.3\nJournal: "+upgradeTestJournal+"/starport-upgrade/abc\nStatus: running\nSteps:\n"+
		"  fence: done\n  sql-schema: refused (schema_migrations has an unknown name)\n", output.String())

	output.Reset()
	require.NoError(t, Run(t.Context(), upgradeTestArgs("run", "--json"), deps))
	require.NotContains(t, output.String(), upgradeRotationNotice)

	output.Reset()
	require.NoError(t, Run(t.Context(), upgradeTestArgs("rollback"), deps))
	require.NotContains(t, output.String(), upgradeRotationNotice)
	require.Contains(t, output.String(), "Status: rolled_back\n")

	output.Reset()
	require.NoError(t, Run(t.Context(), upgradeTestArgs("finish"), deps))
	require.Equal(t, "Operation: upgrade-1\nPath: v1.2-to-v1.3\nDeleted: 3\nKept: 1\nAbsent: 2\n", output.String())

	output.Reset()
	require.NoError(t, Run(t.Context(), upgradeTestArgs("inspect"), deps))
	for _, line := range []string{"Operation: upgrade-1\n", "Path: v1.2-to-v1.3\n", "  sql-schema\n", "  starport:apikey:: 2 (convert)\n", "  install-kv: valkey write 2\n", "Refusals: 1\n", "  key aa: unknown prefix\n", "Checked only by run: fence\n"} {
		require.Contains(t, output.String(), line)
	}
}

// TestUpgradeCommandFailures checks that a runner failure exits non-zero with
// the runner error unchanged, after the partial result.
func TestUpgradeCommandFailures(t *testing.T) {
	refusal := errors.New("finish upgrade path v1.2-to-v1.3: " + upgrade.ErrGatewayNotStarted.Error())
	for _, subcommand := range []string{"inspect", "run", "rollback", "finish"} {
		t.Run(subcommand, func(t *testing.T) {
			deps, output, _ := upgradeTestDependencies(t)
			deps.InspectUpgrade = func(context.Context, *config.Config, UpgradeRequest) (upgrade.Plan, error) {
				return upgrade.Plan{}, refusal
			}
			deps.RunUpgrade = func(context.Context, *config.Config, UpgradeRequest) (upgrade.Result, error) {
				return upgradeTestResult(upgrade.StatusRunning), refusal
			}
			deps.RollbackUpgrade = deps.RunUpgrade
			deps.FinishUpgrade = func(context.Context, *config.Config, UpgradeRequest) (upgrade.FinishResult, error) {
				return upgrade.FinishResult{}, refusal
			}
			err := Run(t.Context(), upgradeTestArgs(subcommand), deps)
			require.ErrorIs(t, err, refusal)
			require.Equal(t, refusal.Error(), err.Error())
			require.Equal(t, ExitCodeRuntime, ExitCode(err))
			if subcommand == "run" || subcommand == "rollback" {
				require.Contains(t, output.String(), "  sql-schema: refused (schema_migrations has an unknown name)\n")
			}
		})
	}
}

// TestUpgradeCommandRefusesBadInput refuses before the configuration loads.
func TestUpgradeCommandRefusesBadInput(t *testing.T) {
	for name, args := range map[string][]string{
		"relative journal":       {"starport", "upgrade", "run", "--operation", "a", "--journal", "relative", "--key-reference", "k", "--fence-evidence", "e"},
		"missing fence evidence": {"starport", "upgrade", "run", "--operation", "a", "--journal", upgradeTestAbsolute("j"), "--key-reference", "k"},
		"missing key reference":  {"starport", "upgrade", "inspect", "--operation", "a", "--journal", upgradeTestAbsolute("j")},
		"blank key reference":    {"starport", "upgrade", "finish", "--operation", "a", "--journal", upgradeTestAbsolute("j"), "--key-reference", " "},
		"missing operation":      {"starport", "upgrade", "rollback", "--journal", upgradeTestAbsolute("j"), "--key-reference", "k"},
		"arguments":              {"starport", "upgrade", "inspect", "--operation", "a", "--journal", upgradeTestAbsolute("j"), "--key-reference", "k", "extra"},
	} {
		t.Run(name, func(t *testing.T) {
			deps, _, requests := upgradeTestDependencies(t)
			deps.LoadConfig = func(context.Context) (*config.Config, error) {
				t.Fatal("the configuration loaded before the input check")
				return nil, nil
			}
			err := Run(t.Context(), args, deps)
			require.Error(t, err)
			require.Equal(t, ExitCodeUsage, ExitCode(err))
			require.Empty(t, *requests)
		})
	}
}

// TestUpgradeCommandWithoutRunner reports a runtime failure.
func TestUpgradeCommandWithoutRunner(t *testing.T) {
	for _, subcommand := range []string{"inspect", "run", "rollback", "finish"} {
		deps, _, _ := testDependencies()
		err := Run(t.Context(), upgradeTestArgs(subcommand), deps)
		require.Error(t, err)
		require.Equal(t, ExitCodeRuntime, ExitCode(err))
	}
}

// TestUpgradeCommandHelp lists the subcommands and the flags of each.
func TestUpgradeCommandHelp(t *testing.T) {
	deps, output, _ := upgradeTestDependencies(t)
	require.NoError(t, Run(t.Context(), []string{"starport", "upgrade", "--help"}, deps))
	for _, subcommand := range []string{"inspect", "run", "rollback", "finish"} {
		require.Contains(t, output.String(), subcommand)
	}
	for subcommand, flags := range map[string][]string{
		"inspect":  {"--operation", "--journal", "--key-reference", "--json"},
		"run":      {"--operation", "--journal", "--key-reference", "--fence-evidence", "--json"},
		"rollback": {"--operation", "--journal", "--key-reference", "--fence-evidence", "--json"},
		"finish":   {"--operation", "--journal", "--key-reference", "--json"},
	} {
		output.Reset()
		require.NoError(t, Run(t.Context(), []string{"starport", "upgrade", subcommand, "--help"}, deps))
		for _, name := range flags {
			require.Contains(t, output.String(), name, subcommand)
		}
	}
}
