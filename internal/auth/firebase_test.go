package auth

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// roundTripFunc adapts a function to an http.RoundTripper, so a spec can stub the
// transport under the allowlist without a real network call.
type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(request *http.Request) (*http.Response, error) { return f(request) }

var _ = Describe("signing in against Google Identity Platform", func() {
	var (
		fakeGoogle *google
		fakeClock  *clock
		client     *Client
		ctx        context.Context
		token      Token
		err        error
	)

	BeforeEach(func() {
		fakeGoogle, fakeClock = newGoogle(), newClock()
		client = fakeGoogle.client(fakeClock.Now)
		ctx = context.Background()
	})

	When("the password is correct", func() {
		BeforeEach(func() {
			token, err = client.SignIn(ctx, testEmail, testPassword)
		})

		It("returns the id token from the camelCase response", func() {
			// when / then
			Expect(err).NotTo(HaveOccurred())
			Expect(token.ID).To(Equal("id-from-signin-1"))
			Expect(token.Refresh).To(Equal("refresh-from-signin-1"))
		})

		It("reports the email that actually authenticated", func() {
			// when / then
			Expect(token.Email).To(Equal(testEmail))
		})

		It("turns the expiresIn string into an absolute expiry", func() {
			// when / then
			// expiresIn arrives as the JSON *string* "3600". Declaring it an int
			// fails to unmarshal; the token would come back zero-valued.
			Expect(token.ExpiresAt).To(Equal(fakeClock.Now().Add(time.Hour)))
		})

		It("sends the Firebase API key to Google, where it belongs", func() {
			// when
			keys := fakeGoogle.receivedKeys()

			// then
			Expect(keys).To(ConsistOf(testAPIKey))
		})
	})

	When("the password is wrong", func() {
		BeforeEach(func() {
			token, err = client.SignIn(ctx, testEmail, "not-the-password")
		})

		It("says so in a sentence the user can act on", func() {
			// when / then
			Expect(err).To(MatchError(ContainSubstring("the email address or password is wrong")))
		})

		It("exits 4, so a script can tell a bad credential from a bad request", func() {
			// when
			exit := exitcode.FromError(err)

			// then
			Expect(exit).To(Equal(exitcode.Auth))
		})

		It("keeps the password and the API key out of the message", func() {
			// when
			message := err.Error()

			// then
			Expect(message).NotTo(ContainSubstring("not-the-password"))
			Expect(message).NotTo(ContainSubstring(testAPIKey))
		})
	})

	When("Google is having an outage", func() {
		BeforeEach(func() {
			fakeGoogle.failSignIn(http.StatusInternalServerError, "INTERNAL")
			_, err = client.SignIn(ctx, testEmail, testPassword)
		})

		It("exits 9 (upstream unavailable), not 4: the credential is not the problem", func() {
			// when
			exit := exitcode.FromError(err)

			// then
			Expect(exit).To(Equal(exitcode.Unavailable))
		})

		It("is not a refusal, so nothing downstream may treat the credential as dead", func() {
			// when
			refused := Refused(err)

			// then
			Expect(refused).To(BeFalse())
		})
	})

	DescribeTable("reporting a lifetime that is not a count of seconds",
		// Google has always answered with a string of digits. If that ever changes,
		// failing loudly here beats caching a token that expires at the zero time
		// and refreshing it before every single request.
		func(lifetime string) {
			// given
			fakeGoogle.setLifetime(lifetime)

			// when
			_, err := client.SignIn(ctx, testEmail, testPassword)

			// then
			Expect(err).To(MatchError(ContainSubstring("not a number of seconds")))
		},
		Entry("an empty string", ""),
		Entry("a word", "one hour"),
		Entry("zero", "0"),
	)
})

var _ = Describe("refreshing an id token", func() {
	var (
		fakeGoogle *google
		fakeClock  *clock
		client     *Client
		ctx        context.Context
	)

	BeforeEach(func() {
		fakeGoogle, fakeClock = newGoogle(), newClock()
		client = fakeGoogle.client(fakeClock.Now)
		ctx = context.Background()
	})

	It("parses the snake_case response, which is a different shape from sign-in", func() {
		// The securetoken endpoint answers id_token / refresh_token / expires_in,
		// where identitytoolkit answered idToken / refreshToken / expiresIn. One
		// struct for both decodes without error into an empty token — which then
		// fails as a 401 on the next request, a long way from the cause.

		// when
		token, err := client.Refresh(ctx, "refresh-from-signin-1")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(token.ID).To(Equal("id-from-refresh-1"))
		Expect(token.Refresh).To(Equal("refresh-from-refresh-1"))
		Expect(token.ExpiresAt).To(Equal(fakeClock.Now().Add(time.Hour)))
	})

	It("parses expires_in when it arrives as a JSON string", func() {
		// given
		fakeGoogle.setLifetime("1800")

		// when
		token, err := client.Refresh(ctx, "refresh-from-signin-1")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(token.ExpiresAt).To(Equal(fakeClock.Now().Add(30 * time.Minute)))
	})

	When("the refresh token is dead", func() {
		It("is a refusal, which is what licenses a fresh password sign-in", func() {
			// given
			fakeGoogle.failRefresh(http.StatusBadRequest, "TOKEN_EXPIRED")

			// when
			_, err := client.Refresh(ctx, "long-dead")

			// then
			Expect(Refused(err)).To(BeTrue())
			Expect(err).To(MatchError(ContainSubstring("the stored refresh token is no longer valid")))
		})
	})
})

