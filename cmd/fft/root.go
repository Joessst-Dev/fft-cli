package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"
	"github.com/spf13/viper"

	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/buildinfo"
	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/component"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
	"github.com/Joessst-Dev/fft-cli/internal/prompt"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
	"github.com/Joessst-Dev/fft-cli/internal/update"
)

const rootLong = `fft is a command-line client for the fulfillmenttools API.

It puts the whole API in your shell: set up your projects once, switch between
them freely, and let fft obtain and refresh access tokens for you.

Every command's --help explains what the underlying endpoint does, which
permission it needs, and shows a sample request body.

Configuration lives in ~/.config/fft/config.yaml (mode 0600); credentials live in
your OS keychain. In CI, set FFT_BASE_URL, FFT_FIREBASE_API_KEY, FFT_EMAIL and
FFT_PASSWORD — or, to use a token minted elsewhere, just FFT_BASE_URL and
FFT_ID_TOKEN: fft then runs entirely from the environment and touches neither the
config file nor the keychain.

Every global flag can also be given as an environment variable: --output becomes
FFT_OUTPUT, --project becomes FFT_PROJECT, and so on.`

// VerifyFunc authenticates a project's credentials, returning the email address
// that actually worked.
//
// The real implementation is [verifyCredentials], a Firebase sign-in.
// `fft project add` calls it before it writes anything, so a project that cannot
// authenticate is never persisted. Specs replace it with a fake, which is the
// whole reason it is a seam rather than an inline call.
// debug is where --debug's dump goes: stderr, or nil when it is off.
type VerifyFunc func(ctx context.Context, project config.Project, password string, debug io.Writer) (email string, err error)

// TokenSourceFunc builds the TokenSource an authenticated command signs its
// requests with. [newTokenSource] is the real one; specs replace it with a static
// token so that a command spec never talks to Google.
type TokenSourceFunc func(project config.Project, store secrets.Store, now func() time.Time, debug io.Writer) (auth.TokenSource, error)

// InstallerFunc builds the installer `fft component install` downloads through.
// [component.NewInstaller] is the real one; specs point it at an httptest server
// standing in for GitHub.
type InstallerFunc func(root string) *component.Installer

