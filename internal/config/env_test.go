package config_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
)

var _ = Describe("FromEnv", func() {
	// A GitHub Linux runner has no Secret Service, so go-keyring cannot work
	// there. The ephemeral project synthesized from these variables is the only
	// way fft runs in CI at all — which is why "a partial set is ignored" is a
	// spec and not a detail.
	var env map[string]string

	lookup := func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	}

	// fromEnv is the two-value shape these specs read against: they assert what a
	// well-formed environment synthesizes, and a normalization error is a distinct
	// concern exercised on its own below.
	fromEnv := func() (config.Project, bool) {
		GinkgoHelper()
		headless, err := config.FromEnv(lookup)
		Expect(err).NotTo(HaveOccurred())
		return headless.Project, headless.Found
	}

	BeforeEach(func() {
		env = map[string]string{
			config.EnvBaseURL:        "https://acme.api.fulfillmenttools.com",
			config.EnvFirebaseAPIKey: "AIzaSyExample",
			config.EnvEmail:          "bot@ocff-acme-staging.com",
			config.EnvPassword:       "s3cret",
		}
	})

	When("the base URL, API key, email and a password are all set", func() {
		It("synthesizes an ephemeral project", func() {
			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.Name).To(Equal(config.EphemeralName))
			Expect(project.Ephemeral).To(BeTrue())
			Expect(project.BaseURL).To(Equal("https://acme.api.fulfillmenttools.com"))
			Expect(project.FirebaseAPIKey).To(Equal("AIzaSyExample"))
			Expect(project.Email).To(Equal("bot@ocff-acme-staging.com"))
		})

		It("carries the descriptive fields through when they are set", func() {
			// given
			env[config.EnvProjectID] = "acme"
			env[config.EnvEnvironment] = "staging"
			env[config.EnvTenant] = "acme-tenant"
			env[config.EnvUsername] = "bot"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.ProjectID).To(Equal("acme"))
			Expect(project.Environment).To(Equal("staging"))
			Expect(project.Tenant).To(Equal("acme-tenant"))
			Expect(project.Username).To(Equal("bot"))
		})
	})

	When("an id token is supplied instead of a password", func() {
		It("still synthesizes a project, because a token is a credential too", func() {
			// given
			delete(env, config.EnvPassword)
			env[config.EnvIDToken] = "eyJhbGciOi..."

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.Ephemeral).To(BeTrue())
		})
	})

	When("only the base URL and an id token are set", func() {
		// A static token is never refreshed, so the Firebase key and the email are
		// not part of what it takes to use one.
		BeforeEach(func() {
			env = map[string]string{
				config.EnvBaseURL: "https://acme.api.fulfillmenttools.com",
				config.EnvIDToken: "eyJhbGciOi...",
			}
		})

		It("synthesizes an ephemeral project with no key and no email", func() {
			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.Ephemeral).To(BeTrue())
			Expect(project.BaseURL).To(Equal("https://acme.api.fulfillmenttools.com"))
			Expect(project.FirebaseAPIKey).To(BeEmpty())
			Expect(project.Email).To(BeEmpty())
		})

		It("still refuses a base URL that would send the token in the clear", func() {
			// given
			env[config.EnvBaseURL] = "http://acme.api.fulfillmenttools.com"

			// when
			_, err := config.FromEnv(lookup)

			// then
			Expect(err).To(HaveOccurred())
		})

		It("is ignored without a base URL", func() {
			// given
			delete(env, config.EnvBaseURL)

			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		})
	})

	When("the password is whitespace-only beside a base URL and an id token", func() {
		// The environment secret store reads the same variable, and it must agree that
		// no password is set: otherwise this set is synthesized as token-only and then
		// signed in with a blank password, failing on an empty Firebase key.
		It("is token-only, and the secret store sees no password", func() {
			// given
			env = map[string]string{
				config.EnvBaseURL:  "https://acme.api.fulfillmenttools.com",
				config.EnvPassword: "  ",
				config.EnvIDToken:  "eyJhbGciOi...",
			}

			// when
			_, ok := fromEnv()
			_, err := secrets.NewEnv(lookup).Get(secrets.Key("env", secrets.KindPassword))

			// then
			Expect(ok).To(BeTrue())
			Expect(err).To(MatchError(secrets.ErrNotFound))
		})
	})

	When("a password is set beside an id token", func() {
		// The password path keeps its all-or-nothing rule: a token must not mask a
		// sign-in that was half given.
		BeforeEach(func() {
			env = map[string]string{
				config.EnvBaseURL:  "https://acme.api.fulfillmenttools.com",
				config.EnvPassword: "s3cret",
				config.EnvIDToken:  "eyJhbGciOi...",
			}
		})

		It("is ignored while the API key and email are missing", func() {
			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		})

		It("is ignored while only the email is missing", func() {
			// given
			env[config.EnvFirebaseAPIKey] = "AIzaSyExample"

			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		})
	})

	DescribeTable("an incomplete set is ignored entirely, rather than half-honoured",
		// Falling back to the config file when one variable is missing is how a CI
		// job ends up running against the wrong tenant. Better to have no project
		// and fail loudly.
		func(missing string) {
			// given
			delete(env, missing)

			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		},
		Entry("without a base URL", config.EnvBaseURL),
		Entry("without a Firebase API key", config.EnvFirebaseAPIKey),
		Entry("without an email", config.EnvEmail),
		Entry("without any credential", config.EnvPassword),
	)

	When("a required variable is set but empty", func() {
		It("is treated as absent", func() {
			// given
			env[config.EnvEmail] = "   "

			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		})
	})

	When("no email is given but the username, project id and environment are", func() {
		// A CI job should have to configure the same four things a human types into
		// `fft project add`, rather than having to know how fulfillmenttools spells
		// the synthetic address. It is still only a candidate — the sign-in settles
		// it — but it is the one fft would have guessed anyway.
		BeforeEach(func() {
			delete(env, config.EnvEmail)
			env[config.EnvUsername] = "bot"
			env[config.EnvProjectID] = "acme"
		})

		It("builds the email from them", func() {
			// given
			env[config.EnvEnvironment] = "staging"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.Email).To(Equal("bot@ocff-acme-staging.com"))
		})

		It("accepts FFT_ENV as the alias of FFT_ENVIRONMENT, matching the --env flag", func() {
			// given
			env[config.EnvEnv] = "staging"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.Environment).To(Equal("staging"))
			Expect(project.Email).To(Equal("bot@ocff-acme-staging.com"))
		})

		It("prefers the explicit FFT_ENVIRONMENT when both are set", func() {
			// given
			env[config.EnvEnvironment] = "prod"
			env[config.EnvEnv] = "staging"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.Environment).To(Equal("prod"))
		})

		It("still refuses when the environment is missing, rather than inventing an address", func() {
			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		})
	})

	When("an email is given as well as a username", func() {
		It("uses the email verbatim: some tenants sign in with a corporate address", func() {
			// given
			env[config.EnvEmail] = "someone@acme.com"
			env[config.EnvUsername] = "bot"
			env[config.EnvProjectID] = "acme"
			env[config.EnvEnv] = "staging"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.Email).To(Equal("someone@acme.com"))
		})
	})

	When("nothing is set at all", func() {
		It("reports no ephemeral project", func() {
			// given
			env = nil

			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		})
	})

	When("FFT_READ_ONLY is set", func() {
		It("marks the ephemeral project read-only", func() {
			// given
			env[config.EnvReadOnly] = "1"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.ReadOnly).To(BeTrue())
		})

		// The variable is a policy, not a credential. If it were part of the
		// all-or-nothing set, exporting it in a shell that has no other FFT_*
		// variable would conjure a project with no base URL and no way to sign in —
		// and fft would stop reading the config file it should have used.
		It("does not on its own synthesize a project", func() {
			// given
			env = map[string]string{config.EnvReadOnly: "1"}

			// when
			_, ok := fromEnv()

			// then
			Expect(ok).To(BeFalse())
		})
	})

	It("leaves a project writable when FFT_READ_ONLY is absent", func() {
		// when
		project, ok := fromEnv()

		// then
		Expect(ok).To(BeTrue())
		Expect(project.ReadOnly).To(BeFalse())
	})

	When("the base URL is well-formed but not canonical", func() {
		It("normalizes it, exactly as `fft project add` does", func() {
			// given
			env[config.EnvBaseURL] = "acme.api.fulfillmenttools.com/"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.BaseURL).To(Equal("https://acme.api.fulfillmenttools.com"))
		})
	})

	When("the base URL would send the token in the clear", func() {
		// The guard `fft project add` applies must apply here too — this is the CI
		// path, where a mistyped FFT_BASE_URL is exactly how a token leaks.
		It("refuses plain http to a real tenant with an error, not a silent fall-back", func() {
			// given
			env[config.EnvBaseURL] = "http://acme.api.fulfillmenttools.com"

			// when
			headless, err := config.FromEnv(lookup)

			// then
			Expect(err).To(HaveOccurred())
			Expect(err.Error()).To(ContainSubstring(config.EnvBaseURL))
			Expect(headless.Found).To(BeFalse())
			Expect(headless.Project).To(Equal(config.Project{}))
		})

		It("still allows http to localhost, for a mock server", func() {
			// given
			env[config.EnvBaseURL] = "http://localhost:8080"

			// when
			project, ok := fromEnv()

			// then
			Expect(ok).To(BeTrue())
			Expect(project.BaseURL).To(Equal("http://localhost:8080"))
		})
	})

	When("an incomplete set carries a bad base URL", func() {
		It("is still just ignored, not turned into an error", func() {
			// given
			// A stray FFT_BASE_URL in a shell that was never going to run headless
			// must not fail a command that would have used the config file.
			env[config.EnvBaseURL] = "http://acme.api.fulfillmenttools.com"
			delete(env, config.EnvPassword)

			// when
			headless, err := config.FromEnv(lookup)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(headless.Found).To(BeFalse())
		})
	})
})

