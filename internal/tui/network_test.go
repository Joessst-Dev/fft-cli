package tui

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// networkStatusDoc is `fft network status -o json` with each file there or not.
func networkStatusDoc(snapshot, journal, config bool) string {
	file := func(path string, exists bool) string {
		if !exists {
			return `{"path":"` + path + `","exists":false}`
		}
		return `{"path":"` + path + `","exists":true,"modifiedAt":"2026-07-12T11:00:00Z","size":10}`
	}
	return `{"snapshot":` + file("/cache/network/staging.snapshot.json.gz", snapshot) +
		`,"journal":` + file("/cache/network/staging.snapshot.json.gz.partial.jsonl", journal) +
		`,"report":` + file("/cache/network/staging.report.html", false) +
		`,"config":` + file("/work/fft-network.yaml", config) + `}`
}

const twoFindings = `[
  {"rule":"no-source","subject":"BER-11","facilities":["BER-11"],"profiles":["express","standard"],
   "detail":"no hub reaches BER-11","evidence":{"connections":["h1"]},"next":"fft network reach --to BER-11"},
  {"rule":"offline-target","subject":"OLD-01","facilities":["OLD-01"],"detail":"a connection leads to an offline facility","next":"look at o1"}
]`

// flat is a view with the dialog's frame and its line breaks taken out, so that a
// sentence the dialog wrapped reads as one.
func flat(view string) string {
	return strings.Join(strings.Fields(strings.NewReplacer("│", " ", "╭", " ", "╮", " ", "╰", " ", "╯", " ", "─", " ").Replace(view)), " ")
}

