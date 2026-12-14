package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

// failingSource stands in for a token source that cannot mint — the network is
// down, or the user must sign in again.
type failingSource struct{ err error }

func (s failingSource) Token(context.Context) (string, error) { return "", s.err }

var _ = Describe("the fulfillmenttools transport", func() {
	var (
		tenant           *httptest.Server
		receivedRequests []*http.Request
		httpClient       *http.Client
	)

	BeforeEach(func() {
		receivedRequests = nil

		tenant = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			receivedRequests = append(receivedRequests, r.Clone(r.Context()))
			w.WriteHeader(http.StatusOK)
		}))
		DeferCleanup(tenant.Close)

		httpClient = &http.Client{Transport: &Transport{Source: StaticTokenSource("the-id-token")}}
	})

	It("presents the id token as a bearer credential", func() {
		// when
		response, err := httpClient.Get(tenant.URL + "/api/facilities")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Body.Close()).To(Succeed())
		Expect(receivedRequests).To(HaveLen(1))
		Expect(receivedRequests[0].Header.Get("Authorization")).To(Equal("Bearer the-id-token"))
	})

	// This is the invariant the whole package is arranged around. The Firebase Web
	// API key is Google's, it identifies a Firebase project, and a fulfillmenttools
	// tenant has no business receiving it. Assert it at the wire, not at the call
	// site: the wire is what actually leaves the machine.
	It("sends no API key to the tenant — not as a parameter, not as a header", func() {
		// when
		response, err := httpClient.Get(tenant.URL + "/api/facilities?status=ACTIVE")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Body.Close()).To(Succeed())
		request := receivedRequests[0]
		Expect(request.URL.Query()).NotTo(HaveKey("key"))
		Expect(request.URL.RawQuery).NotTo(ContainSubstring("key="))
		for _, header := range []string{"X-Goog-Api-Key", "X-Api-Key", "Api-Key"} {
			Expect(request.Header.Get(header)).To(BeEmpty())
		}
		for name, values := range request.Header {
			Expect(strings.Join(values, " ")).NotTo(ContainSubstring(testAPIKey),
				"header %s carries the Firebase API key", name)
		}
	})

	It("leaves the caller's request untouched, as an http.RoundTripper must", func() {
		// given
		request, err := http.NewRequestWithContext(context.Background(), http.MethodGet, tenant.URL, nil)
		Expect(err).NotTo(HaveOccurred())

		// when
		response, err := httpClient.Do(request)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Body.Close()).To(Succeed())
		Expect(request.Header).NotTo(HaveKey("Authorization"))
	})

	When("no token can be minted", func() {
		It("never sends the request, so the tenant sees no anonymous call", func() {
			// given
			httpClient = &http.Client{Transport: &Transport{Source: failingSource{err: ErrReauthRequired}}}

			// when
			_, err := httpClient.Get(tenant.URL + "/api/facilities")

			// then
			Expect(err).To(MatchError(ErrReauthRequired))
			Expect(receivedRequests).To(BeEmpty())
		})
	})

	When("it has no token source at all", func() {
		It("fails rather than sending an unauthenticated request", func() {
			// given
			httpClient = &http.Client{Transport: &Transport{}}

			// when
			_, err := httpClient.Get(tenant.URL + "/api/facilities")

			// then
			Expect(err).To(MatchError(ContainSubstring("no token source")))
			Expect(receivedRequests).To(BeEmpty())
		})
	})
})

var _ = Describe("an authenticated request driven by a real Firebase source", func() {
	// End to end within this package: a token minted from the fake Google servers,
	// carried to a fake tenant. The key goes to Google; the tenant gets a bearer
	// token and nothing more.
	It("takes the key to Google and only the bearer token to the tenant", func() {
		// given
		fakeGoogle, fakeClock := newGoogle(), newClock()
		source := NewFirebaseTokenSource(fakeGoogle.client(fakeClock.Now), testProjectConfig(), storeWithPassword(testPassword), fakeClock.Now)

		var tenantRequest *http.Request
		tenant := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			tenantRequest = r.Clone(r.Context())
			w.WriteHeader(http.StatusOK)
		}))
		DeferCleanup(tenant.Close)

		httpClient := &http.Client{Transport: &Transport{Source: source}}

		// when
		response, err := httpClient.Get(tenant.URL + "/api/status")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(response.Body.Close()).To(Succeed())
		Expect(fakeGoogle.receivedKeys()).To(ConsistOf(testAPIKey))
		Expect(tenantRequest.Header.Get("Authorization")).To(Equal("Bearer id-from-signin-1"))
		Expect(tenantRequest.URL.RawQuery).To(BeEmpty())
	})

	It("refuses the request when authentication has run out of options", func() {
		// given
		fakeGoogle, fakeClock := newGoogle(), newClock()
		fakeGoogle.failSignIn(http.StatusBadRequest, "INVALID_LOGIN_CREDENTIALS")
		source := NewFirebaseTokenSource(fakeGoogle.client(fakeClock.Now), testProjectConfig(), storeWithPassword("stale"), fakeClock.Now)

		httpClient := &http.Client{Transport: &Transport{Source: source}}

		// when
		_, err := httpClient.Get("https://acme.api.fulfillmenttools.com/api/status")

		// then
		Expect(errors.Is(err, ErrReauthRequired)).To(BeTrue())
	})
})
