package main

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/tui"
)

// The Projects screen in internal/tui builds these command lines and decodes what
// they print. It cannot import this package, so this is where the two halves are
// checked against each other: each invocation below is the one the screen sends,
// and each key asserted on is one the screen reads.
var _ = Describe("the commands behind the TUI's Projects screen", func() {
	var (
		harness *cli
		runner  *cliRunner
	)

	BeforeEach(func() {
		harness = newCLI()
		runner = harness.newRunner()
	})

	run := func(invocation tui.Invocation) tui.Result {
		GinkgoHelper()
		id := start(runner, invocation)
		return awaitDone(runner, id)[id]
	}

	succeeds := func(invocation tui.Invocation) map[string]any {
		GinkgoHelper()
		result := run(invocation)
		Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)
		var doc map[string]any
		Expect(json.Unmarshal(result.Stdout, &doc)).To(Succeed(), "stdout: %s", result.Stdout)
		return doc
	}

	// add is the form's invocation: both secrets on stdin, neither in the arguments.
	add := func(name string) tui.Invocation {
		return tui.Invocation{
			Args: []string{"project", "add", name,
				"--base-url", "https://" + name + ".example.com",
				"--username", "bot", "--project-id", "acme", "--env", "pre",
				"--api-key-stdin", "--password-stdin"},
			Stdin:     []byte("AIzaSyFromTheForm\npassword from the form"),
			Exclusive: true,
		}
	}

	It("adds a project from the form's stdin, and says whether it became the active one", func() {
		// when / then
		// Each add is checked before the next: the keychain must hold the first
		// project's secrets alone, and only the first add becomes the active one.
		doc := succeeds(add("qa"))
		Expect(doc).To(HaveKeyWithValue("name", "qa"))
		Expect(doc).To(HaveKeyWithValue("active", true))
		Expect(harness.secrets.Snapshot()).To(Equal(map[string]string{
			"fft:qa:apiKey":   "AIzaSyFromTheForm",
			"fft:qa:password": "password from the form",
		}))

		Expect(succeeds(add("qa2"))).To(HaveKeyWithValue("active", false))
	})

	When("two projects are configured", func() {
		BeforeEach(func() {
			succeeds(add("qa"))
			succeeds(add("prod"))
		})

		It("lists them with the fields the table and the badge read", func() {
			// when
			result := run(tui.Invocation{Args: []string{"project", "list"}})

			// then
			Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)

			var rows []map[string]any
			Expect(json.Unmarshal(result.Stdout, &rows)).To(Succeed())
			Expect(rows).To(HaveLen(2))
			for _, key := range []string{"name", "active", "baseUrl", "email", "credential", "readOnly"} {
				Expect(rows[0]).To(HaveKey(key))
			}
		})

		It("reports the selected project's credential state with the fields the status bar reads", func() {
			// given
			runner.SetProject("prod")

			// when
			doc := succeeds(tui.Invocation{Args: []string{"auth", "status"}})

			// then
			Expect(doc).To(HaveKeyWithValue("project", "prod"))
			for _, key := range []string{"store", "signIn", "token", "expired"} {
				Expect(doc).To(HaveKey(key))
			}
		})

		It("switches, protects, re-arms and removes a project without a terminal to ask on", func() {
			// when / then
			for _, args := range [][]string{
				{"project", "use", "prod"},
				{"project", "read-only", "prod"},
				{"project", "read-only", "prod", "--off", "--yes"},
				{"project", "remove", "qa", "--yes"},
			} {
				result := run(tui.Invocation{Args: args, Exclusive: true})
				Expect(result.ExitCode).To(Equal(exitcode.OK), "%v: %s", args, result.Stderr)
			}

			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.ActiveProject).To(Equal("prod"))
			Expect(fftConfig.Projects).To(HaveLen(1))
			Expect(fftConfig.Projects[0].ReadOnly).To(BeFalse())
		})
	})

	When("fft is running from the environment", func() {
		BeforeEach(func() {
			harness.headless()
			harness.deps.Secrets = nil
		})

		It("lists the environment's project as ephemeral, which is how the screen knows", func() {
			// when
			result := run(tui.Invocation{Args: []string{"project", "list"}})

			// then
			Expect(result.ExitCode).To(Equal(exitcode.OK), "stderr: %s", result.Stderr)

			var rows []map[string]any
			Expect(json.Unmarshal(result.Stdout, &rows)).To(Succeed())
			Expect(rows).To(ConsistOf(HaveKeyWithValue("ephemeral", true)))
		})

		It("refuses the changes the screen refuses before sending them", func() {
			// when
			result := run(tui.Invocation{Args: []string{"project", "use", "env"}, Exclusive: true})

			// then
			Expect(result.ExitCode).To(Equal(exitcode.Config))
			Expect(string(result.Stderr)).To(ContainSubstring("running from the environment"))
		})
	})
})