var _ = Describe("ReadOnlyFromEnv", func() {
	lookup := func(value string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			if name != config.EnvReadOnly {
				return "", false
			}
			return value, true
		}
	}

	// The parse fails closed, and that asymmetry is the spec: every way of saying
	// no is enumerated, and everything else — including a typo a user believed was
	// switching the guardrail off — means yes.
	DescribeTable("saying no",
		func(value string) {
			// when
			readOnly := config.ReadOnlyFromEnv(lookup(value))

			// then
			Expect(readOnly).To(BeFalse())
		},
		Entry("empty", ""),
		Entry("zero", "0"),
		Entry("false", "false"),
		Entry("FALSE", "FALSE"),
		Entry("f", "f"),
		Entry("no", "no"),
		Entry("off", "off"),
		Entry("padded", "  false  "),
	)

	DescribeTable("saying yes",
		func(value string) {
			// when
			readOnly := config.ReadOnlyFromEnv(lookup(value))

			// then
			Expect(readOnly).To(BeTrue())
		},
		Entry("one", "1"),
		Entry("true", "true"),
		Entry("TRUE", "TRUE"),
		Entry("yes", "yes"),
		Entry("on", "on"),
		Entry("a typo nobody meant as a yes", "flase"),
		Entry("anything at all", "banana"),
	)

	It("is false when the variable is not set", func() {
		// when
		readOnly := config.ReadOnlyFromEnv(func(string) (string, bool) { return "", false })

		// then
		Expect(readOnly).To(BeFalse())
	})
})

