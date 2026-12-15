package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// idp stands in for Google. It counts how often fft went back for a new token,
// which is the number the reactive-401 spec is really about: one refresh, not one
// per attempt and not none.
type idp struct {
	tokens   atomic.Int64
	renewals atomic.Int64
}

func (i *idp) Token(context.Context) (string, error) {
	i.tokens.Add(1)
	return fmt.Sprintf("token-%d", i.renewals.Load()), nil
}

func (i *idp) Renew(context.Context) (auth.Token, error) {
	i.renewals.Add(1)
	return auth.Token{ID: fmt.Sprintf("token-%d", i.renewals.Load())}, nil
}

var _ auth.TokenSource = (*idp)(nil)
var _ auth.Renewer = (*idp)(nil)

// tenant is a fake fulfillmenttools that records every request it was sent.
//
// Each request is served on its own goroutine, so the recording is behind a mutex:
// the requests are sequential in time, but nothing tells the race detector that.
type tenant struct {
	*httptest.Server

	mu      sync.Mutex
	methods []string
	tokens  []string
	bodies  [][]byte
	queries []url.Values
	handler func(w http.ResponseWriter, r *http.Request, attempt int)
}

func newTenant(handler func(w http.ResponseWriter, r *http.Request, attempt int)) *tenant {
	fakeTenant := &tenant{handler: handler}
	fakeTenant.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		Expect(err).NotTo(HaveOccurred())

		fakeTenant.mu.Lock()
		fakeTenant.methods = append(fakeTenant.methods, r.Method)
		fakeTenant.tokens = append(fakeTenant.tokens, r.Header.Get("Authorization"))
		fakeTenant.bodies = append(fakeTenant.bodies, body)
		fakeTenant.queries = append(fakeTenant.queries, r.URL.Query())
		attempt := len(fakeTenant.methods)
		fakeTenant.mu.Unlock()

		fakeTenant.handler(w, r, attempt)
	}))
	DeferCleanup(fakeTenant.Close)
	return fakeTenant
}

// asked returns the query string of the nth request (counting from zero). A cursor
// search carries its paging in the body and a GET list carries it in the query, so
// the pagination specs of list.go assert on this where the search specs assert on
// [tenant.sent].
func (t *tenant) asked(index int) url.Values {
	GinkgoHelper()

	t.mu.Lock()
	defer t.mu.Unlock()

	Expect(index).To(BeNumerically("<", len(t.queries)), "the tenant was not sent that many requests")
	return t.queries[index]
}

func (t *tenant) hits() int { return len(t.seen()) }

func (t *tenant) seen() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.methods)
}

func (t *tenant) bearers() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.tokens)
}

// sent decodes the body of the nth request (counting from zero), which is how the
// pagination specs assert that the cursor was actually followed.
func (t *tenant) sent(index int) searched {
	GinkgoHelper()

	t.mu.Lock()
	defer t.mu.Unlock()

	Expect(t.bodies).To(HaveLen(len(t.methods)))
	Expect(index).To(BeNumerically("<", len(t.bodies)), "the tenant was not sent that many requests")

	var body searched
	Expect(json.Unmarshal(t.bodies[index], &body)).To(Succeed())
	return body
}

// noWait is the retry policy the specs use: the same decisions, none of the
// waiting. The durations it was asked to sleep for are recorded, so that "the
// Retry-After was honoured" is an assertion rather than a stopwatch.
type noWait struct{ slept []time.Duration }

func (n *noWait) retry() client.Retry {
	return client.Retry{
		Base: time.Millisecond,
		Max:  2 * time.Millisecond,
		Sleep: func(ctx context.Context, delay time.Duration) error {
			n.slept = append(n.slept, delay)
			return ctx.Err()
		},
	}
}

// get is the simplest possible request through the client: GET /api/status.
func get(apiClient *client.Client) client.Doer {
	return func(ctx context.Context) (*http.Response, error) {
		return apiClient.API().Status(ctx)
	}
}

