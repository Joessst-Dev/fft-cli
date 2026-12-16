package tui

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	tea "charm.land/bubbletea/v2"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// request opens the Request screen on op, as enter on the Operations screen does.
func (h *harness) request(operation Operation) {
	GinkgoHelper()
	h.send(h.m.openRequest(operation))
	Expect(h.m.current).To(Equal(tabRequest))
}

// fill types value into the form's field at row, the way a user does.
func (h *harness) fill(row int, value string) {
	GinkgoHelper()
	h.m.request.cursor = row
	h.press("enter")
	Expect(h.m.request.editing).To(BeTrue())
	h.typeText(value)
	h.press("enter")
}

// last is the invocation started last.
func (h *harness) last() Invocation {
	GinkgoHelper()
	Expect(h.r.started).NotTo(BeEmpty())
	return h.r.started[len(h.r.started)-1]
}

var _ = Describe("the Request screen", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{})
		driver.loaded(twoProjects, validToken)
	})

	It("asks for an operation before there is one", func() {
		// when
		driver.press("3")

		// then
		Expect(driver.view()).To(ContainSubstring("Choose an operation on the Operations screen"))
	})

	Describe("the form", func() {
		BeforeEach(func() {
			driver.request(opListFacilities)
		})

		It("has a row per flag, with what each takes", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("Search facilities"))
			Expect(view).To(ContainSubstring("POST /api/facilities/search · searchFacility"))
			Expect(view).To(MatchRegexp(`> --status\s+ONLINE \| OFFLINE`))
			Expect(view).To(MatchRegexp(`--size\s+integer, default 20`))
			Expect(view).To(MatchRegexp(`--all\s+\[ \]`))
			Expect(view).To(ContainSubstring("Only facilities in this status"))
			Expect(view).To(ContainSubstring("Body: this command takes none."))
		})

		It("marks what is required, arguments first", func() {
			// when / then
			driver.request(opDeleteFacility)
			Expect(driver.view()).To(MatchRegexp(`> <id> \(required\)`))

			driver.request(opGetPickJob)
			Expect(driver.view()).To(ContainSubstring("--pick-job-id (required)"))
		})

		It("shows the command it stands for as it is filled in", func() {
			// when / then
			Expect(driver.view()).To(ContainSubstring("$ fft facility list"))

			driver.fill(0, "ONLINE, OFFLINE")
			driver.fill(1, "50")
			driver.m.request.cursor = 2
			driver.press("space")

			Expect(driver.view()).To(ContainSubstring("$ fft facility list --status ONLINE --status OFFLINE --size 50 --all"))
		})

		It("cycles an on/off field through on, an explicit off, and unset", func() {
			// when / then
			driver.m.request.cursor = 2
			Expect(driver.view()).To(MatchRegexp(`--all\s+\[ \] unset`))

			driver.press("space")
			Expect(driver.view()).To(MatchRegexp(`--all\s+\[x\] on`))
			Expect(driver.view()).To(ContainSubstring("$ fft facility list --all --project staging"))

			driver.press("space")
			Expect(driver.view()).To(MatchRegexp(`--all\s+\[-\] off`))
			Expect(driver.view()).To(ContainSubstring("$ fft facility list --all=false --project staging"))
			driver.press("s")
			Expect(driver.last().Args).To(Equal([]string{"facility", "list", "--all=false"}))

			driver.press("3")
			driver.press("space")
			Expect(driver.view()).To(ContainSubstring("$ fft facility list --project staging"))
		})

		It("leaves a default on to the command until the field is set", func() {
			// given
			operation := opListFacilities
			operation.Command.Flags = []Flag{{Name: "wait", Kind: FlagBool, Default: "true"}}

			// when / then
			driver.request(operation)
			Expect(driver.view()).To(MatchRegexp(`--wait\s+\[ \] unset, default true`))
			Expect(driver.view()).To(ContainSubstring("$ fft facility list --project staging"))

			driver.press("space", "space")
			Expect(driver.view()).To(ContainSubstring("$ fft facility list --wait=false --project staging"))
			driver.press("x")
			Expect(driver.view()).To(ContainSubstring("$ fft facility list --project staging"))
		})

		It("takes every key as text while a field is being edited", func() {
			// given
			driver.m.request.cursor = 1
			driver.press("enter")

			// when
			driver.typeText("q2iy")

			// then
			Expect(driver.m.owner()).To(Equal(ownerFocused))
			Expect(driver.view()).To(ContainSubstring("[3 Request]"))
			Expect(driver.m.confirmQuit).To(BeFalse())
			Expect(driver.view()).To(ContainSubstring("enter done"))
			Expect(driver.view()).NotTo(ContainSubstring("$ fft"), "a field being edited offers no command to copy")
		})

		It("puts back what the field held when esc leaves it", func() {
			// given
			driver.fill(1, "50")
			driver.press("enter")
			driver.typeText("0")

			// when
			driver.press("esc")

			// then
			Expect(driver.m.request.fields[1].value()).To(Equal("50"))
		})

		It("moves between fields with tab while editing, and stops at an on/off row", func() {
			// given
			driver.press("enter")
			driver.typeText("ONLINE")

			// when / then
			driver.press("tab")
			Expect(driver.m.request.editing).To(BeTrue())
			driver.typeText("5")
			driver.press("tab")

			Expect(driver.m.request.editing).To(BeFalse())
			Expect(driver.m.request.cursor).To(Equal(2))
			Expect(driver.view()).To(ContainSubstring("--status ONLINE --size 5"))
		})

		It("drops the line break a pasted value brings along", func() {
			// given
			driver.press("enter")
			driver.send(tea.PasteMsg{Content: "ONLINE\n"})

			// when
			driver.press("enter")

			// then
			Expect(driver.m.request.fields[0].value()).To(Equal("ONLINE"))
		})

		It("clears a field with x", func() {
			// given
			driver.fill(1, "50")

			// when
			driver.press("x")

			// then
			Expect(driver.m.request.fields[1].value()).To(BeEmpty())
			Expect(driver.view()).NotTo(ContainSubstring("--size 50"))
		})

		It("goes back to the operations with esc", func() {
			// when
			driver.press("esc")

			// then
			Expect(driver.m.current).To(Equal(tabOperations))
		})
	})

	Describe("sending a read", func() {
		BeforeEach(func() {
			driver.request(opListFacilities)
		})

		It("runs the command line the form describes, without asking, and shows its response", func() {
			// given
			driver.fill(1, "50")

			// when
			driver.press("s")
			inv := driver.last()

			// then
			Expect(inv.Args).To(Equal([]string{"facility", "list", "--size", "50"}))
			Expect(inv.Stdin).To(BeNil())
			Expect(inv.Exclusive).To(BeFalse())

			Expect(driver.m.current).To(Equal(tabResponse))
			Expect(driver.view()).To(ContainSubstring("Press c to cancel it."))
		})

		It("refuses what the command would refuse, and sends nothing", func() {
			// given
			driver.fill(1, "fifty")
			startedBefore := len(driver.r.started)

			// when
			driver.press("s")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			Expect(driver.view()).To(ContainSubstring(`--size wants integer, not "fifty"`))
		})

		It("refuses a request without a required value", func() {
			// given
			driver.request(opGetPickJob)
			startedBefore := len(driver.r.started)

			// when
			driver.press("s")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			Expect(driver.view()).To(ContainSubstring("--pick-job-id is required"))
		})

		Context("with two optional arguments", func() {
			operation := Operation{
				ID: "evaluateNode", Summary: "Evaluate a node", Method: "GET", Path: "/api/nodes/{from}/{to}",
				Command: Command{Path: []string{"node", "evaluate"}, Args: []Arg{{Name: "from"}, {Name: "to"}}},
			}

			It("refuses the second without the first, rather than send it as the first", func() {
				// given
				driver.request(operation)
				driver.fill(1, "n-2")
				startedBefore := len(driver.r.started)

				// when
				driver.press("s")

				// then
				Expect(driver.r.started).To(HaveLen(startedBefore))
				Expect(driver.view()).To(ContainSubstring("<to> needs <from> filled in before it"))
			})

			It("sends the first alone", func() {
				// given
				driver.request(operation)
				driver.fill(0, "n-1")

				// when
				driver.press("s")

				// then
				Expect(driver.last().Args).To(Equal([]string{"node", "evaluate", "n-1"}))
			})
		})

		It("sends from a field being edited with ctrl+s", func() {
			// given
			driver.request(opGetPickJob)
			driver.press("enter")
			driver.typeText("pj-1")

			// when
			driver.press("ctrl+s")

			// then
			Expect(driver.last().Args).To(Equal([]string{"picking", "get-pick-job", "--pick-job-id", "pj-1"}))
		})

		It("keeps a name=value pair whole, commas and all, and starts a new one at the next name=", func() {
			// when / then
			driver.request(opAPIGetPickJobs)
			Expect(driver.view()).To(MatchRegexp(`--query\s+name=value, comma-separated`))
			driver.fill(2, "status=OPEN,CLOSED, orderRef=a,b=")

			driver.press("s")
			Expect(driver.last().Args).To(Equal([]string{
				"api", "getPickJobs", "--query", "status=OPEN,CLOSED", "--query", "orderRef=a", "--query", "b=",
			}))
		})

		It("joins a value that starts with a dash to its flag", func() {
			// given
			driver.request(opGetPickJob)
			driver.fill(0, "-1")

			// when
			driver.press("s")

			// then
			Expect(driver.last().Args).To(Equal([]string{"picking", "get-pick-job", "--pick-job-id=-1"}))
		})

		It("pins it to the project the UI selected, and shows that project", func() {
			// given
			driver = newHarness(Options{Project: "staging"})
			driver.loaded(twoProjects, validToken)
			driver.request(opGetPickJob)
			driver.fill(0, "pj-1")

			// when
			driver.press("s")

			// then
			Expect(driver.last().Project).To(Equal("staging"))
			Expect(driver.last().Args).NotTo(ContainElement("--project"), "the project travels beside the command line")
			Expect(driver.view()).To(ContainSubstring("fft picking get-pick-job --pick-job-id pj-1 --project staging"))
		})

		It("pins it to the active project when the UI has selected none", func() {
			// given
			driver.request(opGetPickJob)

			// when / then
			driver.fill(0, "pj-1")
			Expect(driver.view()).To(ContainSubstring("$ fft picking get-pick-job --pick-job-id pj-1 --project staging"))
			driver.press("s")

			Expect(driver.last().Project).To(Equal("staging"))
		})

		It("leaves the project to the environment when fft runs headless", func() {
			// given
			driver = newHarness(Options{Headless: true})
			driver.loaded(`[{"name":"env","active":true,"baseUrl":"https://env.example.com","credential":"env"}]`, validToken)
			driver.request(opGetPickJob)
			driver.fill(0, "pj-1")

			// when
			driver.press("s")

			// then
			Expect(driver.last().Project).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("$ fft picking get-pick-job --pick-job-id pj-1"))
			Expect(driver.view()).NotTo(ContainSubstring("--project"))
		})
	})

	Describe("sending a write", func() {
		BeforeEach(func() {
			driver.request(opUnlockOrder)
			driver.fill(0, "ORD-1")
		})

		It("asks first, showing the command a yes runs, and sends nothing yet", func() {
			// given
			startedBefore := len(driver.r.started)

			// when
			driver.press("s")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			view := driver.view()
			Expect(view).To(ContainSubstring("Send Unlock an order to staging?"))
			Expect(view).To(ContainSubstring("POST /api/orders/{orderId}/actions changes data on the tenant."))
			Expect(view).To(ContainSubstring("runs: fft order unlock ORD-1 --project staging"))
			Expect(driver.m.owner()).To(Equal(ownerFocused))
		})

		It("sends it to the project the question named, whatever is selected by the time it goes", func() {
			// when / then
			driver.press("s")
			Expect(driver.view()).To(ContainSubstring("Send Unlock an order to staging?"))
			// A switch the user asked for before, finishing while the question is open.
			driver.m.s.selectProject("prod")
			driver.wait()
			driver.press("y")

			Expect(driver.last().Project).To(Equal("staging"))
			Expect(driver.m.response.entry().display.String()).To(ContainSubstring("--project staging"))
		})

		It("sends nothing on no", func() {
			// given
			startedBefore := len(driver.r.started)
			driver.press("s")
			driver.wait()

			// when
			driver.press("n")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			Expect(driver.m.current).To(Equal(tabRequest))
		})

		It("sends nothing on a pasted yes", func() {
			// given
			startedBefore := len(driver.r.started)
			driver.press("s")
			driver.wait()

			// when
			driver.send(tea.PasteMsg{Content: "y"})

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
		})

		It("sends it once confirmed, with no --yes", func() {
			// given
			driver.press("s")
			driver.wait()

			// when
			driver.press("y")

			// then
			Expect(driver.last().Args).To(Equal([]string{"order", "unlock", "ORD-1"}))
			Expect(driver.m.current).To(Equal(tabResponse))
		})

		It("takes no key until the question has been in front of the user for a moment", func() {
			// given
			startedBefore := len(driver.r.started)

			// when / then
			driver.press("s", "y")
			Expect(driver.r.started).To(HaveLen(startedBefore), "a y pressed straight after s answered a question nobody had read")
			Expect(driver.m.owner()).To(Equal(ownerFocused))

			driver.wait()
			driver.press("y")
			Expect(driver.r.started).To(HaveLen(startedBefore + 1))
		})

		It("does not take a y typed straight after ctrl+s sent the field being edited", func() {
			// given
			startedBefore := len(driver.r.started)
			driver.press("x", "enter")
			driver.typeText("ORD-2")
			driver.press("ctrl+s")

			// when
			driver.typeText("y")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			Expect(driver.view()).To(ContainSubstring("Send Unlock an order to staging?"))
		})

		It("says a read-only project will refuse it, and still leaves the refusal to fft", func() {
			// given
			driver = newHarness(Options{ReadOnly: true})
			driver.loaded(twoProjects, validToken)
			driver.request(opUnlockOrder)

			// when / then
			driver.fill(0, "ORD-1")
			Expect(driver.view()).To(ContainSubstring("This project or session is read-only"))

			driver.press("s")
			Expect(driver.view()).To(ContainSubstring("fft will refuse it and send"))
			driver.wait()
			driver.press("y")
			Expect(driver.last().Args).To(Equal([]string{"order", "unlock", "ORD-1"}))
		})

		It("puts an argument that starts with a dash after every flag", func() {
			// given
			driver.request(opAddPickJob)
			driver.m.request.body = []byte(`{}`)
			driver.request(opUnlockOrder)
			driver.fill(0, "-odd")
			driver.press("s")
			driver.wait()

			// when
			driver.press("y")

			// then
			Expect(driver.last().Args).To(Equal([]string{"order", "unlock", "--", "-odd"}))
		})
	})

	Describe("a write whose command asks its own question", func() {
		var run RunID

		BeforeEach(func() {
			driver.request(opDeleteFacility)
			driver.fill(0, "BER-01")
			driver.press("s")
			run = RunID(len(driver.r.started))
		})

		It("is sent at once, without --yes, for the command to ask", func() {
			// when / then
			Expect(driver.last().Args).To(Equal([]string{"facility", "delete", "BER-01"}))
			Expect(driver.last().Project).To(Equal("staging"))
			Expect(driver.m.current).To(Equal(tabResponse))
			Expect(driver.m.owner()).To(Equal(ownerScreen))
		})

		It("says on the form that the command asks", func() {
			// when
			driver.request(opDeleteFacility)

			// then
			Expect(driver.view()).To(ContainSubstring("the command asks first, once it has looked up what it changes"))
		})

		It("shows the command's question, whatever screen is in front", func() {
			// given
			driver.press("2")

			// when
			driver.ask(run, "Delete facility Berlin Mitte (BER-01)? This cannot be undone.", "delete")

			// then
			Expect(driver.m.owner()).To(Equal(ownerQuestion))
			view := driver.view()
			Expect(view).To(ContainSubstring("Delete facility Berlin Mitte (BER-01)? This cannot be undone."))
			Expect(view).To(ContainSubstring("Command #%d is waiting for your answer, on project staging.", run))
			Expect(view).To(ContainSubstring("Type delete to confirm."))
			Expect(view).To(ContainSubstring("runs: fft facility delete BER-01 --project staging"))
			Expect(view).To(ContainSubstring("enter confirm · esc cancel"))
			Expect(view).NotTo(ContainSubstring("$ fft"), "a question offers no command to copy")
		})

		It("answers yes only once the word is typed back", func() {
			// given
			questionID := driver.ask(run, "Delete facility BER-01? This cannot be undone.", "delete")
			driver.wait()
			driver.typeText("y")

			// when / then
			driver.press("enter")
			Expect(driver.r.answers).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("That is not the word; nothing was sent."))

			driver.press("x")
			driver.m.s.asking().dialog.dialog.(*typeNameDialog).input.SetValue("")
			driver.typeText("delete")
			driver.press("enter")
			Expect(driver.r.answers).To(Equal([]answer{{run: run, question: questionID, yes: true}}))
			Expect(driver.m.owner()).To(Equal(ownerScreen))
			Expect(driver.m.s.runs.byID[run].asking).To(BeFalse())
		})

		It("answers no on esc", func() {
			// given
			questionID := driver.ask(run, "Delete facility BER-01?", "delete")
			driver.wait()

			// when
			driver.press("esc")

			// then
			Expect(driver.r.answers).To(Equal([]answer{{run: run, question: questionID, yes: false}}))
		})

		It("takes no key before it has been in front of the user for a moment", func() {
			// given
			driver.ask(run, "Delete facility BER-01?", "delete")
			driver.typeText("delete")

			// when
			driver.press("enter")

			// then
			Expect(driver.r.answers).To(BeEmpty())
			Expect(driver.m.s.asking().dialog.dialog.(*typeNameDialog).input.Value()).To(BeEmpty())
		})

		It("takes a y for a question that does not ask for a word, and not a pasted one", func() {
			// given
			questionID := driver.ask(run, "Replace the template?", "")
			driver.wait()

			// when / then
			driver.send(tea.PasteMsg{Content: "y"})
			Expect(driver.r.answers).To(BeEmpty())

			driver.press("y")
			Expect(driver.r.answers).To(Equal([]answer{{run: run, question: questionID, yes: true}}))
		})

		It("waits behind a field being typed into, says so, and is armed only once it shows", func() {
			// given
			driver.request(opGetPickJob)
			driver.press("enter")

			// when / then
			driver.ask(run, "Delete facility BER-01?", "")

			Expect(driver.m.owner()).To(Equal(ownerFocused))
			Expect(driver.view()).To(ContainSubstring("1 waiting for your answer"))
			driver.typeText("pj-y")
			Expect(driver.r.answers).To(BeEmpty())
			Expect(driver.m.request.fields[0].value()).To(Equal("pj-y"))

			driver.wait()
			driver.press("enter")
			Expect(driver.m.owner()).To(Equal(ownerQuestion))
			driver.press("y")
			Expect(driver.r.answers).To(BeEmpty(), "a y pressed as the question appeared answered it")
		})

		It("waits behind the command panel, which shows the run waiting", func() {
			// given
			driver.press("i")

			// when / then
			driver.ask(run, "Delete facility BER-01?", "delete")

			Expect(driver.m.owner()).To(Equal(ownerPanel))
			Expect(driver.view()).To(MatchRegexp(`#%d\s+fft facility delete BER-01 --project staging\s+waiting for your answer`, run))
			Expect(driver.view()).To(ContainSubstring("It is waiting for your answer to its question."))

			driver.press("esc")
			Expect(driver.m.owner()).To(Equal(ownerQuestion))
		})

		It("lets the panel cancel a run that is waiting", func() {
			// given
			driver.press("i")
			driver.ask(run, "Delete facility BER-01?", "delete")

			// when / then
			driver.press("c")

			Expect(driver.r.cancelled).To(Equal([]RunID{run}))
			driver.finishID(run, Result{ExitCode: exitcode.Interrupted})
			driver.press("esc")
			Expect(driver.m.owner()).To(Equal(ownerScreen))
			Expect(driver.r.answers).To(BeEmpty(), "the runner answers a cancelled question itself")
		})

		It("asks one question at a time, in the order they came, and answers each for its own run", func() {
			// given
			driver.request(opDeleteFacility)
			driver.fill(0, "HAM-02")

			// when / then
			driver.press("s")
			second := RunID(len(driver.r.started))

			firstQuestion := driver.ask(run, "Delete facility BER-01?", "")
			secondQuestion := driver.ask(second, "Delete facility HAM-02?", "")
			Expect(driver.view()).To(ContainSubstring("Delete facility BER-01?"))
			Expect(driver.view()).To(ContainSubstring("2 waiting for your answer"))

			driver.wait()
			driver.press("n")
			Expect(driver.view()).To(ContainSubstring("Delete facility HAM-02?"))
			driver.press("y")
			Expect(driver.r.answers).To(HaveLen(1), "a y pressed as the second question appeared answered it")
			driver.wait()
			driver.press("y")

			Expect(driver.r.answers).To(Equal([]answer{
				{run: run, question: firstQuestion, yes: false},
				{run: second, question: secondQuestion, yes: true},
			}))
		})

		It("drops the question of a run that has ended", func() {
			// given
			driver.ask(run, "Delete facility BER-01?", "delete")

			// when
			driver.finishID(run, Result{ExitCode: exitcode.Interrupted})

			// then
			Expect(driver.m.owner()).To(Equal(ownerScreen))
			Expect(driver.m.s.questions).To(BeEmpty())
			Expect(driver.r.answers).To(BeEmpty())
		})

		It("answers no for a run it did not start", func() {
			// when
			questionID := driver.ask(99, "Delete everything?", "")

			// then
			Expect(driver.m.owner()).To(Equal(ownerScreen))
			Expect(driver.r.answers).To(Equal([]answer{{run: 99, question: questionID, yes: false}}))
		})

		It("draws nothing of the question a terminal would act on", func() {
			// given
			driver.ask(run, "Delete \x1b]0;owned\x07facility \x1b[2Jnow?", "delete")

			// when
			content := driver.m.View().Content

			// then
			Expect(content).NotTo(ContainSubstring("\x1b]0;"))
			Expect(content).NotTo(ContainSubstring("\x1b[2J"))
			Expect(driver.view()).To(ContainSubstring("facility"))
		})

		It("quits on ctrl+c, as every dialog does", func() {
			// given
			driver.ask(run, "Delete facility BER-01?", "delete")

			// when
			driver.press("ctrl+c")

			// then
			Expect(driver.m.confirmQuit).To(BeTrue())
		})
	})

	Describe("the body", func() {
		BeforeEach(func() {
			driver.request(opAddPickJob)
		})

		It("is required before the request goes", func() {
			// given
			startedBefore := len(driver.r.started)

			// when
			driver.press("s")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			Expect(driver.view()).To(ContainSubstring("the body is required: press e to write it"))
		})

		It("is edited in the user's editor, on a private file seeded with the sample", func() {
			// when
			driver.press("e")

			// then
			cmd := driver.editor.cmds[0]
			Expect(cmd.Args[:2]).To(Equal([]string{"fake-editor", "--wait"}))
			path := driver.editor.path()
			dir := filepath.Dir(path)
			Expect(filepath.Dir(dir)).To(Equal(driver.tmp))
			Expect(filepath.Base(path)).To(Equal("body.json"))
			Expect(os.ReadFile(path)).To(BeEquivalentTo(opAddPickJob.SampleBody))

			if runtime.GOOS != "windows" {
				info, err := os.Stat(path)
				Expect(err).NotTo(HaveOccurred())
				Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))

				info, err = os.Stat(dir)
				Expect(err).NotTo(HaveOccurred())
				Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o700)), "the directory is the session's alone")
			}
		})

		It("gives the editor none of fft's credentials", func() {
			// given
			driver.env["FFT_PASSWORD"] = "hunter2"
			driver.env["fft_api_key"] = "AIzaSyExample"
			driver.env["PATH"] = "/usr/bin"

			// when
			driver.press("e")

			// then
			env := driver.editor.cmds[0].Env
			Expect(env).NotTo(BeNil(), "a nil Env inherits everything")
			Expect(env).To(ContainElements("PATH=/usr/bin", "EDITOR=fake-editor --wait"))
			Expect(env).NotTo(ContainElement(ContainSubstring("hunter2")))
			Expect(env).NotTo(ContainElement(ContainSubstring("AIzaSyExample")))
		})

		It("is shown, from its start, in the question asked before a write sends it", func() {
			// given
			const edited = `{"pickLineItems":[{"article":"A-1"}]}`
			driver.press("e")
			driver.editorExits([]byte(edited), nil)

			// when
			driver.press("s")

			// then
			Expect(driver.view()).To(ContainSubstring("The body, 37 bytes:"))
			Expect(driver.view()).To(ContainSubstring(`"article": "A-1"`))
		})

		It("travels on stdin, never on the command line, and the file is removed", func() {
			// given
			const edited = `{"pickLineItems":[{"article":"stdin-only"}]}`
			driver.press("e")

			// when / then
			driver.editorExits([]byte(edited), nil)

			Expect(driver.files()).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("Body: 44 bytes, sent on stdin"))
			Expect(driver.view()).To(ContainSubstring("The body is ready to send."))

			driver.press("s")
			driver.wait()
			driver.press("y")
			inv := driver.last()
			Expect(inv.Args).To(Equal([]string{"picking", "add-pick-job", "--file", "-"}))
			Expect(string(inv.Stdin)).To(Equal(edited))
			Expect(strings.Join(inv.Args, " ")).NotTo(ContainSubstring("stdin-only"))
			Expect(driver.view()).NotTo(ContainSubstring("stdin-only"))
		})

		It("removes what the editor left beside the body, with the body", func() {
			// given
			driver.press("e")
			dir := filepath.Dir(driver.editor.path())
			Expect(os.WriteFile(filepath.Join(dir, ".body.json.swp"), []byte(`{"secret":1}`), 0o600)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, "body.json~"), []byte(`{"secret":1}`), 0o600)).To(Succeed())

			// when
			driver.editorExits([]byte(`{"a":1}`), nil)

			// then
			Expect(driver.files()).To(BeEmpty())
			Expect(dir).NotTo(BeADirectory())
		})

		It("reopens the body as it was left", func() {
			// given
			driver.press("e")
			driver.editorExits([]byte(`{"a":1}`), nil)

			// when
			driver.press("e")

			// then
			Expect(os.ReadFile(driver.editor.path())).To(BeEquivalentTo(`{"a":1}`))
		})

		It("keeps the body, and removes the file, when the editor fails", func() {
			// given
			driver.press("e")
			driver.editorExits([]byte(`{"a":1}`), nil)
			driver.press("e")

			// when
			driver.editorExits([]byte(`{"lost":true}`), errors.New("exit status 1"))

			// then
			Expect(driver.files()).To(BeEmpty())
			Expect(string(driver.m.request.body)).To(Equal(`{"a":1}`))
			Expect(driver.view()).To(ContainSubstring("editing the body failed"))
			Expect(driver.view()).To(ContainSubstring("exit status 1"))
		})

		It("keeps the body, and says why, when the editor left one too large to load", func() {
			// given
			driver.press("e")
			driver.editorExits([]byte(`{"a":1}`), nil)
			driver.press("e")

			// when
			driver.editorExits([]byte(strings.Repeat(" ", maxEditedBody+1)), nil)

			// then
			Expect(driver.files()).To(BeEmpty())
			Expect(string(driver.m.request.body)).To(Equal(`{"a":1}`))
			Expect(driver.view()).To(ContainSubstring("editing the body failed"))
			Expect(driver.view()).To(ContainSubstring("too large to load back"))
		})

		It("keeps a body that is not JSON for fixing, and refuses to send it", func() {
			// given
			driver.press("e")
			driver.editorExits([]byte(`{"a":`), nil)

			startedBefore := len(driver.r.started)

			// when
			driver.press("s")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			Expect(driver.view()).To(ContainSubstring("the body is not valid JSON"))
		})

		It("sends none when the editor leaves the file empty", func() {
			// given
			driver.press("e")

			// when
			driver.editorExits([]byte("  \n"), nil)

			// then
			Expect(driver.m.request.body).To(BeNil())
			Expect(driver.view()).To(ContainSubstring("The body is empty, so none will be sent."))
		})

		It("opens nothing a second time while the editor is open", func() {
			// given
			driver.press("e")

			// when
			driver.press("e")

			// then
			Expect(driver.editor.cmds).To(HaveLen(1))
		})

		It("says a command without a body has none to edit", func() {
			// given
			driver.request(opGetPickJob)

			// when
			driver.press("e")

			// then
			Expect(driver.editor.cmds).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("takes no request body"))
		})

		It("leaves no file behind when the editor cannot be named", func() {
			// given
			driver.env["EDITOR"] = `vim "unclosed`

			// when
			driver.press("e")

			// then
			Expect(driver.editor.cmds).To(BeEmpty())
			Expect(driver.files()).To(BeEmpty())
			Expect(driver.view()).To(ContainSubstring("$EDITOR: a quote or a backslash is not closed"))
		})

		It("removes the directory of an editor still open when the UI ends", func() {
			// when / then
			driver.press("e")
			Expect(driver.files()).To(HaveLen(1))
			swap := filepath.Join(filepath.Dir(driver.editor.path()), ".body.json.swp")
			Expect(os.WriteFile(swap, []byte(`{}`), 0o600)).To(Succeed())

			driver.m.s.cleanup()
			Expect(driver.files()).To(BeEmpty())
		})
	})

	Describe("a command that prints an example body of its own", func() {
		BeforeEach(func() {
			driver.request(opReplaceFacility)
			driver.fill(0, "BER-01")
			driver.fill(1, "MANAGED")
			driver.fill(2, "3")
			driver.press("e")
		})

		It("asks the command for it, with the flags that shape it", func() {
			// when / then
			Expect(driver.editor.cmds).To(BeEmpty())
			id := driver.lookup("facility", "update", "--kind", "MANAGED", "--example")
			Expect(driver.r.invocation(id).Stdin).To(BeNil())
			Expect(driver.view()).To(ContainSubstring("Fetching the example body"))
		})

		It("opens the editor on what the command printed", func() {
			// when
			driver.finish(ok(`{"name":"from the command"}`), "facility", "update", "--kind", "MANAGED", "--example")

			// then
			Expect(os.ReadFile(driver.editor.path())).To(BeEquivalentTo(`{"name":"from the command"}`))
		})

		It("falls back to the operation's sample when the command prints none", func() {
			// when
			driver.finish(failed(exitcode.Usage, "no example"), "facility", "update", "--kind", "MANAGED", "--example")

			// then
			Expect(os.ReadFile(driver.editor.path())).To(BeEquivalentTo(opReplaceFacility.SampleBody))
			Expect(driver.view()).To(ContainSubstring("this is the operation's sample body"))
		})

		It("does not open the editor over a screen the user has since gone to", func() {
			// given
			driver.press("1")

			// when / then
			driver.finish(ok(`{"name":"x"}`), "facility", "update", "--kind", "MANAGED", "--example")

			Expect(driver.editor.cmds).To(BeEmpty())
			driver.press("3")
			Expect(driver.view()).To(ContainSubstring("The example body is ready: press e to edit it."))

			driver.press("e")
			Expect(os.ReadFile(driver.editor.path())).To(BeEquivalentTo(`{"name":"x"}`))
			Expect(strings.Count(strings.Join(driver.r.commandLines(), "\n"), "--example")).To(Equal(1),
				"the example was asked for more than once")
		})

		It("ignores the answer once another form has been opened", func() {
			// given
			driver.request(opAddPickJob)

			// when
			driver.finish(ok(`{"name":"x"}`), "facility", "update", "--kind", "MANAGED", "--example")

			// then
			Expect(driver.editor.cmds).To(BeEmpty())
		})
	})
})