// Deps are the collaborators the commands need. root.go builds the real ones in
// PersistentPreRunE; specs construct a Deps of fakes and pass it to newRootCmd.
//
// Any field left nil is filled in with its real implementation, so a spec
// overrides only what it cares about. Printer is the exception: it is rebuilt
// from the command's streams on every run, because that is what lets a spec
// capture the output with cmd.SetOut.
//
// A Deps is not safe for concurrent runs: [Deps.complete] rewrites a good part of
// it on every one. `fft tui` runs commands side by side, so each gets its own copy
// from [Deps.forRun] — and that copy is an explicit list of fields, not a struct
// copy. A new field must therefore be classified there as shared, set per run, or
// rebuilt by complete; a field nobody classified is simply absent from a TUI run,
// which is a bug that is found, rather than state that is silently shared.
type Deps struct {
	Config         *config.Store
	Secrets        secrets.Store
	Printer        *output.Printer
	Prompt         *prompt.Prompter
	Clock          func() time.Time
	Verify         VerifyFunc
	NewTokenSource TokenSourceFunc
	NewInstaller   InstallerFunc

	// Components is the set of installed components, and the one field that is
	// resolved while the command tree is being *built* rather than in
	// [Deps.complete].
	//
	// It has to be: what it holds decides which commands exist, and by the time
	// PersistentPreRunE runs cobra has already matched the arguments against a tree
	// that either had them or did not. So [newRootCmd] fills it in, and everything
	// else about it follows from that — a discovery failure degrades to an empty
	// registry rather than an error, because there is nobody to report an error to
	// yet.
	//
	// A spec sets it to point at a temp directory, which is also what keeps the
	// default tree free of whatever the developer happens to have installed.
	Components *component.Registry

	// componentWarnings are what registering the components had to say, held until
	// there is a printer to say it with. See [addComponentCommands].
	componentWarnings []string

	// In is the command's standard input: the source of an interactive answer, or
	// of a --password-stdin secret.
	In io.Reader

	// Debug is where --debug logs requests and responses. It is stderr, so that a
	// trace never contaminates `-o json | jq`, and nil when --debug is off.
	Debug io.Writer

	// Project is the value of --project / FFT_PROJECT, "" when neither is set.
	Project string

	// Ephemeral is the project synthesized from FFT_* variables in headless mode.
	// While it is set, no command may read the config file or the keychain.
	Ephemeral *config.Project

	// lookupEnv is where every FFT_* variable this run reads comes from, nil for the
	// process's own environment ([Deps.complete] fills it in).
	//
	// It is a seam rather than a direct os.LookupEnv because a run's tenant is
	// decided by the environment — config.FromEnv synthesizes [Deps.Ephemeral] from
	// it, and [Deps.openSecrets] reads the credential out of it — and `fft tui` has
	// to be able to point one run at the local emulator while the rest of the
	// session goes on talking to the configured project. An environment a caller can
	// decide is what makes that a per-run choice rather than a property of the
	// process; see [uiRun.env].
	lookupEnv func(string) (string, bool)

	// Timeout bounds a single command's API calls.
	Timeout time.Duration

	// Retry is the API client's retry policy. The zero value is the real one
	// ([client.Retry] fills in its own defaults); a spec replaces Sleep so that
	// exercising a retry costs no wall-clock time.
	Retry client.Retry

	// AssumeYes answers every confirmation prompt with yes (-y/--yes).
	AssumeYes bool

	// ReadOnlyFlag is --read-only as the user gave it, and nil when they did not
	// give it at all.
	//
	// It is a *bool because false is a thing a user can type and a thing fft must
	// refuse to honour: --read-only=false against a project configured read-only is
	// an attempt to *loosen*, and the flag can only ever tighten. Absence and false
	// are different answers, so absence cannot be spelled as the zero value.
	ReadOnlyFlag *bool

	// ReadOnlyEnv is FFT_READ_ONLY.
	//
	// It is read straight from the environment rather than through viper, and that
	// is the whole point of it. Viper would rank it *below* the flag, as a mere
	// default — so `--read-only=false` would silently switch off a guardrail a CI
	// job exported on purpose. Here it is a floor that the flag can raise and
	// cannot lower.
	ReadOnlyEnv bool

	// noKeyringFromConfig records that the 0600 file store was chosen by
	// settings.noKeyring in the config file; explicitNoKeyring, that --no-keyring or
	// FFT_NO_KEYRING was given for this run.
	//
	// The distinction is the whole point. config.yaml holds no secrets and is meant
	// to be readable, editable and syncable — but this one setting decides whether
	// credentials are kept in cleartext, and it travels with the file. On a second
	// machine that picked it up, nobody is ever asked: the file store is open before
	// the first command runs. So a run that is storing secrets in cleartext because
	// of something nobody typed here says so, and one where the user said it does
	// not.
	noKeyringFromConfig bool
	explicitNoKeyring   bool

	// unused overrides the store [Deps.unusedSecrets] resolves to. A spec's Secrets
	// is in memory and so has no counterpart to pair with; this is how the
	// cross-store sweep gets exercised without a real keychain on the runner.
	unused secrets.Store

	// Update is the release checker behind the "a new version is available"
	// notice, and behind `fft update check`. nil means the real one, reading and
	// writing ~/.cache/fft/update.json; a spec points it at a fake GitHub.
	//
	// Setting it does not force the check to run: the notice is suppressed on a
	// dev build, a pipe, -o json and the rest of it either way.
	Update *update.Checker

	// Terminal overrides terminal detection for the update notice. nil means "ask
	// stderr", which is what production does.
	//
	// It is a seam in the same spirit as prompt.WithInteractive: a bytes.Buffer
	// has no file descriptor, so without it a spec could only ever prove that the
	// notice is *suppressed*, never that it appears and never that it lands on
	// stderr — which is the whole contract.
	Terminal *bool

	// StartTUI shows the interactive UI. nil means [tui.Run]; a spec replaces it,
	// because a real one needs a real terminal.
	StartTUI func(ctx context.Context, opts tui.Options) error

	// observeStatus, when set, is told the HTTP status of every response the API
	// client receives. The TUI's runner uses it to report what a run got back.
	observeStatus func(status int)

	// tokens, when set, is the token sources a `fft tui` session shares between its
	// runs; see [sessionTokens]. The runner sets it on each run. A command typed in
	// a shell is its own session, and builds its source itself.
	tokens *sessionTokens

	// HistoryPath is the request history file. "" means the real one in the state
	// directory; a spec points it somewhere it can read, or somewhere unwritable.
	HistoryPath string

	// historyMaxBytes is the size at which the history is compacted, 0 for the
	// real limit. A spec lowers it rather than write a megabyte.
	historyMaxBytes int64

	// run collects what this run's history entry needs to know. [execute] sets a
	// fresh one for every command line.
	run *runRecord

	// ui is set on a run that `fft tui` started, and nil on a command line typed in
	// a shell. Unlike the fields complete rebuilds, it is never reset: it is how a
	// flag given to the session reaches a run that parses only its own flags.
	ui *uiRun

	// cfg caches the parsed config file, so that a command reading it twice does
	// not read the disk twice and a mutation followed by a save sees its own
	// writes.
	cfg *config.Config

	// updates carries the background release check's result to
	// PersistentPostRun. It is buffered and read without blocking: a check that
	// has not finished is dropped, never waited for.
	updates <-chan update.State

	// updateState is the answer a fresh cache gave, which needed no goroutine at
	// all. nil means "ask updates, if anything was started".
	updateState *update.State

	// updateDone is closed when the background check's goroutine has exited. nil
	// when no goroutine was started.
	//
	// Nothing in production waits on it: the process exits and the goroutine dies
	// with it, which is the entire point. It exists because a goroutine with no way
	// to be awaited is one that goes on writing files after whoever started it has
	// finished — under the specs that is a race with Ginkgo's temp-directory
	// cleanup, and a goroutine that can be joined is simply a goroutine one owns.
	updateDone chan struct{}
}

