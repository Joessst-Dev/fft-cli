package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
	"github.com/Joessst-Dev/fft-cli/internal/testsupport"
)

// addStaging is the canonical non-interactive `project add`: every value as a
// flag, the password piped in. It is what a provisioning script would run.
func addStaging(harness *cli, password string) int {
	harness.stdin.WriteString(password)
	return harness.run("project", "add", "staging",
		"--base-url", "https://acme.api.fulfillmenttools.com",
		"--api-key", "AIzaSyExample",
		"--project-id", "acme",
		"--env", "staging",
		"--username", "bot",
		"--password-stdin")
}

var _ = Describe("fft project add", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	When("every value is given as a flag and the password is piped in", func() {
		BeforeEach(func() {
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))
		})

		It("persists the project to a config file only its owner can read", func() {
			// when / then
			testsupport.ExpectOwnerOnlyFile(harness.configPath)
		})

		It("stores the base URL verbatim, deriving nothing from the project id", func() {
			// when
			fftConfig, err := config.NewStore(harness.configPath).Load()

			// then
			Expect(err).NotTo(HaveOccurred())
			project, ok := fftConfig.Find("staging")
			Expect(ok).To(BeTrue())
			Expect(project.BaseURL).To(Equal("https://acme.api.fulfillmenttools.com"))
		})

		It("builds the email from the username, the project id and the environment", func() {
			// when
			fftConfig, err := config.NewStore(harness.configPath).Load()

			// then
			Expect(err).NotTo(HaveOccurred())
			project, _ := fftConfig.Find("staging")
			Expect(project.Email).To(Equal("bot@ocff-acme-staging.com"))
		})

		It("stores the password and the API key in the keychain, each under its own key, and nothing else", func() {
			// when / then
			Expect(harness.secrets.Snapshot()).To(Equal(map[string]string{
				"fft:staging:password": "s3cret",
				"fft:staging:apiKey":   "AIzaSyExample",
			}))
		})

		It("keeps the password out of the config file", func() {
			// when
			data, err := os.ReadFile(harness.configPath)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("s3cret"))
		})

		It("keeps the API key out of the config file, since it is sensitive", func() {
			// when
			data, err := os.ReadFile(harness.configPath)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("firebaseApiKey"))
			Expect(string(data)).NotTo(ContainSubstring("AIzaSyExample"))
		})

		It("makes the first project the active one", func() {
			// when
			fftConfig, err := config.NewStore(harness.configPath).Load()

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.ActiveProject).To(Equal("staging"))
			Expect(harness.errOut()).To(ContainSubstring(`Project "staging" added and is now active.`))
		})
	})

	When("the login name is entered interactively", func() {
		// The prompt asks for a username, never an email: typing a corporate email
		// there built a wrong ocff address and a failed sign-in, so an "@" is
		// rejected and re-asked. --email remains the way to pass a verbatim address.
		It("rejects an email address, re-asks, and derives the ocff sign-in email from the username", func() {
			// given
			harness.answer("jane@acme.com", "jane", "s3cret")

			// when
			code := harness.run("project", "add", "demo",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--project-id", "acme",
				"--env", "prd")

			// then
			Expect(code).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("Username (login name)"))
			Expect(harness.errOut()).To(ContainSubstring("enter the short login name, not an email address"))

			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			project, ok := fftConfig.Find("demo")
			Expect(ok).To(BeTrue())
			Expect(project.Username).To(Equal("jane"))
			Expect(project.Email).To(Equal("jane@ocff-acme-prd.com"))
		})
	})

	When("the same project is added twice", func() {
		BeforeEach(func() {
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))
		})

		It("refuses, rather than silently replacing what is already there", func() {
			// when
			code := addStaging(harness, "different")

			// then
			Expect(code).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("already configured"))
		})

		It("overwrites it when --force is given", func() {
			// given
			harness.stdin.WriteString("rotated")

			// when
			code := harness.run("project", "add", "staging", "--force",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "someone@acme.com",
				"--password-stdin")

			// then
			Expect(code).To(Equal(exitcode.OK))
			Expect(harness.secrets.Snapshot()).To(HaveKeyWithValue("fft:staging:password", "rotated"))
		})
	})

	When("--email is given", func() {
		It("uses it verbatim rather than deriving one", func() {
			// given
			harness.stdin.WriteString("s3cret")

			// when
			code := harness.run("project", "add", "staging",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "someone@acme.com",
				"--password-stdin")

			// then
			Expect(code).To(Equal(exitcode.OK))

			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			project, _ := fftConfig.Find("staging")
			Expect(project.Email).To(Equal("someone@acme.com"))
		})
	})

	When("stdin is not a terminal and a required flag is missing", func() {
		It("exits 2 and names every flag it still needs, rather than one at a time", func() {
			// when
			code := harness.run("project", "add", "staging")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("--base-url"))
			Expect(harness.errOut()).To(ContainSubstring("--api-key"))
			Expect(harness.errOut()).To(ContainSubstring("--email or --username"))
		})

		It("writes nothing to the config file", func() {
			// when
			exit := harness.run("project", "add", "staging")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.configPath).NotTo(BeAnExistingFile())
		})
	})

	When("the project name contains a colon", func() {
		It("exits 2 and refuses it, because a colon breaks the secret storage key", func() {
			// when
			code := harness.run("project", "add", "a:b",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "someone@acme.com",
				"--password-stdin")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("colon"))
			Expect(harness.configPath).NotTo(BeAnExistingFile())
		})
	})

	When("stdin is not a terminal and --password-stdin was not given", func() {
		It("exits 2 and says to pipe the password in", func() {
			// when
			code := harness.run("project", "add", "staging",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "someone@acme.com")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("--password-stdin"))
		})
	})

	When("--password-stdin is given but stdin is empty", func() {
		It("exits 2 rather than storing an empty password", func() {
			// when
			code := harness.run("project", "add", "staging",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "someone@acme.com",
				"--password-stdin")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.secrets.Snapshot()).To(BeEmpty())
		})
	})

	When("the password is piped in with a trailing newline", func() {
		It("strips the newline, which the user did not mean to be part of the password", func() {
			// given
			harness.stdin.WriteString("s3cret\n")

			// when
			code := harness.run("project", "add", "staging",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "someone@acme.com",
				"--password-stdin")

			// then
			Expect(code).To(Equal(exitcode.OK))
			Expect(harness.secrets.Snapshot()).To(HaveKeyWithValue("fft:staging:password", "s3cret"))
		})
	})

	// A caller that must keep the API key out of the argument list — fft tui shows
	// every command line it runs — pipes it in with the password.
	When("the API key is piped in with --api-key-stdin", func() {
		add := func(extra ...string) int {
			return harness.run(append([]string{"project", "add", "staging",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--email", "someone@acme.com"}, extra...)...)
		}

		It("reads the key from the first line and the password from the rest", func() {
			// given
			harness.stdin.WriteString("AIzaSyPiped\r\npass word\nwith a second line\n")

			// when
			exit := add("--api-key-stdin", "--password-stdin")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.secrets.Snapshot()).To(Equal(map[string]string{
				"fft:staging:apiKey":   "AIzaSyPiped",
				"fft:staging:password": "pass word\nwith a second line",
			}))
			Expect(harness.out()).NotTo(ContainSubstring("AIzaSyPiped"))
		})

		It("keeps the piped key out of the config file", func() {
			// given
			harness.stdin.WriteString("AIzaSyPiped\ns3cret")

			// when
			exit := add("--api-key-stdin", "--password-stdin")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			data, err := os.ReadFile(harness.configPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("AIzaSyPiped"))
		})

		DescribeTable("exits 2 and stores nothing when stdin does not hold what the flags promise",
			func(stdin, message string, flags ...string) {
				// given
				harness.stdin.WriteString(stdin)

				// when
				exit := add(flags...)

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring(message))
				Expect(harness.secrets.Snapshot()).To(BeEmpty())
				Expect(harness.configPath).NotTo(BeAnExistingFile())
			},
			Entry("one line for two secrets", "AIzaSyPiped", "on the first line of stdin",
				"--api-key-stdin", "--password-stdin"),
			Entry("an empty key line", "\ns3cret", "held no API key",
				"--api-key-stdin", "--password-stdin"),
			Entry("a key and an empty password line", "AIzaSyPiped\n\n", "stdin held the API key but no password after it",
				"--api-key-stdin", "--password-stdin"),
			Entry("the key both piped and given", "AIzaSyPiped\ns3cret", "api-key",
				"--api-key", "AIzaSyFlag", "--api-key-stdin", "--password-stdin"),
		)

		It("exits 2 without reading stdin when the password is not piped in with the key", func() {
			// given
			harness.stdin.WriteString("AIzaSyPiped\ns3cret")

			// when
			exit := add("--api-key-stdin")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("--api-key-stdin requires --password-stdin"))
			Expect(harness.stdin.String()).To(Equal("AIzaSyPiped\ns3cret"), "stdin was read")
			Expect(harness.secrets.Snapshot()).To(BeEmpty())
			Expect(harness.configPath).NotTo(BeAnExistingFile())
		})

		It("says so in its help", func() {
			// when
			exit := harness.run("project", "add", "--help")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			// \S* rather than a literal: pflag decorates a bool flag's name in help
			// (1.1 prints --api-key-stdin[=true|false]), and that is not what this asserts.
			Expect(harness.out()).To(MatchRegexp(`--api-key-stdin\S*\s+Read the API key from the first line of stdin.*requires --password-stdin`))
		})
	})

	When("the base URL is plain http to a real host", func() {
		It("exits 2, because fft would send the bearer token in the clear", func() {
			// given
			harness.stdin.WriteString("s3cret")

			// when
			code := harness.run("project", "add", "staging",
				"--base-url", "http://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "someone@acme.com",
				"--password-stdin")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("in the clear"))
			Expect(harness.secrets.Snapshot()).To(BeEmpty())
		})
	})

	When("credential verification is wired in", func() {
		// These two specs pin the contract the credential check must honour: nothing
		// is persisted unless verification passes, and the email that actually
		// worked is the one stored.
		It("persists nothing when the credentials do not authenticate", func() {
			// given
			harness.deps.Verify = func(_ context.Context, _ config.Project, _ string, _ io.Writer) (string, error) {
				return "", errors.New("wrong password")
			}

			// when
			code := addStaging(harness, "s3cret")

			// then
			Expect(code).To(Equal(exitcode.General))
			Expect(harness.configPath).NotTo(BeAnExistingFile())
			Expect(harness.secrets.Snapshot()).To(BeEmpty())
		})

		It("stores the email that actually authenticated, not the one fft guessed", func() {
			// given
			harness.deps.Verify = func(_ context.Context, _ config.Project, _ string, _ io.Writer) (string, error) {
				return "the-real-one@acme.com", nil
			}

			// when
			exit := addStaging(harness, "s3cret")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			project, _ := fftConfig.Find("staging")
			Expect(project.Email).To(Equal("the-real-one@acme.com"))
		})
	})

	When("there is no --password flag", func() {
		It("rejects one, so that a password can never land in the shell history", func() {
			// when
			code := harness.run("project", "add", "staging", "--password", "s3cret")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("unknown flag"))
		})
	})
})

