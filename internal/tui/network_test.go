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
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
	})

	// open goes to the screen and answers its status read.
	open := func(snapshot, journal, config bool) {
		GinkgoHelper()
		driver.press("9")
		driver.finish(ok(networkStatusDoc(snapshot, journal, config)), "network", "status")
	}

	It("reads where the files are when first shown, in the background, and not before", func() {
		// when / then
		Expect(strings.Join(driver.r.commandLines(), "\n")).NotTo(ContainSubstring("network status"))

		driver.press("9")
		id := driver.lookup("network", "status")
		Expect(driver.r.invocation(id).Background).To(BeTrue(), "a read nobody asked for")
		Expect(driver.view()).To(ContainSubstring("Looking at the files…"))

		driver.finishID(id, ok(networkStatusDoc(true, false, false)))
		Expect(driver.view()).To(MatchRegexp(`Snapshot \(taken [0-9-]+ [0-9:]+, 1h ago\): /cache/network/staging\.snapshot\.json\.gz`))
		Expect(driver.view()).To(ContainSubstring("Config: none at /work/fft-network.yaml"))
	})

	It("offers a snapshot when there is none, and starts no offline command against nothing", func() {
		// when / then
		open(false, false, false)
		Expect(driver.view()).To(ContainSubstring("Snapshot: none yet. Press s"))

		before := len(driver.r.started)
		driver.press("c")
		driver.press("p")
		driver.press("t")
		Expect(driver.r.started).To(HaveLen(before))
		Expect(driver.view()).To(ContainSubstring("There is no snapshot of this project's network yet. Press s to take one."))
	})

	Describe("taking a snapshot", func() {
		It("streams the crawl's progress lines as they arrive, and shows the summary at the end", func() {
			// given
			open(false, false, false)

			// when / then
			driver.press("s")
			id := driver.lookup("network", "snapshot")
			Expect(driver.r.invocation(id).Stream).To(BeTrue())
			Expect(driver.r.invocation(id).Background).To(BeFalse())

			driver.chunk(id, "facilities: 120 so far\nconnections: 3 of 120 fac")
			Expect(driver.view()).To(ContainSubstring("facilities: 120 so far"))
			Expect(driver.view()).NotTo(ContainSubstring("3 of 120 fac"), "half a line waits for its newline")
			driver.chunk(id, "ilities\n")
			Expect(driver.view()).To(ContainSubstring("connections: 3 of 120 facilities"))

			driver.finishID(id, ok(`{"path":"/cache/network/staging.snapshot.json.gz","facilities":120,"online":118,`+
				`"connections":340,"groups":2,"strategies":1,"decisionLogs":250,"orderProfiles":4,"pauses":0,"duration":"1h2m0s"}`))
			Expect(driver.view()).To(ContainSubstring("FACILITIES"))
			Expect(driver.view()).To(MatchRegexp(`120\s+118\s+340`))
			Expect(driver.view()).To(ContainSubstring("Snapshot written to /cache/network/staging.snapshot.json.gz."))
			Expect(driver.lookup("network", "status")).NotTo(BeZero(), "the files are looked at again")
		})

		It("stops the crawl on x and offers to resume it", func() {
			// given
			open(false, false, false)
			driver.press("s")
			id := driver.lookup("network", "snapshot")

			// when / then
			driver.press("x")
			Expect(driver.r.cancelled).To(ConsistOf(id))

			driver.finishID(id, failed(exitcode.Interrupted, "Interrupted. Run again with --resume to continue"))
			Expect(driver.view()).To(ContainSubstring("Stopped. Press r to resume"))
			Expect(driver.view()).NotTo(ContainSubstring("failed"), "a crawl the user stopped is not a failure")
		})

		It("resumes with --resume when an interrupted crawl left its journal", func() {
			// when / then
			open(false, true, false)
			Expect(driver.view()).To(ContainSubstring("an interrupted one can be resumed. Press r."))

			driver.press("r")
			id := driver.lookup("network", "snapshot", "--resume")
			Expect(driver.r.invocation(id).Stream).To(BeTrue())
		})

		It("says there is nothing to resume when there is no journal, and starts nothing", func() {
			// given
			open(true, false, false)
			before := len(driver.r.started)

			// when
			driver.press("r")

			// then
			Expect(driver.r.started).To(HaveLen(before))
			Expect(driver.view()).To(ContainSubstring("There is no interrupted crawl to resume."))
		})

		It("asks before starting over on a journal, and starts nothing on no", func() {
			// given
			open(true, true, false)
			before := len(driver.r.started)

			// when / then
			driver.press("s")
			Expect(flat(driver.view())).To(ContainSubstring("Start over, and discard what it read?"))
			driver.wait()
			driver.press("n")
			Expect(driver.r.started).To(HaveLen(before))

			driver.press("s")
			driver.wait()
			driver.press("y")
			Expect(driver.lookup("network", "snapshot")).NotTo(BeZero())
		})

		It("shows the crawl running on s, rather than starting a second one", func() {
			// given
			open(true, false, false)
			driver.press("s")
			driver.lookup("network", "snapshot")
			before := len(driver.r.started)

			// when
			driver.press("s")

			// then
			Expect(driver.r.started).To(HaveLen(before))
			Expect(driver.view()).To(ContainSubstring("Crawl: running."))
		})

		It("shows the failure of a crawl refused for want of credentials", func() {
			// given
			open(false, false, false)
			driver.press("s")

			// when
			driver.finish(failed(exitcode.Auth, "Error: not signed in to staging"), "network", "snapshot")

			// then
			Expect(driver.view()).To(ContainSubstring("taking the snapshot failed: exit 4"))
			Expect(driver.view()).To(ContainSubstring("not signed in to staging"))
		})

		It("says on the way out that a stopped snapshot can be resumed", func() {
			// given
			open(false, false, false)
			driver.press("s")

			// when
			driver.press("q")

			// then
			Expect(flat(driver.view())).To(ContainSubstring("A snapshot that is stopped can be resumed: press 9, then r."))
		})
	})

	Describe("checking", func() {
		BeforeEach(func() { open(true, false, false) })

		It("shows the findings of a check that exited 11, which is its answer and not a failure", func() {
			// given
			driver.press("c")

			// when
			driver.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings),
				Stderr: []byte("Hubs: HUB-01\nError: the check found 2 problems\n-o json gives each finding's evidence\n")},
				"network", "check")
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("RULE"))
			Expect(view).To(MatchRegexp(`no-source\s+BER-11\s+express \+1\s+no hub reaches BER-11`))
			Expect(view).To(ContainSubstring("offline-target"))
			Expect(view).To(ContainSubstring("Hubs: HUB-01"))
			Expect(view).NotTo(ContainSubstring("failed"))
			Expect(view).NotTo(ContainSubstring("Error:"), "11 is the answer here, not an error")
			Expect(view).NotTo(ContainSubstring("-o json gives"))
			Expect(driver.m.network.equivalent().line).To(Equal("fft network check"))
		})

		It("says so when there are no problems", func() {
			// given
			driver.press("c")

			// when
			driver.finish(ok(`[]`), "network", "check")

			// then
			Expect(driver.view()).To(ContainSubstring("The check found no problems."))
		})

		It("shows everything about the selected finding on enter, and goes back on esc", func() {
			// given
			driver.press("c")
			driver.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")

			// when / then
			driver.press("enter")
			Expect(driver.view()).To(ContainSubstring("no-source: BER-11"))
			Expect(driver.view()).To(ContainSubstring("Profiles: express, standard"))
			Expect(driver.view()).To(ContainSubstring("Next: fft network reach --to BER-11"))
			Expect(driver.view()).To(ContainSubstring(`connections: ["h1"]`))

			driver.press("esc")
			Expect(driver.view()).To(ContainSubstring("RULE"))
		})

		It("shows the answer of the last check only", func() {
			// given
			driver.press("c")
			first := driver.lookup("network", "check")
			driver.press("c")
			driver.finish(ok(`[]`), "network", "check")

			// when
			driver.finishID(first, Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)})

			// then
			Expect(driver.view()).To(ContainSubstring("The check found no problems."))
		})
	})

	Describe("reach", func() {
		BeforeEach(func() { open(true, false, false) })

		It("asks for a facility, offering the selected finding's, and runs reach --to it", func() {
			// given
			driver.press("c")
			driver.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")
			driver.press("down")

			// when / then
			driver.press("t")
			Expect(driver.view()).To(ContainSubstring("Which facility should the connections reach?"))
			Expect(driver.view()).To(ContainSubstring("OLD-01"))
			driver.press("enter")

			driver.finish(ok(`[{"connection":"o1","source":"HUB-01","kind":"hub","result":"excluded","entry":0,`+
				`"reason":"the target is offline","transit":{"minTransitDays":1,"maxTransitDays":2}}]`),
				"network", "reach", "--to", "OLD-01")
			Expect(driver.view()).To(MatchRegexp(`o1\s+HUB-01\s+hub\s+excluded\s+1-2d\s+the target is offline`))
			Expect(driver.m.network.equivalent().line).To(Equal("fft network reach --to OLD-01"))
		})

		It("runs nothing for an empty facility", func() {
			// given
			before := len(driver.r.started)

			// when
			driver.press("t", "enter")

			// then
			Expect(driver.r.started).To(HaveLen(before))
		})
	})

	Describe("the report", func() {
		BeforeEach(func() { open(true, false, false) })

		It("says where the report was written, and y copies that path", func() {
			// given
			driver.press("p")

			// when
			driver.finish(Result{ExitCode: 0, Stdout: []byte(`{"project":"staging"}`),
				Stderr: []byte("Report written to /cache/network/staging.report.html; open it in a browser.\n")},
				"network", "report")

			// then
			Expect(driver.view()).To(ContainSubstring("Report written to /cache/network/staging.report.html"))
			Expect(strings.Count(driver.view(), "Report written to")).To(Equal(1), "said once, not again in the notes")
			Expect(clipboard(driver.press("y"))).To(Equal("/cache/network/staging.report.html"))
		})

		It("shows the failure of a report that could not be written", func() {
			// given
			driver.press("p")

			// when
			driver.finish(failed(exitcode.General, "write /cache/x.html: permission denied"), "network", "report")

			// then
			Expect(driver.view()).To(ContainSubstring("drawing the report failed: exit 1"))
		})
	})

	Describe("the config", func() {
		It("writes one with infer when there is none", func() {
			// given
			open(true, false, false)

			driver.press("n")

			// when
			driver.finish(ok(""), "network", "infer")

			// then
			Expect(driver.view()).To(ContainSubstring("Config written to /work/fft-network.yaml"))
		})

		It("asks before infer replaces one, and passes --force on yes", func() {
			// given
			open(true, false, true)
			before := len(driver.r.started)

			// when / then
			driver.press("n")
			Expect(flat(driver.view())).To(ContainSubstring("/work/fft-network.yaml exists. Replace it"))
			Expect(driver.view()).To(ContainSubstring("runs: fft network infer --force"))
			Expect(driver.r.started).To(HaveLen(before))
			driver.wait()
			driver.press("y")

			Expect(driver.lookup("network", "infer", "--force")).NotTo(BeZero())
		})

		It("lists the problems of a config that has them, on exit 3", func() {
			// given
			open(true, false, true)

			driver.press("v")

			// when
			driver.finish(Result{ExitCode: exitcode.Config,
				Stdout: []byte(`[{"line":4,"path":"hubs[0]","message":"names nothing in the network"}]`)},
				"network", "config", "validate")

			// then
			Expect(driver.view()).To(MatchRegexp(`4\s+hubs\[0\]\s+names nothing in the network`))
			Expect(driver.view()).NotTo(ContainSubstring("failed"))
		})

		It("fails a validate that exited 3 with nothing to show", func() {
			// given
			open(true, false, true)

			driver.press("v")

			// when
			driver.finish(failed(exitcode.Config, "Error: no project is selected"), "network", "config", "validate")

			// then
			Expect(driver.view()).To(ContainSubstring("validating the config failed: exit 3"))
		})
	})

	It("leaves the cursor of the table on display alone when t asks for a facility", func() {
		// given
		open(true, false, false)
		driver.press("c")
		driver.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")
		driver.press("t")
		driver.press("enter")
		driver.finish(ok(`[
			{"connection":"c1","source":"A","kind":"x","result":"ok"},
			{"connection":"c2","source":"B","kind":"x","result":"ok"},
			{"connection":"c3","source":"C","kind":"x","result":"ok"},
			{"connection":"c4","source":"D","kind":"x","result":"ok"}]`), "network", "reach", "--to", "BER-11")

		// when / then
		driver.press("down", "down", "down")
		Expect(driver.m.network.cursor).To(Equal(3))

		// The reach table is on display, so the findings, which are not, have no say
		// in where the cursor is.
		driver.press("t")
		Expect(driver.m.network.cursor).To(Equal(3))
	})

	It("forgets what it showed when the project changes, and looks at the files again", func() {
		// given
		open(true, false, false)
		driver.press("c")
		driver.finish(Result{ExitCode: exitcode.ProblemsFound, Stdout: []byte(twoFindings)}, "network", "check")

		driver.m.s.selectProject("prod")

		// when
		driver.send(nil)

		// then
		Expect(driver.view()).NotTo(ContainSubstring("no-source"))
		Expect(driver.lookup("network", "status")).NotTo(BeZero())
	})

	It("forgets a crawl that has finished when the project changes, instead of showing it under the new project", func() {
		// given
		open(false, false, false)
		driver.press("s")

		// when / then
		driver.finish(ok(`{"path":"/cache/network/staging.snapshot.json.gz","facilities":120,"online":118,`+
			`"connections":340,"groups":2,"strategies":1,"decisionLogs":250,"orderProfiles":4,"pauses":0,"duration":"1h2m0s"}`),
			"network", "snapshot")
		Expect(driver.view()).To(MatchRegexp(`120\s+118\s+340`))

		driver.m.s.selectProject("prod")
		driver.send(nil)

		// The summary names project A's snapshot; `y` would copy that path for B.
		Expect(driver.view()).NotTo(MatchRegexp(`120\s+118\s+340`))
		Expect(driver.m.network.copyText()).NotTo(ContainSubstring("staging.snapshot"))
	})

	Describe("starting a snapshot before the screen knows whether a journal is there", func() {
		snapshotsStarted := func() int {
			count := 0
			for _, line := range driver.r.commandLines() {
				if strings.Contains(line, "network snapshot") {
					count++
				}
			}
			return count
		}

		It("does not start one before the status read has answered", func() {
			// given
			driver.press("9")

			// when
			driver.press("s")

			// then
			// A plain snapshot discards an interrupted crawl's journal, so an
			// unknown status must not be read as "there is none".
			Expect(snapshotsStarted()).To(BeZero())
			Expect(driver.view()).To(ContainSubstring("Still looking for an interrupted crawl"))
		})

		It("keeps the reason the status could not be read, and does not say it is still looking", func() {
			// given
			driver.press("9")

			// when / then
			driver.finish(failed(exitcode.Config, "Error: no project is selected"), "network", "status")
			Expect(driver.view()).To(ContainSubstring("reading where the network's files are failed: exit 3"))

			driver.press("s")

			Expect(snapshotsStarted()).To(BeZero())
			Expect(driver.view()).To(ContainSubstring("reading where the network's files are failed: exit 3"))
			Expect(driver.view()).To(ContainSubstring("ctrl+r"))
			Expect(driver.view()).NotTo(ContainSubstring("Still looking"))
		})

		It("does not start one right after a project switch, until the files are looked at again", func() {
			// given
			open(false, true, false)
			driver.m.s.selectProject("prod")
			driver.send(nil)

			// when
			driver.press("s")

			// then
			Expect(snapshotsStarted()).To(BeZero())
		})
	})
})