// uiRun is what makes a run inside `fft tui` differ from the same command line in
// a shell: the project the UI selected, and the flags the session was started with.
//
// They cannot simply be copied onto the run's Deps, because [Deps.complete]
// rewrites those fields from the run's own command line — which never saw them.
// Nor can they be appended to that command line: a value-taking flag left
// dangling at its end would swallow the first of them, and the rest would be
// parsed as something else entirely.
//
// A run inside the UI also always answers in JSON, which the UI parses, and never
// starts a component, which would inherit the terminal the UI is drawing on.
type uiRun struct {
	// project is the project the UI selected, "" to leave the choice to fft's own
	// resolution. It decides; a run's own --project is refused rather than weighed
	// against it.
	project string

	// readOnly is `fft tui --read-only`: a floor under every run in the session,
	// which a run's own --read-only=false may not lower, exactly like FFT_READ_ONLY.
	readOnly bool

	// timeout is `fft tui --timeout`, the bound for every run that does not give
	// its own; nil when the session was started without one.
	timeout *time.Duration

	// background is a run the UI started on its own rather than at the user's
	// request, which the request history leaves out. It is the run's, never the
	// session's: see [tui.Invocation.Background].
	background bool

	// stream says the UI is showing this run's output as it is produced rather
	// than waiting for the result. It is what lets the run dispatch to a component,
	// whose output is worth nothing to a screen that will only be handed it once the
	// process has ended; see [Deps.guard].
	stream bool

	// env is the FFT_* environment the UI decided for this run, nil for the
	// process's own. It is how the session points a run at the local emulator: the
	// emulator cannot stand in for Google's sign-in, so the headless recipe
	// ([config.EmulatorEnv]) is the only way to address it, and a run's environment
	// is the one thing the UI could not previously decide.
	//
	// It is not merely overlaid on the process's environment; see [maskedEnv].
	env []config.EnvVar
}

// uiEnvPassThrough are the FFT_* variables an environment the UI supplied does not
// hide. They say what fft may do, not which tenant it does it to: dropping them
// would disarm the session's read-only floor because the user changed tenant, and
// would move the component root out from under a run that is only being pointed
// somewhere else.
var uiEnvPassThrough = map[string]bool{
	config.EnvReadOnly: true,
	config.EnvHistory:  true,
	"FFT_NO_KEYRING":   true,
	component.EnvRoot:  true,
}

// env is where this run reads its FFT_* variables.
//
// It is an accessor rather than the field itself because two callers run before
// [Deps.complete] has filled the field in — historyOff, for a command that failed
// before complete did, and openComponents, while the command tree is being built —
// and a run the UI pointed at another tenant must not read the process's
// environment for those two and its own for everything else.
func (d *Deps) env() func(string) (string, bool) {
	if d.lookupEnv != nil {
		return d.lookupEnv
	}
	if d.ui != nil && d.ui.env != nil {
		return maskedEnv(d.ui.env)
	}
	return os.LookupEnv
}

// maskedEnv reads env, and reports every other FFT_* variable as unset.
//
// Masking rather than overlaying, and fail closed. A shell that already exports a
// real tenant's FFT_TENANT, FFT_USERNAME or FFT_PASSWORD must not have them
// half-adopted by the project synthesized here — [config.FromEnv] would build one
// project out of two tenants' variables — and a tenant variable the upstream spec
// grows later is hidden by this rule before anyone has thought about it, which is
// the direction to be wrong in.
//
// Anything without the FFT_ prefix is the machine's, not the tenant's: XDG_DATA_HOME
// and XDG_STATE_HOME still say where this machine keeps its files.
//
// The name is matched without regard to case, because Windows environment lookups
// ignore it: a mask that a lowercase fft_password walks through is not a mask. It
// costs nothing where the case was canonical already, and it is what lets this be
// the single rule — [Deps.componentBaseEnv] filters a whole os.Environ through it,
// whatever case the entries happen to have.
func maskedEnv(env []config.EnvVar) func(string) (string, bool) {
	supplied := make(map[string]string, len(env))
	for _, envVar := range env {
		supplied[strings.ToUpper(envVar.Name)] = envVar.Value
	}
	return func(name string) (string, bool) {
		upper := strings.ToUpper(name)
		if value, ok := supplied[upper]; ok {
			return value, true
		}
		if strings.HasPrefix(upper, "FFT_") && !uiEnvPassThrough[upper] {
			return "", false
		}
		return os.LookupEnv(name)
	}
}

// forRun returns the Deps one concurrent run of the command tree should use,
// reading its standard input from in, inside the session described by session.
//
// Every field is accounted for, in one of three groups. What is shared is safe to
// share: stores that serialise their own access, pure functions, and seams a spec
// set. What is set per run is what makes a run inside the UI different from one
// in a shell. Everything else is left zero, because [Deps.complete] and
// [newRootCmd] rebuild it from the run's own flags and streams — and sharing it
// would be a data race between runs, or one run's --project leaking into another.
func (d *Deps) forRun(in io.Reader, session uiRun) *Deps {
	return &Deps{
		// Shared.
		Config: d.Config,
		// Except when the UI decided this run's environment: the credential then lives
		// in that environment rather than in the session's store, and leaving the field
		// nil is what has complete open the environment-backed one — the same store a
		// shell given the same recipe would get.
		Secrets:        sharedSecrets(d.Secrets, session),
		Clock:          d.Clock,
		Verify:         d.Verify,
		NewTokenSource: d.NewTokenSource,
		NewInstaller:   d.NewInstaller,
		Retry:          d.Retry,
		Update:         d.Update,
		unused:         d.unused,
		HistoryPath:    d.HistoryPath,

		historyMaxBytes: d.historyMaxBytes,
		// Read-only once discovered, and discovering it costs a directory walk per
		// run, so the scan is shared rather than repeated. It is a snapshot, and the
		// TUI's runner replaces the one it hands each run after an install, an upgrade
		// or a removal ([cliRunner.rescanComponents]) — which is what lets a component
		// installed from inside the UI be listed, and run, without restarting it.
		Components: d.Components,

		// Per run. A run inside the UI has no terminal of its own: nothing may prompt,
		// and no update notice may be drawn over the screen.
		In:       in,
		Terminal: ptr(false),
		ui:       &session,

		// Rebuilt by complete, by newRootCmd or by execute, from this run's flags and
		// streams — run among them:
		// Printer, Debug, Project, Ephemeral, lookupEnv, Timeout, AssumeYes,
		// ReadOnlyFlag, ReadOnlyEnv, noKeyringFromConfig, explicitNoKeyring, cfg,
		// componentWarnings and the update-check plumbing. StartTUI stays nil — a
		// run cannot open a second UI, it has no terminal — and observeStatus,
		// tokens and Prompt are the caller's to set: the runner's Prompt asks the
		// run's questions in the UI.
	}
}

