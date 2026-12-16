package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// sent sends op's form as it stands and returns the run it started, answering yes
// if the screen asks.
func (h *harness) sent(operation Operation, fill ...string) RunID {
	GinkgoHelper()
	h.request(operation)
	for i, value := range fill {
		h.fill(i, value)
	}
	h.press("s")
	if h.m.request.dialog != nil {
		h.wait()
		h.press("y")
	}
	Expect(h.m.current).To(Equal(tabResponse))
	return RunID(len(h.r.started))
}

// wrote is the file at path, relative to the harness's temporary directory.
func (h *harness) wrote(name string) string {
	GinkgoHelper()
	raw, err := os.ReadFile(filepath.Join(h.tmp, name))
	Expect(err).NotTo(HaveOccurred())
	return string(raw)
}

// saveAs answers the save prompt with path.
func (h *harness) saveAs(path string) {
	GinkgoHelper()
	h.press("s")
	Expect(h.view()).To(ContainSubstring("Save the response body to:"))
	in := h.m.response.dialog.(*inputDialog)
	in.input.SetValue(path)
	h.press("enter")
}

var _ = Describe("the Response screen", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
	})

	It("says there is nothing to show before anything was sent", func() {
		// when
		driver.press("4")

		// then
		Expect(driver.view()).To(ContainSubstring("Nothing has been sent yet."))
	})

	Describe("while the request runs", func() {
		var id RunID

		BeforeEach(func() {
			id = driver.sent(opGetPickJob, "pj-1")
			driver.send(runEventMsg{ID: id, State: RunRunning, At: driver.now})
			driver.now = driver.now.Add(1500 * time.Millisecond)
		})

		It("says it is running, and for how long", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("running 1.5s"))
			Expect(view).To(ContainSubstring("$ fft picking get-pick-job --pick-job-id pj-1"))
			Expect(view).To(ContainSubstring("c cancel"))
		})

		It("cancels it with c", func() {
			// when
			driver.press("c")

			// then
			Expect(driver.r.cancelled).To(Equal([]RunID{id}))
			Expect(driver.view()).To(ContainSubstring("Cancelling"))
		})

		It("shows how it ended once it has", func() {
			// when
			driver.finishID(id, Result{ExitCode: exitcode.Interrupted})

			// then
			Expect(driver.view()).To(ContainSubstring("exit 130 (interrupted)"))
			Expect(driver.view()).To(ContainSubstring("no HTTP response"))
		})

		It("says the cancel stopped it, once it has ended so", func() {
			// given
			driver.press("c")

			// when
			driver.finishID(id, Result{ExitCode: exitcode.Interrupted})

			// then
			Expect(driver.view()).To(ContainSubstring("Cancelled. A write that had already reached the tenant may still have landed."))
			Expect(driver.view()).NotTo(ContainSubstring("Cancelling"))
		})

		It("knows what the cancel did before anything is drawn", func() {
			// given
			driver.press("c")

			// when
			driver.finishID(id, Result{ExitCode: exitcode.Interrupted})

			// then
			Expect(driver.m.response.notice).To(HavePrefix("Cancelled."))
			Expect(driver.m.response.cancelled).To(BeFalse())
		})

		It("says when the run finished before the cancel reached it", func() {
			// given
			driver.press("c")

			// when
			driver.finishID(id, Result{ExitCode: exitcode.OK, Status: 200, Stdout: []byte(`{}`)})

			// then
			Expect(driver.view()).To(ContainSubstring("exit 0 (success) · HTTP 200"))
			Expect(driver.view()).To(ContainSubstring("It finished before the cancel reached it"))
		})
	})

	Describe("a finished response", func() {
		var id RunID

		BeforeEach(func() {
			id = driver.sent(opListFacilities)
			driver.finishID(id, Result{
				ExitCode: exitcode.OK,
				Status:   200,
				Duration: 132 * time.Millisecond,
				Stdout:   []byte(`[{"id":"f-1","name":"Berlin\u001b[2J"}]`),
				Stderr:   []byte("Total: 1\n\x1b]52;c;cGF5bG9hZA==\a"),
				Project:  "staging",
			})
		})

		It("heads it with the exit code and what it means, the HTTP status and the time", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("exit 0 (success) · HTTP 200 · 132ms · staging"))
		})

		It("shows the JSON indented", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("[JSON]"))
			Expect(view).To(MatchRegexp(`\[\s*\n\s+\{\s*\n\s+"id": "f-1",`))
		})

		It("draws nothing the tenant sent as a terminal instruction", func() {
			// when / then
			content := driver.m.View().Content
			Expect(content).NotTo(ContainSubstring("\x1b[2J"))

			driver.press("right", "right")
			content = driver.m.View().Content
			Expect(driver.view()).To(ContainSubstring("[Stderr]"))
			Expect(driver.view()).To(ContainSubstring("Total: 1"))
			Expect(content).NotTo(ContainSubstring("\x1b]52"))
			Expect(content).NotTo(ContainSubstring("\a"))
		})

		It("offers the table of a command that prints one", func() {
			// when
			driver.press("right")

			// then
			Expect(driver.view()).To(ContainSubstring("[Table]"))
			Expect(driver.view()).To(ContainSubstring(`TABLE OF [{"id":"f-1"`))
		})

		It("falls back to the JSON once the table has gone with the request, without forgetting the choice by drawing", func() {
			// given
			driver.press("right")

			// when / then
			delete(driver.m.s.requests, id)

			Expect(driver.view()).To(ContainSubstring("[JSON]"))
			Expect(driver.m.response.tab).To(Equal(tabTable), "drawing the screen changed what it shows next")
			driver.press("right")
			Expect(driver.view()).To(ContainSubstring("[Stderr]"))
		})

		It("offers no table for a command without one", func() {
			// given
			other := driver.sent(opGetPickJob, "pj-1")

			// when / then
			driver.finishID(other, ok(`{"id":"pj-1"}`))

			Expect(driver.view()).NotTo(ContainSubstring("Table"))
			driver.press("right")
			Expect(driver.view()).To(ContainSubstring("[Stderr]"))
			Expect(driver.view()).To(ContainSubstring("The command said nothing on stderr."))
		})

		It("shows the command it ran, to copy", func() {
			// when / then
			Expect(driver.view()).To(ContainSubstring("$ fft facility list --project staging"))
			Expect(clipboard(driver.press("y"))).To(Equal("fft facility list --project staging"))
		})

		It("goes back to the request with esc", func() {
			// when
			driver.press("esc")

			// then
			Expect(driver.m.current).To(Equal(tabRequest))
			Expect(driver.view()).To(ContainSubstring("Search facilities"))
		})

		Describe("sending it again", func() {
			It("sends the same command line to the project it went to, and shows the new response", func() {
				// when
				driver.press("r")
				again := driver.last()

				// then
				Expect(again.Args).To(Equal([]string{"facility", "list"}))
				Expect(again.Project).To(Equal("staging"))
				Expect(driver.m.response.id).To(Equal(RunID(len(driver.r.started))))
				Expect(driver.view()).To(ContainSubstring("$ fft facility list --project staging"))
			})

			It("still goes there after the UI has switched project", func() {
				// given
				driver.m.projects.selectProject("prod")

				// when
				driver.press("r")

				// then
				Expect(driver.last().Project).To(Equal("staging"))
			})

			It("asks first when it is a write, and sends the same body", func() {
				// given
				driver.request(opAddPickJob)
				driver.m.request.body = []byte(`{"pickLineItems":[1]}`)
				driver.press("s")
				driver.wait()
				driver.press("y")
				write := RunID(len(driver.r.started))
				driver.finishID(write, Result{ExitCode: exitcode.OK, Project: "staging"})

				startedBefore := len(driver.r.started)

				// when / then
				driver.press("r")
				Expect(driver.r.started).To(HaveLen(startedBefore))
				Expect(driver.view()).To(ContainSubstring("Send Create a pick job to staging again?"))

				driver.press("y")
				Expect(driver.r.started).To(HaveLen(startedBefore), "a y pressed straight after r answered the question")
				driver.wait()
				driver.press("y")
				Expect(driver.r.started).To(HaveLen(startedBefore + 1))
				Expect(string(driver.last().Stdin)).To(Equal(`{"pickLineItems":[1]}`))
				Expect(driver.last().Args).To(Equal([]string{"picking", "add-pick-job", "--file", "-"}))
			})

			It("sends a command that asks its own question without asking first, and with no --yes", func() {
				// given
				del := driver.sent(opDeleteFacility, "BER-01")
				driver.finishID(del, Result{ExitCode: exitcode.OK, Project: "staging"})

				// when
				driver.press("r")

				// then
				Expect(driver.m.owner()).To(Equal(ownerScreen))
				Expect(driver.last().Args).To(Equal([]string{"facility", "delete", "BER-01"}))
				Expect(driver.last().Project).To(Equal("staging"))
			})

			It("is not offered for a run the Request screen did not send", func() {
				// when / then
				// Newest first: the one below the request is the credential check.
				driver.press("1", "i", "down", "enter")
				Expect(driver.m.current).To(Equal(tabResponse))
				Expect(driver.view()).NotTo(ContainSubstring("r send again"))

				startedBefore := len(driver.r.started)
				driver.press("r")
				Expect(driver.r.started).To(HaveLen(startedBefore))
				Expect(driver.view()).To(ContainSubstring("Only a request sent from the Request screen can be sent again"))
			})
		})

		Describe("saving the body", func() {
			BeforeEach(func() {
				// A relative name is relative to where fft was started.
				GinkgoT().Chdir(driver.tmp)
			})

			It("proposes a name, and writes the body privately", func() {
				// given
				// Named after the run, whose number counts every command the UI started.
				name := fmt.Sprintf("response-%d.json", driver.m.response.id)

				// when / then
				driver.press("s")
				Expect(driver.view()).To(ContainSubstring("> " + name))
				driver.press("enter")

				Expect(driver.wrote(name)).To(Equal(`[{"id":"f-1","name":"Berlin\u001b[2J"}]`))
				info, err := os.Stat(filepath.Join(driver.tmp, name))
				Expect(err).NotTo(HaveOccurred())
				// Windows carries no Unix mode bits and reports 0666 for any writable file.
				if runtime.GOOS != "windows" {
					Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
				}
				Expect(driver.view()).To(ContainSubstring("Saved 39 bytes to "))
			})

			It("asks before it replaces a file, and leaves it alone on no", func() {
				// given
				Expect(os.WriteFile(filepath.Join(driver.tmp, "out.json"), []byte("keep"), 0o600)).To(Succeed())

				// when / then
				driver.saveAs("out.json")
				Expect(driver.view()).To(ContainSubstring("out.json?"))
				driver.wait()
				driver.press("n")
				Expect(driver.wrote("out.json")).To(Equal("keep"))

				driver.saveAs("out.json")
				driver.wait()
				driver.press("y")
				Expect(driver.wrote("out.json")).To(HavePrefix(`[{"id":"f-1"`))
			})

			It("replaces a link rather than writing through it", func() {
				// given
				target := filepath.Join(driver.tmp, "elsewhere.txt")
				Expect(os.WriteFile(target, []byte("untouched"), 0o600)).To(Succeed())
				Expect(os.Symlink(target, filepath.Join(driver.tmp, "link.json"))).To(Succeed())

				// when
				driver.saveAs("link.json")

				// then
				Expect(driver.view()).To(ContainSubstring("is not a plain file"))
				Expect(driver.wrote("elsewhere.txt")).To(Equal("untouched"))
			})

			It("refuses a directory it would have to create", func() {
				// when
				driver.saveAs("missing/out.json")

				// then
				Expect(driver.view()).To(ContainSubstring("the directory must already exist"))
				Expect(filepath.Join(driver.tmp, "missing")).NotTo(BeADirectory())
			})

			It("refuses a directory in place of the file", func() {
				// given
				Expect(os.Mkdir(filepath.Join(driver.tmp, "dir.json"), 0o700)).To(Succeed())

				// when
				driver.saveAs("dir.json")

				// then
				Expect(driver.view()).To(ContainSubstring("is not a plain file"))
			})

			It("does nothing when the prompt is cancelled", func() {
				// when
				driver.press("s", "esc")

				// then
				Expect(driver.files()).To(BeEmpty())
			})
		})
	})

	Describe("a response it cannot show whole", func() {
		It("says the response was cut short, and will not save it", func() {
			// given
			id := driver.sent(opGetPickJob, "pj-1")

			// when / then
			// Cut off, it is no longer JSON, and a raw escape in it is not escaped.
			driver.finishID(id, Result{ExitCode: exitcode.OK, Stdout: []byte("{\"id\":\"pj-1\",\"note\":\"\x1b[2Jxx"), StdoutTruncated: true})

			Expect(driver.view()).To(ContainSubstring("Only the first 27 bytes of the response is shown"))
			Expect(driver.view()).To(ContainSubstring(`{"id":"pj-1","note":"[2Jxx`))
			Expect(driver.m.View().Content).NotTo(ContainSubstring("\x1b[2J"))
			driver.press("s")
			Expect(driver.m.response.dialog).To(BeNil())
			Expect(driver.view()).To(ContainSubstring("too large to keep whole"))
		})

		It("says a long stderr was cut short", func() {
			// given
			id := driver.sent(opGetPickJob, "pj-1")

			// when
			driver.finishID(id, Result{ExitCode: exitcode.General, Stderr: []byte("Error: …"), StderrTruncated: true})

			// then
			Expect(driver.view()).To(ContainSubstring("Stderr was too long to keep whole"))
		})

		It("describes a binary body rather than drawing it", func() {
			// given
			id := driver.sent(opGetPickJob, "pj-1")

			// when
			driver.finishID(id, ok("%PDF-1.7\x00\x01\x02"))

			// then
			Expect(driver.view()).To(ContainSubstring("The response is 11 bytes of binary data"))
			Expect(driver.m.View().Content).NotTo(ContainSubstring("\x00"))
		})

		It("says an older response is no longer held, once the session's budget is spent", func() {
			// given
			first := driver.sent(opGetPickJob, "pj-1")
			driver.finishID(first, ok(`{"id":"pj-1"}`))
			second := driver.sent(opGetPickJob, "pj-2")
			driver.finishID(second, ok(strings.Repeat(" ", keptOutputBytes)))

			// when / then
			driver.m.openResponse(first)
			Expect(driver.view()).To(ContainSubstring("This response is no longer held in memory"))
			driver.press("s")
			Expect(driver.m.response.dialog).To(BeNil())
		})
	})

	It("falls back to the JSON when the request behind the table is no longer kept", func() {
		// given
		id := driver.sent(opListFacilities)
		driver.finishID(id, ok(`[]`))

		// when / then
		driver.press("right")
		Expect(driver.view()).To(ContainSubstring("[Table]"))

		delete(driver.m.s.requests, id)
		Expect(driver.view()).To(ContainSubstring("[JSON]"))
	})

	It("says so when the run on display is no longer kept at all", func() {
		// given
		id := driver.sent(opListFacilities)
		driver.finishID(id, ok(`[]`))

		// when
		delete(driver.m.s.runs.byID, id)

		// then
		Expect(driver.view()).To(ContainSubstring("That run is no longer kept"))
	})

	Describe("from the command panel", func() {
		It("opens the response of the selected run, and closes the panel", func() {
			// given
			driver.press("i")

			// when
			driver.press("down", "enter")

			// then
			Expect(driver.m.showPanel).To(BeFalse())
			Expect(driver.m.current).To(Equal(tabResponse))
			Expect(driver.view()).To(ContainSubstring("$ fft project list"))
			Expect(driver.view()).To(ContainSubstring("exit 0 (success)"))
		})
	})
})

var _ = Describe("the session's hold on output", func() {
	It("lets the oldest outputs go first, and keeps the newest within the budget", func() {
		// given
		runs := newRunList()
		for id := RunID(1); id <= 3; id++ {
			runs.add(id, shellCommand{}, time.Time{})
			runs.update(RunEvent{ID: id, State: RunDone, Result: Result{Stdout: make([]byte, 40)}})
		}

		// when
		runs.shed(100)

		// then
		Expect(runs.byID[1].dropped).To(BeTrue())
		Expect(runs.byID[1].result.Stdout).To(BeNil())
		Expect(runs.byID[2].dropped).To(BeFalse())
		Expect(runs.byID[3].result.Stdout).To(HaveLen(40))
	})

	It("keeps a run's exit code when it lets its output go", func() {
		// given
		runs := newRunList()
		runs.add(1, shellCommand{}, time.Time{})
		runs.update(RunEvent{ID: 1, State: RunDone, Result: Result{ExitCode: exitcode.Conflict, Stderr: []byte("409")}})

		// when
		runs.shed(1)

		// then
		Expect(runs.byID[1].result.ExitCode).To(Equal(exitcode.Conflict))
	})
})