var _ = Describe("fft project list", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	When("no project is configured", func() {
		It("says so on stderr and leaves stdout empty, so a pipe gets nothing", func() {
			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("No projects are configured"))
		})

		It("still emits a parseable empty array under -o json", func() {
			// when
			exit := harness.run("project", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var views []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &views)).To(Succeed())
			Expect(views).To(BeEmpty())
		})
	})

	When("projects are configured", func() {
		BeforeEach(func() {
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))

			harness.stdin.WriteString("prod-secret")
			Expect(harness.run("project", "add", "prod",
				"--base-url", "https://prod.api.fulfillmenttools.com",
				"--api-key", "AIzaSyProd",
				"--email", "bot@acme.com",
				"--password-stdin")).To(Equal(exitcode.OK))
		})

		It("marks the active project with an asterisk", func() {
			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(MatchRegexp(`\* staging`))
			Expect(harness.out()).To(MatchRegexp(`  prod`))
		})

		It("shows the name, base URL, email and where the credential lives", func() {
			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("NAME"))
			Expect(harness.out()).To(ContainSubstring("BASE URL"))
			Expect(harness.out()).To(ContainSubstring("EMAIL"))
			Expect(harness.out()).To(ContainSubstring("CREDENTIAL"))
			Expect(harness.out()).To(ContainSubstring("https://acme.api.fulfillmenttools.com"))
			Expect(harness.out()).To(ContainSubstring("bot@ocff-acme-staging.com"))
			Expect(harness.out()).To(ContainSubstring("memory"))
		})

		It("reports a project whose secrets have vanished as missing, not as usable", func() {
			// given
			Expect(secrets.DeleteAll(harness.secrets, "prod")).To(Succeed())

			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("missing"))
		})

		It("emits valid JSON on stdout under -o json, with a clean stderr", func() {
			// when
			exit := harness.run("project", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var views []struct {
				Name     string `json:"name"`
				Active   bool   `json:"active"`
				BaseURL  string `json:"baseUrl"`
				Password string `json:"password"`
			}
			Expect(json.Unmarshal([]byte(harness.out()), &views)).To(Succeed())
			Expect(views).To(HaveLen(2))
			Expect(views[0].Name).To(Equal("staging"))
			Expect(views[0].Active).To(BeTrue())
			Expect(views[0].BaseURL).To(Equal("https://acme.api.fulfillmenttools.com"))
			Expect(harness.errOut()).To(BeEmpty())
		})

		It("never puts a secret in the JSON, because the view has nowhere to hold one", func() {
			// when
			exit := harness.run("project", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring("s3cret"))
			Expect(harness.out()).NotTo(ContainSubstring("prod-secret"))
		})

		It("renders YAML under -o yaml", func() {
			// when
			exit := harness.run("project", "list", "-o", "yaml")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("name: staging"))
			Expect(harness.out()).To(ContainSubstring("baseUrl: https://acme.api.fulfillmenttools.com"))
		})
	})

	When("an unknown output format is asked for", func() {
		It("exits 2", func() {
			// when
			exit := harness.run("project", "list", "-o", "xml")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("unknown output format"))
		})
	})
})