// sharedSecrets is the store a UI run inherits: the session's, unless the UI gave
// the run an environment of its own, in which case the run opens the store that
// environment describes.
//
// The two go together. An environment the UI supplied names a project and the
// credential to reach it with; a keychain entry for a project this run cannot even
// see is not the credential it needs, and reading one would be the session's tenant
// answering for the one the run was pointed at.
func sharedSecrets(store secrets.Store, session uiRun) secrets.Store {
	if session.env != nil {
		return nil
	}
	return store
}

// LoadConfig returns the parsed config file, reading it at most once.
func (d *Deps) LoadConfig() (*config.Config, error) {
	if d.cfg != nil {
		return d.cfg, nil
	}

	projectConfig, err := d.Config.Load()
	if err != nil {
		return nil, err
	}
	d.cfg = projectConfig
	return projectConfig, nil
}

// SaveConfig persists the config file.
func (d *Deps) SaveConfig(projectConfig *config.Config) error {
	if err := d.Config.Save(projectConfig); err != nil {
		return err
	}
	d.cfg = projectConfig
	return nil
}

// ActiveProject resolves the project the command should act on: the headless
// project synthesized from the environment, else --project / FFT_PROJECT, else
// the config file's activeProject.
//
// An explicit --project beats the headless project, so that a developer with
// FFT_* exported in their shell can still reach a configured project. Otherwise
// the environment wins, which is what makes a CI job deterministic.
func (d *Deps) ActiveProject() (config.Project, error) {
	if d.Ephemeral != nil && (d.Project == "" || d.Project == d.Ephemeral.Name) {
		d.noteProject(d.Ephemeral.Name)
		return *d.Ephemeral, nil
	}

	projectConfig, err := d.LoadConfig()
	if err != nil {
		return config.Project{}, err
	}
	project, err := projectConfig.Resolve(d.Project)
	if err != nil {
		return config.Project{}, err
	}

	// The API key lives in the secret store, not the config file, so hydrate it
	// onto the returned copy: newTokenSource and verifyCredentials read it off the
	// project exactly as before. The stored config is untouched.
	key, err := lookupSecret(d.Secrets, project.Name, secrets.KindAPIKey)
	if err != nil {
		return config.Project{}, err
	}
	if key == "" {
		// The migration has not landed: either its store write failed (fail-soft,
		// so the key was left in the config file) or it was skipped because FFT_* is
		// set yet --project named this configured project. Either way the cleartext
		// key in the config is still authoritative, so use it rather than fail auth
		// with an empty key while a working copy sits untouched. It is "" for every
		// already-migrated project, so this costs nothing once the sweep has run.
		key = project.LegacyFirebaseAPIKey
	}
	project.FirebaseAPIKey = key
	d.noteProject(project.Name)
	return project, nil
}

// noteProject remembers the project this run acts on, for its history entry.
func (d *Deps) noteProject(name string) {
	if d.run != nil {
		d.run.project.Store(&name)
	}
}

// Context bounds the command's work by --timeout. A zero timeout means no bound.
func (d *Deps) Context(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}
	if d.Timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, d.Timeout)
}