// post is a create: POST /api/facilities. It is the request that must never be
// sent twice.
func post(apiClient *client.Client) client.Doer {
	return func(ctx context.Context) (*http.Response, error) {
		return apiClient.API().AddFacility(ctx, api.AddFacilityJSONRequestBody{})
	}
}

var _ = Describe("sending a request", func() {
	var (
		ctx    context.Context
		google *idp
		policy *noWait
	)

	BeforeEach(func() {
		ctx = context.Background()
		google = &idp{}
		policy = &noWait{}
	})

	newClient := func(fakeTenant *tenant) *client.Client {
		apiClient, err := client.New(fakeTenant.URL,
			client.WithTokenSource(google),
			client.WithRetry(policy.retry()))
		Expect(err).NotTo(HaveOccurred())
		return apiClient
	}

	Describe("a token the API no longer accepts", func() {
		// The 401 retry lives here and not in the RoundTripper: a RoundTripper is
		// handed a body it has already consumed by the time the 401 comes back.
		When("the first request is refused", func() {
			var fakeTenant *tenant

			BeforeEach(func() {
				fakeTenant = newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
					if attempt == 1 {
						w.WriteHeader(http.StatusUnauthorized)
						fmt.Fprint(w, `[{"summary":"the token has expired"}]`)
						return
					}
					fmt.Fprint(w, `{"status":"OK"}`)
				})
			})

			It("refreshes the token and retries, and the second request succeeds", func() {
				// given
				apiClient := newClient(fakeTenant)

				// when
				result, err := apiClient.Do(ctx, "check the status", get(apiClient))

				// then
				Expect(err).NotTo(HaveOccurred())
				Expect(result.Status).To(Equal(http.StatusOK))
			})

			It("goes back to the API exactly twice, and to the identity provider exactly once", func() {
				// given
				apiClient := newClient(fakeTenant)

				// when
				_, err := apiClient.Do(ctx, "check the status", get(apiClient))

				// then
				Expect(err).NotTo(HaveOccurred())
				Expect(fakeTenant.hits()).To(Equal(2))
				Expect(google.renewals.Load()).To(BeEquivalentTo(1))
			})

			It("retries with the new token, not the one that was just refused", func() {
				// given
				apiClient := newClient(fakeTenant)

				// when
				_, err := apiClient.Do(ctx, "check the status", get(apiClient))

				// then
				Expect(err).NotTo(HaveOccurred())
				Expect(fakeTenant.bearers()).To(Equal([]string{"Bearer token-0", "Bearer token-1"}))
			})
		})

		When("the retried request is refused as well", func() {
			// The bool that guards the refresh is what makes this a spec about
			// termination rather than about timing: a second 401 cannot reach the
			// refresh branch at all, so there is no loop to get lucky with.
			It("gives up after one retry rather than refreshing forever", func() {
				// given
				fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
					w.WriteHeader(http.StatusUnauthorized)
					fmt.Fprint(w, `[{"summary":"the token has expired"}]`)
				})
				apiClient := newClient(fakeTenant)

				// when
				_, err := apiClient.Do(ctx, "check the status", get(apiClient))

				// then
				Expect(err).To(MatchError(ContainSubstring("the token has expired")))
				Expect(fakeTenant.hits()).To(Equal(2))
				Expect(google.renewals.Load()).To(BeEquivalentTo(1))
			})

			It("exits 4, so a script can tell an authentication failure from any other", func() {
				// given
				fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
					w.WriteHeader(http.StatusUnauthorized)
					fmt.Fprint(w, `[{"summary":"nope"}]`)
				})
				apiClient := newClient(fakeTenant)

				// when
				_, err := apiClient.Do(ctx, "check the status", get(apiClient))

				// then
				Expect(exitcode.FromError(err)).To(Equal(exitcode.Auth))
			})
		})

		When("the token source has nothing to refresh from", func() {
			It("surfaces the 401 rather than sending the same dead token twice", func() {
				// given
				// FFT_ID_TOKEN: a fixed string with no password and no refresh token
				// behind it. Retrying it would be sending the identical request.
				fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
					w.WriteHeader(http.StatusUnauthorized)
					fmt.Fprint(w, `[{"summary":"nope"}]`)
				})
				apiClient, err := client.New(fakeTenant.URL,
					client.WithTokenSource(auth.StaticTokenSource("stale")),
					client.WithRetry(policy.retry()))
				Expect(err).NotTo(HaveOccurred())

				// when
				_, err = apiClient.Do(ctx, "check the status", get(apiClient))

				// then
				Expect(exitcode.FromError(err)).To(Equal(exitcode.Auth))
				Expect(fakeTenant.hits()).To(Equal(1))
			})
		})
	})

	Describe("a request the API asks us to slow down", func() {
		// A 429 means the request provably did not happen, so it is safe to repeat
		// whatever the method — including a create.
		It("waits as long as Retry-After says, and retries a GET", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					w.Header().Set("Retry-After", "2")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				fmt.Fprint(w, `{"status":"OK"}`)
			})
			apiClient := newClient(fakeTenant)

			// when
			_, err := apiClient.Do(ctx, "check the status", get(apiClient))

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(fakeTenant.hits()).To(Equal(2))
			Expect(policy.slept).To(Equal([]time.Duration{2 * time.Second}))
		})

		It("retries a POST too, because a 429 is a request that never ran", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					w.Header().Set("Retry-After", "1")
					w.WriteHeader(http.StatusTooManyRequests)
					return
				}
				w.WriteHeader(http.StatusCreated)
				fmt.Fprint(w, `{"name":"warehouse"}`)
			})
			apiClient := newClient(fakeTenant)

			// when
			result, err := apiClient.Do(ctx, "create the facility", post(apiClient))

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Status).To(Equal(http.StatusCreated))
			Expect(fakeTenant.seen()).To(Equal([]string{http.MethodPost, http.MethodPost}))
			Expect(policy.slept).To(Equal([]time.Duration{time.Second}))
		})

		It("gives up after the third attempt rather than waiting forever", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.Header().Set("Retry-After", "1")
				w.WriteHeader(http.StatusTooManyRequests)
			})
			apiClient := newClient(fakeTenant)

			// when
			_, err := apiClient.Do(ctx, "check the status", get(apiClient))

			// then
			Expect(err).To(HaveOccurred())
			Expect(fakeTenant.hits()).To(Equal(3))
		})

		It("does not sit out a rate limit measured in minutes; it says so instead", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.Header().Set("Retry-After", "600")
				w.WriteHeader(http.StatusTooManyRequests)
			})
			apiClient := newClient(fakeTenant)

			// when
			_, err := apiClient.Do(ctx, "check the status", get(apiClient))

			// then
			Expect(err).To(MatchError(ContainSubstring("429")))
			Expect(fakeTenant.hits()).To(Equal(1))
			Expect(policy.slept).To(BeEmpty())
		})
	})

	Describe("a request the API failed to answer", func() {
		// This is the rule that matters most in the whole package. POST /api/facilities
		// and POST /api/stocks are creates: a 500 does not say the facility was not
		// created, it says we were not told whether it was.
		It("never retries a POST on a 500 — the resource may already exist", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.WriteHeader(http.StatusInternalServerError)
				fmt.Fprint(w, `[{"summary":"internal error"}]`)
			})
			apiClient := newClient(fakeTenant)

			// when
			_, err := apiClient.Do(ctx, "create the facility", post(apiClient))

			// then
			Expect(err).To(MatchError(ContainSubstring("internal error")))
			Expect(fakeTenant.hits()).To(Equal(1))
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Unavailable))
		})

		DescribeTable("retries the methods that may safely be repeated",
			func(method string, want int) {
				// given
				fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
					w.WriteHeader(http.StatusInternalServerError)
					fmt.Fprint(w, `[{"summary":"internal error"}]`)
				})
				apiClient := newClient(fakeTenant)

				do := func(ctx context.Context) (*http.Response, error) {
					request, err := http.NewRequestWithContext(ctx, method, fakeTenant.URL+"/api/facilities/x", nil)
					if err != nil {
						return nil, err
					}
					return http.DefaultClient.Do(request)
				}

				// when
				_, err := apiClient.Do(ctx, "act on the facility", do)

				// then
				Expect(err).To(HaveOccurred())
				Expect(fakeTenant.hits()).To(Equal(want))
			},
			Entry("a GET reads, so repeating it changes nothing", http.MethodGet, 3),
			Entry("a PUT is idempotent by definition", http.MethodPut, 3),
			Entry("a DELETE of the same id twice is still one deletion", http.MethodDelete, 3),
			Entry("a PATCH is not idempotent in this API", http.MethodPatch, 1),
			Entry("a POST creates, and may have created", http.MethodPost, 1),
		)

		It("succeeds on the retry when the API recovers", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					w.WriteHeader(http.StatusServiceUnavailable)
					return
				}
				fmt.Fprint(w, `{"status":"OK"}`)
			})
			apiClient := newClient(fakeTenant)

			// when
			result, err := apiClient.Do(ctx, "check the status", get(apiClient))

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(result.Status).To(Equal(http.StatusOK))
			Expect(fakeTenant.hits()).To(Equal(2))
		})
	})

	Describe("a request that was cancelled", func() {
		It("stops rather than backing off into a timeout that has already passed", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.WriteHeader(http.StatusInternalServerError)
			})
			apiClient := newClient(fakeTenant)

			cancelled, cancel := context.WithCancel(ctx)
			cancel()

			// when
			_, err := apiClient.Do(cancelled, "check the status", get(apiClient))

			// then
			Expect(err).To(MatchError(context.Canceled))
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Interrupted))
		})
	})

	Describe("an answer that is not the documented envelope", func() {
		It("reports a 502 of HTML as a 502, not as an unmarshal error", func() {
			// given
			// A CDN or a proxy in front of the tenant answers with an HTML error page.
			// "invalid character '<' looking for beginning of value" tells the user
			// nothing they can act on.
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
				w.Header().Set("Content-Type", "text/html")
				w.WriteHeader(http.StatusBadGateway)
				fmt.Fprint(w, "<html><body>502 Bad Gateway</body></html>")
			})
			apiClient := newClient(fakeTenant)

			// when
			_, err := apiClient.Do(ctx, "check the status", get(apiClient))

			// then
			var apiErr *client.APIError
			Expect(errors.As(err, &apiErr)).To(BeTrue())
			Expect(apiErr.Status).To(Equal(http.StatusBadGateway))
			Expect(err).To(MatchError(ContainSubstring("502 Bad Gateway")))
			Expect(err).NotTo(MatchError(ContainSubstring("invalid character")))
		})
	})
})