var _ = Describe("fft project use", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
		Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))

		harness.stdin.WriteString("prod-secret")
		Expect(harness.run("project", "add", "prod",
			"--base-url", "https://prod.api.fulfillmenttools.com",
			"--api-key", "AIzaSyProd",
			"--email", "bot@acme.com",
			"--password-stdin")).To(Equal(exitcode.OK))
	})

	It("switches the active project", func() {
		// when
		exit := harness.run("project", "use", "prod")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		fftConfig, err := config.NewStore(harness.configPath).Load()
		Expect(err).NotTo(HaveOccurred())
		Expect(fftConfig.ActiveProject).To(Equal("prod"))
		Expect(harness.errOut()).To(ContainSubstring(`Now using project "prod".`))
	})

	When("the project is not configured", func() {
		It("exits 3 and lists the projects that are", func() {
			// when
			code := harness.run("project", "use", "nope")

			// then
			Expect(code).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("project not found"))
			Expect(harness.errOut()).To(ContainSubstring("staging"))
			Expect(harness.errOut()).To(ContainSubstring("prod"))
		})
	})

	When("the project has lost its credentials", func() {
		It("switches anyway, but warns that nothing can sign in as it", func() {
			// given
			Expect(secrets.DeleteAll(harness.secrets, "prod")).To(Succeed())

			// when
			exit := harness.run("project", "use", "prod")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("no credentials are stored"))
		})
	})

	When("no project is named", func() {
		It("exits 2", func() {
			// when
			exit := harness.run("project", "use")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
		})
	})
})

