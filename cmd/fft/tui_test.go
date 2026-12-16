package main

import (
	"context"
	"errors"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

var _ = Describe("fft tui", func() {
	var (
		harness *cli
		api     *tenant
		started []tui.Options
	)

	BeforeEach(func() {
		harness = newCLI()
		api = harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.WriteHeader(http.StatusInternalServerError)
		})

		started = nil
		harness.deps.StartTUI = func(_ context.Context, opts tui.Options) error {
			started = append(started, opts)
			return nil
		}
	})

	When("there is no terminal to draw on", func() {
		BeforeEach(func() {
			harness.deps.Terminal = ptr(false)
		})

		It("refuses as a usage error, sending nothing and printing no data", func() {
			// when
			exit := harness.run("tui")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("needs a terminal"))
			Expect(harness.out()).To(BeEmpty())
			Expect(api.recorded()).To(BeEmpty())
			Expect(started).To(BeEmpty(), "the UI was started without a terminal")
		})
	})

	When("it is at a terminal", func() {
		BeforeEach(func() {
			harness.deps.Terminal = ptr(true)
		})

		It("hands the UI a runner, its catalog and the stderr stream to draw on", func() {
			// when
			exit := harness.run("tui")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(started).To(HaveLen(1))
			Expect(started[0].Runner).NotTo(BeNil())
			Expect(started[0].Catalog).NotTo(BeNil())
			Expect(started[0].Catalog.Groups()).NotTo(BeEmpty())
			Expect(started[0].Out).To(BeIdenticalTo(&harness.stderr))
			Expect(started[0].In).To(BeIdenticalTo(harness.stdin))
			Expect(harness.out()).To(BeEmpty())
		})

		It("gives the UI a runner that is shut down once the UI returns", func() {
			// when / then
			// Each step is checked before the next: the runner is there to try only
			// once the UI has run and returned.
			Expect(harness.run("tui")).To(Equal(exitcode.OK))
			_, err := started[0].Runner.Start(tui.Invocation{Args: []string{"version"}})
			Expect(err).To(MatchError(errRunnerClosed))
		})

		It("reports the UI's failure with the exit code it means", func() {
			// given
			harness.deps.StartTUI = func(context.Context, tui.Options) error {
				return context.Canceled
			}

			// when / then
			// Two failures in turn: each run is checked before the UI is swapped for the
			// next one.
			Expect(harness.run("tui")).To(Equal(exitcode.Interrupted))

			harness.deps.StartTUI = func(context.Context, tui.Options) error {
				return errors.New("the terminal went away")
			}
			Expect(harness.run("tui")).To(Equal(exitcode.General))
			Expect(harness.errOut()).To(ContainSubstring("the terminal went away"))
		})

		DescribeTable("tells the UI what the session was started with",
			func(setup func(), args []string, want tui.Options) {
				// given
				setup()

				// when
				exit := harness.run(append([]string{"tui"}, args...)...)

				// then
				Expect(exit).To(Equal(exitcode.OK), harness.errOut())
				Expect(started).To(HaveLen(1))
				Expect(started[0].Project).To(Equal(want.Project))
				Expect(started[0].ReadOnly).To(Equal(want.ReadOnly))
				Expect(started[0].Color).To(Equal(want.Color))
			},
			Entry("nothing", func() {}, nil, tui.Options{Color: true}),
			Entry("--project", func() {}, []string{"--project", "staging"},
				tui.Options{Project: "staging", Color: true}),
			Entry("--read-only", func() {}, []string{"--read-only"}, tui.Options{ReadOnly: true, Color: true}),
			Entry("FFT_READ_ONLY", func() { harness.setenv("FFT_READ_ONLY", "1") }, nil,
				tui.Options{ReadOnly: true, Color: true}),
			Entry("--no-color", func() {}, []string{"--no-color"}, tui.Options{}),
			Entry("FFT_NO_COLOR", func() { harness.setenv("FFT_NO_COLOR", "true") }, nil, tui.Options{}),
			Entry("NO_COLOR", func() { harness.setenv("NO_COLOR", "1") }, nil, tui.Options{}),
		)

		It("tells the UI it runs from the environment before the UI has listed anything", func() {
			// when
			exit := harness.run("tui")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(started[0].Headless).To(BeTrue())
		})

		It("tells the UI a session on the config file may change it", func() {
			// given
			harness.setenv(config.EnvBaseURL, "")
			harness.configuredTenant(func(http.ResponseWriter, *http.Request) {})

			// when
			exit := harness.run("tui")

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(started[0].Headless).To(BeFalse())
		})

		It("cancels what is still running when the UI returns, and reports how it ended", func() {
			// given
			blocking := harness.fakeTenant(func(_ http.ResponseWriter, r *http.Request, _ []byte) {
				<-r.Context().Done()
			})
			var runner tui.Runner
			var id tui.RunID
			harness.deps.StartTUI = func(_ context.Context, opts tui.Options) error {
				runner = opts.Runner
				id = start(runner, tui.Invocation{Args: []string{"facility", "list"}})
				awaitState(runner, id, tui.RunRunning)
				Eventually(blocking.recorded).WithTimeout(runTimeout).Should(HaveLen(1))
				return nil
			}

			// when
			exit := harness.run("tui")

			// then
			Expect(exit).To(Equal(exitcode.OK))

			// Close has already waited for the run, so its last event is buffered.
			var last tui.RunEvent
			for event := range runner.Events() {
				last = event
			}
			Expect(last.ID).To(Equal(id))
			Expect(last.State).To(Equal(tui.RunDone))
			Expect(last.Result.ExitCode).To(Equal(exitcode.Interrupted))
		})

		It("takes no arguments", func() {
			// when
			exit := harness.run("tui", "facility")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(started).To(BeEmpty())
		})
	})
})

