package tui

import (
	"slices"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/template"
)

// The operations only the template specs need: a read that takes a body, and a
// write whose command asks its own question.
var (
	opSearchPickJobs = Operation{
		ID: "searchPickJobs", Summary: "Search pick jobs", Method: "POST", Path: "/api/pickjobs/search",
		Tag:     "Picking (Operations)",
		Command: Command{Path: []string{"picking", "search"}, Curated: true, Body: true, BodyRequired: true},
	}
	opPurgeListings = Operation{
		ID: "purgeListings", Summary: "Purge listings", Method: "POST", Path: "/api/listings/purge",
		Tag: "Listings (Core)", Mutates: true,
		Command: Command{Path: []string{"listing", "purge"}, Curated: true, Body: true, Confirms: true},
	}
)

// templateCatalog is the fake catalog, and the operations above.
type templateCatalog struct{ fakeCatalog }

func (c templateCatalog) Groups() []OperationGroup {
	return append(c.fakeCatalog.Groups(),
		OperationGroup{Tag: "Templates", Operations: []Operation{opSearchPickJobs, opPurgeListings}})
}

const (
	// oneTemplate is `template list` with one user template for addPickJob.
	oneTemplate = `[{"name":"rush","scope":"user","operationId":"addPickJob","project":"staging",
	  "params":["email","id"],"description":"Rush pick job","path":"/home/u/.local/share/fft/templates/rush.json"}]`

	// rushDoc is `template show rush`: a required parameter, and one whose default is
	// a string.
	rushDoc = `{
	  "schemaVersion": 1,
	  "description": "Rush pick job",
	  "operationId": "addPickJob",
	  "project": "staging",
	  "params": {
	    "email": {"path": "consumer.email", "required": true, "description": "Who is told"},
	    "id": {"path": "orderRef", "default": "00042"}
	  },
	  "body": {"consumer": {"email": "old@example.de"}, "orderRef": "00042", "big": 9007199254740993}
	}`

	rendered = `{"consumer":{"email":"a@b.de"},"orderRef":"00042","big":9007199254740993}`
)

// templateDoc is rushDoc for another operation, or for none when id is "".
func docFor(id string) string {
	return `{"schemaVersion":1,"operationId":"` + id + `","body":{"a":1}}`
}

// pinned is args with the --if-digest a render of doc carries.
func pinned(doc string, args ...string) []string {
	GinkgoHelper()
	t, err := template.Decode([]byte(doc))
	Expect(err).NotTo(HaveOccurred())
	digest, err := template.Digest(t)
	Expect(err).NotTo(HaveOccurred())
	return append(args, "--if-digest", digest)
}

// showTemplates goes to the Templates screen and answers its list.
func (h *harness) showTemplates(list string) {
	GinkgoHelper()
	h.press("5")
	h.finish(ok(list), "template", "list")
}

// openTemplate opens the selected template, and answers show with doc.
func (h *harness) openTemplate(doc string) {
	GinkgoHelper()
	h.press("enter")
	h.finish(ok(doc), "template", "show", "rush")
}

// fillParam types value into the template's parameter at row.
func (h *harness) fillParam(row int, value string) {
	GinkgoHelper()
	h.m.templates.open.cursor = row
	h.press("enter")
	Expect(h.m.templates.open.editing).To(BeTrue())
	h.typeText(value)
	h.press("enter")
}