var _ = Describe("fft project remove", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
		Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))

		// Give the project the full set of secrets a signed-in project would have,
		// so that "remove deletes all of them" is actually being tested.
		for _, kind := range secrets.AllKinds() {
			Expect(harness.secrets.Set(secrets.Key("staging", kind), "value-of-"+kind)).To(Succeed())
		}
	})

	When("--yes is given", func() {
		It("removes the project from the config file", func() {
			// when
			exit := harness.run("project", "remove", "staging", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.Projects).To(BeEmpty())
			Expect(fftConfig.ActiveProject).To(BeEmpty())
		})

		It("deletes every one of its keychain entries, leaving nothing behind", func() {
			// when
			exit := harness.run("project", "remove", "staging", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.secrets.Snapshot()).To(BeEmpty())
		})

		It("leaves another project's secrets alone", func() {
			// given
			Expect(harness.secrets.Set(secrets.Key("prod", secrets.KindPassword), "prod-secret")).To(Succeed())

			// when
			exit := harness.run("project", "remove", "staging", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.secrets.Snapshot()).To(Equal(map[string]string{"fft:prod:password": "prod-secret"}))
		})
	})

	When("-y is not given and stdin is not a terminal", func() {
		It("refuses rather than assuming yes, and destroys nothing", func() {
			// when
			code := harness.run("project", "remove", "staging")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("--yes"))
			Expect(harness.secrets.Snapshot()).To(HaveLen(len(secrets.AllKinds())))

			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.Projects).To(HaveLen(1))
		})
	})

	When("the project is not configured", func() {
		It("exits 3", func() {
			// when
			exit := harness.run("project", "remove", "nope", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.Config))
		})
	})
})

