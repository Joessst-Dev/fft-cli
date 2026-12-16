package main

import (
	"encoding/json"
	"net/http"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// A GitHub Linux runner has no Secret Service, so go-keyring cannot work there
// at all. Synthesizing an ephemeral project from the environment — and touching
// neither the config file nor the keychain while doing it — is therefore not a
// convenience, it is the only way fft runs in CI.
var _ = Describe("running headless from the environment", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()

		// The credential store is left unset, so that the spec exercises fft's own
		// choice of store rather than one handed to it.
		harness.deps.Secrets = nil

		harness.headless()
	})

	It("synthesizes an ephemeral project with no config file present", func() {
		// when
		exit := harness.run("project", "current")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring(config.EphemeralName))
		Expect(harness.out()).To(ContainSubstring("https://ci.api.fulfillmenttools.com"))
	})

	It("never creates the config file", func() {
		// when / then
		// A sequence of commands, each checked before the next runs; none of them
		// may leave the file behind.
		Expect(harness.run("project", "current")).To(Equal(exitcode.OK))
		Expect(harness.run("project", "list")).To(Equal(exitcode.OK))

		Expect(harness.configPath).NotTo(BeAnExistingFile())
	})

	It("refuses a cleartext FFT_BASE_URL to a real host, end to end, rather than falling back", func() {
		// given
		// The env base URL now runs through the same guard `project add` applies; a
		// bad one is a hard stop (exit 3), not a silent fall-back to the config file.
		harness.setenv(config.EnvBaseURL, "http://ci.api.fulfillmenttools.com")

		// when
		exit := harness.run("project", "current")

		// then
		Expect(exit).To(Equal(exitcode.Config))
		Expect(harness.errOut()).To(ContainSubstring(config.EnvBaseURL))
	})

	It("reads its credentials from the environment rather than the keychain", func() {
		// when
		exit := harness.run("project", "current")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.deps.Secrets.Kind()).To(Equal("env"))
		Expect(harness.out()).To(ContainSubstring("env"))
	})

	It("reports the ephemeral project as the active one", func() {
		// when
		exit := harness.run("project", "list", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var views []struct {
			Name       string `json:"name"`
			Active     bool   `json:"active"`
			Credential string `json:"credential"`
			Ephemeral  bool   `json:"ephemeral"`
		}
		Expect(json.Unmarshal([]byte(harness.out()), &views)).To(Succeed())
		Expect(views).To(HaveLen(1))
		Expect(views[0].Name).To(Equal(config.EphemeralName))
		Expect(views[0].Active).To(BeTrue())
		Expect(views[0].Ephemeral).To(BeTrue())
		Expect(views[0].Credential).To(Equal("env"))
	})

	It("works with an id token instead of a password, for a job that signs in once", func() {
		// given
		harness.setenv(config.EnvPassword, "")
		harness.setenv(config.EnvIDToken, "eyJhbGciOi...")

		// when
		exit := harness.run("project", "current")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring(config.EphemeralName))
	})

	When("only the base URL and an id token are set", func() {
		// The recipe for handing fft a credential that expires within the hour and
		// cannot mint more: a static token is never refreshed, so the Firebase key and
		// the email were never read and must not be demanded.
		const token = "eyJhbGciOiJub25lIn0.e30.static-token"
		var requests *[]*http.Request

		BeforeEach(func() {
			requests = harness.fakeAPI(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write([]byte(permissionsBody))
				Expect(err).NotTo(HaveOccurred())
			})
			harness.setenv(config.EnvPassword, "")
			harness.setenv(config.EnvFirebaseAPIKey, "")
			harness.setenv(config.EnvEmail, "")
			harness.setenv(config.EnvIDToken, token)
		})

		It("reaches the tenant without the key or the email", func() {
			// when
			// The harness's token source stands in for the real one, so this proves the
			// project is synthesized and used — not which token is sent.
			exit := harness.run("auth", "whoami")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(*requests).To(HaveLen(1))
		})

		It("never prints the token on stdout", func() {
			// when / then
			// A sequence: run resets stdout, so each command's output is checked before the next.
			Expect(harness.run("auth", "whoami", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring(token))

			Expect(harness.run("auth", "status", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring(token))

			Expect(harness.run("project", "list", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring(token))
		})

		It("is not headless once a password is set without its key and email", func() {
			// given
			harness.setenv(config.EnvPassword, "ci-secret")

			// when
			exit := harness.run("project", "current")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("no active project"))
		})
	})

	DescribeTable("refusing to manage the config file while the environment is in charge",
		// Writing a config file that the very next command would ignore — because
		// the environment still wins — is worse than refusing: the user would think
		// they had configured something, and they would not have.
		func(args ...string) {
			// when
			code := harness.run(args...)

			// then
			Expect(code).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("running from the environment"))
			Expect(harness.configPath).NotTo(BeAnExistingFile())
		},
		Entry("project add", "project", "add", "staging",
			"--base-url", "https://acme.api.fulfillmenttools.com",
			"--api-key", "AIza", "--email", "a@b.com", "--password-stdin"),
		Entry("project use", "project", "use", "staging"),
		Entry("project remove", "project", "remove", "staging", "--yes"),
	)

	When("only some of the FFT_* variables are set", func() {
		It("ignores them entirely, rather than running against a half-configured tenant", func() {
			// given
			harness.setenv(config.EnvFirebaseAPIKey, "")

			// when
			// With no ephemeral project and no config file, there is nothing to act
			// on — which is exactly the loud failure a misconfigured CI job needs.
			code := harness.run("project", "current")

			// then
			Expect(code).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("no active project"))
		})
	})
})