var _ = Describe("the Templates screen", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{Catalog: templateCatalog{}})
		driver.loaded(twoProjects, validToken)
		// Wide enough that the command in the status bar is never cut.
		driver.send(tea.WindowSizeMsg{Width: 320, Height: 50})
	})

	Describe("the list", func() {
		It("is read the first time the screen is shown, and not before", func() {
			// when / then
			Expect(driver.r.commandLines()).NotTo(ContainElement("template list"))

			driver.press("5")
			Expect(driver.r.commandLines()).To(ContainElement("template list"))
			Expect(driver.view()).To(ContainSubstring("Loading templates…"))

			driver.finish(ok(oneTemplate), "template", "list")
			driver.press("1", "5")
			Expect(strings.Count(strings.Join(driver.r.commandLines(), "\n"), "template list")).To(Equal(1))
		})

		It("shows each template with what it is for, and the command that describes it", func() {
			// when
			driver.showTemplates(oneTemplate)

			// then
			Expect(driver.view()).To(MatchRegexp(`> rush\s+user\s+addPickJob\s+email, id\s+Rush pick job`))
			Expect(driver.view()).To(ContainSubstring("$ fft template show rush"))
		})

		It("says there are none, and how to save one", func() {
			// when
			driver.showTemplates(`[]`)

			// then
			Expect(driver.view()).To(ContainSubstring("No templates are saved yet."))
			Expect(driver.view()).To(ContainSubstring("with t on the Request screen"))
		})

		It("shows what the list said on stderr about the files it read", func() {
			// given
			driver.press("5")

			// when
			driver.finish(Result{Stdout: []byte(oneTemplate), Stderr: []byte(`Hidden by a project template of the same name: "rush".`)},
				"template", "list")

			// then
			Expect(driver.view()).To(ContainSubstring(`Hidden by a project template of the same name: "rush".`))
		})

		It("says why it could not be read", func() {
			// given
			driver.press("5")

			// when
			driver.finish(failed(exitcode.Usage, "Error: no template directory"), "template", "list")

			// then
			Expect(driver.view()).To(ContainSubstring("listing the templates failed: exit 2"))
			Expect(driver.view()).To(ContainSubstring("no template directory"))
		})

		It("is read again with ctrl+r", func() {
			// given
			driver.showTemplates(oneTemplate)

			// when
			driver.press("ctrl+r")

			// then
			driver.lookup("template", "list")
		})

		It("keeps the selected template selected when the list is read again", func() {
			// given
			driver.showTemplates(`[{"name":"a","scope":"user"},{"name":"rush","scope":"user"}]`)
			driver.press("down")
			driver.press("ctrl+r")

			// when / then
			driver.finish(ok(`[{"name":"a","scope":"user"},{"name":"new","scope":"user"},{"name":"rush","scope":"user"}]`),
				"template", "list")

			Expect(driver.view()).To(MatchRegexp(`> rush\s+user`))
			driver.press("x")
			driver.lookup("template", "remove", "rush")
		})

		It("draws nothing out of a template file that a terminal would act on", func() {
			// when / then
			driver.showTemplates("[{\"name\":\"rush\",\"scope\":\"project\"," +
				"\"operationId\":\"addPickJob\\u001b]52;c;cGF5bG9hZA==\\u0007\"," +
				"\"description\":\"\\u001b[2Jevil\\u202e\",\"path\":\"x\"}]")
			Expect(driver.view()).To(ContainSubstring("addPickJob]52;c;cGF5bG9hZA=="), "the row is drawn")

			content := driver.m.View().Content
			Expect(content).NotTo(ContainSubstring("\x1b]"))
			Expect(content).NotTo(ContainSubstring("\x1b[2J"))
			Expect(content).NotTo(ContainSubstring("\a"))
			Expect(content).NotTo(ContainSubstring("\u202e"))
		})
	})

	Describe("a template's detail", func() {
		BeforeEach(func() {
			driver.showTemplates(oneTemplate)
		})

		It("is read with template show, and shows what the template sends and how", func() {
			// when / then
			driver.press("enter")
			Expect(driver.view()).To(ContainSubstring("Reading the template…"))

			driver.finish(ok(rushDoc), "template", "show", "rush")
			view := driver.view()
			Expect(view).To(ContainSubstring("rush  user scope"))
			Expect(view).To(ContainSubstring("Rush pick job"))
			Expect(view).To(ContainSubstring("operation  addPickJob  POST /api/pickjobs  →  fft picking add-pick-job  (a write)"))
			Expect(view).To(MatchRegexp(`email\s+consumer.email\s+required`))
			Expect(view).To(MatchRegexp(`id\s+orderRef\s+default "00042"`))
			Expect(view).To(ContainSubstring("Saved body"))
			Expect(view).To(ContainSubstring(`"big": 9007199254740993`), "a 64-bit id keeps its digits")
		})

		It("stands for the pipe S runs", func() {
			// when
			driver.openTemplate(rushDoc)

			// then
			Expect(driver.view()).To(ContainSubstring(
				"$ fft template render rush --project staging | fft picking add-pick-job --file - --project staging"))
		})

		It("says when the template was saved under another project", func() {
			// when
			driver.openTemplate(strings.Replace(rushDoc, `"project": "staging"`, `"project": "prod"`, 1))

			// then
			Expect(driver.view()).To(ContainSubstring("saved under prod, not staging: ids in the body may not resolve here"))
		})

		It("goes back to the list with esc, and ignores a show that answers after", func() {
			// given
			driver.press("enter", "esc")

			// when
			driver.finish(ok(rushDoc), "template", "show", "rush")

			// then
			Expect(driver.m.templates.open).To(BeNil())
			Expect(driver.view()).To(MatchRegexp(`> rush\s+user`))
		})

		It("says why it could not be read", func() {
			// given
			driver.press("enter")

			// when
			driver.finish(failed(exitcode.NotFound, "Error: no template rush"), "template", "show", "rush")

			// then
			Expect(driver.view()).To(ContainSubstring("reading rush failed: exit 6"))
		})
	})

	Describe("the parameters", func() {
		BeforeEach(func() {
			driver.showTemplates(oneTemplate)
		})

		It("open with p, once the template has been read, and are typed into", func() {
			// when / then
			driver.press("p")
			Expect(driver.m.templates.open.form).To(BeFalse(), "nothing to fill in before show answers")
			driver.finish(ok(rushDoc), "template", "show", "rush")
			Expect(driver.m.templates.open.form).To(BeTrue())

			driver.fillParam(0, "a@b.de")
			Expect(driver.view()).To(MatchRegexp(`> email\s+consumer.email\s+a@b.de`))
			Expect(driver.view()).To(ContainSubstring("Who is told"))
			Expect(driver.view()).To(ContainSubstring("$ fft template render rush --set-string 'email=a@b.de' --project staging |"))
		})

		It("sends a value as a string when the parameter's default is one", func() {
			// given
			driver.openTemplate(rushDoc)
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.fillParam(1, "12345")

			// when
			driver.press("R")

			// then
			Expect(driver.last().Args).To(Equal(pinned(rushDoc,
				"template", "render", "rush", "--set-string", "email=a@b.de", "--set-string", "id=12345",
			)))
		})

		DescribeTable("sends a value as a string when the saved body holds one where it goes",
			func(spec, body, flag string) {
				// given
				doc := `{"schemaVersion":1,"operationId":"addPickJob","params":{"id":` + spec + `},"body":` + body + `}`
				driver.openTemplate(doc)
				driver.press("p")
				driver.fillParam(0, "12345")

				// when
				driver.press("R")

				// then
				Expect(driver.last().Args).To(Equal(pinned(doc, "template", "render", "rush", flag, "id=12345")))
			},
			Entry("a required parameter with no default", `{"path":"orderRef","required":true}`,
				`{"orderRef":"00042"}`, "--set-string"),
			Entry("inside an array", `{"path":"lines.0.ref"}`, `{"lines":[{"ref":"7"}]}`, "--set-string"),
			Entry("a number in the body", `{"path":"qty","required":true}`, `{"qty":1}`, "--set"),
			Entry("nothing in the body", `{"path":"qty","required":true}`, `{}`, "--set"),
			Entry("nothing in the body, and a string default", `{"path":"ref","default":"1"}`, `{}`, "--set-string"),
		)

		It("keeps every key as text while a value is typed", func() {
			// given
			driver.openTemplate(rushDoc)
			driver.press("p", "enter")

			// when
			driver.typeText("q5xS")

			// then
			Expect(driver.m.owner()).To(Equal(ownerFocused))
			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.m.confirmQuit).To(BeFalse())
			Expect(driver.m.templates.open.params[0].value()).To(Equal("q5xS"))
		})

		It("are remembered when the template is opened again", func() {
			// given
			driver.openTemplate(rushDoc)
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("esc", "esc")

			// when
			driver.openTemplate(rushDoc)

			// then
			Expect(driver.m.templates.open.params[0].value()).To(Equal("a@b.de"))
		})

		It("are not handed to a template of the same name in the other scope", func() {
			// given
			driver.openTemplate(rushDoc)
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("esc", "esc", "ctrl+r")
			driver.finish(ok(strings.Replace(oneTemplate, `"scope":"user"`, `"scope":"project"`, 1)), "template", "list")

			// when
			driver.openTemplate(rushDoc)

			// then
			Expect(driver.m.templates.open.params[0].value()).To(BeEmpty())
		})

		It("puts back what a value held when esc leaves it, and clears it with x", func() {
			// given
			driver.openTemplate(rushDoc)
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("enter")
			driver.typeText("zz")

			// when / then
			driver.press("esc")
			Expect(driver.m.templates.open.params[0].value()).To(Equal("a@b.de"))

			driver.press("x")
			Expect(driver.m.templates.open.params[0].value()).To(BeEmpty())
		})

		It("are never offered for a template that declares one --set would misroute", func() {
			// given
			driver.press("p")

			// when
			driver.finish(ok(`{"schemaVersion":1,"operationId":"addPickJob",`+
				`"params":{"a=b":{"path":"orderRef"},"email":{"path":"consumer.email"}},"body":{"a":1}}`),
				"template", "show", "rush")

			// then
			Expect(driver.m.templates.open.doc).To(BeNil())
			Expect(driver.m.templates.open.form).To(BeFalse())
			Expect(driver.view()).To(ContainSubstring("reading rush failed"))
			Expect(driver.view()).To(ContainSubstring(`parameter "a=b" cannot contain "="`))
		})

		It("say so when the template declares none", func() {
			// given
			driver.openTemplate(docFor("addPickJob"))

			// when
			driver.press("p")

			// then
			Expect(driver.m.templates.open.form).To(BeFalse())
			Expect(driver.view()).To(ContainSubstring("rush declares no parameters."))
		})
	})

	Describe("rendering", func() {
		BeforeEach(func() {
			driver.showTemplates(oneTemplate)
			driver.openTemplate(rushDoc)
		})

		It("asks for a required value first, and runs nothing", func() {
			// given
			startedBefore := len(driver.r.started)

			// when
			driver.press("R")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
			Expect(driver.m.templates.open.form).To(BeTrue())
			Expect(driver.view()).To(ContainSubstring("Give a value for email first"))
		})

		It("runs template render for the project on screen, and shows the body it printed", func() {
			// given
			driver.press("p")
			driver.fillParam(0, "a@b.de")

			// when / then
			driver.press("R")

			id := driver.lookup(pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)
			Expect(driver.r.invocation(id).Project).To(Equal("staging"))
			Expect(driver.r.stdin(id)).To(BeEmpty())

			driver.finishID(id, ok(rendered))
			Expect(driver.view()).To(ContainSubstring("Rendered body"))
			Expect(driver.view()).To(ContainSubstring(`"email": "a@b.de"`))
			Expect(driver.view()).To(ContainSubstring("Rendered. S sends it; nothing has been sent yet."))
			Expect(driver.m.current).To(Equal(tabTemplates))
		})

		It("shows what the render warned about", func() {
			// given
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("R")

			// when
			driver.finish(Result{Stdout: []byte(rendered), Stderr: []byte("Warning: addPickJob is deprecated.\n")},
				pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)

			// then
			Expect(driver.view()).To(ContainSubstring("Warning: addPickJob is deprecated."))
		})

		It("says why it failed", func() {
			// given
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("R")

			// when
			driver.finish(failed(exitcode.Usage, "Error: consumer.email is a string"), pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)

			// then
			Expect(driver.view()).To(ContainSubstring("rendering rush failed: exit 2"))
			Expect(driver.view()).To(ContainSubstring("Saved body"))
		})

		It("fits the screen when the description wraps onto several rows", func() {
			// given
			driver.press("esc")
			long := strings.Repeat("A rush pick job for the flagship store. ", 6)
			doc := strings.Replace(rushDoc, `"description": "Rush pick job"`, `"description": "`+long+`"`, 1)
			doc = strings.Replace(doc, `"big": 9007199254740993`, `"lines": [`+strings.Repeat(`1,`, 40)+`1]`, 1)
			driver.openTemplate(doc)

			const width, height = 40, 24

			// when
			view := ansi.Strip(driver.m.templates.view(width, height))

			// then
			rows := strings.Split(view, "\n")
			Expect(len(rows)).To(BeNumerically("<=", height), view)
			for _, row := range rows {
				Expect(ansi.StringWidth(row)).To(BeNumerically("<=", width), row)
			}
			Expect(view).To(ContainSubstring("Saved body"))
		})

		It("keeps the body it draws, and draws it the same however narrow the screen", func() {
			// when / then
			lines := driver.m.templates.open.lines
			Expect(lines).NotTo(BeEmpty())
			kept := slices.Clone(lines)

			driver.m.templates.view(12, 40)
			driver.press("down")
			Expect(driver.m.templates.open.lines).To(HaveLen(len(lines)))
			Expect(&driver.m.templates.open.lines[0]).To(BeIdenticalTo(&lines[0]), "worked out once, not on every key")
			Expect(driver.m.templates.open.lines).To(Equal(kept), "clipping a row for the screen changes nothing kept")
		})

		It("keeps at most 10,000 lines of a body, and says how many more there are", func() {
			// given
			driver.press("esc")
			items := strings.TrimSuffix(strings.Repeat(`1,`, 20_000), ",")

			// when / then
			driver.openTemplate(`{"schemaVersion":1,"operationId":"addPickJob","body":{"items":[` + items + `]}}`)

			lines := driver.m.templates.open.lines
			Expect(lines).To(HaveLen(maxBodyLines + 1))
			Expect(lines[maxBodyLines]).To(ContainSubstring("10004 more lines not shown"))

			driver.m.templates.open.scroll = driver.m.templates.maxScroll(driver.m.templates.open)
			Expect(driver.view()).To(ContainSubstring("more lines not shown"))
		})

		It("scrolls the body", func() {
			// given
			first := driver.m.templates.open.scroll

			// when / then
			driver.press("down", "down")
			Expect(driver.m.templates.open.scroll).To(Equal(first + 2))
			driver.press("up", "up", "up")
			Expect(driver.m.templates.open.scroll).To(BeZero())
		})
	})

	Describe("render and send", func() {
		// sendRush renders rush with its required value, and answers the render.
		sendRush := func(result Result) {
			GinkgoHelper()
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("S")
			driver.finish(result, pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)
		}

		BeforeEach(func() {
			driver.showTemplates(oneTemplate)
			driver.openTemplate(rushDoc)
		})

		It("hands a write to the Request screen, which asks before it sends the body on stdin", func() {
			// when / then
			sendRush(ok(rendered))

			Expect(driver.m.current).To(Equal(tabRequest))
			Expect(driver.view()).To(ContainSubstring("Send Create a pick job to staging?"))
			Expect(driver.view()).To(ContainSubstring("runs: fft picking add-pick-job --file - --project staging"))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")), "nothing is sent before the answer")

			driver.press("y")
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")), "a y at once is not an answer")

			driver.wait()
			driver.press("y")
			sent := driver.last()
			Expect(sent.Args).To(Equal([]string{"picking", "add-pick-job", "--file", "-"}))
			Expect(string(sent.Stdin)).To(Equal(rendered))
			Expect(sent.Project).To(Equal("staging"))
			Expect(driver.m.current).To(Equal(tabResponse))
		})

		It("sends nothing when the write is declined", func() {
			// given
			sendRush(ok(rendered))
			driver.wait()

			// when
			driver.press("n")

			// then
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))
			Expect(driver.m.request.body).To(Equal([]byte(rendered)), "the body stays in the form")
		})

		It("puts what the render warned about to the user first, and sends nothing on no", func() {
			// when / then
			sendRush(Result{Stdout: []byte(rendered),
				Stderr: []byte("Warning: rush was saved under project \"prod\", and the active project is \"staging\".\n")})

			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.view()).To(ContainSubstring("Rendering rush warned. Send it anyway?"))
			Expect(driver.view()).To(ContainSubstring(`Warning: rush was saved under project "prod"`))
			Expect(driver.m.templates.equivalent().line).To(Equal("fft template render rush --set-string 'email=a@b.de' --project staging | " +
				"fft picking add-pick-job --file - --project staging"))
			Expect(driver.view()).To(ContainSubstring("runs: fft template render rush"))

			driver.press("y")
			Expect(driver.m.templates.dialog).NotTo(BeNil(), "a y at once is not an answer")

			driver.wait()
			driver.press("n")
			Expect(driver.m.templates.dialog).To(BeNil())
			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))
		})

		It("still asks about the write once the warnings are acknowledged", func() {
			// given
			sendRush(Result{Stdout: []byte(rendered), Stderr: []byte("Warning: addPickJob is deprecated.\n")})
			driver.wait()

			// when / then
			driver.press("y")

			Expect(driver.m.current).To(Equal(tabRequest))
			Expect(driver.view()).To(ContainSubstring("Send Create a pick job to staging?"))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))

			driver.wait()
			driver.press("y")
			Expect(driver.last().Args).To(Equal([]string{"picking", "add-pick-job", "--file", "-"}))
		})

		It("sends a read at once, and shows its response", func() {
			// given
			driver.press("esc")
			driver.openTemplate(docFor("searchPickJobs"))
			driver.press("S")

			// when
			driver.finish(ok(`{"a":1}`), pinned(docFor("searchPickJobs"), "template", "render", "rush")...)

			// then
			Expect(driver.last().Args).To(Equal([]string{"picking", "search", "--file", "-"}))
			Expect(string(driver.last().Stdin)).To(Equal(`{"a":1}`))
			Expect(driver.m.current).To(Equal(tabResponse))
		})

		It("leaves the question to a command that asks its own, and never adds --yes", func() {
			// given
			driver.press("esc")
			driver.openTemplate(docFor("purgeListings"))
			driver.press("S")

			// when / then
			driver.finish(ok(`{"a":1}`), pinned(docFor("purgeListings"), "template", "render", "rush")...)

			id := driver.lookup("listing", "purge", "--file", "-")
			Expect(driver.m.request.dialog).To(BeNil())

			driver.ask(id, "Purge 12 listings?", "purge")
			Expect(driver.view()).To(ContainSubstring("Type purge to confirm."))
		})

		It("waits for what the command needs beyond the body, and sends it once given", func() {
			// given
			driver.press("esc")
			driver.openTemplate(docFor("replaceFacility"))
			driver.press("S")

			// when / then
			driver.finish(ok(`{"a":1}`), pinned(docFor("replaceFacility"), "template", "render", "rush")...)

			Expect(driver.m.current).To(Equal(tabRequest))
			Expect(driver.view()).To(ContainSubstring("Fill in what the command still needs"))
			Expect(driver.view()).To(ContainSubstring("<id> is required"))
			Expect(driver.view()).To(ContainSubstring("Body: 7 bytes, sent on stdin"))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("facility")))

			driver.fill(0, "BER-01")
			driver.press("s")
			driver.wait()
			driver.press("y")
			Expect(driver.last().Args).To(Equal([]string{"facility", "update", "BER-01", "--file", "-"}))
			Expect(string(driver.last().Stdin)).To(Equal(`{"a":1}`))
		})

		DescribeTable("renders nothing for a template it cannot send",
			func(doc, says string) {
				// given
				driver.press("esc")
				driver.openTemplate(doc)
				startedBefore := len(driver.r.started)

				// when
				driver.press("S")

				// then
				Expect(driver.r.started).To(HaveLen(startedBefore))
				Expect(driver.view()).To(ContainSubstring(says))
			},
			Entry("no operation", docFor(""), "rush names no operation"),
			Entry("an operation this fft does not know", docFor("goneOperation"), "This fft has no operation goneOperation"),
			Entry("an operation that takes no body", docFor("deleteFacility"), "fft facility delete takes no request body"),
		)

		It("renders only the template it showed, and sends nothing once the file has changed", func() {
			// given
			driver.press("esc")
			driver.openTemplate(docFor("searchPickJobs"))
			driver.press("S")

			// when / then
			driver.finish(failed(exitcode.Conflict, `Error: the template "rush" has changed`),
				pinned(docFor("searchPickJobs"), "template", "render", "rush")...)

			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))
			Expect(driver.view()).To(ContainSubstring("rush changed on disk after it was opened, so nothing was rendered or sent."))

			changed := docFor("purgeListings")
			driver.finish(ok(changed), "template", "show", "rush")
			Expect(driver.view()).To(ContainSubstring("operation  purgeListings"))
			Expect(driver.view()).To(ContainSubstring("It has been read again"))

			driver.press("S")
			driver.lookup(pinned(changed, "template", "render", "rush")...)
		})

		It("sends nothing when the project changed while the template rendered", func() {
			// given
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("S")
			driver.m.projects.selectProject("prod")

			// when
			driver.finish(ok(rendered), pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)

			// then
			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.view()).To(ContainSubstring("The project changed while the template rendered, so nothing was sent."))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))
		})

		It("sends nothing when the project changed while its warnings were read", func() {
			// given
			sendRush(Result{Stdout: []byte(rendered), Stderr: []byte("Warning: addPickJob is deprecated.\n")})
			driver.m.projects.selectProject("prod")
			driver.wait()

			// when
			driver.press("y")

			// then
			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.view()).To(ContainSubstring("The project changed before the template was sent"))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))
		})

		It("sends nothing, and takes the user nowhere, once they have moved on", func() {
			// given
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("S", "esc", "2")

			// when / then
			driver.finish(ok(rendered), pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)

			Expect(driver.m.current).To(Equal(tabOperations))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))
			driver.press("5")
			Expect(driver.view()).To(ContainSubstring("nothing was sent: you had moved on"))
		})

		It("leaves a read-only refusal to fft, and says it is coming", func() {
			// given
			driver.m.s.readOnlyFloor = true

			// when / then
			sendRush(ok(rendered))

			Expect(driver.view()).To(ContainSubstring("fft will refuse it and send nothing"))
			driver.wait()
			driver.press("y")
			Expect(driver.last().Args).To(Equal([]string{"picking", "add-pick-job", "--file", "-"}))
		})
	})

	Describe("a name that resolves to another template than the list showed", func() {
		// The list was read while only the user template existed; show resolves the
		// name once a project template of the same name has appeared.
		const movedDoc = `{"schemaVersion":1,"operationId":"addPickJob","body":{"a":1},
		  "resolved":{"name":"rush","scope":"project","path":"/work/.fft/templates/rush.json"}}`
		const shadowWarning = "Warning: rush resolved to the project template /work/.fft/templates/rush.json, " +
			"which shadows a user template of the same name.\n"

		BeforeEach(func() {
			driver.showTemplates(oneTemplate)
			driver.press("enter")
			driver.finish(Result{Stdout: []byte(movedDoc), Stderr: []byte(shadowWarning)}, "template", "show", "rush")
		})

		It("is headed with the scope and the file show read, and says what show warned", func() {
			// when
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("rush  project scope"))
			Expect(view).To(ContainSubstring("/work/.fft/templates/rush.json"))
			Expect(view).NotTo(ContainSubstring("/home/u/.local/share/fft/templates/rush.json"))
			Expect(view).To(ContainSubstring("The list showed the user template rush; the name now reads the project one"))
			Expect(view).To(ContainSubstring("which shadows a user template of the same name."))
		})

		It("names the template show read in the question before its body is sent", func() {
			// given
			driver.press("S")

			// when
			driver.finish(ok(`{"a":1}`), pinned(movedDoc, "template", "render", "rush")...)

			// then
			Expect(driver.view()).To(ContainSubstring("The body, 7 bytes, from the project template rush"))
			Expect(driver.view()).To(ContainSubstring("(/work/.fft/templates/rush.json):"))
			Expect(driver.view()).NotTo(ContainSubstring("from the user template"))
		})

		It("removes the template show read", func() {
			// when
			driver.press("x")

			// then
			Expect(driver.last().Args).To(Equal([]string{"template", "remove", "rush", "--local"}))
		})
	})

	Describe("the body a question about sending a template shows", func() {
		projectList := strings.NewReplacer(`"scope":"user"`, `"scope":"project"`,
			`/home/u/.local/share/fft/templates/rush.json`, `/work/.fft/templates/rush.json`).Replace(oneTemplate)
		long := `{"lines":[` + strings.TrimSuffix(strings.Repeat(`{"sku":"A-1"},`, 30), ",") + `]}`

		// sendProject renders the project template rush for addPickJob, and answers
		// the render with body.
		sendProject := func(body string) {
			GinkgoHelper()
			driver.showTemplates(projectList)
			driver.openTemplate(docFor("addPickJob"))
			driver.press("S")
			driver.finish(ok(body), pinned(docFor("addPickJob"), "template", "render", "rush")...)
		}

		It("names a project template and its file, and starts the body, before a write goes", func() {
			// when
			sendProject(long)
			view := driver.view()

			// then
			Expect(view).To(ContainSubstring("Send Create a pick job to staging?"))
			Expect(view).To(ContainSubstring("The body, " + strconv.Itoa(len(long)) + " bytes, from the project template rush"))
			Expect(view).To(ContainSubstring("(/work/.fft/templates/rush.json):"))
			Expect(view).To(ContainSubstring(`"lines": [`))
			Expect(view).To(ContainSubstring(`"sku": "A-1"`))
			Expect(view).To(ContainSubstring("… 82 more lines"))
			Expect(view).To(ContainSubstring("y yes · n no"))
		})

		It("names a user template without a file", func() {
			// given
			driver.showTemplates(oneTemplate)
			driver.openTemplate(docFor("addPickJob"))
			driver.press("S")

			// when
			driver.finish(ok(`{"a":1}`), pinned(docFor("addPickJob"), "template", "render", "rush")...)

			// then
			Expect(driver.view()).To(ContainSubstring("The body, 7 bytes, from the user template rush:"))
			Expect(driver.view()).To(ContainSubstring(`"a": 1`))
			Expect(driver.view()).NotTo(ContainSubstring("more line"))
		})

		It("shows fewer lines of the body on a short terminal, and never cuts off the answer", func() {
			// given
			driver.send(tea.WindowSizeMsg{Width: 80, Height: 24})
			sendProject(long)

			// when
			content := strings.Split(driver.view(), "\n")

			// then
			Expect(len(content)).To(BeNumerically("<=", 24))
			Expect(driver.view()).To(ContainSubstring("y yes · n no"))
			Expect(driver.view()).To(ContainSubstring("from the project template rush"))
			Expect(driver.view()).To(MatchRegexp(`… \d+ more lines`))
		})

		It("draws nothing out of the body that a terminal would act on", func() {
			// when / then
			sendProject("{\"note\":\"\\u001b]52;c;cGF5bG9hZA==\\u0007\\u001b[2J\"}")

			Expect(driver.view()).To(ContainSubstring("]52;c;cGF5bG9hZA=="), "the line is drawn")
			content := driver.m.View().Content
			Expect(content).NotTo(ContainSubstring("\x1b]"))
			Expect(content).NotTo(ContainSubstring("\x1b[2J"))
			Expect(content).NotTo(ContainSubstring("\a"))
		})

		It("is shown with a render's warnings, before anything is handed over", func() {
			// given
			driver.showTemplates(projectList)
			driver.openTemplate(docFor("addPickJob"))
			driver.press("S")

			// when
			driver.finish(Result{Stdout: []byte(`{"a":1}`), Stderr: []byte("Warning: addPickJob is deprecated.\n")},
				pinned(docFor("addPickJob"), "template", "render", "rush")...)

			// then
			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.view()).To(ContainSubstring("from the project template rush"))
			Expect(driver.view()).To(ContainSubstring(`"a": 1`))
		})

		It("is shown under the question a command asks for itself", func() {
			// given
			driver.showTemplates(projectList)
			driver.openTemplate(docFor("purgeListings"))
			driver.press("S")
			driver.finish(ok(`{"a":1}`), pinned(docFor("purgeListings"), "template", "render", "rush")...)
			id := driver.lookup("listing", "purge", "--file", "-")

			// when
			driver.ask(id, "Purge 12 listings?", "purge")

			// then
			Expect(driver.view()).To(ContainSubstring("Type purge to confirm."))
			Expect(driver.view()).To(ContainSubstring("The body, 7 bytes, from the project template rush"))
			Expect(driver.view()).To(ContainSubstring(`"a": 1`))
		})

		It("stops naming the template once the body has been edited", func() {
			// given
			driver.showTemplates(oneTemplate)
			driver.openTemplate(docFor("replaceFacility"))
			driver.press("S")
			driver.finish(ok(`{"a":1}`), pinned(docFor("replaceFacility"), "template", "render", "rush")...)
			driver.press("e")
			driver.editorExits([]byte(`{"a":2}`), nil)
			driver.fill(0, "BER-01")

			// when
			driver.press("s")

			// then
			Expect(driver.view()).To(ContainSubstring("The body, 7 bytes:"))
			Expect(driver.view()).NotTo(ContainSubstring("template rush"))
		})
	})

	Describe("a Request form holding work that was never sent", func() {
		// sendSearch renders the search template, and hands its body over.
		sendSearch := func() {
			GinkgoHelper()
			driver.showTemplates(oneTemplate)
			driver.openTemplate(docFor("searchPickJobs"))
			driver.press("S")
			driver.finish(ok(`{"a":1}`), pinned(docFor("searchPickJobs"), "template", "render", "rush")...)
		}

		BeforeEach(func() {
			driver.request(opReplaceFacility)
			driver.fill(0, "BER-01")
			driver.m.request.body = []byte(`{"mine":true}`)
		})

		It("is not replaced before the user says so, and says what would be lost", func() {
			// when / then
			sendSearch()

			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.view()).To(ContainSubstring("Replace the Request form for Replace a facility?"))
			Expect(driver.view()).To(ContainSubstring("It holds 1 filled-in field and a 13-byte body"))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))

			driver.press("y")
			Expect(driver.m.request.op.ID).To(Equal("replaceFacility"), "a y at once is not an answer")

			driver.wait()
			driver.press("n")
			Expect(driver.m.current).To(Equal(tabTemplates))
			Expect(driver.m.request.op.ID).To(Equal("replaceFacility"))
			Expect(driver.m.request.fields[0].value()).To(Equal("BER-01"))
			Expect(driver.m.request.body).To(Equal([]byte(`{"mine":true}`)))
			Expect(driver.r.commandLines()).NotTo(ContainElement(HavePrefix("picking")))
		})

		It("is replaced, and the template's body sent, once the user says yes", func() {
			// given
			sendSearch()
			driver.wait()

			// when
			driver.press("y")

			// then
			Expect(driver.last().Args).To(Equal([]string{"picking", "search", "--file", "-"}))
			Expect(string(driver.last().Stdin)).To(Equal(`{"a":1}`))
			Expect(driver.m.current).To(Equal(tabResponse))
		})

		It("is replaced without a question once it has been sent as it is", func() {
			// given
			driver.press("s")
			driver.wait()
			driver.press("y")
			driver.lookup("facility", "update", "BER-01", "--file", "-")

			// when
			sendSearch()

			// then
			Expect(driver.m.templates.dialog).To(BeNil())
			Expect(driver.last().Args).To(Equal([]string{"picking", "search", "--file", "-"}))
		})

		It("is replaced without a question when it holds nothing the user typed", func() {
			// given
			driver.request(opAddPickJob)
			driver.m.request.body = []byte(sampleOf(opAddPickJob))

			// when
			sendSearch()

			// then
			Expect(driver.m.templates.dialog).To(BeNil())
			Expect(driver.m.current).To(Equal(tabResponse))
		})
	})

	Describe("an answer that arrives while the list is read again", func() {
		It("still hands over a render that a save on the Request screen finished during", func() {
			// given
			driver.request(opAddPickJob)
			driver.m.request.body = []byte(`{"a":1}`)
			driver.press("t")
			driver.m.request.dialog.(*inputDialog).input.SetValue("other")
			driver.press("enter")
			saveID := driver.lookup("template", "save", "other", "--operation", "addPickJob", "--file", "-")

			driver.showTemplates(oneTemplate)
			driver.openTemplate(rushDoc)
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("S")
			renderID := driver.lookup(pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)

			driver.finishID(saveID, ok(`{"template":"other","path":"/home/u/.local/share/fft/templates/other.json"}`))
			driver.lookup("template", "list")

			// when
			driver.finishID(renderID, ok(rendered))

			// then
			Expect(driver.m.current).To(Equal(tabRequest))
			Expect(driver.view()).To(ContainSubstring("Send Create a pick job to staging?"))
		})

		It("still shows a template whose show a removal finished during", func() {
			// given
			driver.showTemplates(`[{"name":"rush","scope":"user"},{"name":"b","scope":"user"}]`)
			driver.press("x")
			removeID := driver.lookup("template", "remove", "rush")
			driver.press("down", "enter")
			showID := driver.lookup("template", "show", "b")

			driver.finishID(removeID, ok(`{"template":"rush"}`))

			// when
			driver.finishID(showID, ok(docFor("addPickJob")))

			// then
			Expect(driver.view()).NotTo(ContainSubstring("Reading the template…"))
			Expect(driver.view()).To(ContainSubstring("Saved body"))
		})

		It("still shows a render that a declined removal finished during", func() {
			// given
			driver.showTemplates(oneTemplate)
			driver.openTemplate(rushDoc)
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("R")
			renderID := driver.lookup(pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)
			driver.press("esc", "x")
			driver.finish(failed(exitcode.Usage, "Error: cancelled"), "template", "remove", "rush")
			driver.lookup("template", "list")

			// when
			driver.finishID(renderID, ok(rendered))

			// then
			Expect(driver.view()).To(ContainSubstring("Rendered body"))
			Expect(driver.view()).NotTo(ContainSubstring("Rendering rush…"))
		})

		It("says nothing more about a render once esc has left its template", func() {
			// given
			driver.showTemplates(oneTemplate)
			driver.openTemplate(rushDoc)
			driver.press("p")
			driver.fillParam(0, "a@b.de")
			driver.press("R", "esc", "esc")

			// when
			driver.finish(ok(rendered), pinned(rushDoc, "template", "render", "rush", "--set-string", "email=a@b.de")...)

			// then
			Expect(driver.m.templates.open).To(BeNil())
			Expect(driver.view()).NotTo(ContainSubstring("Rendering rush…"))
		})
	})

	DescribeTable("puts a template name that starts with a dash after every flag",
		func(key string, flags ...string) {
			// given
			driver.showTemplates(`[{"name":"-y","scope":"project","operationId":"addPickJob"}]`)
			if key != "enter" {
				driver.press("enter")
				driver.finish(ok(docFor("addPickJob")), "template", "show", "--", "-y")
			}
			if key == "R" {
				flags = pinned(docFor("addPickJob"), flags...)
			}

			// when
			driver.press(key)

			// then
			driver.lookup(append(flags, "--", "-y")...)
		},
		Entry("show", "enter", "template", "show"),
		Entry("render", "R", "template", "render"),
		Entry("remove", "x", "template", "remove", "--local"),
	)

	Describe("removing a template", func() {
		It("runs template remove, whose own question is the confirmation, and reads the list again", func() {
			// given
			driver.showTemplates(oneTemplate)

			// when / then
			driver.press("x")

			id := driver.lookup("template", "remove", "rush")
			Expect(driver.m.templates.dialog).To(BeNil(), "the command asks, not the screen")

			driver.ask(id, "Remove the template rush (/home/u/.local/share/fft/templates/rush.json)?", "")
			Expect(driver.view()).To(ContainSubstring("Remove the template rush"))
			driver.wait()
			driver.press("y")
			Expect(driver.r.answers).To(ConsistOf(answer{run: id, question: 1, yes: true}))

			driver.finishID(id, ok(`{"template":"rush"}`))
			Expect(driver.view()).To(ContainSubstring("Removed rush."))
			driver.lookup("template", "list")
		})

		It("names the project scope for a project template", func() {
			// given
			driver.showTemplates(strings.Replace(oneTemplate, `"scope":"user"`, `"scope":"project"`, 1))

			// when
			driver.press("x")

			// then
			driver.lookup("template", "remove", "rush", "--local")
		})

		It("leaves a template of the same name in the other scope open", func() {
			// given
			driver.showTemplates(`[{"name":"rush","scope":"project"},{"name":"b","scope":"user"}]`)
			driver.openTemplate(rushDoc)
			driver.m.templates.remove(templateRow{Name: "rush", Scope: "user"})

			// when
			driver.finish(ok(`{"template":"rush"}`), "template", "remove", "rush")

			// then
			Expect(driver.m.templates.open).NotTo(BeNil())
			Expect(driver.m.templates.open.row.Scope).To(Equal("project"))
		})

		It("says nothing was removed when its question is answered no, and that is no failure", func() {
			// given
			driver.showTemplates(oneTemplate)
			driver.openTemplate(rushDoc)
			driver.press("x")
			id := driver.lookup("template", "remove", "rush")
			driver.ask(id, "Remove the template rush?", "")
			driver.wait()

			// when / then
			driver.press("n")
			Expect(driver.r.answers).To(ConsistOf(answer{run: id, question: 1, yes: false}))
			driver.finishID(id, failed(exitcode.Usage, "Error: cancelled"))

			Expect(driver.view()).To(ContainSubstring("Nothing was removed."))
			Expect(driver.view()).NotTo(ContainSubstring("failed"))
			Expect(driver.m.templates.open).NotTo(BeNil())
			Expect(driver.m.s.declined).To(BeEmpty(), "forgotten once the run has been reported")
		})

		It("says why nothing was removed when the command failed", func() {
			// given
			driver.showTemplates(oneTemplate)
			driver.openTemplate(rushDoc)
			driver.press("x")

			// when
			driver.finish(failed(exitcode.General, "Error: remove: permission denied"), "template", "remove", "rush")

			// then
			Expect(driver.view()).To(ContainSubstring("removing rush failed: exit 1"))
			Expect(driver.view()).To(ContainSubstring("permission denied"))
			Expect(driver.m.templates.open).NotTo(BeNil())
		})
	})
})

