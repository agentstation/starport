package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	urfavecli "github.com/urfave/cli/v3"

	"github.com/agentstation/starport/internal/apikey"
	"github.com/agentstation/starport/internal/config"
	"github.com/agentstation/starport/internal/localauth"
)

const (
	authFormatJSON       = "json"
	flagBootstrapName    = "name"
	flagBootstrapRecover = "recover"
	// localRootNextStep names the two commands that start a gateway on the
	// local root.
	localRootNextStep = "Run: starport dev or starport serve"
)

// authStatusView is what `starport auth status` reports. It never carries the
// secret: a status command is the one an operator runs in front of other
// people, and a credential in that output is a credential in a screen share.
type authStatusView struct {
	Present    bool       `json:"present"`
	TokenFile  string     `json:"token_file"`
	Generation uint64     `json:"generation,omitempty"`
	IssuedAt   *time.Time `json:"issued_at,omitempty"`
	RotatedAt  *time.Time `json:"rotated_at,omitempty"`
	// AllowsNetworkBind is the AON8 tripwire's answer for this token. It is
	// here because it is the reason an operator runs the command: they are
	// about to bind a public address and want to know whether it will start.
	AllowsNetworkBind bool `json:"allows_network_bind"`
}

func newAuthCommand(deps Dependencies, usageError usageErrorHandler) *urfavecli.Command {
	jsonFlag := func() urfavecli.Flag {
		return &urfavecli.BoolFlag{
			Name:  authFormatJSON,
			Usage: jsonOutputUsage,
		}
	}
	// openStore reads the roots that a serving gateway reads, the process
	// environment and the configuration file, and no other setting. A data
	// root set only in the file selects the same token as the gateway, and an
	// invalid unrelated setting does not block token recovery.
	openStore := func(ctx context.Context) (*localauth.Store, error) {
		paths, err := deps.ResolvePaths(ctx)
		if err != nil {
			return nil, fmt.Errorf("resolve configuration paths: %w", config.OperatorError(err))
		}
		return localauth.NewStore(paths.LocalTokenFile)
	}

	token := &urfavecli.Command{
		Name: "token", Usage: "Print this machine's local admin token",
		OnUsageError: usageError,
		Flags: []urfavecli.Flag{
			jsonFlag(),
			&urfavecli.BoolFlag{
				Name:  flagCopy,
				Usage: "Copy the token to the clipboard instead of printing it",
			},
		},
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if err := rejectArguments(cmd); err != nil {
				return err
			}
			// --json exists to be read by a program; --copy targets the desktop
			// of the person typing. Honouring both would put a JSON document
			// containing the secret on the clipboard, which is neither what the
			// script wanted nor what the operator meant to paste.
			if cmd.Bool(flagCopy) && cmd.Bool(authFormatJSON) {
				return urfavecli.Exit(
					fmt.Sprintf("%s does not accept --copy with --json", cmd.FullName()),
					ExitCodeUsage,
				)
			}
			store, err := openStore(ctx)
			if err != nil {
				return runtimeFailure{cause: err}
			}
			// Minting here rather than refusing means an operator who runs this
			// before ever starting the gateway gets a token instead of an
			// instruction to go start one. It is the same token the first start
			// would have minted.
			current, _, err := store.LoadOrMint(ctx, time.Now())
			if err != nil {
				return runtimeFailure{cause: err}
			}
			if cmd.Bool(flagCopy) {
				return copyAuthToken(ctx, cmd.Writer, deps, current)
			}
			if err := writeAuthToken(cmd.Writer, current, store.Path(), cmd.Bool(authFormatJSON)); err != nil {
				return runtimeFailure{cause: fmt.Errorf("write the local admin token: %w", err)}
			}
			return nil
		},
	}
	status := &urfavecli.Command{
		Name: "status", Usage: "Show the local admin token's age, generation, and exposure",
		OnUsageError: usageError, Flags: []urfavecli.Flag{jsonFlag()},
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if err := rejectArguments(cmd); err != nil {
				return err
			}
			store, err := openStore(ctx)
			if err != nil {
				return runtimeFailure{cause: err}
			}
			view := authStatusView{TokenFile: store.Path()}
			current, err := store.Load(ctx)
			switch {
			case err == nil:
				view.Present = true
				view.Generation = current.Generation
				issuedAt := current.IssuedAt
				view.IssuedAt = &issuedAt
				view.RotatedAt = current.RotatedAt
				view.AllowsNetworkBind = current.Rotated()
			case errors.Is(err, localauth.ErrNotFound):
				// A machine that has never started has no token, and that is
				// the ordinary answer rather than a failure.
			default:
				return runtimeFailure{cause: err}
			}
			if err := writeAuthStatus(cmd.Writer, view, cmd.Bool(authFormatJSON)); err != nil {
				return runtimeFailure{cause: fmt.Errorf("write the local admin token status: %w", err)}
			}
			return nil
		},
	}
	rotate := &urfavecli.Command{
		Name: "rotate", Usage: "Replace the local admin token with a new secret",
		OnUsageError: usageError, Flags: []urfavecli.Flag{
			jsonFlag(),
			&urfavecli.BoolFlag{Name: "no-secret", Usage: "Report rotation metadata without printing the secret"},
		},
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if err := rejectArguments(cmd); err != nil {
				return err
			}
			store, err := openStore(ctx)
			if err != nil {
				return runtimeFailure{cause: err}
			}
			rotated, err := store.Rotate(ctx, time.Now())
			if err != nil {
				return runtimeFailure{cause: err}
			}
			var outputErr error
			if cmd.Bool("no-secret") {
				outputErr = writeAuthRotationMetadata(cmd.Writer, rotated, store.Path(), cmd.Bool(authFormatJSON))
			} else {
				outputErr = writeAuthRotation(cmd.Writer, rotated, store.Path(), cmd.Bool(authFormatJSON))
			}
			if outputErr != nil {
				return runtimeFailure{cause: fmt.Errorf("write the rotated local admin token: %w", outputErr)}
			}
			return nil
		},
	}
	return &urfavecli.Command{
		Name: "auth", Usage: "Manage this machine's local admin token and the first gateway API key",
		Description: "The local admin token is a file on this machine. It is not a gateway " +
			"API key: it belongs to nobody, it is never issued to an account, and holding it " +
			"is a claim about where you are rather than who you are.",
		OnUsageError: usageError, Commands: []*urfavecli.Command{
			token, status, rotate, newAuthURLCommand(deps, usageError), newAuthBootstrapCommand(deps, usageError, jsonFlag()),
		},
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if cmd.NArg() == 0 {
				return urfavecli.ShowSubcommandHelp(cmd)
			}
			return usageError(ctx, cmd, fmt.Errorf("unknown auth command %q", cmd.Args().First()), true)
		},
	}
}

