package main

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/template"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// awaitEnd reads r's events until run id has finished, and returns its last event.
func awaitEnd(runner tui.Runner, id tui.RunID) tui.RunEvent {
	GinkgoHelper()
	for {
		var event tui.RunEvent
		Eventually(runner.Events()).WithTimeout(runTimeout).Should(Receive(&event))
		if event.ID == id && event.State == tui.RunDone {
			return event
		}
	}
}

var _ = Describe("templates in the TUI", func() {
	const body = `{"order":{"consumer":{"email":"old@example.de"},"id":9007199254740993}}`

	var (
		harness *cli
		dataDir string
	)

	BeforeEach(func() {
		harness = newCLI()
		dataDir = GinkgoT().TempDir()
		harness.setenv("XDG_DATA_HOME", dataDir)
		GinkgoT().Chdir(GinkgoT().TempDir())
	})

	userPath := func(name string) string {
		return filepath.Join(dataDir, "fft", "templates", name+".json")
	}

	// saveRush saves body as the template rush for addOrder, the way the Request
	// screen's t does, pinned to project.
	saveRush := func(runner *cliRunner, project string) {
		GinkgoHelper()
		id := start(runner, tui.Invocation{
			Args:    []string{"template", "save", "--operation", "addOrder", "--file", "-", "rush"},
			Stdin:   []byte(body),
			Project: project,
		})
		event := awaitEnd(runner, id)
		Expect(event.Result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", event.Result.Stderr)
		Expect(event.Invocation.Exclusive).To(BeTrue(), "a save must not run beside another")
	}

	// render renders rush with args, pinned to project.
	render := func(runner *cliRunner, project string, args ...string) tui.Result {
		GinkgoHelper()
		id := start(runner, tui.Invocation{
			Args:    append([]string{"template", "render", "rush"}, args...),
			Project: project,
		})
		result := awaitDone(runner, id)[id]
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		return result
	}

	// sendWith sends stdin through the command the catalog names for addOrder.
	sendWith := func(runner *cliRunner, project string, stdin []byte) tui.Result {
		GinkgoHelper()
		cmd := catalogOps(runner.Catalog())["addOrder"].Command
		Expect(cmd.Body).To(BeTrue())
		id := start(runner, tui.Invocation{
			Args:    append(slices.Clone(cmd.Path), "--file", "-"),
			Stdin:   stdin,
			Project: project,
		})
		return awaitDone(runner, id)[id]
	}

	It("renders a saved template, and its output is what the operation's command sends", func() {
		// given
		api := harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
			answerJSON(w, `{"id":"order-1"}`)
		})
		runner := harness.newRunner()

		saveRush(runner, "prod")
		Expect(userPath("rush")).To(BeAnExistingFile())

		// when / then
		// The render and the send of what it printed are both the subject; the render
		// is checked before its output is sent.
		result := render(runner, "prod", "--set", "order.consumer.email=a@b.de")
		Expect(result.Stderr).To(BeEmpty(), "a template rendered for the project it was saved under warns about nothing")

		sent := sendWith(runner, "prod", result.Stdout)
		Expect(sent.ExitCode).To(Equal(exitcode.OK), "stderr: %s", sent.Stderr)

		calls := api.recorded()
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].Method).To(Equal(http.MethodPost))
		Expect(calls[0].Path).To(Equal("/prod/api/orders"))
	})

	It("carries the body to the tenant exactly, 64-bit ids and all", func() {
		// given
		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			answerJSON(w, `{"id":"order-1"}`)
		})
		runner := harness.newRunner()
		saveRush(runner, "")

		result := render(runner, "", "--set", "order.consumer.email=a@b.de")

		// when
		sent := sendWith(runner, "", result.Stdout)

		// then
		Expect(sent.ExitCode).To(Equal(exitcode.OK), "stderr: %s", sent.Stderr)

		call := api.only()
		Expect(string(call.Body)).To(Equal(`{"order":{"consumer":{"email":"a@b.de"},"id":9007199254740993}}`))
	})

	It("renders only the template show printed, once it has been decoded again as the UI does", func() {
		// given
		runner := harness.newRunner()
		saveRush(runner, "")

		id := start(runner, tui.Invocation{Args: []string{"template", "show", "rush"}})
		shown := awaitDone(runner, id)[id]
		Expect(shown.ExitCode).To(Equal(exitcode.OK), "stderr: %s", shown.Stderr)
		doc, err := template.Decode(shown.Stdout)
		Expect(err).NotTo(HaveOccurred())
		digest, err := template.Digest(doc)
		Expect(err).NotTo(HaveOccurred())

		// when / then
		// A sequence: the digest renders, the file changes under it, and the same
		// digest is then refused.
		render(runner, "", "--if-digest", digest)

		Expect(os.WriteFile(userPath("rush"),
			[]byte(`{"schemaVersion":1,"operationId":"deleteFacility","body":{"a":1}}`), 0o600)).To(Succeed())
		id = start(runner, tui.Invocation{Args: []string{"template", "render", "rush", "--if-digest", digest}})
		changed := awaitDone(runner, id)[id]
		Expect(changed.ExitCode).To(Equal(exitcode.Conflict))
		Expect(changed.Stdout).To(BeEmpty())
	})

	It("warns when the template is rendered for a project other than the one it was saved under", func() {
		// given
		api := harness.configuredTenant(func(w http.ResponseWriter, _ *http.Request) {
			answerJSON(w, `{}`)
		})
		runner := harness.newRunner()
		saveRush(runner, "prod")

		// when
		result := render(runner, "other")

		// then
		Expect(string(result.Stderr)).To(ContainSubstring(`rush was saved under project "prod", and the active project is "other"`))
		Expect(api.recorded()).To(BeEmpty(), "rendering reaches nothing")
	})

	It("refuses to send a rendered write to a read-only project, and sends nothing", func() {
		// given
		api := harness.readOnlyProject(true)
		runner := harness.newRunner()
		runner.SetProject("prod")
		saveRush(runner, "prod")

		result := render(runner, "prod")

		// when
		sent := sendWith(runner, "prod", result.Stdout)

		// then
		Expect(sent.ExitCode).To(Equal(exitcode.ReadOnly))
		Expect(sent.Status).To(BeZero())
		Expect(string(sent.Stderr)).To(ContainSubstring(`project "prod" is read-only`))
		Expect(api.recorded()).To(BeEmpty(), "a read-only project was sent a request")
	})

	It("records the operation, refusing one this fft does not know", func() {
		// given
		runner := harness.newRunner()

		// when
		id := start(runner, tui.Invocation{
			Args:  []string{"template", "save", "--operation", "noSuchOperation", "--file", "-", "rush"},
			Stdin: []byte(body),
		})
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.Usage))
		Expect(string(result.Stderr)).To(ContainSubstring(`there is no operation "noSuchOperation"`))
		Expect(userPath("rush")).NotTo(BeAnExistingFile())
	})

	It("removes a template only once its question is answered, alone", func() {
		// given
		runner := harness.newRunner()
		saveRush(runner, "")

		// when / then
		id := start(runner, tui.Invocation{Args: []string{"template", "remove", "rush"}})
		question := awaitQuestion(runner, id)
		Expect(question.Text).To(ContainSubstring("Remove the template rush"))
		Expect(question.Confirm).To(BeEmpty(), "a y answers it")
		Expect(userPath("rush")).To(BeAnExistingFile())

		runner.Answer(id, question.ID, true)
		event := awaitEnd(runner, id)
		Expect(event.Result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", event.Result.Stderr)
		Expect(event.Invocation.Exclusive).To(BeTrue())
		Expect(userPath("rush")).NotTo(BeAnExistingFile())
	})

	It("keeps a template when its removal is declined", func() {
		// given
		runner := harness.newRunner()
		saveRush(runner, "")
		id := start(runner, tui.Invocation{Args: []string{"template", "remove", "rush"}})
		question := awaitQuestion(runner, id)

		// when
		runner.Answer(id, question.ID, false)
		result := awaitDone(runner, id)[id]

		// then
		Expect(result.ExitCode).To(Equal(exitcode.Usage))
		Expect(userPath("rush")).To(BeAnExistingFile())
	})
})