var _ = Describe("migrating a pre-v2 config that stored the API key in cleartext", func() {
	var harness *cli

	// seedLegacyConfig writes a version-1 config file with the Firebase API key in
	// the plaintext field, exactly as a pre-migration fft would have left it.
	seedLegacyConfig := func(harness *cli) {
		Expect(os.MkdirAll(filepath.Dir(harness.configPath), 0o700)).To(Succeed())
		Expect(os.WriteFile(harness.configPath, []byte(`version: 1
activeProject: legacy
projects:
    - name: legacy
      baseUrl: https://legacy.api.fulfillmenttools.com
      firebaseApiKey: AIzaSyLegacy
      email: bot@ocff-acme-prd.com
settings:
    output: table
    updateCheck: true
`), 0o600)).To(Succeed())
	}

	BeforeEach(func() {
		harness = newCLI()
		seedLegacyConfig(harness)
	})

	It("moves the key into the secret store on the next run", func() {
		// when
		exit := harness.run("project", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.secrets.Snapshot()).To(HaveKeyWithValue("fft:legacy:apiKey", "AIzaSyLegacy"))
	})

	It("rewrites the config file without the cleartext key, stamped at the new version", func() {
		// when
		exit := harness.run("project", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		data, err := os.ReadFile(harness.configPath)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(data)).NotTo(ContainSubstring("firebaseApiKey"))
		Expect(string(data)).NotTo(ContainSubstring("AIzaSyLegacy"))

		fftConfig, err := config.NewStore(harness.configPath).Load()
		Expect(err).NotTo(HaveOccurred())
		Expect(fftConfig.Version).To(Equal(config.Version))
	})

	It("leaves the key usable: the active project hydrates it back from the store", func() {
		// when
		exit := harness.run("project", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK)) // migrate first
		project, err := harness.deps.ActiveProject()
		Expect(err).NotTo(HaveOccurred())
		Expect(project.FirebaseAPIKey).To(Equal("AIzaSyLegacy"))
	})

	It("is a no-op on the second run, writing nothing further", func() {
		// given
		Expect(harness.run("project", "list")).To(Equal(exitcode.OK))
		before, err := os.ReadFile(harness.configPath)
		Expect(err).NotTo(HaveOccurred())

		// when
		exit := harness.run("project", "list")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		after, err := os.ReadFile(harness.configPath)
		Expect(err).NotTo(HaveOccurred())

		Expect(after).To(Equal(before))
	})

	When("the secret store cannot be written (a locked or unavailable keychain)", func() {
		BeforeEach(func() {
			// A store that refuses every write but otherwise behaves. Migration must
			// not brick the CLI on it: it warns, leaves the cleartext key in place,
			// and the key stays usable through the config-file fallback.
			harness.deps.Secrets = failingSetStore{secrets.NewMem()}
		})

		It("stays fail-soft: warns, exits OK, and leaves the key in the config file", func() {
			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("Could not move the API key"))

			data, err := os.ReadFile(harness.configPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).To(ContainSubstring("firebaseApiKey: AIzaSyLegacy"))

			// The version is not bumped while a cleartext key still sits in the file,
			// so a retry on the next run still recognises there is work to do.
			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.Version).To(Equal(1))
		})

		It("keeps the key usable, falling back to the config copy the store never took", func() {
			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			project, err := harness.deps.ActiveProject()
			Expect(err).NotTo(HaveOccurred())
			Expect(project.FirebaseAPIKey).To(Equal("AIzaSyLegacy"))
		})
	})

	When("only some of several projects can be migrated", func() {
		BeforeEach(func() {
			// Two projects; the store refuses "beta" but accepts "alpha".
			Expect(os.WriteFile(harness.configPath, []byte(`version: 1
activeProject: alpha
projects:
    - name: alpha
      baseUrl: https://alpha.api.fulfillmenttools.com
      firebaseApiKey: AIzaSyAlpha
      email: bot@ocff-acme-prd.com
    - name: beta
      baseUrl: https://beta.api.fulfillmenttools.com
      firebaseApiKey: AIzaSyBeta
      email: bot@ocff-acme-prd.com
settings:
    output: table
    updateCheck: true
`), 0o600)).To(Succeed())
			harness.deps.Secrets = failSetForProject{Store: secrets.NewMem(), project: "beta"}
		})

		It("does not stamp v2 while a cleartext key still remains on disk", func() {
			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			// The file was saved (alpha's cleartext key is gone) but stays at v1,
			// because beta's is still there — a v2 stamp would be a false signal.
			Expect(fftConfig.Version).To(Equal(1))
		})

		It("clears only the migrated project's key, leaving the failed one for a retry", func() {
			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			data, err := os.ReadFile(harness.configPath)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("AIzaSyAlpha"))
			Expect(string(data)).To(ContainSubstring("firebaseApiKey: AIzaSyBeta"))

			Expect(harness.deps.Secrets.Get(secrets.Key("alpha", secrets.KindAPIKey))).To(Equal("AIzaSyAlpha"))
		})
	})
})

