package main

import (
	"context"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// awaitQuestion reads r's events until run id asks a question, and returns it.
func awaitQuestion(runner tui.Runner, id tui.RunID) tui.Question {
	GinkgoHelper()
	for {
		var event tui.RunEvent
		Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
		Expect(event.ID != id || event.State != tui.RunDone).To(BeTrue(),
			"run %d ended without asking: exit %d, %s", id, event.Result.ExitCode, event.Result.Stderr)
		if event.ID == id && event.Question != nil {
			Expect(event.State).To(Equal(tui.RunRunning))
			return *event.Question
		}
	}
}

var _ = Describe("a question a command asks in the TUI", func() {
	var (
		harness *cli
		api     *tenant
		runner  *cliRunner
	)

	deleteFacility := tui.Invocation{Args: []string{"facility", "delete", "BER-01"}}

	BeforeEach(func() {
		harness = newCLI()
		api = harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.WriteHeader(http.StatusNoContent)
		})
		runner = harness.newRunner()
	})

	deletes := func() []call {
		var out []call
		for _, sent := range api.recorded() {
			if sent.Method == http.MethodDelete {
				out = append(out, sent)
			}
		}
		return out
	}

	It("is the command's own question, asked in the UI, with the word it must be answered with", func() {
		// when / then
		// Each step is checked before the next: nothing may be deleted until the
		// question is answered.
		id := start(runner, deleteFacility)
		question := awaitQuestion(runner, id)
		Expect(question.Text).To(Equal("Delete facility urn:fft:facility:tenantFacilityId:BER-01? This cannot be undone."))
		Expect(question.Confirm).To(Equal("delete"))
		Expect(api.recorded()).To(BeEmpty(), "the facility was deleted before anyone answered")

		runner.Answer(id, question.ID, true)
		result := awaitDone(runner, id)[id]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(deletes()).To(HaveLen(1))
		Expect(string(result.Stderr)).To(ContainSubstring("This cannot be undone. [y/N]: y"))
	})

	It("is asked even when FFT_YES answers every question in the shell", func() {
		// given
		harness.setenv("FFT_YES", "true")

		// when / then
		// Each step is checked before the next: nothing may be deleted until the
		// question is answered.
		id := start(runner, deleteFacility)
		question := awaitQuestion(runner, id)
		Expect(api.recorded()).To(BeEmpty(), "the facility was deleted before anyone answered")

		runner.Answer(id, question.ID, false)
		Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))
		Expect(deletes()).To(BeEmpty())
	})

	It("is not asked when the UI passed --yes after asking itself", func() {
		// when
		id := start(runner, tui.Invocation{Args: []string{"facility", "delete", "BER-01", "--yes"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(deletes()).To(HaveLen(1))
	})

	It("sends nothing on no", func() {
		// given
		id := start(runner, deleteFacility)
		question := awaitQuestion(runner, id)

		// when
		runner.Answer(id, question.ID, false)
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(string(result.Stderr)).To(ContainSubstring("Aborted"))
		Expect(api.recorded()).To(BeEmpty())
	})

	It("takes no answer meant for another question, or for another run", func() {
		// given
		id := start(runner, deleteFacility)
		question := awaitQuestion(runner, id)

		// when / then
		// A sequence: the misaddressed answers are checked to have been ignored
		// before the right one ends the run.
		runner.Answer(id, question.ID+1, true)
		runner.Answer(id+1, question.ID, true)
		Consistently(api.recorded).WithTimeout(100 * time.Millisecond).Should(BeEmpty())

		runner.Answer(id, question.ID, false)
		Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))
		Expect(api.recorded()).To(BeEmpty())
	})

	It("is answered no when the run is cancelled, whatever is answered after", func() {
		// given
		id := start(runner, deleteFacility)
		question := awaitQuestion(runner, id)

		// when
		runner.Cancel(id)
		runner.Answer(id, question.ID, true)
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.Interrupted), "stderr: %s", result.Stderr)
		Expect(api.recorded()).To(BeEmpty())
	})

	It("does not keep the runner from shutting down", func() {
		// given
		runner := newCLIRunner(context.Background(), harness.deps, uiRun{})
		id := start(runner, deleteFacility)
		awaitQuestion(runner, id)

		closed := make(chan struct{})

		// when
		go func() {
			defer close(closed)
			runner.Close()
		}()

		// then
		Eventually(closed).WithTimeout(runTimeout).Should(BeClosed())
		Expect(api.recorded()).To(BeEmpty())
	})

	It("is answered with a y when what it asks about can be undone", func() {
		// given
		harness = newCLI()
		harness.configuredTenant(func(http.ResponseWriter, *http.Request) {})
		runner = harness.newRunner()

		// when / then
		id := start(runner, tui.Invocation{Args: []string{"project", "remove", "other"}})
		question := awaitQuestion(runner, id)
		Expect(question.Text).To(ContainSubstring(`Remove project "other"`))
		Expect(question.Confirm).To(BeEmpty())

		runner.Answer(id, question.ID, false)
		Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))
		fftConfig, err := harness.deps.Config.Load()
		Expect(err).NotTo(HaveOccurred())
		Expect(fftConfig.Resolve("other")).Error().NotTo(HaveOccurred(), "the project was removed on no")
	})

	It("is not asked of a command given --yes on its own command line", func() {
		// when
		id := start(runner, tui.Invocation{Args: []string{"facility", "delete", "BER-01", "--yes"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(deletes()).To(HaveLen(1))
	})

	It("still leaves every other prompt without a terminal to ask on", func() {
		// when
		id := start(runner, tui.Invocation{Args: []string{"template", "render"}})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.Usage), "stderr: %s", result.Stderr)
	})
})