// newAuthBootstrapCommand claims the first gateway API key in configured
// shared storage, or retries an interrupted local setup. A clean local root
// needs neither: the first run of dev or serve initializes it.
func newAuthBootstrapCommand(deps Dependencies, usageError usageErrorHandler, jsonFlag urfavecli.Flag) *urfavecli.Command {
	return &urfavecli.Command{
		Name: "bootstrap", Usage: "Create the first gateway API key in shared storage, or recover an interrupted local setup",
		Description: "--name creates the first gateway API key in configured shared storage and prints it once. " +
			"It refuses storage that already holds a key. --recover retries the interrupted setup of this " +
			"machine's local root. A clean local root needs neither: the first run of starport dev or starport serve initializes it.",
		OnUsageError: usageError,
		Flags: []urfavecli.Flag{
			&urfavecli.StringFlag{Name: flagBootstrapName, Usage: "Name for the first gateway API key in configured shared storage"},
			&urfavecli.BoolFlag{Name: flagBootstrapRecover, Usage: "Retry the interrupted setup of this machine's local root"},
			jsonFlag,
		},
		Action: func(ctx context.Context, cmd *urfavecli.Command) error {
			if err := rejectArguments(cmd); err != nil {
				return err
			}
			options := InitOptions{APIKeyName: cmd.String(flagBootstrapName), Recover: cmd.Bool(flagBootstrapRecover)}
			switch {
			case options.Recover && cmd.IsSet(flagBootstrapName):
				return urfavecli.Exit(fmt.Sprintf("%s accepts --name or --recover, not both", cmd.FullName()), ExitCodeUsage)
			case options.Recover:
			case !cmd.IsSet(flagBootstrapName):
				return urfavecli.Exit(fmt.Sprintf("%s requires --name or --recover", cmd.FullName()), ExitCodeUsage)
			default:
				if err := apikey.ValidateName(options.APIKeyName); err != nil {
					return urfavecli.Exit(err.Error(), ExitCodeUsage)
				}
			}
			asJSON := cmd.Bool(authFormatJSON)
			result, bootstrapErr := deps.Initialize(ctx, options)
			// The key prints even when a later step fails. Storage already
			// holds it, and this output is the only place it exists.
			if err := deliverCredential(ctx, cmd.Writer, result, asJSON, bootstrapNextStep(options)); err != nil {
				return runtimeFailure{cause: err}
			}
			if bootstrapErr != nil {
				return runtimeFailure{cause: bootstrapErr}
			}
			if options.Recover && result.APIKey == "" {
				if err := writeSettledRecovery(cmd.Writer, asJSON); err != nil {
					return runtimeFailure{cause: fmt.Errorf("write the recovery result: %w", err)}
				}
			}
			return nil
		},
	}
}

