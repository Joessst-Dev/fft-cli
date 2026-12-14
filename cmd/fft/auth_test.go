package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
)

// permissionsBody is what GET /api/users/me/effectivepermissions answers with.
const permissionsBody = `{
  "userId": "user-42",
  "roles": [
    {"name": "PICKER", "permissions": ["PICKJOB_READ", "PICKJOB_WRITE"]},
    {"name": "VIEWER", "permissions": ["FACILITY_READ"]}
  ]
}`

var _ = Describe("fft auth whoami", func() {
	var (
		harness  *cli
		requests *[]*http.Request
	)

	BeforeEach(func() {
		harness = newCLI()
		requests = harness.fakeAPI(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, err := w.Write([]byte(permissionsBody))
			Expect(err).NotTo(HaveOccurred())
		})
	})

	It("renders the roles and their permissions", func() {
		// when
		exit := harness.run("auth", "whoami")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring("PICKER"))
		Expect(harness.out()).To(ContainSubstring("PICKJOB_READ, PICKJOB_WRITE"))
		Expect(harness.out()).To(ContainSubstring("FACILITY_READ"))
	})

	It("presents the id token as a bearer credential", func() {
		// when
		exit := harness.run("auth", "whoami")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(*requests).To(HaveLen(1))
		Expect((*requests)[0].URL.Path).To(Equal("/api/users/me/effectivepermissions"))
		Expect((*requests)[0].Header.Get("Authorization")).To(Equal("Bearer " + testIDToken))
	})

	It("sends no Firebase API key to the tenant", func() {
		// when
		// The key is Google's and identifies a Firebase project. A tenant has no
		// business receiving it, and the transport is built so that it cannot.
		exit := harness.run("auth", "whoami")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		request := (*requests)[0]
		Expect(request.URL.Query()).NotTo(HaveKey("key"))
		Expect(request.Header.Get("X-Goog-Api-Key")).To(BeEmpty())
	})

	It("keeps the identity line on stderr, so -o json pipes cleanly into jq", func() {
		// when
		exit := harness.run("auth", "whoami", "-o", "json")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		var view struct {
			UserID string `json:"userId"`
			Roles  []struct {
				Name        string   `json:"name"`
				Permissions []string `json:"permissions"`
			} `json:"roles"`
		}
		Expect(json.Unmarshal([]byte(harness.out()), &view)).To(Succeed())
		Expect(view.UserID).To(Equal("user-42"))
		Expect(view.Roles).To(HaveLen(2))

		Expect(harness.errOut()).To(ContainSubstring("Signed in as"))
	})

	When("the tenant rejects the token", func() {
		BeforeEach(func() {
			harness.fakeAPI(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusUnauthorized)
				_, err := w.Write([]byte(`[{"summary":"Unauthorized"}]`))
				Expect(err).NotTo(HaveOccurred())
			})
		})

		It("exits 4 and tells the user how to sign in again", func() {
			// when
			code := harness.run("auth", "whoami")

			// then
			Expect(code).To(Equal(exitcode.Auth))
			Expect(harness.errOut()).To(ContainSubstring("Unauthorized"))
			Expect(harness.errOut()).To(ContainSubstring("fft auth refresh"))
			Expect(harness.out()).To(BeEmpty())
		})
	})

	When("the account lacks the permission", func() {
		BeforeEach(func() {
			harness.fakeAPI(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusForbidden)
				_, err := w.Write([]byte(`[{"summary":"Forbidden"}]`))
				Expect(err).NotTo(HaveOccurred())
			})
		})

		It("exits 5, which is a different thing from a bad credential", func() {
			// when
			exit := harness.run("auth", "whoami")

			// then
			Expect(exit).To(Equal(exitcode.Forbidden))
		})
	})

	When("authentication itself cannot be completed", func() {
		BeforeEach(func() {
			harness.deps.NewTokenSource = func(config.Project, secrets.Store, func() time.Time, io.Writer) (auth.TokenSource, error) {
				return nil, &auth.ReauthError{Project: "env", Err: context.DeadlineExceeded}
			}
		})

		It("exits 4 and names the command that fixes it", func() {
			// when
			code := harness.run("auth", "whoami")

			// then
			Expect(code).To(Equal(exitcode.Auth))
			Expect(harness.errOut()).To(ContainSubstring("fft project add env --force"))
		})
	})
})

