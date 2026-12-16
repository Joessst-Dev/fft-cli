package tui

import (
	"errors"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/history"
)

// fakeHistory answers reads with what a spec put in it, and counts them. It is
// read from the goroutine a command runs on.
type fakeHistory struct {
	mu      sync.Mutex
	entries []history.Entry
	off     string
	err     error
	reads   int

	// panics has the next read panic with this value, once.
	panics any
}

func (f *fakeHistory) Read() (HistorySnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.reads++
	if panicValue := f.panics; panicValue != nil {
		f.panics = nil
		panic(panicValue)
	}
	return HistorySnapshot{Entries: append([]history.Entry(nil), f.entries...), Off: f.off}, f.err
}

func (f *fakeHistory) readCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reads
}

func (f *fakeHistory) add(entries ...history.Entry) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.entries = append(f.entries, entries...)
}

// historyCatalog is the fake catalog, and an operation only `fft api` sends.
type historyCatalog struct{ fakeCatalog }

func (c historyCatalog) Groups() []OperationGroup {
	return append(c.fakeCatalog.Groups(),
		OperationGroup{Tag: "Picking (API)", Operations: []Operation{opAPIGetPickJobs}})
}

var sentAt = time.Date(2026, 7, 12, 11, 0, 0, 0, time.UTC)

// entry is a recorded request, sent minutes after sentAt.
func entry(minutes int, project, operationID, command string, args ...string) history.Entry {
	return history.Entry{
		V: history.Version, TS: sentAt.Add(time.Duration(minutes) * time.Minute), Source: history.SourceCLI,
		Project: project, OperationID: operationID, Command: command, Args: args, Status: 200, DurationMS: 120,
	}
}

