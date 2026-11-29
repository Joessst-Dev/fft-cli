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
	var c *cli

	BeforeEach(func() { c = newCLI() })

	status := func(r tui.Runner) networkStatus {
		GinkgoHelper()
		id := start(r, tui.Invocation{Args: []string{"network", "status"}, Background: true})
		res := awaitDone(r, id)[id]
		Expect(res.ExitCode).To(Equal(exitcode.OK), "stderr: %s", res.Stderr)
		var st networkStatus
		Expect(json.Unmarshal(res.Stdout, &st)).To(Succeed(), "stdout: %s", res.Stdout)
		return st
	}

	It("takes a snapshot with its progress streamed, then checks and draws it without a request", func() {
		t := c.fakeTenant(networkTenant)
		r := c.newRunner()
		Expect(status(r).Snapshot.Exists).To(BeFalse())

		crawl := start(r, tui.Invocation{Args: []string{"network", "snapshot"}, Stream: true})
		var progress strings.Builder
		var res tui.Result
		for done := false; !done; {
			var ev tui.RunEvent
			Eventually(r.Events()).WithTimeout(runTimeout).Should(Receive(&ev))
			switch {
			case ev.ID != crawl:
			case ev.Chunk != nil && ev.Chunk.Stderr:
				progress.Write(ev.Chunk.Bytes)
			case ev.State == tui.RunDone:
				res, done = ev.Result, true
			}
		}
		Expect(res.ExitCode).To(Equal(exitcode.OK), "stderr: %s", res.Stderr)
		Expect(progress.String()).NotTo(BeEmpty(), "the crawl's progress reached the UI as it went")

		var sum snapshotSummary
		Expect(json.Unmarshal(res.Stdout, &sum)).To(Succeed(), "stdout: %s", res.Stdout)
		st := status(r)
		Expect(sum.Path).To(Equal(st.Snapshot.Path))
		Expect(st.Snapshot.Exists).To(BeTrue())
		Expect(st.Journal.Exists).To(BeFalse())
		crawled := len(t.recorded())

		check := start(r, tui.Invocation{Args: []string{"network", "check"}})
		res = awaitDone(r, check)[check]
		Expect(res.ExitCode).To(BeElementOf(exitcode.OK, exitcode.ProblemsFound), "stderr: %s", res.Stderr)
		var findings []map[string]any
		Expect(json.Unmarshal(res.Stdout, &findings)).To(Succeed(), "stdout: %s", res.Stdout)

		report := start(r, tui.Invocation{Args: []string{"network", "report"}})
		res = awaitDone(r, report)[report]
		Expect(res.ExitCode).To(Equal(exitcode.OK), "stderr: %s", res.Stderr)
		_, err := os.Stat(st.Report.Path)
		Expect(err).NotTo(HaveOccurred(), "the report is where the status said it would be")

		Expect(t.recorded()).To(HaveLen(crawled), "only the crawl reached the tenant")
	})

	It("takes a snapshot in a session started read-only, since every request it sends is a read", func() {
		t := c.fakeTenant(networkTenant)
		r := newCLIRunner(context.Background(), c.deps, uiRun{readOnly: true})
		DeferCleanup(r.Close)

		id := start(r, tui.Invocation{Args: []string{"network", "snapshot"}, Stream: true})
		res := awaitDone(r, id)[id]

		Expect(res.ExitCode).To(Equal(exitcode.OK), "stderr: %s", res.Stderr)
		for _, sent := range t.recorded() {
			Expect(sent.Method).To(BeElementOf(http.MethodGet, http.MethodPost))
		}
	})
})
