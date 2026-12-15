package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
)

// commandsWithoutOperation are the commands that carry no operationId annotation,
// each with the reason they need none. Every one of them either makes no request at
// all, or makes one that is not to the tenant.
//
// This map is the other half of the read-only gate. The gate is keyed on the
// annotation, so a command that could reach the tenant without one would not be
// gated — it would write to a read-only project and no one would find out. The spec
// below therefore refuses to let such a command exist: a new command that can
// address an operation is either annotated, or it is named here with a reason
// somebody had to write down.
//
// That is the enforcement. There is no transport backstop catching mutating
// requests on their way out, because an invariant that says no such request can be
// *built* is worth more than a net under one that can.
var commandsWithoutOperation = map[string]string{
	"fft version": "prints the build info; no network",

	// Analyses a snapshot on disk. The crawl that wrote it is the command that
	// reached the tenant, and it is gated on every operation it sent.
	"fft network check":           "analyses a local snapshot file; no network",
	"fft network infer":           "writes a config file from a local snapshot; no network",
	"fft network reach":           "explains connections from a local snapshot; no network",
	"fft network coverage":        "measures reach in a local snapshot; no network",
	"fft network diff":            "compares two local snapshot files; no network",
	"fft network report":          "draws a local snapshot into a local HTML file; no network",
	"fft network config schema":   "prints the config file's JSON Schema; no network",
	"fft network config validate": "checks a local config file against a local snapshot; no network",
	"fft network config show":     "prints a local config file, merged with its base; no network",
	"fft network status":          "reports which local network files exist; no network",

	// The one command that reaches the tenant and cannot be annotated: its operation
	// is an argument, not a compile-time fact. It calls guardOperation itself, and the
	// specs below pin that it does — for a write, for a read, and for the read-alike
	// that writes.
	"fft api": "resolves its operation from args, so it gates itself in RunE",

	// The config file and the keychain are not the tenant. Blocking these on a
	// read-only project would make it unconfigurable — and `project read-only --off`,
	// the way out, would be the first thing to go.
	"fft project add":       "writes the config file and the keychain; its only request is a Firebase sign-in",
	"fft project list":      "reads the config file",
	"fft project use":       "writes the config file",
	"fft project remove":    "writes the config file and the keychain",
	"fft project current":   "reads the config file",
	"fft project read-only": "writes the config file",

	"fft auth token":   "mints a token at Google, never at the tenant",
	"fft auth refresh": "mints a token at Google, never at the tenant",
	// The one auth command that makes no request at all: the TUI asks it for the
	// token's state on every project switch, which must not cost a sign-in.
	"fft auth status": "reads the credential store; no network",

	"fft api list":     "reads the embedded spec table; no network",
	"fft api describe": "reads the embedded spec table; no network",

	// The skill is documentation compiled into the binary. `install` copies it onto
	// this machine and `show` prints it: neither reaches the tenant, and neither needs
	// a project — which is what lets `fft skill install` be the first thing a user
	// runs, before `fft project add`.
	"fft skill install": "copies the embedded skill onto the local disk; no network",
	"fft skill show":    "prints the embedded skill; no network",
	"fft skill status":  "reads the installed skill's frontmatter; no network",

	// A template is a file on this machine, not an entity in the tenant. None of
	// these builds a request — which is also why `save` is allowed on a read-only
	// project: the local disk is not the tenant, exactly as it is not for
	// `fft project add`. What `render` prints is gated where it is sent, by the
	// command that receives it.
	"fft template list":   "reads the local template directory; no network",
	"fft template show":   "reads one local template file; no network",
	"fft template render": "renders a saved body to stdout; makes no request",
	"fft template save":   "writes a local template file; no network",
	"fft template remove": "deletes a local template file; no network",

	"fft update check": "asks GitHub for the latest release",

	// The request history is a file on this machine that fft writes after a request,
	// not a request of its own.
	"fft history list":  "reads the local request history; no network",
	"fft history top":   "reads the local request history; no network",
	"fft history clear": "deletes the local request history; no network",

	// The UI sends nothing itself. Every request it makes is an fft command line run
	// through the tree, so each is gated by the annotation of the command it names.
	"fft tui": "runs other fft commands, each of which passes the read-only gate on its own",

	// Renders the command tree to Markdown for the docs site. Builds a tree and
	// prints it — no project, no network, nothing that reaches the tenant.
	"fft gen-docs": "writes the CLI reference to local disk; no network",

	// Components are installed alongside fft, not inside the tenant. `install` and
	// `upgrade` reach GitHub for a release; the rest read and write the component
	// directory. None of them can address an operation.
	//
	// Note what is *not* excused here: the commands a component adds. Those carry the
	// component annotation instead, and are gated by [Deps.guardComponent] — see the
	// class exemption in the walk below.
	"fft component list":    "reads the component directory; no network",
	"fft component info":    "reads one component's manifest; no network",
	"fft component init":    "stamps a component skeleton onto local disk; no network",
	"fft component install": "downloads a release from GitHub; makes no request to any tenant",
	"fft component upgrade": "downloads a release from GitHub; makes no request to any tenant",
	"fft component remove":  "deletes a component directory; no network",
}