var _ = Describe("HistoryFromEnv", func() {
	lookup := func(value string) func(string) (string, bool) {
		return func(name string) (string, bool) {
			if name != config.EnvHistory {
				return "", false
			}
			return value, true
		}
	}

	DescribeTable("switching it on",
		func(value string) {
			// when
			enabled, set := config.HistoryFromEnv(lookup(value))

			// then
			Expect(set).To(BeTrue())
			Expect(enabled).To(BeTrue())
		},
		Entry("on", "on"),
		Entry("ON, padded", "  ON "),
		Entry("one", "1"),
		Entry("true", "true"),
		Entry("yes", "yes"),
	)

	// A record kept on disk must not be started by a typo, so everything that is
	// not a yes is a no.
	DescribeTable("switching it off",
		func(value string) {
			// when
			enabled, set := config.HistoryFromEnv(lookup(value))

			// then
			Expect(set).To(BeTrue())
			Expect(enabled).To(BeFalse())
		},
		Entry("off", "off"),
		Entry("zero", "0"),
		Entry("false", "false"),
		Entry("a typo nobody meant as a no", "onn"),
	)

	It("leaves the decision to the rest of fft when the variable is unset or empty", func() {
		// when
		_, setWhenUnset := config.HistoryFromEnv(func(string) (string, bool) { return "", false })
		_, setWhenEmpty := config.HistoryFromEnv(lookup(""))

		// then
		Expect(setWhenUnset).To(BeFalse())
		Expect(setWhenEmpty).To(BeFalse())
	})
})