// failingSetStore is a secret store whose writes always fail, standing in for a
// locked or unavailable keychain. Reads, deletes and Kind come from the embedded
// store so the rest of a command behaves normally.
type failingSetStore struct {
	secrets.Store
}

func (failingSetStore) Set(string, string) error {
	return errors.New("keychain is locked")
}

// failSetForProject fails writes for one named project and lets every other
// write through, standing in for a keychain entry that is locked for just one
// project — the multi-project partial-migration case.
type failSetForProject struct {
	secrets.Store
	project string
}

func (s failSetForProject) Set(key, value string) error {
	if parts, ok := secrets.ParseKey(key); ok && parts.Project == s.project {
		return errors.New("keychain is locked")
	}
	return s.Store.Set(key, value)
}

var _ = Describe("fft project current", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	When("a project is active", func() {
		It("prints it", func() {
			// given
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("project", "current")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("* staging"))
		})
	})

	When("--project names another project", func() {
		It("prints that one instead, without changing what is active", func() {
			// given
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))
			harness.stdin.WriteString("prod-secret")
			Expect(harness.run("project", "add", "prod",
				"--base-url", "https://prod.api.fulfillmenttools.com",
				"--api-key", "AIzaSyProd",
				"--email", "bot@acme.com",
				"--password-stdin")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("project", "current", "--project", "prod")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("prod"))

			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.ActiveProject).To(Equal("staging"))
		})
	})

	When("--project names a project that is not configured", func() {
		It("exits 3", func() {
			// given
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("project", "current", "--project", "nope")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("project not found"))
		})
	})

	When("nothing is configured at all", func() {
		It("exits 3 and tells the user to run 'fft project add'", func() {
			// when
			code := harness.run("project", "current")

			// then
			Expect(code).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring("no active project"))
			Expect(harness.errOut()).To(ContainSubstring("fft project add"))
		})
	})

	When("FFT_PROJECT names the project", func() {
		It("is honoured, since every global flag has an environment equivalent", func() {
			// given
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))
			harness.setenv("FFT_PROJECT", "nope")

			// when
			exit := harness.run("project", "current")

			// then
			Expect(exit).To(Equal(exitcode.Config))
			Expect(harness.errOut()).To(ContainSubstring(`"nope"`))
		})
	})
})