// newRootCmd builds the command tree against deps. deps must not be nil; any of
// its fields may be, and PersistentPreRunE fills those in.
func newRootCmd(deps *Deps) *cobra.Command {
	// Before the tree is built, because what it holds decides what the tree has in
	// it. See [Deps.Components] for why this one field cannot wait for complete().
	deps.openComponents()

	cmd := &cobra.Command{
		Use:   "fft",
		Short: "Command-line client for the fulfillmenttools API",
		Long:  rootLong,

		// Errors are printed and classified by main; usage noise on a runtime
		// failure just buries the actual message.
		SilenceUsage:  true,
		SilenceErrors: true,

		Version: buildinfo.Version,

		PersistentPreRunE: func(cmd *cobra.Command, args []string) error {
			return prepareRun(deps, cmd, args)
		},

		// Cobra runs this only when the command succeeded, which is the only time a
		// "by the way, there is a new version" is worth reading.
		PersistentPostRun: func(cmd *cobra.Command, _ []string) {
			deps.reportUpdate()
			deps.reportSkill(cmd)
		},
	}

	// Bad flags are a usage problem (exit 2), not a generic failure (exit 1).
	// Cobra reports them as plain errors, so we tag them on the way out.
	cmd.SetFlagErrorFunc(func(_ *cobra.Command, err error) error {
		return exitcode.UsageError{Err: err}
	})

	bindRootFlags(cmd)

	// The groups exist because the tree does not fit on a screen without them: six
	// hand-written commands and sixty tag-derived ones, in one flat list, would be a
	// help page nobody reads.
	cmd.AddGroup(
		&cobra.Group{ID: groupCore, Title: "Core commands:"},
		&cobra.Group{ID: groupResource, Title: "API operations, by resource:"},
		&cobra.Group{ID: groupComponent, Title: "Installed components:"},
	)
	cmd.SetHelpCommandGroupID(groupCore)
	cmd.SetCompletionCommandGroupID(groupCore)

	for _, child := range []*cobra.Command{
		newVersionCmd(deps),
		newProjectCmd(deps),
		newAuthCmd(deps),
		newPingCmd(deps),
		newAPICmd(deps),
		newSkillCmd(deps),
		newTemplateCmd(deps),
		newUpdateCmd(deps),
		newComponentCmd(deps),
		newGenDocsCmd(deps),
		newTUICmd(deps),
		newHistoryCmd(deps),
	} {
		child.GroupID = groupCore
		cmd.AddCommand(child)
	}

	for _, child := range []*cobra.Command{
		newFacilityCmd(deps),
		newConnectionCmd(deps),
		newListingCmd(deps),
		newStockCmd(deps),
		newSourcingCmd(deps),
		newOrderCmd(deps),
		newRoutingCmd(deps),
		newNetworkCmd(deps),
	} {
		child.GroupID = groupResource
		cmd.AddCommand(child)
	}

	// After the curated commands and before the generated ones. A component is a
	// Tier-1 command written by somebody else, so it claims its operations the same
	// way a curated command does — and it can only do that if it is in the tree
	// before addGeneratedCommands walks it.
	addComponentCommands(deps, cmd)

	// Last, and it has to be last: a generated command is registered only for an
	// operation no curated command has claimed, and it learns what has been claimed
	// by walking the tree the curated commands were just added to.
	addGeneratedCommands(deps, cmd)

	// The help function is the spec-aware one for every command carrying an
	// operationId, and cobra's own for the rest. Setting it on the root is enough:
	// cobra inherits it down the tree.
	installHelp(deps, cmd)

	return cmd
}

// prepareRun is the root's PersistentPreRunE: it completes deps for the command
// about to run and decides whether it may run at all.
func prepareRun(deps *Deps, cmd *cobra.Command, args []string) error {
	if err := deps.complete(cmd); err != nil {
		return err
	}
	// Cobra checks its own flag groups — but only after this hook, and it
	// returns the failure straight to the caller rather than through
	// SetFlagErrorFunc. So `--file` together with `--data` would exit 1, as
	// though something had gone wrong out in the world, when it is a bad
	// command line like any other. Caught here, it exits 2 like the rest of
	// them.
	//
	// And before the gate below, because a command line that contradicts
	// itself is not a request to write. `--file x --data y` against a
	// read-only project would otherwise exit 10 — sending whoever read that
	// code, human or agent, to argue about a permission they do not need,
	// over a command that was never going to be sent either way.
	if err := cmd.ValidateFlagGroups(); err != nil {
		return exitcode.UsageError{Err: err}
	}

	// Before the update check and long before the token: a write refused
	// against a read-only project must start no goroutine, open no keychain
	// and sign in to nothing. args is passed for the one command that cannot
	// find --read-only through the flag set — a component, whose stub turns flag
	// parsing off, so the flag arrives as a raw argument instead. See guard.
	if err := deps.guard(cmd, args); err != nil {
		return err
	}

	deps.startUpdateCheck(cmd)
	return nil
}

// bindRootFlags declares the global flags every command inherits.
func bindRootFlags(cmd *cobra.Command) {
	// The flag values are read back through viper, which owns the
	// flag → env → config → default precedence chain, so nothing binds them to
	// local variables here.
	flags := cmd.PersistentFlags()
	flags.String("project", "", "Project to act on (default: the active project)")
	flags.StringP("output", "o", string(output.Table),
		"Output format: "+strings.Join(output.Formats(), ", "))
	flags.Bool("no-color", false, "Disable coloured output")
	flags.Bool("debug", false, "Log requests and responses to stderr")
	flags.Duration("timeout", 30*time.Second, "Timeout for a single command")
	flags.BoolP("yes", "y", false, "Assume yes for every confirmation prompt")
	flags.Bool("no-keyring", false, "Store credentials in a 0600 file instead of the OS keychain (settings.noKeyring makes it permanent)")
	flags.Bool("read-only", false, "Refuse any request that would change data (can only tighten, never loosen)")

	if err := cmd.RegisterFlagCompletionFunc("output", completeOutput); err != nil {
		// The only way this fails is a typo in the flag name above — a
		// programming error we would rather find at startup than never.
		panic(fmt.Sprintf("register --output completion: %v", err))
	}
}

func completeOutput(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
	return output.Formats(), cobra.ShellCompDirectiveNoFileComp
}