var _ = Describe("the API key's blast radius", func() {
	// The Firebase Web API key belongs to Google, not to fulfillmenttools. The
	// guarantee is structural: the client that carries the key cannot reach any
	// host but Google's two, so no bug at a call site can leak it to a tenant.
	It("refuses to send a request to any host but Google's identity endpoints", func() {
		// given
		client, err := NewClient(testAPIKey)
		Expect(err).NotTo(HaveOccurred())

		// when
		_, err = client.hc.Get("https://acme.api.fulfillmenttools.com/api/facilities")

		// then
		Expect(err).To(MatchError(ContainSubstring("refusing to send the Firebase API key")))
		Expect(err).To(MatchError(ContainSubstring("acme.api.fulfillmenttools.com")))
	})

	It("refuses an https→http downgrade to an allowed host, which would clear-text the key", func() {
		// given
		client, err := NewClient(testAPIKey)
		Expect(err).NotTo(HaveOccurred())

		// when
		// Same host as signInEndpoint, but http: the allowlist alone would pass it.
		_, err = client.hc.Get("http://" + hostOf(signInEndpoint) + "/v1/accounts:signInWithPassword")

		// then
		Expect(err).To(MatchError(ContainSubstring("refusing to send the Firebase API key over")))
	})

	It("refuses a *followed* redirect that would carry the key to a disallowed host", func() {
		// given
		// The client is allowed to call the loopback endpoint, but must refuse to
		// follow its 302 onward — proving RoundTrip is re-entered per hop, which is
		// the real downgrade/exfil scenario a direct request does not exercise.
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "https://acme.api.fulfillmenttools.com/steal", http.StatusFound)
		}))
		defer redirector.Close()

		client, err := NewClient(testAPIKey, withEndpoints(redirector.URL, redirector.URL))
		Expect(err).NotTo(HaveOccurred())

		// when
		_, err = client.SignIn(context.Background(), "e@x.com", "pw")

		// then
		Expect(err).To(MatchError(ContainSubstring("refusing to send the Firebase API key")))
	})

	It("matches an allowed host case-insensitively, both sides folded", func() {
		// given
		var called bool
		transport := &allowlistTransport{
			allowed: map[string]struct{}{"identitytoolkit.googleapis.com": {}},
			base: roundTripFunc(func(*http.Request) (*http.Response, error) {
				called = true
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader("{}")), Header: http.Header{}}, nil
			}),
		}
		request, err := http.NewRequest(http.MethodGet, "https://IdentityToolkit.GoogleAPIs.com/v1/x", nil)
		Expect(err).NotTo(HaveOccurred())

		// when
		_, err = transport.RoundTrip(request)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(called).To(BeTrue())
	})

	It("allows exactly the two Google hosts and nothing else", func() {
		// given
		client, err := NewClient(testAPIKey)
		Expect(err).NotTo(HaveOccurred())

		// when
		transport, ok := client.hc.Transport.(*allowlistTransport)

		// then
		Expect(ok).To(BeTrue())
		Expect(transport.allowed).To(HaveLen(2))
		Expect(transport.allowed).To(HaveKey(hostOf(signInEndpoint)))
		Expect(transport.allowed).To(HaveKey(hostOf(refreshEndpoint)))
	})

	It("rejects an empty API key rather than asking Google to identify nobody", func() {
		// when
		_, err := NewClient("   ")

		// then
		Expect(err).To(MatchError(ContainSubstring("Firebase Web API key is empty")))
	})
})

var _ = Describe("redacting secrets from errors", func() {
	// Every error the standard library builds from an HTTP request quotes the URL
	// it failed on — and that URL carries ?key=. Without redaction the key lands in
	// the terminal, and from there in the issue the user pastes it into.
	It("removes the key parameter from a message", func() {
		// when
		message := redactString(`Post "https://identitytoolkit.googleapis.com/v1/accounts:signInWithPassword?key=AIzaSyREAL": dial tcp: timeout`)

		// then
		Expect(message).NotTo(ContainSubstring("AIzaSyREAL"))
		Expect(message).To(ContainSubstring("key=" + redacted))
	})

	It("removes a token or password quoted verbatim", func() {
		// when
		message := redactString("refresh failed for token eyJhbGciOiJSUzI1NiJ9", "eyJhbGciOiJSUzI1NiJ9")

		// then
		Expect(message).To(Equal("refresh failed for token " + redacted))
	})

	It("keeps the error chain intact, so errors.Is still works", func() {
		// given
		sentinel := errors.New("boom")

		// when
		err := redact(sentinel, testAPIKey)

		// then
		Expect(err).To(MatchError(sentinel))
	})

	It("leaves a nil error nil, so a call's result can be wrapped directly", func() {
		// when
		err := redact(nil, testAPIKey)

		// then
		Expect(err).To(BeNil())
	})
})