var _ = Describe("fft auth token", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
		harness.fakeAPI(func(http.ResponseWriter, *http.Request) {})
	})

	It("prints the id token bare, so it can be substituted into a curl command", func() {
		// when
		// The specs' stdout is a buffer, not a terminal, so this is the piped case:
		// $(fft auth token) needs no flag.
		exit := harness.run("auth", "token")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(Equal(testIDToken + "\n"))
		Expect(harness.errOut()).To(BeEmpty())
	})

	It("prints it with --raw too", func() {
		// when
		exit := harness.run("auth", "token", "--raw")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(Equal(testIDToken + "\n"))
	})

	When("the token source can renew", func() {
		var (
			expiry  time.Time
			renewer *fakeRenewer
		)

		BeforeEach(func() {
			expiry = time.Date(2026, 7, 12, 13, 0, 0, 0, time.UTC)
			harness.deps.Clock = func() time.Time { return expiry.Add(-34 * time.Minute) }
			renewer = &fakeRenewer{
				cached: "cached-id-token",
				token:  auth.Token{ID: "fresh-id-token", ExpiresAt: expiry},
			}
			harness.deps.NewTokenSource = func(config.Project, secrets.Store, func() time.Time, io.Writer) (auth.TokenSource, error) {
				return renewer, nil
			}
		})

		It("serves the cached token without minting one when --refresh is absent", func() {
			// when
			// The default stays what it was: $(fft auth token) run straight away must
			// not cost a sign-in.
			exit := harness.run("auth", "token")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(Equal("cached-id-token\n"))
			Expect(renewer.renewals).To(BeZero())
			Expect(harness.errOut()).To(BeEmpty())
		})

		It("mints a new token and prints exactly that one with --refresh", func() {
			// when
			exit := harness.run("auth", "token", "--refresh")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(Equal("fresh-id-token\n"))
			Expect(renewer.renewals).To(Equal(1))
		})

		It("reports the new token's lifetime on stderr, never on stdout", func() {
			// when
			exit := harness.run("auth", "token", "--refresh")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(Equal("token valid for 34m\n"))
			Expect(harness.out()).NotTo(ContainSubstring("valid for"))
		})

		It("keeps the token off stderr", func() {
			// when
			exit := harness.run("auth", "token", "--refresh")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("fresh-id-token"))
		})

		It("prints nothing and exits 4 when the renewal fails", func() {
			// given
			renewer.renewErr = &auth.ReauthError{Project: "staging", Err: auth.ErrReauthRequired}

			// when
			exit := harness.run("auth", "token", "--refresh")

			// then
			Expect(exit).To(Equal(exitcode.Auth))
			Expect(harness.out()).To(BeEmpty())
			Expect(renewer.renewals).To(Equal(1))
		})
	})

	When("the project authenticates with a fixed id token", func() {
		It("exits 2 with --refresh and prints nothing: there is nothing to renew from", func() {
			// when
			exit := harness.run("auth", "token", "--refresh")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("cannot be refreshed"))
		})

		It("still prints the token without it", func() {
			// when
			exit := harness.run("auth", "token")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(Equal(testIDToken + "\n"))
		})
	})
})

var _ = DescribeTable("the remaining-lifetime notice rounds to what a consumer can plan with",
	func(left time.Duration, want string) {
		// when
		rounded := lifetime(left)

		// then
		Expect(rounded).To(Equal(want))
	},
	Entry("under a minute", 40*time.Second, "under a minute"),
	Entry("whole minutes", 34*time.Minute, "34m"),
	Entry("the nearest minute", 34*time.Minute+40*time.Second, "35m"),
	Entry("an exact hour", time.Hour, "1h"),
	Entry("a token a few seconds short of an hour", 59*time.Minute+50*time.Second, "1h"),
	Entry("hours and minutes", time.Hour+5*time.Minute, "1h5m"),
)

var _ = Describe("fft auth refresh", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
		harness.fakeAPI(func(http.ResponseWriter, *http.Request) {})
	})

	When("the token source can renew", func() {
		var expiry time.Time

		BeforeEach(func() {
			expiry = time.Date(2026, 7, 12, 13, 0, 0, 0, time.UTC)
			harness.deps.Clock = func() time.Time { return expiry.Add(-time.Hour) }
			harness.deps.NewTokenSource = func(config.Project, secrets.Store, func() time.Time, io.Writer) (auth.TokenSource, error) {
				return &fakeRenewer{token: auth.Token{
					ID:        "fresh-id-token",
					Refresh:   "fresh-refresh-token",
					ExpiresAt: expiry,
					Email:     "ci-bot@ocff-acme-staging.com",
				}}, nil
			}
		})

		It("reports when the new token expires", func() {
			// when
			exit := harness.run("auth", "refresh")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("2026-07-12T13:00:00Z"))
			Expect(harness.out()).To(ContainSubstring("1h0m0s"))
		})

		It("never prints the token itself", func() {
			// when
			// `fft auth token --raw` is how a user asks for the token. A command whose
			// job is "prove the refresh worked" has no reason to leave one in the
			// scrollback.
			exit := harness.run("auth", "refresh")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring("fresh-id-token"))
			Expect(harness.out()).NotTo(ContainSubstring("fresh-refresh-token"))
		})

		It("renders JSON without the token either", func() {
			// when
			exit := harness.run("auth", "refresh", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring("fresh-id-token"))
			Expect(json.Valid([]byte(harness.out()))).To(BeTrue())
		})
	})

	When("the project authenticates with a fixed id token", func() {
		It("exits 2: FFT_ID_TOKEN has nothing behind it to refresh from", func() {
			// when
			code := harness.run("auth", "refresh")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("cannot be refreshed"))
		})
	})
})

