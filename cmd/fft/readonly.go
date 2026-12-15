package main

import (
	"errors"
	"fmt"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// The read-only gate.
//
// A project can be marked read-only — in the config file, through FFT_READ_ONLY,
// or for one invocation with --read-only — and fft then refuses every request that
// would change the tenant, while every read keeps working. Which is not the same
// as "refuse the POSTs": the API's cursor searches are POSTs, and they are the read
// path behind every list command there is. [api.Operation.Mutates] is what knows
// the difference.
//
// The gate is keyed on annotationOperationID, the annotation every curated and
// every generated command already carries. That is the enforcement: not a
// transport that catches a mutating request on its way out, but an invariant that
// no such request is ever built. The tree-walk spec in readonly_test.go fails the
// build the day a command can reach the tenant without saying which operation it
// is, which is what makes the annotation something the gate may rely on.

// guard refuses a command that would change a read-only project.
//
// A command with no operationId annotation makes no tenant request — `fft version`,
// `fft project use`, `fft api describe` — and is never gated. The one command it
// cannot see this way is `fft api <operationId>`, whose operation is an argument
// rather than an annotation; it gates itself with [Deps.guardOperation].
func (d *Deps) guard(cmd *cobra.Command, args []string) error {
	if name, ok := cmd.Annotations[annotationComponent]; ok {
		if d.ui != nil && !d.ui.stream {
			// A component is another process whose output arrives while it runs, and a
			// run the UI is not streaming hands that output back only once it has ended
			// — which for a server is never. So it is refused unless the UI said it is
			// watching: the emulator pane does, and it is drawn from what the child
			// writes. The child is on pipes either way, never on the UI's terminal.
			//
			// Refused here, inside the run, so that nothing the runner concluded about
			// the command line beforehand can be what lets it through.
			return exitcode.UsageError{Err: fmt.Errorf(
				"%q runs the %s component, whose output fft tui only shows for a run it is watching; run it from a shell",
				cmd.CommandPath(), name)}
		}
		return d.guardComponent(cmd, name, args)
	}

	if ids, ok := cmd.Annotations[annotationOperations]; ok {
		return d.guardOperations(cmd, ids)
	}

	id, ok := cmd.Annotations[annotationOperationID]
	if !ok {
		return nil
	}

	operation, ok := api.LookupOperation(id)
	if !ok {
		// An annotation naming an operation the spec does not have is a build defect,
		// and the tree-walk spec exists to catch it. Until it does, the command must
		// not run: fft cannot say whether it writes, and guessing is the one thing
		// this whole file is here to avoid.
		return fmt.Errorf("%s is annotated with the operation %q, which the API spec does not have", cmd.CommandPath(), id)
	}
	return d.guardOperation(cmd, operation)
}

// guardOperations gates a command that sends several operations: it is refused
// if any one of them would be. An empty or unknown id refuses it outright, for the
// reason [Deps.guard] gives for one.
func (d *Deps) guardOperations(cmd *cobra.Command, ids string) error {
	for id := range strings.SplitSeq(ids, ",") {
		operation, ok := api.LookupOperation(strings.TrimSpace(id))
		if !ok {
			return fmt.Errorf("%s is annotated with the operation %q, which the API spec does not have", cmd.CommandPath(), id)
		}
		if err := d.guardOperation(cmd, operation); err != nil {
			return err
		}
	}
	return nil
}

// guardComponent refuses a component command that would change a read-only project.
//
// A component carries no operationId, because fft builds none of its requests — so
// without this the gate would wave every component through on the strength of a
// missing annotation, and a component's writes would be the one way past a
// guardrail the rest of the CLI cannot get past.
//
// What it gates on is two things, and the second is the interesting one:
//
//   - the manifest's own `mutates` declaration, which is the component telling the
//     truth about itself; and
//   - whether any operation the command *claims* is a mutation according to the
//     spec, which does not depend on the manifest being honest at all.
//
// So a component that claims `updateFacility` while declaring `mutates: false` is
// still gated. That is deliberate: `claims` is how a component supersedes a
// generated command, and an operation fft already knows to be a write does not stop
// being one because somebody else's manifest says otherwise.
//
// It cannot catch a component that writes while claiming nothing and declaring
// nothing. Nothing could, short of not running it — which is why `fft component
// install` says, in those words, that a component runs as you.
//
// args are the component's own arguments, and they carry the one thing the flag set
// does not: whether --read-only was given. A component stub turns flag parsing off so
// its arguments reach it untouched (`fft weather -o wide` must give the component its
// own -o), and the price is that fft's global --read-only, typed before the component
// name, arrives here as a raw argument rather than a parsed flag with its Changed bit
// set. So it is read from args — see [readOnlyRequested].
func (d *Deps) guardComponent(cmd *cobra.Command, name string, args []string) error {
	// Recover the --read-only the flag set never parsed, before any gate below reads
	// d.ReadOnlyFlag. Fail-safe: any --read-only in a mutating component's line counts,
	// because a guardrail a copied-and-pasted command line can slip past is not one,
	// and refusing a write the user typed --read-only over is the safe way to be wrong.
	// Set here rather than in complete because this is where the component's raw args
	// are, and it feeds both the claim path below and the component's own session.
	if d.ReadOnlyFlag == nil && readOnlyRequested(args) {
		d.ReadOnlyFlag = ptr(true)
	}

	if operation, ok := d.mutatingClaim(cmd); ok {
		return d.guardOperation(cmd, operation)
	}
	if cmd.Annotations[annotationComponentMutates] != "true" {
		return nil
	}

	project, err := d.ActiveProject()
	if err != nil {
		return err
	}

	source, blocked := d.readOnlySource(project)
	if !blocked {
		return nil
	}
	return &componentReadOnlyError{component: name, command: cmd.CommandPath(), project: project.Name, source: source}
}

// readOnlyRequested reports whether --read-only appears among a component's arguments,
// set to anything but a denial. It is the DisableFlagParsing counterpart of the flag's
// Changed bit: the same tighten-only spirit as [config.ReadOnlyFromEnv], applied to a
// flag that arrived as a bare string.
func readOnlyRequested(args []string) bool {
	for _, arg := range args {
		name, value, hasValue := strings.Cut(arg, "=")
		if name != "--read-only" {
			continue
		}
		// `--read-only` alone is on; `--read-only=false` and friends are off, so a user
		// can still spell the negative even here.
		if !hasValue || !config.ReadOnlyDenied(value) {
			return true
		}
	}
	return false
}

// mutatingClaim finds an operation the command claims that the spec says is a
// write.
func (d *Deps) mutatingClaim(cmd *cobra.Command) (api.Operation, bool) {
	for _, id := range componentClaims(cmd) {
		operation, ok := api.LookupOperation(id)
		if ok && operation.Mutates() {
			return operation, true
		}
	}
	return api.Operation{}, false
}

// componentReadOnlyError is a component command refused before it was spawned.
//
// Its own type rather than a [readOnlyError] with an invented operation, because
// what it can honestly say is different: fft did not refuse a request, it refused to
// *start* something that says it makes them. Naming an endpoint here would be fft
// making one up.
type componentReadOnlyError struct {
	component string
	command   string
	project   string
	source    readOnlySource
}

func (e *componentReadOnlyError) Error() string {
	return fmt.Sprintf("project %q is read-only: %s comes from the %s component, which declares that it changes data, and it was not started",
		e.project, e.command, e.component)
}

func (e *componentReadOnlyError) ExitCode() int { return exitcode.ReadOnly }

func (e *componentReadOnlyError) Hint() string { return readOnlyHint(e.source, e.project) }

// guardOperation refuses operation when the project, the environment or the session is
// read-only.
//
// The order of the checks is the contract, and every step of it is load-bearing.
func (d *Deps) guardOperation(cmd *cobra.Command, operation api.Operation) error {
	// A read is never gated — and it is answered first so that resolving the project
	// stays the business of the command that needs one. Otherwise `fft facility list`
	// with no active project would fail *here*, and this gate would become the thing
	// that decides what "no active project" means.
	if !operation.Mutates() {
		return nil
	}

	// --example prints a sample request body from the spec. It needs no project, no
	// credential and no network — and it is read inside RunE, which this gate runs
	// before. Without this line, `fft api addPickJob --example` on a read-only
	// project would exit 10: a refusal to print an example. (--help needs no such
	// exemption: cobra answers it before PersistentPreRunE runs at all.)
	if exampleWanted(cmd) {
		return nil
	}

	// The project comes before the tighten-only check below, because whether
	// --read-only=false is *loosening* anything is a question only the project can
	// answer. So a command with no project at all fails with the usual config error
	// (exit 3) rather than being told about a flag — which is the right order: the
	// missing project is the thing wrong with that command line.
	project, err := d.ActiveProject()
	if err != nil {
		// The same config error the command itself would have raised a moment later.
		return err
	}

	source, blocked := d.readOnlySource(project)

	// Tighten-only. --read-only=false is not a request fft grants: a guardrail that a
	// flag can switch off is a guardrail that a copied-and-pasted command line
	// switches off. It is refused as a usage error rather than ignored, because
	// silently disregarding a flag the user typed is its own kind of lie.
	if d.ReadOnlyFlag != nil && !*d.ReadOnlyFlag {
		switch source {
		case sourceProject:
			return exitcode.UsageError{Err: fmt.Errorf(
				"--read-only=false cannot loosen project %q, which is configured read-only", project.Name)}
		case sourceEnv:
			return exitcode.UsageError{Err: fmt.Errorf(
				"--read-only=false cannot loosen %s, which is set", config.EnvReadOnly)}
		case sourceSession:
			return exitcode.UsageError{Err: errors.New(
				"--read-only=false cannot loosen this fft tui session, which was started with --read-only")}
		}
	}

	if !blocked {
		return nil
	}
	return &readOnlyError{op: operation, project: project.Name, source: source}
}

// readOnlySource is where the refusal came from, and there may be more than one.
// It decides the hint, so it has to name the source whose remedy is the one the
// user can actually carry out.
//
// A configured project is reported first: it is the durable setting, and the one
// whose remedy is a decision rather than a keystroke. But an *ephemeral* project is
// only ever read-only because FFT_READ_ONLY made it so — it has no config entry, so
// telling its user to run `fft project read-only env --off` would send them looking
// for a project that exists nowhere.
func (d *Deps) readOnlySource(project config.Project) (readOnlySource, bool) {
	switch {
	case project.ReadOnly && !project.Ephemeral:
		return sourceProject, true
	case project.ReadOnly, d.ReadOnlyEnv:
		// An ephemeral project is read-only only because the environment said so.
		return sourceEnv, true
	case d.ui != nil && d.ui.readOnly:
		// Ahead of the run's own flag: its remedy is the one that works, since a
		// run inside the session cannot drop a --read-only it never typed.
		return sourceSession, true
	case d.ReadOnlyFlag != nil && *d.ReadOnlyFlag:
		return sourceFlag, true
	default:
		return 0, false
	}
}

// exampleWanted reports whether the user asked for --example.
//
// Asked *for* it: --example=false is a flag given and a request not made, so the
// value is read rather than merely its Changed bit.
func exampleWanted(cmd *cobra.Command) bool {
	flag := cmd.Flags().Lookup("example")
	return flag != nil && flag.Value.String() == "true"
}

// readOnlySource is what made the project read-only, which is what decides the hint.
type readOnlySource int

const (
	sourceProject readOnlySource = iota + 1
	sourceEnv
	sourceFlag
	// sourceSession is `fft tui --read-only`, which covers every run in the UI.
	sourceSession
)

// readOnlyError is a write refused before it was sent.
//
// Its own exit code (10) rather than a Forbidden (5), because they are different
// facts about the world with different fixes: a 403 means the tenant refused the
// request, and this means fft never made it. Nothing left the machine, no token was
// minted, and trying again with better credentials will not help.
type readOnlyError struct {
	op      api.Operation
	project string
	source  readOnlySource
}

func (e *readOnlyError) Error() string {
	return fmt.Sprintf("project %q is read-only: %s (%s %s) would change data, and nothing was sent",
		e.project, e.op.ID, e.op.Method, e.op.Path)
}

func (e *readOnlyError) ExitCode() int { return exitcode.ReadOnly }

func (e *readOnlyError) Hint() string { return readOnlyHint(e.source, e.project) }

// readOnlyHint is the remedy for a refusal, which depends on what made the project
// read-only rather than on what was refused.
func readOnlyHint(source readOnlySource, project string) string {
	switch source {
	case sourceEnv:
		return fmt.Sprintf("Unset %s to allow writes.", config.EnvReadOnly)
	case sourceFlag:
		return "Drop --read-only to allow writes."
	case sourceSession:
		return "Restart fft tui without --read-only to allow writes."
	default:
		return fmt.Sprintf("Run 'fft project read-only %s --off' to allow writes.", project)
	}
}
