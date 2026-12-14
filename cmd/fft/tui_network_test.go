package main

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// The TUI's Network screen sends exactly these command lines. These specs run
// them through the real runner — with the -o json it forces and the flags it
// owns — so that a screen spec's fake answers are answers the commands give.
var _ = Describe("the TUI's network commands, through the runner", func() {
	var harness *cli

	BeforeEach(func() { harness = newCLI() })

	status := func(runner tui.Runner) networkStatus {
		GinkgoHelper()
		id := start(runner, tui.Invocation{Args: []string{"network", "status"}, Background: true})
		result := awaitDone(runner, id)[id]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		var networkState networkStatus
		Expect(json.Unmarshal(result.Stdout, &networkState)).To(Succeed(), "stdout: %s", result.Stdout)
		return networkState
	}

	It("takes a snapshot with its progress streamed, then checks and draws it without a request", func() {
		// given
		api := harness.fakeTenant(networkTenant)
		runner := harness.newRunner()
		Expect(status(runner).Snapshot.Exists).To(BeFalse())

		// when / then
		crawl := start(runner, tui.Invocation{Args: []string{"network", "snapshot"}, Stream: true})
		var progress strings.Builder
		var result tui.Result
		for done := false; !done; {
			var event tui.RunEvent
			Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
			switch {
			case event.ID != crawl:
			case event.Chunk != nil && event.Chunk.Stderr:
				progress.Write(event.Chunk.Bytes)
			case event.State == tui.RunDone:
				result, done = event.Result, true
			}
		}
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		Expect(progress.String()).NotTo(BeEmpty(), "the crawl's progress reached the UI as it went")

		var sum snapshotSummary
		Expect(json.Unmarshal(result.Stdout, &sum)).To(Succeed(), "stdout: %s", result.Stdout)
		networkState := status(runner)
		Expect(sum.Path).To(Equal(networkState.Snapshot.Path))
		Expect(networkState.Snapshot.Exists).To(BeTrue())
		Expect(networkState.Journal.Exists).To(BeFalse())
		crawled := len(api.recorded())

		check := start(runner, tui.Invocation{Args: []string{"network", "check"}})
		result = awaitDone(runner, check)[check]
		Expect(result.ExitCode).To(BeElementOf(exitcode.OK, exitcode.ProblemsFound), "stderr: %s", result.Stderr)
		var findings []map[string]any
		Expect(json.Unmarshal(result.Stdout, &findings)).To(Succeed(), "stdout: %s", result.Stdout)

		report := start(runner, tui.Invocation{Args: []string{"network", "report"}})
		result = awaitDone(runner, report)[report]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		_, err := os.Stat(networkState.Report.Path)
		Expect(err).NotTo(HaveOccurred(), "the report is where the status said it would be")
		Expect(api.recorded()).To(HaveLen(crawled), "only the crawl reached the tenant")
	})

	It("takes a snapshot in a session started read-only, since every request it sends is a read", func() {
		// given
		api := harness.fakeTenant(networkTenant)
		runner := newCLIRunner(context.Background(), harness.deps, uiRun{readOnly: true})
		DeferCleanup(runner.Close)

		// when
		id := start(runner, tui.Invocation{Args: []string{"network", "snapshot"}, Stream: true})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		for _, sent := range api.recorded() {
			Expect(sent.Method).To(BeElementOf(http.MethodGet, http.MethodPost))
		}
	})
})