// fakeRenewer is a TokenSource that can be renewed, standing in for the real
// Firebase one — whose own refresh path is covered against fake Google servers in
// internal/auth.
type fakeRenewer struct {
	token auth.Token
	// cached is what Token serves, standing in for the id token already in the
	// keychain. Empty means the same token Renew mints.
	cached string
	// renewErr, when set, is what Renew fails with.
	renewErr error
	// renewals counts the mints: the observable difference between a command that
	// refreshed and one that served the cache.
	renewals int
}

func (r *fakeRenewer) Token(context.Context) (string, error) {
	if r.cached != "" {
		return r.cached, nil
	}
	return r.token.ID, nil
}

func (r *fakeRenewer) Renew(context.Context) (auth.Token, error) {
	r.renewals++
	if r.renewErr != nil {
		return auth.Token{}, r.renewErr
	}
	return r.token, nil
}

var _ = Describe("fft auth status", func() {
	const (
		password     = "pw-must-not-appear"
		refreshToken = "refresh-must-not-appear"
		apiKey       = "AIzaSyExample"
	)

	var (
		harness   *cli
		now       time.Time
		minted    int
		idToken   string
		statusDoc func() map[string]any
	)

	BeforeEach(func() {
		harness = newCLI()
		now = time.Date(2026, 7, 12, 12, 0, 0, 0, time.UTC)
		harness.deps.Clock = func() time.Time { return now }

		// Status is offline: a token source being built at all means it would sign in.
		minted = 0
		harness.deps.NewTokenSource = func(config.Project, secrets.Store, func() time.Time, io.Writer) (auth.TokenSource, error) {
			minted++
			return auth.StaticTokenSource(testIDToken), nil
		}

		idToken = jwtWithExpiry(now.Add(2 * time.Hour))

		statusDoc = func() map[string]any {
			GinkgoHelper()
			Expect(harness.run("auth", "status", "-o", "json")).To(Equal(exitcode.OK))
			var doc map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
			return doc
		}
	})

	cache := func(expiry string) {
		GinkgoHelper()
		Expect(harness.secrets.Set(secrets.Key("staging", secrets.KindRefreshToken), refreshToken)).To(Succeed())
		Expect(harness.secrets.Set(secrets.Key("staging", secrets.KindIDToken), idToken)).To(Succeed())
		Expect(harness.secrets.Set(secrets.Key("staging", secrets.KindIDTokenExp), expiry)).To(Succeed())
	}

	When("the project has only just been added", func() {
		BeforeEach(func() {
			Expect(addStaging(harness, password)).To(Equal(exitcode.OK))
		})

		It("reports a password to sign in with and no cached token", func() {
			// when
			doc := statusDoc()

			// then
			Expect(doc).To(HaveKeyWithValue("project", "staging"))
			Expect(doc).To(HaveKeyWithValue("email", "bot@ocff-acme-staging.com"))
			Expect(doc).To(HaveKeyWithValue("store", "memory"))
			Expect(doc).To(HaveKeyWithValue("signIn", "password"))
			Expect(doc).To(HaveKeyWithValue("hasPassword", true))
			Expect(doc).To(HaveKeyWithValue("hasRefreshToken", false))
			Expect(doc).To(HaveKeyWithValue("hasIdToken", false))
			Expect(doc).To(HaveKeyWithValue("token", "none"))
			Expect(doc).To(HaveKeyWithValue("expired", false))
			Expect(doc).NotTo(HaveKey("expiresAt"))
		})

		It("neither signs in nor builds anything that could", func() {
			// when
			exit := harness.run("auth", "status")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(minted).To(BeZero())
		})

		It("renders a one-row table naming what is stored", func() {
			// when
			exit := harness.run("auth", "status")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("SIGN-IN"))
			Expect(harness.out()).To(MatchRegexp(`staging\s+memory\s+password\s+password\s+none`))
		})
	})

	DescribeTable("classifies the cached token by how long it has left",
		func(left time.Duration, state string, expired bool, table string) {
			// given
			Expect(addStaging(harness, password)).To(Equal(exitcode.OK))
			cache(now.Add(left).Format(time.RFC3339))

			// when / then
			doc := statusDoc()
			Expect(doc).To(HaveKeyWithValue("token", state))
			Expect(doc).To(HaveKeyWithValue("expired", expired))
			Expect(doc).To(HaveKeyWithValue("expiresAt", now.Add(left).Format(time.RFC3339)))
			Expect(doc).To(HaveKeyWithValue("hasRefreshToken", true))
			Expect(doc).To(HaveKeyWithValue("hasIdToken", true))

			Expect(harness.run("auth", "status")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(table))
		},
		Entry("valid", 42*time.Minute, "valid", false, "valid (42m0s left)"),
		Entry("inside the refresh leeway", 3*time.Minute, "expiring", false, "expiring (3m0s left)"),
		Entry("expired", -10*time.Minute, "expired", true, "expired (10m0s ago)"),
	)

	It("trusts the stored expiry over the token's own claim, as the token cache does", func() {
		// given
		Expect(addStaging(harness, password)).To(Equal(exitcode.OK))
		cache(now.Add(-time.Minute).Format(time.RFC3339))

		// when
		doc := statusDoc()

		// then
		Expect(doc).To(HaveKeyWithValue("token", "expired"))
	})

	It("does not read a signed-in token's own claim when its stored expiry is unreadable", func() {
		// given
		// The token cache treats that token as stale and signs in again, whatever the
		// claim says, so "valid" would be a promise the next command does not keep.
		Expect(addStaging(harness, password)).To(Equal(exitcode.OK))
		cache("not a time")

		// when
		doc := statusDoc()

		// then
		Expect(doc).To(HaveKeyWithValue("signIn", "password"))
		Expect(doc).To(HaveKeyWithValue("token", "unknown"))
		Expect(doc).NotTo(HaveKey("expiresAt"))
	})

	It("asks the store whether the credentials are there without reading them", func() {
		// given
		Expect(addStaging(harness, password)).To(Equal(exitcode.OK))
		cache(now.Add(time.Hour).Format(time.RFC3339))
		reads := &readRecorder{MemStore: harness.secrets}
		harness.deps.Secrets = reads

		// when
		doc := statusDoc()

		// then
		Expect(doc).To(HaveKeyWithValue("hasPassword", true))
		Expect(doc).To(HaveKeyWithValue("hasRefreshToken", true))
		Expect(doc).To(HaveKeyWithValue("token", "valid"))
		for _, kind := range []string{secrets.KindPassword, secrets.KindRefreshToken, secrets.KindIDToken} {
			Expect(reads.keys).NotTo(ContainElement(secrets.Key("staging", kind)))
		}
	})

	It("reports an id token whose expiry nothing records as unknown", func() {
		// given
		Expect(addStaging(harness, password)).To(Equal(exitcode.OK))
		idToken = "opaque-token-must-not-appear"
		cache("not a time")

		// when
		doc := statusDoc()

		// then
		Expect(doc).To(HaveKeyWithValue("token", "unknown"))
		Expect(doc).NotTo(HaveKey("expiresAt"))
	})

	DescribeTable("never prints a stored secret",
		func(format ...string) {
			// given
			Expect(addStaging(harness, password)).To(Equal(exitcode.OK))
			cache(now.Add(time.Hour).Format(time.RFC3339))

			// when
			exit := harness.run(append([]string{"auth", "status"}, format...)...)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			for _, secret := range []string{password, refreshToken, idToken, apiKey} {
				Expect(harness.out()).NotTo(ContainSubstring(secret))
				Expect(harness.errOut()).NotTo(ContainSubstring(secret))
			}
		},
		Entry("as a table"),
		Entry("as JSON", "-o", "json"),
		Entry("as YAML", "-o", "yaml"),
	)

	It("keeps a project name edited into the config file by hand from steering the terminal", func() {
		// given
		const name = "evil\x1b]52;c;cGF5bG9hZA==\a\u202e\nforged"
		fileConfig := config.New()
		fileConfig.ActiveProject = name
		fileConfig.Upsert(config.Project{Name: name, BaseURL: "https://acme.api.fulfillmenttools.com", Email: "bot@example.com"})
		Expect(harness.deps.Config.Save(fileConfig)).To(Succeed())

		// when / then
		Expect(harness.run("auth", "status")).To(Equal(exitcode.OK), harness.errOut())
		lines := strings.Split(strings.TrimRight(harness.out(), "\n"), "\n")
		Expect(lines).To(HaveLen(2), "a newline in the name forged a row")
		Expect(lines[1]).To(HavePrefix("evil]52;c;cGF5bG9hZA== forged"))
		Expect(harness.out()).NotTo(ContainSubstring("\x1b"))
		Expect(harness.out()).NotTo(ContainSubstring("\u202e"))

		Expect(statusDoc()).To(HaveKeyWithValue("project", name), "JSON carries the name as it is")
	})

	When("no project is configured", func() {
		It("exits 3", func() {
			// when
			exit := harness.run("auth", "status")

			// then
			Expect(exit).To(Equal(exitcode.Config))
		})
	})

	When("fft is running from the environment", func() {
		var api *tenant

		BeforeEach(func() {
			api = harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.WriteHeader(http.StatusInternalServerError)
			})
			// The harness's in-memory store stands in for the keychain; headless mode
			// reads the environment instead, and must be let to choose it.
			harness.deps.Secrets = nil
		})

		It("reports the environment's password and sends nothing", func() {
			// when
			doc := statusDoc()

			// then
			Expect(doc).To(HaveKeyWithValue("project", config.EphemeralName))
			Expect(doc).To(HaveKeyWithValue("store", "env"))
			Expect(doc).To(HaveKeyWithValue("signIn", "password"))
			Expect(doc).To(HaveKeyWithValue("token", "none"))
			Expect(api.recorded()).To(BeEmpty())
			Expect(minted).To(BeZero())
		})

		When("it is given a fixed id token and no password", func() {
			BeforeEach(func() {
				unsetenv(config.EnvPassword)
				harness.setenv(config.EnvIDToken, idToken)
			})

			It("reads the token's expiry from its own claim", func() {
				// when
				doc := statusDoc()

				// then
				Expect(doc).To(HaveKeyWithValue("signIn", "idToken"))
				Expect(doc).To(HaveKeyWithValue("hasPassword", false))
				Expect(doc).To(HaveKeyWithValue("token", "valid"))
				Expect(doc).To(HaveKeyWithValue("expiresAt", now.Add(2*time.Hour).Format(time.RFC3339)))
				Expect(harness.out()).NotTo(ContainSubstring(idToken))
			})

			DescribeTable("reports a claim it cannot carry as a date as unknown, in any format",
				func(exp int64) {
					// given
					harness.setenv(config.EnvIDToken, jwtWithExpiry(time.Unix(exp, 0)))

					// when / then
					doc := statusDoc()
					Expect(doc).To(HaveKeyWithValue("token", "unknown"))
					Expect(doc).NotTo(HaveKey("expiresAt"))
					for _, format := range []string{"table", "yaml"} {
						Expect(harness.run("auth", "status", "-o", format)).To(Equal(exitcode.OK), harness.errOut())
					}
				},
				Entry("past the year 9999", int64(253402300800)),
				Entry("far past it", int64(1)<<62),
				Entry("before 1970", int64(-1)),
				Entry("zero", int64(0)),
			)

			It("still reports the last second of the year 9999", func() {
				// given
				harness.setenv(config.EnvIDToken, jwtWithExpiry(time.Unix(253402300799, 0)))

				// when
				doc := statusDoc()

				// then
				Expect(doc).To(HaveKeyWithValue("token", "valid"))
				Expect(doc).To(HaveKeyWithValue("expiresAt", "9999-12-31T23:59:59Z"))
			})

			It("prefers FFT_ID_TOKEN_EXPIRES_AT when it is set", func() {
				// given
				harness.setenv("FFT_ID_TOKEN_EXPIRES_AT", now.Add(-time.Second).Format(time.RFC3339))

				// when
				doc := statusDoc()

				// then
				Expect(doc).To(HaveKeyWithValue("token", "expired"))
			})
		})
	})
})

// readRecorder is the spec's store, noting every key a command reads a secret
// from. Asking whether one exists is not a read.
type readRecorder struct {
	*secrets.MemStore
	keys []string
}

func (r *readRecorder) Get(key string) (string, error) {
	r.keys = append(r.keys, key)
	return r.MemStore.Get(key)
}

// jwtWithExpiry builds an unsigned token whose only claim that matters is exp.
func jwtWithExpiry(exp time.Time) string {
	encoding := base64.RawURLEncoding
	claims := fmt.Sprintf(`{"sub":"user-42","exp":%d}`, exp.Unix())
	return encoding.EncodeToString([]byte(`{"alg":"none"}`)) + "." + encoding.EncodeToString([]byte(claims)) + ".sig"
}