var _ = Describe("the Network screen", func() {
	var h *harness

	BeforeEach(func() {
		h = newHarness(Options{})
		h.loaded(twoProjects, validToken)
	})

	// open goes to the screen and answers its status read.
	open := func(snapshot, journal, config bool) {
		GinkgoHelper()
		h.press("9")
		h.finish(ok(networkStatusDoc(snapshot, journal, config)), "network", "status")
	}

	It("reads where the files are when first shown, in the background, and not before", func() {
		Expect(strings.Join(h.r.commandLines(), "\n")).NotTo(ContainSubstring("network status"))

		h.press("9")
		id := h.lookup("network", "status")
		Expect(h.r.invocation(id).Background).To(BeTrue(), "a read nobody asked for")
		Expect(h.view()).To(ContainSubstring("Looking at the files…"))

		h.finishID(id, ok(networkStatusDoc(true, false, false)))
		Expect(h.view()).To(MatchRegexp(`Snapshot \(taken [0-9-]+ [0-9:]+, 1h ago\): /cache/network/staging\.snapshot\.json\.gz`))
		Expect(h.view()).To(ContainSubstring("Config: none at /work/fft-network.yaml"))
	})

	It("offers a snapshot when there is none, and starts no offline command against nothing", func() {
		open(false, false, false)
		Expect(h.view()).To(ContainSubstring("Snapshot: none yet. Press s"))

		before := len(h.r.started)
		h.press("c")
		h.press("p")
		h.press("t")
		Expect(h.r.started).To(HaveLen(before))
		Expect(h.view()).To(ContainSubstring("There is no snapshot of this project's network yet. Press s to take one."))
	})

	Describe("taking a snapshot", func() {
		It("streams the crawl's progress lines as they arrive, and shows the summary at the end", func() {
			open(false, false, false)

			h.press("s")
			id := h.lookup("network", "snapshot")
			Expect(h.r.invocation(id).Stream).To(BeTrue())
			Expect(h.r.invocation(id).Background).To(BeFalse())

			h.chunk(id, "facilities: 120 so far\nconnections: 3 of 120 fac")
			Expect(h.view()).To(ContainSubstring("facilities: 120 so far"))
			Expect(h.view()).NotTo(ContainSubstring("3 of 120 fac"), "half a line waits for its newline")
			h.chunk(id, "ilities\n")
			Expect(h.view()).To(ContainSubstring("connections: 3 of 120 facilities"))

			h.finishID(id, ok(`{"path":"/cache/network/staging.snapshot.json.gz","facilities":120,"online":118,`+
				`"connections":340,"groups":2,"strategies":1,"decisionLogs":250,"orderProfiles":4,"pauses":0,"duration":"1h2m0s"}`))
			Expect(h.view()).To(ContainSubstring("FACILITIES"))
			Expect(h.view()).To(MatchRegexp(`120\s+118\s+340`))
			Expect(h.view()).To(ContainSubstring("Snapshot written to /cache/network/staging.snapshot.json.gz."))
			Expect(h.lookup("network", "status")).NotTo(BeZero(), "the files are looked at again")
		})

		It("stops the crawl on x and offers to resume it", func() {
			open(false, false, false)
			h.press("s")
			id := h.lookup("network", "snapshot")

			h.press("x")
			Expect(h.r.cancelled).To(ConsistOf(id))

			h.finishID(id, failed(exitcode.Interrupted, "Interrupted. Run again with --resume to continue"))
			Expect(h.view()).To(ContainSubstring("Stopped. Press r to resume"))
			Expect(h.view()).NotTo(ContainSubstring("failed"), "a crawl the user stopped is not a failure")
		})

		It("resumes with --resume when an interrupted crawl left its journal", func() {
			open(false, true, false)
			Expect(h.view()).To(ContainSubstring("an interrupted one can be resumed. Press r."))

			h.press("r")
			id := h.lookup("network", "snapshot", "--resume")
			Expect(h.r.invocation(id).Stream).To(BeTrue())
		})

		It("says there is nothing to resume when there is no journal, and starts nothing", func() {
			open(true, false, false)
			before := len(h.r.started)

			h.press("r")
			Expect(h.r.started).To(HaveLen(before))
			Expect(h.view()).To(ContainSubstring("There is no interrupted crawl to resume."))
		})

		It("asks before starting over on a journal, and starts nothing on no", func() {
			open(true, true, false)
			before := len(h.r.started)

			h.press("s")
			Expect(flat(h.view())).To(ContainSubstring("Start over, and discard what it read?"))
			h.wait()
			h.press("n")
			Expect(h.r.started).To(HaveLen(before))

			h.press("s")
			h.wait()
			h.press("y")
			Expect(h.lookup("network", "snapshot")).NotTo(BeZero())
		})

		It("shows the crawl running on s, rather than starting a second one", func() {
			open(true, false, false)
			h.press("s")
			h.lookup("network", "snapshot")
			before := len(h.r.started)

			h.press("s")
			Expect(h.r.started).To(HaveLen(before))
			Expect(h.view()).To(ContainSubstring("Crawl: running."))
		})

		It("shows the failure of a crawl refused for want of credentials", func() {
			open(false, false, false)
			h.press("s")

			h.finish(failed(exitcode.Auth, "Error: not signed in to staging"), "network", "snapshot")
			Expect(h.view()).To(ContainSubstring("taking the snapshot failed: exit 4"))
			Expect(h.view()).To(ContainSubstring("not signed in to staging"))
		})

		It("says on the way out that a stopped snapshot can be resumed", func() {
			open(false, false, false)
			h.press("s")

			h.press("q")
			Expect(flat(h.view())).To(ContainSubstring("A snapshot that is stopped can be resumed: press 9, then r."))
		})
	})

	Describe("checking", func() {
		BeforeEach(func() { open(true, false, false) })

		It("shows the findings of a check that exited 11, which is its answer and not a failure", func() {
			h.press("c")
			h.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings),
				Stderr: []byte("Hubs: HUB-01\nError: the check found 2 problems\n-o json gives each finding's evidence\n")},
				"network", "check")

			view := h.view()
			Expect(view).To(ContainSubstring("RULE"))
			Expect(view).To(MatchRegexp(`no-source\s+BER-11\s+express \+1\s+no hub reaches BER-11`))
			Expect(view).To(ContainSubstring("offline-target"))
			Expect(view).To(ContainSubstring("Hubs: HUB-01"))
			Expect(view).NotTo(ContainSubstring("failed"))
			Expect(view).NotTo(ContainSubstring("Error:"), "11 is the answer here, not an error")
			Expect(view).NotTo(ContainSubstring("-o json gives"))
			Expect(h.m.network.equivalent().line).To(Equal("fft network check"))
		})

		It("says so when there are no problems", func() {
			h.press("c")
			h.finish(ok(`[]`), "network", "check")

			Expect(h.view()).To(ContainSubstring("The check found no problems."))
		})

		It("shows everything about the selected finding on enter, and goes back on esc", func() {
			h.press("c")
			h.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")

			h.press("enter")
			Expect(h.view()).To(ContainSubstring("no-source: BER-11"))
			Expect(h.view()).To(ContainSubstring("Profiles: express, standard"))
			Expect(h.view()).To(ContainSubstring("Next: fft network reach --to BER-11"))
			Expect(h.view()).To(ContainSubstring(`connections: ["h1"]`))

			h.press("esc")
			Expect(h.view()).To(ContainSubstring("RULE"))
		})

		It("shows the answer of the last check only", func() {
			h.press("c")
			first := h.lookup("network", "check")
			h.press("c")
			h.finish(ok(`[]`), "network", "check")

			h.finishID(first, Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)})
			Expect(h.view()).To(ContainSubstring("The check found no problems."))
		})
	})

	Describe("reach", func() {
		BeforeEach(func() { open(true, false, false) })

		It("asks for a facility, offering the selected finding's, and runs reach --to it", func() {
			h.press("c")
			h.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")
			h.press("down")

			h.press("t")
			Expect(h.view()).To(ContainSubstring("Which facility should the connections reach?"))
			Expect(h.view()).To(ContainSubstring("OLD-01"))
			h.press("enter")

			h.finish(ok(`[{"connection":"o1","source":"HUB-01","kind":"hub","result":"excluded","entry":0,`+
				`"reason":"the target is offline","transit":{"minTransitDays":1,"maxTransitDays":2}}]`),
				"network", "reach", "--to", "OLD-01")
			Expect(h.view()).To(MatchRegexp(`o1\s+HUB-01\s+hub\s+excluded\s+1-2d\s+the target is offline`))
			Expect(h.m.network.equivalent().line).To(Equal("fft network reach --to OLD-01"))
		})

		It("runs nothing for an empty facility", func() {
			before := len(h.r.started)
			h.press("t", "enter")

			Expect(h.r.started).To(HaveLen(before))
		})
	})

	Describe("the report", func() {
		BeforeEach(func() { open(true, false, false) })

		It("says where the report was written, and y copies that path", func() {
			h.press("p")
			h.finish(Result{ExitCode: 0, Stdout: []byte(`{"project":"staging"}`),
				Stderr: []byte("Report written to /cache/network/staging.report.html; open it in a browser.\n")},
				"network", "report")

			Expect(h.view()).To(ContainSubstring("Report written to /cache/network/staging.report.html"))
			Expect(strings.Count(h.view(), "Report written to")).To(Equal(1), "said once, not again in the notes")
			Expect(clipboard(h.press("y"))).To(Equal("/cache/network/staging.report.html"))
		})

		It("shows the failure of a report that could not be written", func() {
			h.press("p")
			h.finish(failed(exitcode.General, "write /cache/x.html: permission denied"), "network", "report")

			Expect(h.view()).To(ContainSubstring("drawing the report failed: exit 1"))
		})
	})

	Describe("the config", func() {
		It("writes one with infer when there is none", func() {
			open(true, false, false)

			h.press("n")
			h.finish(ok(""), "network", "infer")
			Expect(h.view()).To(ContainSubstring("Config written to /work/fft-network.yaml"))
		})

		It("asks before infer replaces one, and passes --force on yes", func() {
			open(true, false, true)
			before := len(h.r.started)

			h.press("n")
			Expect(flat(h.view())).To(ContainSubstring("/work/fft-network.yaml exists. Replace it"))
			Expect(h.view()).To(ContainSubstring("runs: fft network infer --force"))
			Expect(h.r.started).To(HaveLen(before))
			h.wait()
			h.press("y")

			Expect(h.lookup("network", "infer", "--force")).NotTo(BeZero())
		})

		It("lists the problems of a config that has them, on exit 3", func() {
			open(true, false, true)

			h.press("v")
			h.finish(Result{ExitCode: exitcode.Config,
				Stdout: []byte(`[{"line":4,"path":"hubs[0]","message":"names nothing in the network"}]`)},
				"network", "config", "validate")

			Expect(h.view()).To(MatchRegexp(`4\s+hubs\[0\]\s+names nothing in the network`))
			Expect(h.view()).NotTo(ContainSubstring("failed"))
		})

		It("fails a validate that exited 3 with nothing to show", func() {
			open(true, false, true)

			h.press("v")
			h.finish(failed(exitcode.Config, "Error: no project is selected"), "network", "config", "validate")

			Expect(h.view()).To(ContainSubstring("validating the config failed: exit 3"))
		})
	})

	It("leaves the cursor of the table on display alone when t asks for a facility", func() {
		open(true, false, false)
		h.press("c")
		h.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")
		h.press("t")
		h.press("enter")
		h.finish(ok(`[
			{"connection":"c1","source":"A","kind":"x","result":"ok"},
			{"connection":"c2","source":"B","kind":"x","result":"ok"},
			{"connection":"c3","source":"C","kind":"x","result":"ok"},
			{"connection":"c4","source":"D","kind":"x","result":"ok"}]`), "network", "reach", "--to", "BER-11")
		h.press("down", "down", "down")
		Expect(h.m.network.cursor).To(Equal(3))

		// The reach table is on display, so the findings, which are not, have no say
		// in where the cursor is.
		h.press("t")
		Expect(h.m.network.cursor).To(Equal(3))
	})

	It("forgets what it showed when the project changes, and looks at the files again", func() {
		open(true, false, false)
		h.press("c")
		h.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")

		h.m.s.selectProject("prod")
		h.send(nil)

		Expect(h.view()).NotTo(ContainSubstring("no-source"))
		Expect(h.lookup("network", "status")).NotTo(BeZero())
	})

	It("forgets a crawl that has finished when the project changes, instead of showing it under the new project", func() {
		open(false, false, false)
		h.press("s")
		h.finish(ok(`{"path":"/cache/network/staging.snapshot.json.gz","facilities":120,"online":118,`+
			`"connections":340,"groups":2,"strategies":1,"decisionLogs":250,"orderProfiles":4,"pauses":0,"duration":"1h2m0s"}`),
			"network", "snapshot")
		Expect(h.view()).To(MatchRegexp(`120\s+118\s+340`))

		h.m.s.selectProject("prod")
		h.send(nil)

		// The summary names project A's snapshot; `y` would copy that path for B.
		Expect(h.view()).NotTo(MatchRegexp(`120\s+118\s+340`))
		Expect(h.m.network.copyText()).NotTo(ContainSubstring("staging.snapshot"))
	})

	Describe("starting a snapshot before the screen knows whether a journal is there", func() {
		snapshotsStarted := func() int {
			n := 0
			for _, line := range h.r.commandLines() {
				if strings.Contains(line, "network snapshot") {
					n++
				}
			}
			return n
		}

		It("does not start one before the status read has answered", func() {
			h.press("9")

			h.press("s")

			// A plain snapshot discards an interrupted crawl's journal, so an
			// unknown status must not be read as "there is none".
			Expect(snapshotsStarted()).To(BeZero())
			Expect(h.view()).To(ContainSubstring("Still looking for an interrupted crawl"))
		})

		It("keeps the reason the status could not be read, and does not say it is still looking", func() {
			h.press("9")
			h.finish(failed(exitcode.Config, "Error: no project is selected"), "network", "status")
			Expect(h.view()).To(ContainSubstring("reading where the network's files are failed: exit 3"))

			h.press("s")

			Expect(snapshotsStarted()).To(BeZero())
			Expect(h.view()).To(ContainSubstring("reading where the network's files are failed: exit 3"))
			Expect(h.view()).To(ContainSubstring("ctrl+r"))
			Expect(h.view()).NotTo(ContainSubstring("Still looking"))
		})

		It("does not start one right after a project switch, until the files are looked at again", func() {
			open(false, true, false)
			h.m.s.selectProject("prod")
			h.send(nil)

			h.press("s")

			Expect(snapshotsStarted()).To(BeZero())
		})
	})
})
