package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/buildinfo"
	"github.com/Joessst-Dev/fft-cli/internal/component"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// annotationComponent marks a command that dispatches to a component, and names it.
//
// The read-only gate reads it: a component command carries no operationId — its
// requests are the component's, not fft's — so [Deps.guard] would wave it through
// on the strength of a missing annotation. This is what gives the gate something to
// look at. See [Deps.guardComponent].
const annotationComponent = "component"

// annotationComponentMutates records the manifest's own claim about whether the
// command changes the tenant. It is a string because cobra annotations are, and it
// is separate from the operationId annotation because the two answer to different
// authorities: one is the spec, the other is a manifest fft is choosing to believe.
const annotationComponentMutates = "componentMutates"

// annotationClaims lists the operationIds a component command supersedes, comma
// separated.
//
// It is a second annotation rather than a reuse of annotationOperationID because
// the two mean different things to two different readers. [claimedOperations] reads
// both, which is what suppresses the generated twins. [Deps.guard] reads only the
// first, because an operationId annotation is a promise that *fft* builds that
// request — and for a component, fft builds nothing.
const annotationClaims = "componentClaims"

// openComponents resolves the component registry.
//
// Every failure here is swallowed into an empty registry, and it has to be: this
// runs while the command tree is being built, before flags are parsed, before the
// printer exists and before there is any stream to report an error on. A machine
// whose home directory cannot be resolved gets an fft with no components rather than
// an fft that will not start.
func (d *Deps) openComponents() {
	if d.Components != nil {
		return
	}

	root, err := component.Root(d.env())
	if err != nil || !root.Enabled {
		d.Components = component.Open("")
		return
	}
	d.Components = component.Open(root.Path)
}

// flushComponentWarnings reports whatever registering the components had to say,
// once, on stderr.
//
// Warnings and not errors: fft still works, one command of one component is missing
// from the tree, and only the user can decide what to do about that.
//
// It is called from two places, and needs to be. [Deps.complete] covers every
// command that runs — but cobra answers --help *before* PersistentPreRunE, and
// `fft --help` is precisely where someone notices that a command they installed is
// not there. Emptying the slice is what keeps the two from both printing it.
func (d *Deps) flushComponentWarnings(out io.Writer) {
	for _, warning := range d.componentWarnings {
		fmt.Fprintf(out, "Warning: %s\n", warning)
	}
	d.componentWarnings = nil
}

// addComponentCommands registers a command for everything the installed components
// declare.
//
// It runs after the curated commands and before the generated ones, which is what
// makes a component's `claims` work: [claimedOperations] walks the tree for
// operationId annotations, so an operation a component claims is already spoken for
// by the time [addGeneratedCommands] looks. A component is therefore a Tier-1
// command written by somebody else, with exactly the shadowing a curated one has.
//
// A component may not take a name a built-in command already has. Ordering alone
// would let it — cobra would keep both and resolve to one of them — and a component
// that could shadow `fft facility` is a component that can silently change what a
// script does. The built-in wins, and the collision is reported on stderr rather
// than swallowed, because a component whose command never appears is otherwise a
// mystery.
func addComponentCommands(deps *Deps, root *cobra.Command) {
	if deps.Components == nil {
		return
	}

	// The names a component may not take. Three sources, because none of them are in
	// the tree yet at this point: the curated commands already added (found by
	// root.Find); the resource-group names the generated step is about to create
	// (without which a component named `picking` would be adopted as that group's
	// parent); and cobra's own `help` and `completion`, which it registers lazily on
	// first Execute — so root.Find cannot see them now, and a component named `help`
	// would shadow the one command every CLI must have.
	//
	// The output formats are reserved as well. They are what follows -o, so they are
	// what a command line with a dangling value-taking flag — `fft --project -o json`
	// — resolves to as a command, and that mistake must end in an error, not in
	// somebody's component being started.
	reserved := generatedGroupNames()
	reserved["help"] = true
	reserved["completion"] = true
	for _, format := range output.Formats() {
		reserved[format] = true
	}

	for _, installed := range deps.Components.All() {
		if installed.Kind != component.KindCommand {
			continue
		}
		addInstalledCommands(deps, root, installed, reserved)
	}
}