// A flag given to `fft tui` is a flag for the whole session. Each run builds its
// own Deps and parses only its own command line, so a session flag that is not
// carried over explicitly is a flag the runs never hear of — and for --read-only
// that is a guardrail the user asked for and did not get.
var _ = Describe("fft tui's session flags", func() {
	var (
		harness *cli
		api     *tenant
		results []tui.Result
	)

	// session starts the UI with flags, and has it run each of invocations to the
	// end before it returns.
	session := func(flags []string, invocations ...tui.Invocation) int {
		GinkgoHelper()
		harness.deps.StartTUI = func(_ context.Context, opts tui.Options) error {
			for _, invocation := range invocations {
				id := start(opts.Runner, invocation)
				results = append(results, awaitDone(opts.Runner, id)[id])
			}
			return nil
		}
		return harness.run(append([]string{"tui"}, flags...)...)
	}

	pickJob := func(extra ...string) tui.Invocation {
		return tui.Invocation{
			Args:  append([]string{"picking", "add-pick-job", "--file", "-"}, extra...),
			Stdin: []byte(`{"pickLineItems":[]}`),
		}
	}

	BeforeEach(func() {
		harness = newCLI()
		harness.deps.Terminal = ptr(true)
		api = harness.readOnlyProject(false)
		results = nil
	})

	When("the session was started with --read-only", func() {
		It("refuses a write, sending nothing", func() {
			// when
			exit := session([]string{"--read-only"}, pickJob())

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(results).To(HaveLen(1))
			Expect(results[0].ExitCode).To(Equal(exitcode.ReadOnly), "stderr: %s", results[0].Stderr)
			Expect(string(results[0].Stderr)).To(ContainSubstring("fft tui"))
			Expect(api.recorded()).To(BeEmpty(), "a write was sent in a read-only session")
		})

		It("refuses a run's own --read-only=false rather than letting it loosen the session", func() {
			// when
			exit := session([]string{"--read-only"}, pickJob("--read-only=false"))

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(results).To(HaveLen(1))
			Expect(results[0].ExitCode).To(Equal(exitcode.Usage), "stderr: %s", results[0].Stderr)
			Expect(string(results[0].Stderr)).To(ContainSubstring("cannot loosen"))
			Expect(api.recorded()).To(BeEmpty())
		})

		It("still lets a read through", func() {
			// when
			exit := session([]string{"--read-only"}, tui.Invocation{Args: []string{"facility", "list"}})

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(results[0].ExitCode).To(Equal(exitcode.OK), "stderr: %s", results[0].Stderr)
			Expect(api.recorded()).To(HaveLen(1))
		})
	})

	When("the session was started without it", func() {
		It("sends the write", func() {
			// when
			exit := session(nil, pickJob())

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(results[0].ExitCode).To(Equal(exitcode.OK), "stderr: %s", results[0].Stderr)
			Expect(api.recorded()).To(HaveLen(1))
		})

		It("leaves no read-only session behind for the next command in the shell", func() {
			// given
			Expect(session([]string{"--read-only"})).To(Equal(exitcode.OK))

			// when
			exit := harness.run("picking", "add-pick-job", "--data", `{"pickLineItems":[]}`)

			// then
			Expect(exit).To(Equal(exitcode.OK), harness.errOut())
			Expect(api.recorded()).To(HaveLen(1))
		})
	})

	When("the session was started with --timeout", func() {
		It("bounds every run that does not give its own", func() {
			// given
			harness.fakeTenant(func(_ http.ResponseWriter, r *http.Request, _ []byte) {
				<-r.Context().Done()
			})

			// when
			exit := session([]string{"--timeout", "50ms"},
				tui.Invocation{Args: []string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}},
			)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(results[0].ExitCode).NotTo(Equal(exitcode.OK))
			Expect(string(results[0].Stderr)).To(ContainSubstring("deadline exceeded"))
		})
	})
})