var _ = DescribeTable("splitting name=value pairs",
	func(value string, want []string) {
		// when
		pairs := splitPairs(value)

		// then
		Expect(pairs).To(Equal(want))
	},
	Entry("one pair", "status=OPEN", []string{"status=OPEN"}),
	Entry("a list value", "status=OPEN,CLOSED", []string{"status=OPEN,CLOSED"}),
	Entry("two pairs", "status=OPEN, size=5", []string{"status=OPEN", " size=5"}),
	Entry("a list, then a pair", "status=OPEN,CLOSED,size=5", []string{"status=OPEN,CLOSED", "size=5"}),
	Entry("a header value with commas and equals signs", "Accept=text/html;q=0.9,application/json",
		[]string{"Accept=text/html;q=0.9,application/json"}),
	Entry("a value that is only commas", "tags=,,", []string{"tags=,,"}),
	Entry("a bracketed name", "a=1,filter[x]=2", []string{"a=1", "filter[x]=2"}),
	Entry("a comma before something with a space in its name", "a=1,b c=2", []string{"a=1,b c=2"}),
	Entry("no pair at all", "", []string{""}),
)

var _ = DescribeTable("splitting an editor setting into words",
	func(value string, backslashes bool, want []string) {
		// when
		words, err := splitCommand(value, backslashes)

		// then
		Expect(words, err).To(Equal(want))
	},
	Entry("a program", "vim", true, []string{"vim"}),
	Entry("a program and its flags", "code --wait  -n", true, []string{"code", "--wait", "-n"}),
	Entry("a path with a space, quoted", `"/Applications/Sublime Text.app/subl" -w`, true,
		[]string{"/Applications/Sublime Text.app/subl", "-w"}),
	Entry("single quotes, kept literally", `'a\b "c"'`, true, []string{`a\b "c"`}),
	Entry("an escaped space", `my\ editor`, true, []string{"my editor"}),
	Entry("an escaped quote in double quotes", `"say \"hi\""`, true, []string{`say "hi"`}),
	Entry("a backslash in double quotes that escapes nothing", `"a\b"`, true, []string{`a\b`}),
	Entry("shell syntax, which is only text", `vim $(rm -rf x); echo`, true, []string{"vim", "$(rm", "-rf", "x);", "echo"}),
	Entry("a Windows path", `C:\Tools\edit.exe /n`, false, []string{`C:\Tools\edit.exe`, "/n"}),
	Entry("an empty quoted word", `ed ''`, true, []string{"ed", ""}),
)

var _ = DescribeTable("refusing an editor setting that does not end",
	func(value string) {
		// when
		_, err := splitCommand(value, true)

		// then
		Expect(err).To(MatchError(errUnclosed))
	},
	Entry("an open double quote", `vim "file`),
	Entry("an open single quote", `vim 'file`),
	Entry("a trailing backslash", `vim \`),
)

var _ = Describe("choosing the editor", func() {
	env := func(vars map[string]string) func(string) string {
		return func(name string) string { return vars[name] }
	}

	It("takes $VISUAL first", func() {
		// when
		command, err := editorCommand(env(map[string]string{"EDITOR": "nano", "VISUAL": "code -w"}))

		// then
		Expect(command, err).To(Equal([]string{"code", "-w"}))
	})

	It("takes $EDITOR when $VISUAL is not set", func() {
		// when
		command, err := editorCommand(env(map[string]string{"EDITOR": "nano", "VISUAL": "  "}))

		// then
		Expect(command, err).To(Equal([]string{"nano"}))
	})

	It("falls back to one the system has", func() {
		// when
		command, err := editorCommand(env(nil))

		// then
		Expect(command, err).To(HaveLen(1))
	})
})