// addressableCommands are the commands that can name an operation to send: every
// runnable leaf, plus every runnable parent that accepts an argument.
//
// That second clause is not a technicality. `fft api <operationId>` is a parent —
// it has `list` and `describe` under it — and it is also the single most dangerous
// command in the tree, because the operation it sends is an *argument*. A walk that
// collected only childless commands would skip it, and the invariant below would be
// asserting nothing about exactly the command that most needs it.
//
// A group like `fft facility` is runnable too, in that cobra will print its help,
// but it takes no arguments and so can address nothing. That is what tells the two
// apart here — structurally, rather than by a list someone has to remember to update.
func addressableCommands(root *cobra.Command) []*cobra.Command {
	var out []*cobra.Command

	var walk func(cmd *cobra.Command)
	walk = func(cmd *cobra.Command) {
		if cmd.Runnable() && (len(cmd.Commands()) == 0 || acceptsArgs(cmd)) {
			out = append(out, cmd)
		}
		for _, sub := range cmd.Commands() {
			walk(sub)
		}
	}
	walk(root)

	return out
}

// acceptsArgs reports whether the command would accept a positional argument, by
// offering it one. A command group rejects it (cobra.NoArgs); `fft api` takes it.
func acceptsArgs(cmd *cobra.Command) bool {
	if cmd.Args == nil {
		return true
	}
	return cmd.Args(cmd, []string{"probe"}) == nil
}

var _ = Describe("the read-only gate's coverage of the command tree", func() {
	var root *cobra.Command

	BeforeEach(func() {
		root = newRootCmd(&Deps{})
	})

	It("annotates every command that can address an operation, unless it is excused", func() {
		// when / then
		for _, cmd := range addressableCommands(root) {
			path := cmd.CommandPath()
			if _, excused := commandsWithoutOperation[path]; excused {
				continue
			}

			// A component's command is excused as a class, not by name: fft cannot know
			// what the community will install, so an allow-list of paths could never be
			// complete. What replaces it is that the annotation it *does* carry is gated
			// too — [Deps.guardComponent] refuses a component that declares it writes, and
			// one that claims a mutating operation whatever it declares. The specs for
			// that are in component_test.go, and they are the other half of this one.
			if _, dispatches := cmd.Annotations[annotationComponent]; dispatches {
				Expect(cmd.Annotations).To(HaveKey(annotationComponentMutates),
					"%s dispatches to a component but does not record whether it mutates, "+
						"so the read-only gate has nothing to read", path)
				continue
			}

			// A command that sends several operations names them all instead; the
			// spec below holds each to the spec.
			if _, several := cmd.Annotations[annotationOperations]; several {
				continue
			}

			Expect(cmd.Annotations).To(HaveKey(annotationOperationID),
				"%s has no operationId annotation, so the read-only gate cannot tell whether it writes. "+
					"Annotate it, or — if it makes no request to the tenant — add it to commandsWithoutOperation "+
					"with the reason", path)
		}
	})

	// Both directions. Without this, an excuse outlives the command it excused, and
	// the next command to take that name inherits a hole in the gate.
	It("excuses no command that the tree does not have", func() {
		// when
		paths := make(map[string]bool)
		for _, cmd := range addressableCommands(root) {
			paths[cmd.CommandPath()] = true
		}

		// then
		for path := range commandsWithoutOperation {
			Expect(paths).To(HaveKey(path),
				"commandsWithoutOperation excuses %q, which is not a command any more", path)
		}
	})

	It("annotates every command with an operation the spec actually has", func() {
		// when / then
		for _, cmd := range addressableCommands(root) {
			ids := cmd.Annotations[annotationOperations]
			if id, ok := cmd.Annotations[annotationOperationID]; ok {
				ids = id
			}
			if ids == "" {
				continue
			}

			for id := range strings.SplitSeq(ids, ",") {
				_, found := api.LookupOperation(id)
				Expect(found).To(BeTrue(), "%s is annotated with %q, which the API spec does not have", cmd.CommandPath(), id)
			}
		}
	})

	It("never gives a command both annotations, which would leave one of them unread", func() {
		// when / then
		for _, cmd := range addressableCommands(root) {
			_, one := cmd.Annotations[annotationOperationID]
			_, several := cmd.Annotations[annotationOperations]
			Expect(one && several).To(BeFalse(), cmd.CommandPath())
		}
	})
})

