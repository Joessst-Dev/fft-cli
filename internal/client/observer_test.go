package client_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/client"
)

var _ = Describe("observing response statuses", func() {
	var (
		statusLock sync.Mutex
		statuses   []int
	)

	observe := func(status int) {
		statusLock.Lock()
		defer statusLock.Unlock()
		statuses = append(statuses, status)
	}

	seen := func() []int {
		statusLock.Lock()
		defer statusLock.Unlock()
		return append([]int(nil), statuses...)
	}

	BeforeEach(func() {
		statusLock.Lock()
		statuses = nil
		statusLock.Unlock()
	})

	get := func(apiClient *client.Client) error {
		_, err := apiClient.DoRaw(context.Background(), "get the pickjob", client.RawRequest{
			Method: http.MethodGet,
			Path:   "/api/pickjobs/pj-1",
		})
		return err
	}

	It("reports the status the tenant answered with, error or not", func() {
		// given
		tenantServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`[{"summary":"no such pickjob"}]`))
		}))
		DeferCleanup(tenantServer.Close)

		apiClient, err := client.New(tenantServer.URL,
			client.WithTokenSource(auth.StaticTokenSource("t")),
			client.WithObserver(observe))
		Expect(err).NotTo(HaveOccurred())

		// when
		err = get(apiClient)

		// then
		Expect(err).To(MatchError(ContainSubstring("no such pickjob")))
		Expect(seen()).To(Equal([]int{http.StatusNotFound}))
	})

	It("reports every attempt, so the last report is what the call finally got", func() {
		// given
		renewer := &idp{}
		fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
			if attempt == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`[{"summary":"expired"}]`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"pj-1"}`))
		})

		apiClient, err := client.New(fakeTenant.URL, client.WithTokenSource(renewer), client.WithObserver(observe))
		Expect(err).NotTo(HaveOccurred())

		// when
		err = get(apiClient)

		// then
		Expect(err).To(Succeed())
		Expect(seen()).To(Equal([]int{http.StatusUnauthorized, http.StatusOK}))
	})

	It("reports nothing for a request that never got an answer", func() {
		// given
		tenantServer := httptest.NewServer(http.NotFoundHandler())
		address := tenantServer.URL
		tenantServer.Close()

		apiClient, err := client.New(address,
			client.WithRetry(client.Retry{Sleep: func(ctx context.Context, _ time.Duration) error { return ctx.Err() }}),
			client.WithObserver(observe))
		Expect(err).NotTo(HaveOccurred())

		// when
		err = get(apiClient)

		// then
		Expect(err).NotTo(Succeed())
		Expect(seen()).To(BeEmpty())
	})
})