// addInstalledCommands adds a stub for each command the installed component
// declares whose name is free.
func addInstalledCommands(deps *Deps, root *cobra.Command, installed component.Component, reserved map[string]bool) {
	for _, spec := range installed.Commands {
		existing, _, findErr := root.Find([]string{spec.Name})
		taken := (findErr == nil && existing != nil && existing != root) || reserved[spec.Name]
		if taken {
			// Kept rather than printed: this runs while the tree is being built, before
			// the flags are parsed and before there is a printer to write it with.
			// [Deps.complete] flushes it once there is. A collision that was silently
			// dropped would leave the user with an installed component whose command
			// simply never appears, and nothing anywhere saying why.
			deps.componentWarnings = append(deps.componentWarnings, fmt.Sprintf(
				"the %s component declares a command called %q, which fft already has; ignoring it",
				installed.Name, spec.Name))
			continue
		}
		root.AddCommand(newComponentStub(deps, installed, spec))
	}
}

// generatedGroupNames is the set of resource-group names addGeneratedCommands will
// create — one per distinct tag across the spec. A component command may not take one
// of these, because the generated step reuses an existing same-named child as its
// group parent and would otherwise adopt a component stub.
//
// Every operation's group is reserved, claimed or not: a claim suppresses a single
// generated command, not the group, and over-reserving a name that a fully-claimed
// tag would not have created only forbids a component one more name — which fails
// safe, the way reservedFlags does.
func generatedGroupNames() map[string]bool {
	names := make(map[string]bool)
	for _, operation := range api.Operations() {
		names[groupFor(operation)] = true
	}
	return names
}

// newComponentStub is the cobra command that stands in for a component's.
//
// Flag parsing is off, so everything after the command name reaches the component
// untouched: a component owns its own flag syntax completely, and fft never has to
// be taught it. The cost is that --help goes to the component too — which is right
// when it is installed, since it knows its own flags, and handled below when it is
// not.
func newComponentStub(deps *Deps, installed component.Component, spec component.Command) *cobra.Command {
	cmd := &cobra.Command{
		Use:                strings.TrimSpace(spec.Name + " [flags] [args]"),
		Short:              spec.Short,
		Long:               componentStubLong(installed, spec),
		GroupID:            groupComponent,
		DisableFlagParsing: true,

		Annotations: map[string]string{
			annotationComponent:        installed.Name,
			annotationComponentMutates: strconv.FormatBool(spec.Mutates),
			annotationClaims:           strings.Join(spec.Claims, ","),
		},

		RunE: func(cmd *cobra.Command, args []string) error {
			return runComponent(deps, cmd, installed, spec, args)
		},
	}

	// Cobra's own completion of a component's flags is not something fft can offer:
	// it does not know them, and guessing would complete flags that do not exist.
	cmd.ValidArgsFunction = func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return nil, cobra.ShellCompDirectiveDefault
	}
	return cmd
}

// componentStubLong is the help a stub shows: the component's own description, plus
// the two facts fft knows and the component does not say — who wrote it, and what
// fft will hand it.
func componentStubLong(installed component.Component, spec component.Command) string {
	var builder strings.Builder

	if spec.Long != "" {
		builder.WriteString(strings.TrimSpace(spec.Long))
	} else {
		builder.WriteString(spec.Short)
	}
	builder.WriteString("\n\n")

	origin := fmt.Sprintf("Provided by the %s component", installed.Name)
	if installed.Source != "" {
		origin += " (" + installed.Source + ")"
	}
	builder.WriteString(origin + ", which runs as you.\n")
	builder.WriteString("fft gives it " + grantOf(spec) + ".\n")

	if !installed.Installed {
		builder.WriteString("\nIt is not installed. Run 'fft component install " + installed.Name + "'.\n")
	}
	return builder.String()
}