var _ = Describe("the History screen", func() {
	var (
		driver *harness
		source *fakeHistory
	)

	BeforeEach(func() {
		source = &fakeHistory{entries: []history.Entry{
			entry(1, "staging", "searchFacility", "fft facility list", "--status=ONLINE"),
			entry(2, "prod", "deleteFacility", "fft facility delete", "BER-02"),
			entry(3, "staging", "getPickJob", "fft picking get-pick-job", "--pick-job-id=pj-1"),
			entry(4, "staging", "searchFacility", "fft facility list", "--size=50"),
		}}
		driver = newHarness(Options{Catalog: historyCatalog{}, History: source})
		driver.loaded(twoProjects, validToken)
	})

	// show goes to the History screen, and lets its read answer.
	show := func() {
		GinkgoHelper()
		driver.pump(driver.press("6"))
	}

	It("is read when it is first shown, and not again until something ran", func() {
		// when / then
		Expect(source.readCount()).To(BeZero())
		show()
		Expect(source.readCount()).To(Equal(1))

		driver.pump(driver.press("1"))
		driver.pump(driver.press("6"))
		Expect(source.readCount()).To(Equal(1), "nothing ran, so nothing can have been recorded")
		Expect(driver.r.started).To(HaveLen(2), "the history is read from the file, not through a command")
	})

	It("lists the current project's requests, newest first", func() {
		// when
		show()
		view := driver.view()

		// then
		Expect(view).To(ContainSubstring("History · recent requests  on staging"))
		Expect(view).To(MatchRegexp(`WHEN\s+OPERATION\s+STATUS\s+EXIT\s+TOOK\s+COMMAND`))
		Expect(view).To(MatchRegexp(`(?s)> .*searchFacility\s+200\s+0\s+120ms\s+fft facility list --size=50.*` +
			`getPickJob.*searchFacility.*--status=ONLINE`))
		Expect(view).NotTo(ContainSubstring("deleteFacility"), "sent to prod")
		Expect(view).To(ContainSubstring("$ fft history list --project staging"))
	})

	It("lists the operations used most with t, and back", func() {
		// given
		show()

		// when / then
		driver.press("t")
		view := driver.view()
		Expect(view).To(ContainSubstring("History · most used operations"))
		Expect(view).To(MatchRegexp(`(?s)USES\s+LAST USED\s+OPERATION\s+COMMAND.*> 2\s.*searchFacility.*1\s.*getPickJob`))
		Expect(view).To(ContainSubstring("$ fft history top --project staging"))

		driver.press("t")
		Expect(driver.view()).To(ContainSubstring("History · recent requests"))
	})

	It("is read again once a recorded run has finished, while it is on display", func() {
		// given
		show()
		source.add(entry(5, "staging", "getPickJob", "fft picking get-pick-job", "--pick-job-id=pj-2"))
		driver.send(driver.m.projects.reload())

		// when
		driver.pump(driver.finish(Result{Stdout: []byte(twoProjects), Recorded: true}, "project", "list"))

		// then
		Expect(driver.view()).To(ContainSubstring("--pick-job-id=pj-2"))
		Expect(source.readCount()).To(Equal(2))
	})

	It("is not read again after a run that was not recorded", func() {
		// given
		show()
		driver.send(driver.m.projects.reload())

		// when
		driver.pump(driver.finish(ok(twoProjects), "project", "list"))

		// then
		Expect(source.readCount()).To(Equal(1))
	})

	It("is read again with ctrl+r", func() {
		// given
		show()

		// when
		driver.pump(driver.press("ctrl+r"))

		// then
		Expect(source.readCount()).To(Equal(2))
	})

	It("follows the project switched to", func() {
		// given
		show()
		driver.m.projects.selectProject("prod")

		// when
		driver.pump(driver.press("6"))

		// then
		Expect(driver.view()).To(ContainSubstring("deleteFacility"))
		Expect(driver.view()).NotTo(ContainSubstring("searchFacility"))
	})

	It("says so when the project has no requests yet", func() {
		// given
		source.entries = nil

		// when
		show()

		// then
		Expect(driver.view()).To(ContainSubstring("No requests have been recorded for this project yet."))
	})

	Describe("with no current project", func() {
		const noneActive = `[{"name":"staging","active":false},{"name":"prod","active":false}]`

		BeforeEach(func() {
			driver = newHarness(Options{Catalog: historyCatalog{}, History: source})
			driver.loaded(noneActive, `{}`)
		})

		It("lists every project's requests, and says so", func() {
			// when
			show()

			// then
			Expect(driver.view()).To(ContainSubstring("History · recent requests  on every project"))
			Expect(driver.view()).To(ContainSubstring("deleteFacility"))
			Expect(driver.view()).To(ContainSubstring("--status=ONLINE"))
		})

		It("says the operations used most are counted per project, rather than that none were sent", func() {
			// given
			show()

			// when
			driver.press("t")

			// then
			Expect(driver.view()).NotTo(ContainSubstring("for this project"))
			Expect(driver.view()).To(ContainSubstring("counted per project, and no project is selected"))
		})

		It("says none were recorded at all when there are none", func() {
			// given
			source.entries = nil

			// when
			show()

			// then
			Expect(driver.view()).To(ContainSubstring("No requests have been recorded yet."))
			Expect(driver.view()).NotTo(ContainSubstring("for this project"))
		})
	})

	Describe("when history is off", func() {
		BeforeEach(func() {
			source.off = "FFT_HISTORY is off"
		})

		It("says it is off, rather than looking like nothing was sent", func() {
			// given
			source.entries = nil

			// when
			show()

			// then
			Expect(driver.view()).To(ContainSubstring("Requests are not being recorded: FFT_HISTORY is off."))
			Expect(driver.view()).To(ContainSubstring("this is not a sign that nothing was sent"))
			Expect(driver.view()).NotTo(ContainSubstring("No requests have been recorded"))
		})

		It("still shows what was recorded before", func() {
			// when
			show()

			// then
			Expect(driver.view()).To(ContainSubstring("Requests are not being recorded: FFT_HISTORY is off."))
			Expect(driver.view()).To(ContainSubstring("--status=ONLINE"))
		})
	})

	It("says a history it cannot read failed", func() {
		// given
		source.err = errors.New("read history.jsonl: permission denied")

		// when / then
		show()
		Expect(driver.view()).To(ContainSubstring("reading the history failed"))
		Expect(driver.view()).To(ContainSubstring("permission denied"))
		Expect(driver.view()).NotTo(ContainSubstring("Reading the history…"))

		source.mu.Lock()
		source.err = nil
		source.mu.Unlock()
		driver.pump(driver.press("ctrl+r"))
		Expect(source.readCount()).To(Equal(2), "a failed read is tried again")
		Expect(driver.view()).NotTo(ContainSubstring("reading the history failed"))
		Expect(driver.view()).To(ContainSubstring("--size=50"))
	})

	It("says a read that panicked failed, and reads again", func() {
		// given
		source.panics = "index out of range"

		// when / then
		show()
		Expect(driver.view()).To(ContainSubstring("reading the history failed"))
		Expect(driver.view()).To(ContainSubstring("index out of range"))

		driver.pump(driver.press("ctrl+r"))
		Expect(source.readCount()).To(Equal(2))
		Expect(driver.view()).To(ContainSubstring("--size=50"))
	})

	It("says there is none without a history to read", func() {
		// given
		driver = newHarness(Options{Catalog: historyCatalog{}})
		driver.loaded(twoProjects, validToken)

		// when
		driver.pump(driver.press("6"))

		// then
		Expect(driver.view()).To(ContainSubstring("The request history is not available here."))
	})

	Describe("enter", func() {
		// reopen has e be the one recorded request, and opens it.
		reopen := func(recorded history.Entry) {
			GinkgoHelper()
			source.entries = []history.Entry{recorded}
			show()
			driver.pump(driver.press("ctrl+r"))
			driver.press("enter")
			Expect(driver.m.current).To(Equal(tabRequest))
		}

		// field is what the Request form holds for label.
		field := func(label string) *requestField {
			GinkgoHelper()
			for _, field := range driver.m.request.fields {
				if field.label() == label {
					return field
				}
			}
			Fail("the form has no field " + label)
			return nil
		}

		It("fills in the form the way the request was sent, and sends nothing", func() {
			// when
			reopen(entry(1, "staging", "searchFacility", "fft facility list",
				"--all", "--size=50", "--status=ONLINE", "--status=OFFLINE"))

			// then
			Expect(driver.m.request.op.ID).To(Equal("searchFacility"))
			Expect(field("--status").value()).To(Equal("ONLINE,OFFLINE"))
			Expect(field("--size").value()).To(Equal("50"))
			Expect(field("--all").switched).To(Equal(switchOn))
			Expect(driver.m.request.args()).To(Equal([]string{
				"facility", "list", "--status", "ONLINE", "--status", "OFFLINE", "--size", "50", "--all",
			}))
			Expect(driver.view()).To(ContainSubstring("Filled in from the request of"))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("facility")))
		})

		It("fills in an argument that starts with a dash, sent after the flags", func() {
			// when
			reopen(entry(1, "staging", "deleteFacility", "fft facility delete", "--", "--BER-01"))

			// then
			Expect(field("<id>").value()).To(Equal("--BER-01"))
			Expect(driver.m.request.args()).To(Equal([]string{"facility", "delete", "--", "--BER-01"}))
			Expect(driver.view()).NotTo(ContainSubstring("Not part of this form"))
		})

		It("fills in an on/off flag given as off", func() {
			// when
			reopen(entry(1, "staging", "searchFacility", "fft facility list", "--all=false"))

			// then
			Expect(field("--all").switched).To(Equal(switchOff))
		})

		It("replaces a form it filled in without asking, until the user changes it", func() {
			// given
			reopen(entry(1, "staging", "searchFacility", "fft facility list", "--size=50"))
			driver.press("6")

			// when / then
			reopen(entry(1, "staging", "deleteFacility", "fft facility delete", "BER-01"))
			Expect(field("<id>").value()).To(Equal("BER-01"))

			driver.fill(0, "-02")
			driver.press("6", "enter")
			Expect(driver.m.current).To(Equal(tabHistory))
			Expect(driver.view()).To(ContainSubstring("Replace the Request form for Delete a facility?"))
		})

		It("keeps the pairs history kept, and names the ones it did not", func() {
			// when
			reopen(entry(1, "staging", "getPickJobs", "fft api",
				"getPickJobs", "--header=Authorization: <redacted>",
				"--query=status=OPEN", "--query=apiKey=<redacted>", "--query=size=5"))

			// then
			Expect(field("--header").value()).To(BeEmpty())
			Expect(field("--query").value()).To(Equal("status=OPEN,size=5"))
			Expect(driver.view()).NotTo(ContainSubstring("<redacted>"))
			Expect(driver.view()).To(ContainSubstring("History keeps no value for the Authorization pair of --header " +
				"and the apiKey pair of --query, so they are not filled in."))
		})

		It("withholds a person's data the way history recorded it", func() {
			// given
			recorded := history.Args([]string{"getPickJobs"}, []string{"--query=email=jane@example.com", "--query=status=OPEN"})

			// when
			reopen(entry(1, "staging", "getPickJobs", "fft api", recorded...))

			// then
			Expect(field("--query").value()).To(Equal("status=OPEN"))
			Expect(driver.view()).NotTo(ContainSubstring("jane@example.com"))
			Expect(driver.view()).To(ContainSubstring("History keeps no value for the email pair of --query"))
		})

		It("keeps the values of a list history kept, and says one was not", func() {
			// when
			reopen(entry(1, "staging", "searchFacility", "fft facility list",
				"--status=ONLINE", "--status=<redacted>"))

			// then
			Expect(field("--status").value()).To(Equal("ONLINE"))
			Expect(driver.view()).To(ContainSubstring("History keeps no value for a value of --status, so it is not filled in."))
		})

		It("leaves a redacted argument empty", func() {
			// when
			reopen(entry(1, "staging", "deleteFacility", "fft facility delete", history.Redacted))

			// then
			Expect(field("<id>").value()).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("History keeps no value for <id>, so it is not filled in."))
		})

		It("names a redacted pair only by what the file says, made safe to draw", func() {
			// when
			reopen(entry(1, "staging", "getPickJobs", "fft api", "getPickJobs", "--query=a\u001b[2Jb=<redacted>"))

			// then
			Expect(driver.view()).To(ContainSubstring("History keeps no value for the a"))
			Expect(driver.m.View().Content).NotTo(ContainSubstring("\u001b[2J"), "the view is drawn raw")
		})

		It("says the body was not kept, and what the form has no field for", func() {
			// when
			reopen(entry(1, "staging", "addPickJob", "fft picking add-pick-job", "--file=-", "--debug"))

			// then
			Expect(driver.m.request.body).To(BeNil())
			Expect(driver.view()).To(ContainSubstring("History keeps no request bodies: press e to write it again."))
			Expect(driver.view()).To(ContainSubstring("Not part of this form, so not carried over: --debug."))
		})

		It("opens the form of the other hand-written command the request was sent through", func() {
			// when
			reopen(entry(1, "staging", "searchFacility", "fft facility search", "--file=-", "--max-items=40", "--all"))

			// then
			Expect(driver.m.request.op.ID).To(Equal("searchFacility"))
			Expect(driver.m.request.op.Command.Path).To(Equal([]string{"facility", "search"}))
			Expect(field("--max-items").value()).To(Equal("40"))
			Expect(field("--all").switched).To(Equal(switchOn))
			Expect(driver.view()).To(ContainSubstring("Filled in from the request of"))
			Expect(driver.view()).NotTo(ContainSubstring("whose flags this form does not have"))
			Expect(driver.view()).NotTo(ContainSubstring("Not part of this form"))
			Expect(driver.view()).To(ContainSubstring("History keeps no request bodies"))
		})

		It("sends the reopened twin through its own command", func() {
			// given
			reopen(entry(1, "staging", "searchFacility", "fft facility search", "--max-items=40"))
			driver.press("e")
			driver.editorExits([]byte(`{"query":{}}`), nil)

			// when
			driver.press("s")

			// then
			Expect(driver.last().Args).To(Equal([]string{"facility", "search", "--max-items", "40", "--file", "-"}))
		})

		It("opens the fft api form for a request sent through fft api", func() {
			// when
			reopen(entry(1, "staging", "searchFacility", "fft api", "searchFacility", "--param=x=1"))

			// then
			Expect(driver.m.request.op.ID).To(Equal("searchFacility"))
			Expect(driver.m.request.args()).To(Equal([]string{"api", "searchFacility", "--param", "x=1"}))
			Expect(driver.view()).NotTo(ContainSubstring("whose flags this form does not have"))
		})

		It("opens the fft api form for an operation id fft api was given with spaces around it", func() {
			// when
			reopen(entry(1, "staging", "searchFacility", "fft api", " searchFacility\t", "--param=x=1"))

			// then
			Expect(driver.m.request.args()).To(Equal([]string{"api", "searchFacility", "--param", "x=1"}))
			Expect(driver.view()).NotTo(ContainSubstring("whose flags this form does not have"))
		})

		It("opens an empty form for a request sent through a command this fft does not have", func() {
			// when
			reopen(entry(1, "staging", "searchFacility", "fft facility find", "--size=5"))

			// then
			Expect(driver.m.request.op.ID).To(Equal("searchFacility"))
			Expect(driver.m.request.args()).To(Equal([]string{"facility", "list"}))
			Expect(field("--size").value()).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("was sent as 'fft facility find', whose flags this form does not have"))
		})

		// Rows, newest first: searchFacility --size=50, getPickJob, searchFacility
		// --status=ONLINE. The cursor goes to the last of them, which shares its
		// operation with the first.
		DescribeTable("opens the request the cursor was on, after the history was read again",
			func(arrived []history.Entry) {
				// given
				show()
				driver.press("down", "down")
				source.add(arrived...)

				// when / then
				driver.pump(driver.press("ctrl+r"))
				Expect(source.readCount()).To(Equal(2))

				driver.press("enter")
				Expect(driver.m.request.op.ID).To(Equal("searchFacility"))
				Expect(field("--status").value()).To(Equal("ONLINE"))
				Expect(field("--size").value()).To(BeEmpty(), "the newer request of the same operation was opened")
			},
			Entry("with nothing new", nil),
			Entry("with a newer request of the same operation",
				[]history.Entry{entry(5, "staging", "searchFacility", "fft facility list", "--size=5")}),
			Entry("with a newer request of another operation",
				[]history.Entry{entry(5, "staging", "getPickJob", "fft picking get-pick-job", "--pick-job-id=pj-3")}),
		)

		It("stays on the operation used most it was on, after the history was read again", func() {
			// given
			show()
			driver.press("t", "down")
			source.add(entry(5, "staging", "addPickJob", "fft picking add-pick-job"),
				entry(6, "staging", "addPickJob", "fft picking add-pick-job"),
				entry(7, "staging", "addPickJob", "fft picking add-pick-job"))
			driver.pump(driver.press("ctrl+r"))

			// when
			driver.press("enter")

			// then
			Expect(driver.m.request.op.ID).To(Equal("getPickJob"))
		})

		It("opens the last request of an operation used most", func() {
			// given
			show()

			// when
			driver.press("t", "enter")

			// then
			Expect(driver.m.request.op.ID).To(Equal("searchFacility"))
			Expect(field("--size").value()).To(Equal("50"))
		})

		It("says so for an operation this fft does not know", func() {
			// given
			source.entries = []history.Entry{entry(1, "staging", "getGone", "fft api", "getGone")}
			show()

			// when
			driver.press("enter")

			// then
			Expect(driver.m.current).To(Equal(tabHistory))
			Expect(driver.view()).To(ContainSubstring("This fft has no operation getGone"))
		})

		Describe("over a form holding work that was not sent", func() {
			BeforeEach(func() {
				driver.request(opGetPickJob)
				driver.fill(0, "pj-9")
				source.entries = []history.Entry{entry(1, "staging", "searchFacility", "fft facility list", "--size=50")}
				show()
				driver.press("enter")
			})

			It("asks first, and keeps the form on no", func() {
				// when / then
				Expect(driver.m.current).To(Equal(tabHistory))
				Expect(driver.view()).To(ContainSubstring("Replace the Request form for Get a pick job?"))
				Expect(driver.view()).To(ContainSubstring("It holds 1 filled-in field that you have not sent."))

				driver.wait()
				driver.press("n")
				Expect(driver.m.request.op.ID).To(Equal("getPickJob"))
				Expect(field("--pick-job-id").value()).To(Equal("pj-9"))
			})

			It("replaces it on yes", func() {
				// given
				driver.wait()

				// when
				driver.press("y")

				// then
				Expect(driver.m.current).To(Equal(tabRequest))
				Expect(driver.m.request.op.ID).To(Equal("searchFacility"))
			})
		})
	})

	Describe("c", func() {
		BeforeEach(func() {
			show()
			driver.press("c")
		})

		It("clears through fft history clear, whose question is the one asked", func() {
			// when / then
			id := driver.lookup("history", "clear")
			Expect(driver.m.owner()).To(Equal(ownerScreen), "the command asks, not the screen")
			Expect(driver.view()).To(ContainSubstring("Clearing the history…"))

			questionID := driver.ask(id, "Delete the whole request history?", "")
			Expect(driver.view()).To(ContainSubstring("Delete the whole request history?"))
			driver.wait()
			driver.press("y")
			Expect(driver.r.answers).To(ConsistOf(answer{run: id, question: questionID, yes: true}))

			source.entries = nil
			driver.pump(driver.finishID(id, Result{ExitCode: exitcode.OK, Stderr: []byte("Cleared 4 entries from the request history.\n")}))
			Expect(driver.view()).To(ContainSubstring("Cleared 4 entries from the request history."))
			Expect(driver.view()).To(ContainSubstring("No requests have been recorded"))
			Expect(source.readCount()).To(Equal(2))
		})

		It("says nothing was cleared when the answer was no", func() {
			// given
			id := driver.lookup("history", "clear")
			driver.ask(id, "Delete the whole request history?", "")
			driver.wait()
			driver.press("n")

			// when
			driver.pump(driver.finishID(id, failed(exitcode.General, "Error: cancelled")))

			// then
			Expect(driver.view()).To(ContainSubstring("Nothing was cleared."))
			Expect(driver.view()).NotTo(ContainSubstring("failed"))
		})

		It("says a clear that failed failed", func() {
			// when
			driver.pump(driver.finish(failed(exitcode.General, "Error: remove history.jsonl: permission denied"), "history", "clear"))

			// then
			Expect(driver.view()).To(ContainSubstring("clearing the history failed"))
		})
	})
})