// registerEnumCompletion makes a flag with a fixed set of values complete to it,
// so that a user never has to remember whether it is MANAGED_FACILITY or
// MANAGED-FACILITY.
func registerEnumCompletion(cmd *cobra.Command, flag string, values []string) {
	err := cmd.RegisterFlagCompletionFunc(flag,
		func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return values, cobra.ShellCompDirectiveNoFileComp
		})
	if err != nil {
		// The only way this fails is a flag name that does not exist — a programming
		// error, and one better found at startup than never.
		panic(fmt.Sprintf("register --%s completion on %q: %v", flag, cmd.Name(), err))
	}
	// The same values, where the TUI's form can read them without calling the
	// completion function.
	annotateFlag(cmd, flag, flagAnnotationEnum, values)
}

// Flag annotations fft sets for the TUI's request form. cobra reads its own
// annotations off the same map, so these carry a prefix of their own.
const (
	flagAnnotationRequired = "fft_required"
	flagAnnotationEnum     = "fft_enum"

	// flagAnnotationPairs marks a repeatable name=value flag. A value may hold a
	// comma of its own — --query status=OPEN,CLOSED — so the form must not split
	// one at every comma, as it does a plain list.
	flagAnnotationPairs = "fft_pairs"
)

// annotateFlag sets an annotation on one of cmd's own flags.
func annotateFlag(cmd *cobra.Command, flag, key string, values []string) {
	if err := cmd.Flags().SetAnnotation(flag, key, values); err != nil {
		// As above: only a flag name that does not exist can get here.
		panic(fmt.Sprintf("annotate --%s on %q: %v", flag, cmd.Name(), err))
	}
}

// complete fills in whatever the caller did not supply. It runs before every
// subcommand, so a RunE can assume every field is set.
func (d *Deps) complete(cmd *cobra.Command) error {
	d.fillDefaults(cmd)

	if err := d.openConfig(); err != nil {
		return err
	}

	settings, err := d.bindFlags(cmd)
	if err != nil {
		return err
	}

	if err := d.refuseUIOwnedFlags(cmd); err != nil {
		return err
	}

	d.applyRunFlags(cmd, settings)
	d.AssumeYes = settings.GetBool("yes")
	if d.ui != nil {
		// FFT_YES answers a shell's questions in advance. A TUI run's questions are the
		// UI's to ask, so only a --yes on the run's own command line counts: the one
		// the UI adds after asking in a dialog of its own.
		d.AssumeYes = rootFlagChanged(cmd, "yes") &&
			cmd.Root().PersistentFlags().Lookup("yes").Value.String() == "true"
	}

	d.applyGateFlags(cmd, settings)

	if err := d.buildPrinter(cmd, settings); err != nil {
		return err
	}

	if d.Secrets == nil {
		if d.Secrets, err = d.openSecrets(settings.GetBool("no-keyring")); err != nil {
			return err
		}
		d.noteInheritedFileStore()
	}

	d.flushComponentWarnings(cmd.ErrOrStderr())

	// Sweep any pre-v2 cleartext API key out of the config file and into the
	// secret store now that both are open. Headless runs touch neither file, so
	// there is nothing to migrate there.
	//
	// Nor does a run the UI is streaming. That run holds no lock on the config file,
	// because it may serve until it is stopped (see [cliRunner.execute]) — and this
	// sweep is a read-modify-write, which is exactly the lost update the lock exists
	// to prevent. It is idempotent and keyed off the cleartext key rather than the
	// file's version, so the next ordinary run does it instead.
	if d.Ephemeral == nil && (d.ui == nil || !d.ui.stream) {
		if err := d.migrateAPIKeys(); err != nil {
			return err
		}
	}
	return nil
}

// fillDefaults sets every field complete needs that a caller may have left nil.
func (d *Deps) fillDefaults(cmd *cobra.Command) {
	// Decided first: everything below that reads a variable reads it through here,
	// and a run the UI pointed elsewhere must not see the process's own for even one
	// of them.
	d.lookupEnv = d.env()
	if d.Clock == nil {
		d.Clock = time.Now
	}
	if d.Verify == nil {
		d.Verify = verifyCredentials
	}
	if d.NewTokenSource == nil {
		d.NewTokenSource = newTokenSource
	}
	if d.NewInstaller == nil {
		d.NewInstaller = func(root string) *component.Installer { return component.NewInstaller(root) }
	}
	if d.In == nil {
		d.In = cmd.InOrStdin()
	}
	if d.Prompt == nil {
		// Questions go to stderr: a command that asks something must still be
		// safe to pipe.
		d.Prompt = prompt.New(d.In, cmd.ErrOrStderr())
	}
}

// openConfig opens the config store and, from the environment, the headless
// project.
func (d *Deps) openConfig() error {
	if d.Config == nil {
		path, err := config.DefaultPath()
		if err != nil {
			return config.NewError(err, "Set XDG_CONFIG_HOME to a writable directory.")
		}
		d.Config = config.NewStore(path)
	}

	// Headless mode is decided before anything reads the disk, because the whole
	// point of it is that nothing does.
	if d.Ephemeral == nil {
		headless, err := config.FromEnv(d.lookupEnv)
		if err != nil {
			// A headless set that names an unusable base URL (http to a real
			// tenant, say) is a hard stop, not a quiet fall-back to the config file.
			return config.NewError(err, "Fix "+config.EnvBaseURL+", or unset it to use a configured project.")
		}
		if headless.Found {
			d.Ephemeral = &headless.Project
		}
	}
	return nil
}