// refusing is a transport that fails every round trip, the way a dead network or a
// proxy that will not open the tunnel does: http.Client wraps what it returns in a
// *url.Error, exactly as it does for the real one.
type refusing struct {
	err   error
	calls atomic.Int64
}

func (r *refusing) RoundTrip(*http.Request) (*http.Response, error) {
	r.calls.Add(1)
	return nil, r.err
}

// brokenIDP is a token source that cannot mint a token.
type brokenIDP struct{ err error }

func (b brokenIDP) Token(context.Context) (string, error) { return "", b.err }

var _ = Describe("a request that never gets an answer", func() {
	var (
		ctx    context.Context
		policy *noWait
	)

	BeforeEach(func() {
		ctx = context.Background()
		policy = &noWait{}
	})

	newClient := func(transport http.RoundTripper, source auth.TokenSource) *client.Client {
		apiClient, err := client.New("https://acme.api.fulfillmenttools.com",
			client.WithTokenSource(source),
			client.WithHTTPClient(&http.Client{Transport: transport}),
			client.WithRetry(policy.retry()))
		Expect(err).NotTo(HaveOccurred())
		return apiClient
	}

	// A script backs off on 9 and gives up on 1, so a refused connection, a DNS
	// failure or a proxy that is down must not look like a hard failure.
	DescribeTable("exits 9, so a script knows to retry later, and still names the URL",
		func(cause error) {
			// given
			transport := &refusing{err: cause}
			apiClient := newClient(transport, &idp{})

			// when
			_, err := apiClient.Do(ctx, "list the facilities", get(apiClient))

			// then
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Unavailable))
			Expect(err).To(MatchError(ContainSubstring("list the facilities")))
			Expect(err).To(MatchError(ContainSubstring("https://acme.api.fulfillmenttools.com/api/status")))
			Expect(err).To(MatchError(ContainSubstring(cause.Error())))
		},
		Entry("connection refused", errors.New("dial tcp 10.0.0.1:443: connect: connection refused")),
		Entry("DNS failure", &net.DNSError{Err: "no such host", Name: "acme.api.fulfillmenttools.com", IsNotFound: true}),
		Entry("TLS handshake failure", errors.New("tls: handshake failure")),
		Entry("a proxy refusing the tunnel with a bare status", errors.New("Bad Gateway")),
	)

	It("does not retry a failure it has no reason to think is transient", func() {
		// given
		transport := &refusing{err: errors.New("dial tcp: connection refused")}
		apiClient := newClient(transport, &idp{})

		// when
		_, err := apiClient.Do(ctx, "list the facilities", get(apiClient))

		// then
		Expect(err).To(HaveOccurred())
		Expect(transport.calls.Load()).To(BeEquivalentTo(1))
	})

	It("keeps exit 4 and drops the URL when the cause is a token fft could not mint", func() {
		// given
		reauth := &auth.ReauthError{Project: "staging", Err: errors.New("the refresh token is dead")}
		apiClient := newClient(&refusing{err: errors.New("unreachable")}, brokenIDP{err: reauth})

		// when
		_, err := apiClient.Do(ctx, "list the facilities", get(apiClient))

		// then
		Expect(exitcode.FromError(err)).To(Equal(exitcode.Auth))
		Expect(err.Error()).NotTo(ContainSubstring("https://"))
	})

	// The token source runs inside the round trip, so http.Client wraps its failures
	// in a *url.Error like a network error. A retry cannot unlock a keychain.
	It("exits 1, not 9, when the token source fails locally without reaching the network", func() {
		// given
		transport := &refusing{err: errors.New("unreachable")}
		apiClient := newClient(transport, brokenIDP{err: errors.New(`read the stored password for "staging": keychain is locked`)})

		// when
		_, err := apiClient.Do(ctx, "list the facilities", get(apiClient))

		// then
		Expect(exitcode.FromError(err)).To(Equal(exitcode.General))
		Expect(err).To(MatchError(ContainSubstring("keychain is locked")))
		Expect(transport.calls.Load()).To(BeZero())
	})

	It("still exits 9 when the token source fails because the identity provider is unreachable", func() {
		// given
		netErr := &url.Error{Op: "Post", URL: "https://identitytoolkit.googleapis.com/v1/token", Err: errors.New("dial tcp: connection refused")}
		apiClient := newClient(&refusing{err: errors.New("unreachable")}, brokenIDP{err: fmt.Errorf("refresh the id token: %w", netErr)})

		// when
		_, err := apiClient.Do(ctx, "list the facilities", get(apiClient))

		// then
		Expect(exitcode.FromError(err)).To(Equal(exitcode.Unavailable))
	})

	It("exits 130 when the user pressed ^C, not 9", func() {
		// given
		ctx, cancel := context.WithCancel(ctx)
		cancel()
		apiClient := newClient(&refusing{err: context.Canceled}, &idp{})

		// when
		_, err := apiClient.Do(ctx, "list the facilities", get(apiClient))

		// then
		Expect(exitcode.FromError(err)).To(Equal(exitcode.Interrupted))
	})

	It("exits 9 when --timeout ran out, because the answer may simply have been slow", func() {
		// given
		ctx, cancel := context.WithTimeout(ctx, time.Nanosecond)
		DeferCleanup(cancel)
		<-ctx.Done()
		apiClient := newClient(&refusing{err: context.DeadlineExceeded}, &idp{})

		// when
		_, err := apiClient.Do(ctx, "list the facilities", get(apiClient))

		// then
		Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
		Expect(exitcode.FromError(err)).To(Equal(exitcode.Unavailable))
	})
})
