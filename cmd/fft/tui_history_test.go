package main

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/history"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

var _ = Describe("the TUI's request history", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
		harness.withHistory()
	})

	// read reads the history the way the History screen does.
	read := func(runner *cliRunner) ([]history.Entry, string) {
		GinkgoHelper()
		snapshot, err := runner.History().Read()
		Expect(err).NotTo(HaveOccurred())
		return snapshot.Entries, snapshot.Off
	}

	When("a configured project is used", func() {
		BeforeEach(func() {
			harness.historyTenant()
		})

		It("reads what the runs recorded, and says recording is on", func() {
			// given
			runner := harness.newRunner()

			// when / then
			// Read before and after a run: recording is on from the start, and
			// the run is what fills it.
			entries, off := read(runner)
			Expect(entries).To(BeEmpty())
			Expect(off).To(BeEmpty())

			id := start(runner, tui.Invocation{Args: []string{"facility", "list", "--status", "ONLINE"}})
			Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))
			entries, _ = read(runner)
			Expect(entries).To(ConsistOf(And(
				HaveField("Project", "prod"),
				HaveField("OperationID", "searchFacility"),
				HaveField("Command", "fft facility list"),
				HaveField("Args", []string{"--status=ONLINE"}),
				HaveField("Source", history.SourceTUI),
			)))
		})

		It("says why nothing is recorded when FFT_HISTORY is off, and still reads what was", func() {
			// given
			runner := harness.newRunner()
			id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
			Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))

			harness.setenv(config.EnvHistory, "off")

			// when
			entries, off := read(runner)

			// then
			Expect(off).To(Equal("FFT_HISTORY is off"))
			Expect(entries).To(HaveLen(1))
		})

		It("says why nothing is recorded when the config file switches it off", func() {
			// given
			fftConfig, err := harness.deps.Config.Load()
			Expect(err).NotTo(HaveOccurred())
			fftConfig.Settings.NoHistory = true
			Expect(harness.deps.Config.Save(fftConfig)).To(Succeed())

			// when
			_, off := read(harness.newRunner())

			// then
			Expect(off).To(ContainSubstring("settings.noHistory"))
		})

		It("reports a history file it cannot read", func() {
			// given
			Expect(os.MkdirAll(harness.deps.HistoryPath, 0o700)).To(Succeed())

			// when
			_, err := harness.newRunner().History().Read()

			// then
			Expect(err).To(MatchError(ContainSubstring(filepath.Base(harness.deps.HistoryPath))))
		})
	})

	It("says recording is off by default in headless mode", func() {
		// given
		harness.headless()

		// when
		_, off := read(harness.newRunner())

		// then
		Expect(off).To(ContainSubstring("running from the environment"))
		Expect(off).To(ContainSubstring(config.EnvHistory + "=on"))
	})

	It("clears through the runner, asking first, and reads nothing after", func() {
		// given
		harness.historyTenant()
		runner := harness.newRunner()
		id := start(runner, tui.Invocation{Args: []string{"facility", "list"}})
		Expect(awaitDone(runner, id)[id].ExitCode).To(Equal(exitcode.OK))

		// when / then
		clear := start(runner, tui.Invocation{Args: []string{"history", "clear"}})
		var event tui.RunEvent
		for event.Question == nil {
			Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
		}
		Expect(event.Invocation.Exclusive).To(BeTrue())
		Expect(event.Question.Text).To(ContainSubstring("Delete the whole request history?"))
		runner.Answer(clear, event.Question.ID, true)

		result := awaitDone(runner, clear)[clear]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(string(result.Stderr)).To(ContainSubstring("Cleared 1 entry"))

		entries, _ := read(runner)
		Expect(entries).To(BeEmpty())
	})
})