// applyRunFlags reads the project and the timeout this run acts with.
func (d *Deps) applyRunFlags(cmd *cobra.Command, settings *viper.Viper) {
	d.Project = settings.GetString("project")
	if d.ui != nil && d.ui.project != "" {
		d.Project = d.ui.project
	}
	if d.ui != nil && d.ui.env != nil {
		// An environment the UI supplied describes exactly one project — the ephemeral
		// one above — and nothing else in this process can be reached from it. Cleared
		// rather than left alone because viper reads FFT_PROJECT from the *process*
		// ([Deps.bindFlags] cannot be given a lookup), and a configured project named
		// there would otherwise beat the tenant the UI pointed this run at.
		d.Project = ""
	}
	d.Timeout = settings.GetDuration("timeout")
	if d.ui != nil && d.ui.timeout != nil && !rootFlagChanged(cmd, "timeout") {
		d.Timeout = *d.ui.timeout
	}
}

// applyGateFlags reads --read-only and --debug.
func (d *Deps) applyGateFlags(cmd *cobra.Command, settings *viper.Viper) {
	// Assigned on every run, absence included: the spec harness reuses one Deps
	// across commands, and a --read-only left over from the previous run would be a
	// gate nobody asked for.
	//
	// Read off the *root's* persistent set, never cmd.Flags(): `fft project add`
	// declares a local --read-only, which cobra lets shadow the global one there,
	// and reading it here would mistake "the project I am configuring is read-only"
	// for "block writes in this session". And read off the flag rather than viper,
	// so that FFT_READ_ONLY cannot be talked down to a default — see [Deps.ReadOnlyEnv].
	d.ReadOnlyFlag = nil
	if rootFlagChanged(cmd, "read-only") {
		d.ReadOnlyFlag = ptr(cmd.Root().PersistentFlags().Lookup("read-only").Value.String() == "true")
	}
	d.ReadOnlyEnv = config.ReadOnlyFromEnv(d.lookupEnv)

	// The trace goes to stderr, never to stdout: `fft facility list -o json --debug
	// | jq` must still be piping JSON and nothing else.
	if d.Debug == nil && settings.GetBool("debug") {
		d.Debug = cmd.ErrOrStderr()
	}
}

// buildPrinter builds the printer for this run's streams and --output.
func (d *Deps) buildPrinter(cmd *cobra.Command, settings *viper.Viper) error {
	formatName := settings.GetString("output")
	if d.ui != nil {
		formatName = string(output.JSON)
	}
	format, err := output.ParseFormat(formatName)
	if err != nil {
		return exitcode.UsageError{Err: err}
	}
	// The printer is rebuilt from the command's streams on every run, so a spec
	// that calls cmd.SetOut captures the output without constructing one.
	out := cmd.OutOrStdout()
	d.Printer = output.New(out, cmd.ErrOrStderr(), format, d.ui == nil && useColor(settings, out))
	return nil
}

// uiOwnedFlags are the global flags a run inside `fft tui` may not give, because
// the session decides them: the project is the one selected in the UI, the output
// is the JSON the UI parses, and the credential store is the one the session
// opened. Refused rather than ignored — a flag that silently does nothing is a
// command line that says one thing and does another.
var uiOwnedFlags = []string{"project", "output", "no-keyring"}

// refuseUIOwnedFlags rejects a run inside the UI that gives one of [uiOwnedFlags].
// It asks the parsed flag set, never the raw arguments: "--project" can just as
// well be the value of the flag before it.
func (d *Deps) refuseUIOwnedFlags(cmd *cobra.Command) error {
	if d.ui == nil {
		return nil
	}
	for _, name := range uiOwnedFlags {
		if rootFlagChanged(cmd, name) {
			return exitcode.UsageError{Err: fmt.Errorf(
				"--%s cannot be given to a command run from fft tui, which decides it for every run", name)}
		}
	}
	return nil
}

// rootFlagChanged reports whether the global flag name was given on this command
// line. It asks the root's persistent set, for the reason complete reads
// --read-only there: a subcommand may declare a local flag of the same name.
func rootFlagChanged(cmd *cobra.Command, name string) bool {
	flag := cmd.Root().PersistentFlags().Lookup(name)
	return flag != nil && flag.Changed
}