// bootstrapNextStep names the command that starts the gateway on the storage
// that bootstrap prepared. Persistent dev refuses configured shared storage,
// so only a recovered local root can start with dev.
func bootstrapNextStep(options InitOptions) string {
	if options.Recover {
		return localRootNextStep
	}
	return "Run: starport serve"
}

// writeSettledRecovery reports a recovery that found the interrupted setup
// already complete. That setup stored its key before the run stopped, so
// the operator needs another way to get one.
func writeSettledRecovery(writer io.Writer, asJSON bool) error {
	if asJSON {
		return writeIndentedJSON(writer, struct {
			Recovered bool `json:"recovered"`
		}{Recovered: true})
	}
	_, err := fmt.Fprint(writer, "Recovered the interrupted local setup.\n"+
		"The interrupted run stored a gateway API key that no command can show again.\n"+
		localRootNextStep+"\n"+
		"Then create a gateway API key in the console under Keys.\n")
	return err
}

// writeAuthToken prints the secret and nothing else in text mode, so the
// command composes: `starport auth token | pbcopy` has to copy a token and not
// a paragraph about one.
func writeAuthToken(writer io.Writer, token localauth.Token, path string, asJSON bool) error {
	if asJSON {
		return writeIndentedJSON(writer, struct {
			localauth.Token
			TokenFile string `json:"token_file"`
		}{Token: token, TokenFile: path})
	}
	_, err := fmt.Fprintln(writer, token.Secret)
	return err
}

// copyAuthToken puts the secret on the clipboard instead of on the screen.
//
// Not printing is the point rather than a side effect. The local admin token
// outlives the terminal it was printed in, so the run that succeeds leaves it in
// a clipboard the operator will overwrite in a minute and out of a scrollback
// they may screen-share tomorrow. `starport auth url --copy` prints its link
// anyway because a launch ticket is dead in ninety seconds; this credential is
// not.
//
// A machine with no clipboard command still gets the value. A flag that
// swallowed the credential it was asked to hand over would be worse than one
// that never existed. The command still exits non-zero, so a script cannot read
// the fallback as a copy.
func copyAuthToken(ctx context.Context, writer io.Writer, deps Dependencies, token localauth.Token) error {
	if err := clipboardWriter(deps)(ctx, token.Secret); err != nil {
		if _, printErr := fmt.Fprintln(writer, token.Secret); printErr != nil {
			return runtimeFailure{cause: errors.Join(err, printErr)}
		}
		return runtimeFailure{cause: fmt.Errorf("copy the local admin token: %w", err)}
	}
	if _, err := fmt.Fprintln(writer, "Copied the local admin token to the clipboard."); err != nil {
		return runtimeFailure{cause: err}
	}
	return nil
}

func writeAuthStatus(writer io.Writer, view authStatusView, asJSON bool) error {
	if asJSON {
		return writeIndentedJSON(writer, view)
	}
	if !view.Present {
		_, err := fmt.Fprintf(
			writer,
			"Local admin token: none yet\nToken file: %s\n\nStarport mints one the first time it starts. Run \"starport auth token\" to mint it now.\n",
			view.TokenFile,
		)
		return err
	}
	rotated := "never"
	if view.RotatedAt != nil {
		rotated = view.RotatedAt.UTC().Format(time.RFC3339)
	}
	issued := ""
	if view.IssuedAt != nil {
		issued = view.IssuedAt.UTC().Format(time.RFC3339)
	}
	bind := "allowed"
	if !view.AllowsNetworkBind {
		bind = fmt.Sprintf(
			"refused until you run %q, because this token has only ever been printed at startup",
			localauth.RotateCommand,
		)
	}
	_, err := fmt.Fprintf(
		writer,
		"Local admin token: present\nToken file: %s\nGeneration: %d\nIssued: %s\nRotated: %s\nNetwork bind: %s\n",
		view.TokenFile, view.Generation, issued, rotated, bind,
	)
	return err
}

// writeAuthRotation says what changed and what has not. A rotation writes a
// file; a gateway that is already running keeps the token it loaded at startup,
// and an operator who does not know that will conclude the new token is broken.
func writeAuthRotation(writer io.Writer, token localauth.Token, path string, asJSON bool) error {
	if asJSON {
		return writeIndentedJSON(writer, struct {
			localauth.Token
			TokenFile string `json:"token_file"`
		}{Token: token, TokenFile: path})
	}
	_, err := fmt.Fprintf(
		writer,
		"Rotated the local admin token to generation %d.\nToken file: %s\n\n%s\n\n%s\n",
		token.Generation,
		path,
		token.Secret,
		"A running gateway keeps the token it read at startup. Restart it for this one to take effect.",
	)
	return err
}