var _ = Describe("use counts on the Operations screen", func() {
	var (
		driver *harness
		source *fakeHistory
	)

	BeforeEach(func() {
		source = &fakeHistory{entries: []history.Entry{
			entry(1, "staging", "searchFacility", "fft facility list"),
			entry(2, "staging", "searchFacility", "fft facility list"),
			entry(3, "prod", "searchFacility", "fft facility list"),
			entry(4, "staging", "getPickJob", "fft picking get-pick-job"),
		}}
		driver = newHarness(Options{Catalog: historyCatalog{}, History: source})
		driver.loaded(twoProjects, validToken)
	})

	It("stars each operation with how often the current project sent it", func() {
		// when
		driver.pump(driver.press("2"))

		// then
		Expect(driver.m.hint(opListFacilities).uses).To(Equal(2))
		Expect(driver.m.hint(opGetPickJob).uses).To(Equal(1))
		Expect(driver.m.hint(opDeleteFacility).uses).To(BeZero())
		Expect(driver.view()).To(MatchRegexp(`searchFacility\s+★2`))
		Expect(driver.view()).To(MatchRegexp(`getPickJob\s+★1`))
	})

	It("counts the project switched to", func() {
		// given
		driver.pump(driver.press("2"))
		driver.m.projects.selectProject("prod")

		// when
		driver.pump(driver.press("2"))

		// then
		Expect(driver.m.hint(opListFacilities).uses).To(Equal(1))
		Expect(driver.m.hint(opGetPickJob).uses).To(BeZero())
	})

	It("counts a run that finished since, without reading on every frame", func() {
		// given
		driver.pump(driver.press("2"))

		// when / then
		for range 5 {
			_ = driver.view()
			driver.pump(driver.press("down"))
		}
		Expect(source.readCount()).To(Equal(1))

		source.add(entry(5, "staging", "getPickJob", "fft picking get-pick-job"))
		driver.send(driver.m.projects.reload())
		driver.pump(driver.finish(Result{Stdout: []byte(twoProjects), Recorded: true}, "project", "list"))
		Expect(driver.m.hint(opGetPickJob).uses).To(Equal(2))
		Expect(source.readCount()).To(Equal(2))
	})

	It("is not read for a screen that shows no counts", func() {
		// given
		driver.pump(driver.press("5"))

		// when
		driver.pump(driver.finish(ok(`[]`), "template", "list"))

		// then
		Expect(source.readCount()).To(BeZero())
	})
})