var _ = Describe("saving a request as a template", func() {
	var driver *harness

	BeforeEach(func() {
		driver = newHarness(Options{Catalog: templateCatalog{}})
		driver.loaded(twoProjects, validToken)
		driver.request(opAddPickJob)
	})

	It("needs a body first", func() {
		// when
		driver.press("t")

		// then
		Expect(driver.m.request.dialog).To(BeNil())
		Expect(driver.view()).To(ContainSubstring("There is no body to save yet"))
	})

	It("is not offered for a command without a body", func() {
		// when / then
		driver.request(opListFacilities)
		Expect(driver.view()).NotTo(ContainSubstring("save as template"))
		driver.press("t")
		Expect(driver.view()).To(ContainSubstring("takes no request body, so there is nothing to save"))
	})

	Describe("with a body", func() {
		BeforeEach(func() {
			driver.m.request.body = []byte(`{"pickLineItems":[]}`)
		})

		// saveAs answers the name question with name.
		saveAs := func(name string) {
			GinkgoHelper()
			driver.press("t")
			Expect(driver.view()).To(ContainSubstring("Save this request's body as a template named:"))
			Expect(driver.view()).To(ContainSubstring("not the repository's"))
			in := driver.m.request.dialog.(*inputDialog)
			Expect(in.input.Value()).To(Equal("addPickJob"))
			in.input.SetValue(name)
			driver.press("enter")
		}

		It("runs template save for the operation, with the body on stdin, for the project on screen", func() {
			// when / then
			saveAs("rush")

			id := driver.lookup("template", "save", "rush", "--operation", "addPickJob", "--file", "-")
			Expect(driver.r.stdin(id)).To(Equal(`{"pickLineItems":[]}`))
			Expect(driver.r.invocation(id).Project).To(Equal("staging"))
			Expect(driver.view()).To(ContainSubstring("Saving the template rush…"))

			driver.finishID(id, ok(`{"template":"rush"}`))
			Expect(driver.view()).To(ContainSubstring("Saved the body as the template rush."))
		})

		It("shows what save said beside succeeding", func() {
			// given
			saveAs("rush")

			// when
			driver.finish(Result{
				Stdout: []byte(`{"template":"rush","path":"/home/u/.local/share/fft/templates/rush.json"}`),
				Stderr: []byte("Dropped the top-level \"version\": replaying a saved version is a guaranteed 409.\n" +
					"Saved rush. Render it with 'fft template render rush'.\n"),
			}, "template", "save", "rush", "--operation", "addPickJob", "--file", "-")

			// then
			Expect(driver.view()).To(ContainSubstring("Saved the body as the template rush. The Templates screen (5) renders"))
			Expect(driver.view()).To(ContainSubstring(`Dropped the top-level "version"`))
		})

		It("does not promise the Templates screen renders a template a project one hides", func() {
			// given
			saveAs("rush")

			// when
			driver.finish(Result{
				Stdout: []byte(`{"template":"rush","path":"/home/u/.local/share/fft/templates/rush.json",` +
					`"shadowedBy":"/work/.fft/templates/rush.json"}`),
				Stderr: []byte("Warning: Saved rush, but the project template /work/.fft/templates/rush.json has the same name.\n"),
			}, "template", "save", "rush", "--operation", "addPickJob", "--file", "-")

			// then
			Expect(driver.view()).To(ContainSubstring("but a project template of the same name hides it"))
			Expect(driver.view()).NotTo(ContainSubstring("renders and sends it"))
			Expect(driver.view()).To(ContainSubstring("/work/.fft/templates/rush.json has the same name"))
		})

		It("has the Templates screen read its list again", func() {
			// given
			driver.press("5")
			driver.finish(ok(`[]`), "template", "list")
			driver.press("3")

			saveAs("rush")

			// when
			driver.finish(ok(`{}`), "template", "save", "rush", "--operation", "addPickJob", "--file", "-")
			driver.press("5")

			// then
			driver.lookup("template", "list")
		})

		It("puts a name that starts with a dash after the flags, where fft refuses it as a name", func() {
			// when
			saveAs("-rush")

			// then
			driver.lookup("template", "save", "--operation", "addPickJob", "--file", "-", "--", "-rush")
		})

		It("says why it was not saved", func() {
			// given
			saveAs("rush")

			// when
			driver.finish(failed(exitcode.Usage, `Error: there is already a user template named "rush": pass --force to replace it`),
				"template", "save", "rush", "--operation", "addPickJob", "--file", "-")

			// then
			Expect(driver.view()).To(ContainSubstring("saving the template rush failed: exit 2"))
			Expect(driver.view()).To(ContainSubstring("there is already a user template"))
		})

		It("saves nothing on esc", func() {
			// given
			startedBefore := len(driver.r.started)

			// when
			driver.press("t", "esc")

			// then
			Expect(driver.r.started).To(HaveLen(startedBefore))
		})

		It("refuses a body that is not JSON", func() {
			// given
			driver.m.request.body = []byte(`{`)

			// when
			driver.press("t")

			// then
			Expect(driver.m.request.dialog).To(BeNil())
			Expect(driver.view()).To(ContainSubstring("the body is not valid JSON"))
		})
	})
})