// bindFlags builds the flag → env → config → default precedence chain.
//
// Viper does this one job well, and is used for nothing else: it lower-cases
// every key it touches, which would quietly corrupt `activeProject` and
// `baseUrl` if it were let anywhere near the config file itself.
func (d *Deps) bindFlags(cmd *cobra.Command) (*viper.Viper, error) {
	// Cleared on every run, absence included, for the same reason ReadOnlyFlag is:
	// the spec harness reuses one Deps across commands, and a --no-keyring left over
	// from a previous run would go on suppressing the warning that this run's store
	// was chosen by the config file.
	d.noKeyringFromConfig = false
	d.explicitNoKeyring = false

	settings := viper.New()
	settings.SetEnvPrefix("FFT")
	// So that --no-color reads FFT_NO_COLOR rather than FFT_NO-COLOR.
	settings.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
	settings.AutomaticEnv()

	var bindErr error
	cmd.Root().PersistentFlags().VisitAll(func(flag *pflag.Flag) {
		if err := settings.BindPFlag(flag.Name, flag); err != nil && bindErr == nil {
			bindErr = fmt.Errorf("bind --%s: %w", flag.Name, err)
		}
	})
	if bindErr != nil {
		return nil, bindErr
	}

	// The config file supplies the default output format — but only when there is
	// a config file to read at all. A headless run must not touch it.
	if d.Ephemeral == nil {
		projectConfig, err := d.LoadConfig()
		if err != nil {
			return nil, err
		}
		if projectConfig.Settings.Output != "" {
			settings.SetDefault("output", projectConfig.Settings.Output)
		}
		// Only when true, because setting it to false would be writing nothing:
		// viper consults a default before the bound flag's own, which is false
		// already. The guard says that out loud rather than leaving the next reader
		// to work out why the setting is not simply passed straight through.
		if projectConfig.Settings.NoKeyring {
			settings.SetDefault("no-keyring", true)
			// Remembered so that [Deps.complete] can say so. A setting nobody typed on
			// this machine, deciding where credentials are kept, should not be silent.
			d.noKeyringFromConfig = true
		}
	}

	// Viper ranks a changed flag and the environment above a default, so either of
	// them means this run's store was not decided by the config file.
	if flag := cmd.Root().PersistentFlags().Lookup("no-keyring"); flag != nil && flag.Changed {
		d.explicitNoKeyring = true
	}
	// Non-empty, because that is what viper itself requires before an env value
	// beats a default: FFT_NO_KEYRING= would otherwise leave the config's choice
	// standing and silence the warning about it at the same time.
	if value, ok := d.lookupEnv("FFT_NO_KEYRING"); ok && value != "" {
		d.explicitNoKeyring = true
	}

	return settings, nil
}

// openSecrets picks the credential store. In headless mode it is the read-only
// environment: a GitHub Linux runner has no Secret Service, so there the keychain
// is not merely inconvenient, it does not exist.
func (d *Deps) openSecrets(noKeyring bool) (secrets.Store, error) {
	if d.Ephemeral != nil {
		return secrets.NewEnv(d.lookupEnv), nil
	}
	// Through the printer, not the process's stderr: whoever built this run chose
	// where its notices go, and the file store has no way to know. The printer is
	// read when the warning is raised, not now — it does not exist yet. Under
	// `fft tui` that printer draws on the screen, which is why the UI makes the
	// store warn before it starts; see [announceSecretsWarnings].
	return secrets.Open(noKeyring, secrets.WithWarn(func(message string) {
		d.Printer.Notef("%s", message)
	}))
}

// noteInheritedFileStore says, once per run, that credentials are being kept in
// cleartext because of a config setting rather than anything typed here.
//
// It stays quiet when the user said so themselves for this run — a --no-keyring
// or an FFT_NO_KEYRING is an answer, and repeating it back is noise. Which also
// gives anyone who meant it a way to silence this: export FFT_NO_KEYRING=1 on the
// machine where the file store is the deliberate choice.
func (d *Deps) noteInheritedFileStore() {
	if !d.noKeyringFromConfig || d.Secrets.Kind() != "file" {
		return
	}
	// Viper ranks a changed flag and the environment above the config default, so
	// either of them present means this run was not decided by the file.
	if d.explicitNoKeyring {
		return
	}
	// Warnf, not Notef: this is the same class of thing as the loose-permissions
	// warning the file store raises — your credentials are less protected than you
	// would assume — and it has to be noticeable on the machine nobody asked.
	d.Printer.Warnf(
		"credentials are stored in cleartext at %s, because settings.noKeyring is set in the config file.",
		credentialsFilePath())
}

// reopenSecrets swaps the credential store for the 0600 file fallback.
//
// It exists for the one command that can only find out mid-run that there is no
// keychain to write to: [Deps.complete] has to choose a store before cobra has
// matched the arguments, and a keychain does not say it is missing until
// something is actually stored in it.
func (d *Deps) reopenSecrets() error {
	store, err := d.openSecrets(true)
	if err != nil {
		return err
	}
	d.Secrets = store
	return nil
}

// useColor decides whether to colour output. NO_COLOR (the cross-tool
// convention) and a non-terminal destination both disable it: escape codes in a
// pipe are corruption, not decoration.
//
// The question is asked of out — the writer the printer will actually use — and
// not of os.Stdout. They are the same thing in production and different things
// under test, and asking the wrong one is how a spec's golden output acquires
// colour codes on the day someone runs the suite from a terminal.
func useColor(settings *viper.Viper, out io.Writer) bool {
	if settings.GetBool("no-color") {
		return false
	}
	if os.Getenv("NO_COLOR") != "" {
		return false
	}
	return prompt.IsTerminal(out)
}

// usageArgs tags a positional-argument validator's failures as usage errors, so
// that "wrong number of arguments" also exits 2 rather than 1.
func usageArgs(validator cobra.PositionalArgs) cobra.PositionalArgs {
	return func(cmd *cobra.Command, args []string) error {
		if err := validator(cmd, args); err != nil {
			return exitcode.UsageError{Err: err}
		}
		return nil
	}
}