// runComponent dispatches to the component's executable.
func runComponent(deps *Deps, cmd *cobra.Command, installed component.Component, spec component.Command, args []string) error {
	if !installed.Installed {
		// --help on a component that is not installed is a question fft can answer
		// itself, and a better answer than the error: it says what the thing is, and
		// then how to get it.
		if slices.ContainsFunc(args, isHelpFlag) {
			return cmd.Help()
		}
		return &component.NotInstalledError{Name: installed.Name, Command: cmd.CommandPath()}
	}

	// The command's own context, not deps.Context — a component must not inherit
	// --timeout. That flag bounds a single API call, and a component is not one: the
	// emulator runs until Ctrl-C, and a 30-second default deadline would kill it
	// mid-serve. The context still carries the signal cancellation the root installs,
	// so Ctrl-C drains the child cleanly; how long the child runs is the child's own
	// affair, and any deadline it wants is a flag it parses itself.
	ctx := cmd.Context()
	if ctx == nil {
		ctx = context.Background()
	}

	env, err := deps.componentEnv(ctx, installed, spec)
	if err != nil {
		return err
	}

	return component.Run(ctx, installed, args, env, component.Streams{
		In:  cmd.InOrStdin(),
		Out: cmd.OutOrStdout(),
		Err: cmd.ErrOrStderr(),
	})
}

func isHelpFlag(arg string) bool { return arg == "-h" || arg == "--help" }

// componentEnv builds the environment a component runs with, resolving the tenant
// session only when the manifest asks for one.
//
// The order matters: a component declaring [component.SessionNone] must not cause a
// keychain to be opened or a token to be minted. The emulator is the case that
// proves it — it serves a fake tenant, and running it should not make fft sign in to
// a real one.
func (d *Deps) componentEnv(ctx context.Context, installed component.Component, spec component.Command) ([]string, error) {
	opts := component.EnvOptions{
		Root:    d.Components.Root(),
		Version: buildinfo.Version,
		NoColor: !d.Printer.Style().Enabled(),
		Timeout: d.Timeout,
	}
	if format := d.Printer.Format(); format != output.Table {
		opts.Output = string(format)
	}

	if spec.Session != component.SessionNone {
		session, err := d.componentSession(ctx)
		if err != nil {
			return nil, err
		}
		opts.Session = session
	}

	return component.Environ(d.componentBaseEnv(), installed, spec, opts)
}

// componentBaseEnv is the environment a component's own child process inherits,
// before [component.Environ] applies the manifest's declared FFT_ forwarding.
//
// A run pointed at another tenant by the UI ([uiRun.env]) must give the component
// the same masked view [maskedEnv] gives everything else in that run — otherwise a
// component declaring a forwardable FFT_ variable (the emulator's own
// FFT_BASE_URL, say) reads the shell's real one straight out of os.Environ,
// bypassing the masking entirely. The process's own environment is the right base
// for every other run, which is what os.Environ alone already was.
//
// The filtering asks [Deps.env] rather than reproducing what it decides, so the
// rule lives in one place: an entry survives only if the run's own lookup still
// reports it, whatever case the environment spells it in.
func (d *Deps) componentBaseEnv() []string {
	if d.ui == nil || d.ui.env == nil {
		return os.Environ()
	}

	environ := os.Environ()
	lookup := d.env()
	base := make([]string, 0, len(environ)+len(d.ui.env))
	for _, entry := range environ {
		name, _, _ := strings.Cut(entry, "=")
		if value, ok := lookup(name); ok {
			base = append(base, name+"="+value)
		}
	}
	// Last, and unconditionally: the supplied variables describe the tenant this run
	// was pointed at, and need not be in the process's own environment at all.
	for _, envVar := range d.ui.env {
		base = append(base, envVar.Name+"="+envVar.Value)
	}
	return base
}

// componentSession resolves the tenant session a component is to be given: the
// active project, and a freshly minted id token for it.
//
// The token comes from fft's own token source, which is what keeps the keychain
// something only fft opens. A component receives a credential that expires; it never
// receives the one that mints more.
func (d *Deps) componentSession(ctx context.Context) (*component.SessionInfo, error) {
	session, err := d.tokenSource()
	if err != nil {
		return nil, err
	}
	project := session.project

	token, err := session.source.Token(ctx)
	if err != nil {
		return nil, err
	}

	return &component.SessionInfo{
		BaseURL:     project.BaseURL,
		Email:       project.Email,
		Token:       token,
		Tenant:      project.Tenant,
		ProjectID:   project.ProjectID,
		Environment: project.Environment,
		ReadOnly:    project.ReadOnly || d.ReadOnlyEnv || (d.ReadOnlyFlag != nil && *d.ReadOnlyFlag),
	}, nil
}