// readOnlyProject configures a project in the config file — the path a human uses,
// as opposed to the FFT_* one CI uses — pointing at a fake tenant, and returns the
// tenant so a spec can prove what did and did not reach it.
func (c *cli) readOnlyProject(readOnly bool) *tenant {
	recorder := &tenant{}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		Expect(err).NotTo(HaveOccurred())

		recorder.record(call{Method: r.Method, Path: r.URL.Path, Body: body})

		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"facilities":[],"total":0}`))
	}))
	DeferCleanup(server.Close)

	fftConfig := config.New()
	fftConfig.ActiveProject = "prod"
	fftConfig.Upsert(config.Project{
		Name:           "prod",
		BaseURL:        server.URL,
		FirebaseAPIKey: "AIzaSyExample",
		Email:          "bot@ocff-acme-prod.com",
		ReadOnly:       readOnly,
	})
	Expect(c.deps.Config.Save(fftConfig)).To(Succeed())

	return recorder
}

var _ = Describe("a read-only project", func() {
	var harness *cli
	var recorder *tenant

	BeforeEach(func() {
		harness = newCLI()
		recorder = harness.readOnlyProject(true)
	})

	// The point of the whole feature: the write is refused, and — the part that
	// matters more than the exit code — nothing was sent.
	DescribeTable("refuses a command that would change the tenant",
		func(args ...string) {
			// when
			code := harness.run(args...)

			// then
			Expect(code).To(Equal(exitcode.ReadOnly))
			Expect(recorder.calls).To(BeEmpty(), "a read-only project sent a request")
			Expect(harness.errOut()).To(ContainSubstring(`project "prod" is read-only`))
		},
		Entry("delete", "facility", "delete", "f1", "--yes"),
		Entry("patch", "facility", "patch", "f1", "--name", "x"),
		Entry("a generated command", "picking", "add-pick-job", "--data", "{}"),
		Entry("fft api", "api", "addPickJob", "--data", "{}"),

		// The trap. It sits in the /promises family with the pure calculators, and it
		// reserves stock and creates a PROMISED order. A rule that classified POSTs by
		// their path or their family would have let this through.
		Entry("a POST that reads like a calculator", "api", "postDeliveryPromise", "--data", "{}"),
	)

	// The other half of the point, and the harder half: the API does its searches
	// over POST, so "block the writes" cannot mean "block the POSTs".
	// The gate runs before the body is read, so a create whose body is on stdin is
	// refused rather than left blocking on a pipe it was never going to send.
	It("refuses a create without reading the body it was given", func() {
		// given
		harness.stdin.WriteString(`{"name":"x"}`)

		// when
		exit := harness.run("facility", "create", "--file", "-")

		// then
		Expect(exit).To(Equal(exitcode.ReadOnly))
		Expect(recorder.calls).To(BeEmpty())
		Expect(harness.stdin.Len()).NotTo(BeZero(), "the refused create consumed stdin anyway")
	})

	It("still runs a search, which is a POST", func() {
		// when
		code := harness.run("facility", "list")

		// then
		Expect(code).To(Equal(exitcode.OK))
		Expect(recorder.only().Method).To(Equal(http.MethodPost))
		Expect(recorder.only().Path).To(Equal("/api/facilities/search"))
	})

	It("still runs a read through fft api", func() {
		// when
		exit := harness.run("api", "searchPickJob", "--data", "{}")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(recorder.calls).To(HaveLen(1))
	})

	It("still prints a sample body for a write it would refuse to send", func() {
		// when
		exit := harness.run("api", "addPickJob", "--example")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).NotTo(BeEmpty())
		Expect(recorder.calls).To(BeEmpty())
	})

	It("still prints the help for a write it would refuse to send", func() {
		// when
		exit := harness.run("facility", "delete", "--help")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(recorder.calls).To(BeEmpty())
	})

	It("names the way out", func() {
		// when
		harness.run("facility", "delete", "f1", "--yes")

		// then
		Expect(harness.errOut()).To(ContainSubstring("fft project read-only prod --off"))
	})

	// A refused write must cost nothing: no sign-in, no keychain, no token. The
	// gate runs before any of that, and this is what proves it.
	It("mints no token", func() {
		// given
		minted := false
		harness.deps.NewTokenSource = func(config.Project, secrets.Store, func() time.Time, io.Writer) (auth.TokenSource, error) {
			minted = true
			return auth.StaticTokenSource(testIDToken), nil
		}

		// when
		exit := harness.run("facility", "delete", "f1", "--yes")

		// then
		Expect(exit).To(Equal(exitcode.ReadOnly))
		Expect(minted).To(BeFalse(), "a refused write signed in anyway")
	})

	// A command line that contradicts itself is not a request to write. Reporting it
	// as a read-only refusal would send whoever read that exit code — a human, or an
	// agent whose skill says exit 10 means "ask the user" — off to argue about a
	// permission they do not need, over a command that could never have been sent.
	It("calls a self-contradictory command line a usage error, not a refused write", func() {
		// when
		code := harness.run("api", "addPickJob", "--file", "job.json", "--data", "{}")

		// then
		Expect(code).To(Equal(exitcode.Usage))
		Expect(recorder.calls).To(BeEmpty())
	})

	When("--read-only=false tries to loosen it", func() {
		It("refuses, rather than quietly honouring the flag", func() {
			// when
			code := harness.run("facility", "delete", "f1", "--yes", "--read-only=false")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(recorder.calls).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("cannot loosen"))
		})
	})
})

var _ = Describe("a writable project", func() {
	var harness *cli
	var recorder *tenant

	BeforeEach(func() {
		harness = newCLI()
		recorder = harness.readOnlyProject(false)
	})

	It("deletes, as it always did", func() {
		// when
		exit := harness.run("facility", "delete", "f1", "--yes")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(recorder.only().Method).To(Equal(http.MethodDelete))
	})

	When("--read-only is given for one invocation", func() {
		It("refuses the write", func() {
			// when
			code := harness.run("facility", "delete", "f1", "--yes", "--read-only")

			// then
			Expect(code).To(Equal(exitcode.ReadOnly))
			Expect(recorder.calls).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("Drop --read-only"))
		})

		It("persists nothing: the project is writable again on the next run", func() {
			// given
			Expect(harness.run("facility", "delete", "f1", "--yes", "--read-only")).To(Equal(exitcode.ReadOnly))

			// when
			exit := harness.run("facility", "delete", "f1", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})
	})

	// --read-only=false is only ever refused when it would loosen something. On a
	// project that was writable anyway it asks for nothing it does not already have.
	It("accepts --read-only=false as the no-op it is", func() {
		// when
		exit := harness.run("facility", "delete", "f1", "--yes", "--read-only=false")

		// then
		Expect(exit).To(Equal(exitcode.OK))
	})
})

var _ = Describe("FFT_READ_ONLY", func() {
	var harness *cli
	var recorder *tenant

	BeforeEach(func() {
		harness = newCLI()
		recorder = harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"facilities":[],"total":0}`))
		})
		harness.setenv(config.EnvReadOnly, "1")
	})

	It("refuses a write in the headless project", func() {
		// when
		code := harness.run("picking", "add-pick-job", "--data", "{}")

		// then
		Expect(code).To(Equal(exitcode.ReadOnly))
		Expect(recorder.calls).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("Unset FFT_READ_ONLY"))
	})

	It("still searches", func() {
		// when
		exit := harness.run("facility", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(recorder.only().Method).To(Equal(http.MethodPost))
	})

	It("cannot be loosened by --read-only=false", func() {
		// when
		code := harness.run("picking", "add-pick-job", "--data", "{}", "--read-only=false")

		// then
		Expect(code).To(Equal(exitcode.Usage))
		Expect(recorder.calls).To(BeEmpty())
	})

	// It is a policy, not a credential: on its own it must not conjure a project out
	// of nothing, and it must not stop fft configuring itself.
	It("does not on its own make fft headless", func() {
		// given
		harness = newCLI()
		harness.setenv(config.EnvReadOnly, "1")

		// when
		exit := addStaging(harness, "s3cret")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		_, err := os.Stat(harness.configPath)
		Expect(err).NotTo(HaveOccurred())
	})
})