var _ = Describe("read-only projects in the config file", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	Describe("fft project add --read-only", func() {
		It("persists the flag", func() {
			// given
			harness.stdin.WriteString("s3cret")

			// when
			code := harness.run("project", "add", "staging",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "bot@ocff-acme-staging.com",
				"--password-stdin", "--read-only")

			// then
			Expect(code).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("read-only"))

			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.Projects[0].ReadOnly).To(BeTrue())
		})

		// --force is for rotating a password. The day it also quietly disarms the
		// guardrail on prod is the day the guardrail is worth nothing.
		It("does not clear the flag when the project is overwritten with --force", func() {
			// given
			harness.stdin.WriteString("s3cret")
			Expect(harness.run("project", "add", "prod",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "bot@ocff-acme-prod.com",
				"--password-stdin", "--read-only")).To(Equal(exitcode.OK))

			harness.stdin.WriteString("rotated")

			// when
			exit := harness.run("project", "add", "prod", "--force",
				"--base-url", "https://acme.api.fulfillmenttools.com",
				"--api-key", "AIzaSyExample",
				"--email", "bot@ocff-acme-prod.com",
				"--password-stdin")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(fftConfig.Projects[0].ReadOnly).To(BeTrue(), "--force disarmed the guardrail")
		})

		When("--read-only=false is said out loud", func() {
			readd := func(extra ...string) int {
				harness.stdin.WriteString("s3cret")
				args := append([]string{"project", "add", "prod", "--force", "--read-only=false",
					"--base-url", "https://acme.api.fulfillmenttools.com",
					"--api-key", "AIzaSyExample",
					"--email", "bot@ocff-acme-prod.com",
					"--password-stdin"}, extra...)
				return harness.run(args...)
			}

			BeforeEach(func() {
				harness.stdin.WriteString("s3cret")
				Expect(harness.run("project", "add", "prod",
					"--base-url", "https://acme.api.fulfillmenttools.com",
					"--api-key", "AIzaSyExample",
					"--email", "bot@ocff-acme-prod.com",
					"--password-stdin", "--read-only")).To(Equal(exitcode.OK))
			})

			// Otherwise this is the way around the confirmation on
			// `project read-only --off`: same irreversible step, no question asked.
			It("still asks first, exactly as 'project read-only --off' does", func() {
				// when
				exit := readd()

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				fftConfig, err := config.NewStore(harness.configPath).Load()
				Expect(err).NotTo(HaveOccurred())
				Expect(fftConfig.Projects[0].ReadOnly).To(BeTrue())
			})

			It("clears the flag when it is confirmed", func() {
				// when
				exit := readd("--yes")

				// then
				Expect(exit).To(Equal(exitcode.OK))
				fftConfig, err := config.NewStore(harness.configPath).Load()
				Expect(err).NotTo(HaveOccurred())
				Expect(fftConfig.Projects[0].ReadOnly).To(BeFalse())
			})
		})
	})

	Describe("fft project read-only", func() {
		BeforeEach(func() {
			Expect(addStaging(harness, "s3cret")).To(Equal(exitcode.OK))
		})

		readOnly := func() bool {
			fftConfig, err := config.NewStore(harness.configPath).Load()
			Expect(err).NotTo(HaveOccurred())
			return fftConfig.Projects[0].ReadOnly
		}

		It("marks the project read-only", func() {
			// when
			exit := harness.run("project", "read-only", "staging")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(readOnly()).To(BeTrue())
			Expect(harness.errOut()).To(ContainSubstring("refuse every request"))
		})

		It("shows it in the table", func() {
			// given
			Expect(harness.run("project", "read-only", "staging")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("project", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("ACCESS"))
			Expect(harness.out()).To(ContainSubstring("read-only"))
		})

		It("shows it in the JSON, as false rather than absent when it is off", func() {
			// when
			exit := harness.run("project", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var views []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &views)).To(Succeed())
			Expect(views[0]).To(HaveKeyWithValue("readOnly", false))
		})

		It("is idempotent, and writes nothing when there is nothing to change", func() {
			// given
			Expect(harness.run("project", "read-only", "staging")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("project", "read-only", "staging")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("already read-only"))
			Expect(readOnly()).To(BeTrue())
		})

		When("switching it back off", func() {
			BeforeEach(func() {
				Expect(harness.run("project", "read-only", "staging")).To(Equal(exitcode.OK))
			})

			// Re-arming writes on a protected tenant is the one direction of this
			// command that can lose data. A script that forgot --yes should be noisy.
			It("refuses without a terminal to ask on, rather than assuming yes", func() {
				// when
				code := harness.run("project", "read-only", "staging", "--off")

				// then
				Expect(code).To(Equal(exitcode.Usage))
				Expect(readOnly()).To(BeTrue())
			})

			It("allows writes again when confirmed", func() {
				// when
				exit := harness.run("project", "read-only", "staging", "--off", "--yes")

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(readOnly()).To(BeFalse())
				Expect(harness.errOut()).To(ContainSubstring("accepts writes again"))
			})

			It("aborts on a no, leaving the project protected", func() {
				// given
				harness.answer("n")

				// when
				exit := harness.run("project", "read-only", "staging", "--off")

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(readOnly()).To(BeTrue())
				Expect(harness.errOut()).To(ContainSubstring("still read-only"))
			})
		})

		It("reports an unknown project the way every other command does", func() {
			// when
			exit := harness.run("project", "read-only", "nope")

			// then
			Expect(exit).To(Equal(exitcode.Config))
		})
	})
})
