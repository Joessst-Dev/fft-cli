package emulator

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("webhookTransport", func() {
	webhookTarget := func(url string) map[string]any {
		return map[string]any{"type": targetWebhook, "callbackUrl": url}
	}

	Describe("plan", func() {
		local := newWebhookTransport(false)

		It("labels a delivery with the callback URL", func() {
			// when
			planned, err := local.plan(webhookTarget("http://localhost:3000/hook"))

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(planned.label).To(Equal("http://localhost:3000/hook"))
		})

		It("refuses a target with no callbackUrl", func() {
			// when
			_, err := local.plan(map[string]any{"type": targetWebhook})

			// then
			Expect(err).To(MatchError(ContainSubstring("no callbackUrl")))
		})

		It("refuses a scheme that is not http or https", func() {
			// when
			_, err := local.plan(webhookTarget("ftp://localhost/hook"))

			// then
			Expect(err).To(MatchError(ContainSubstring("not http or https")))
		})

		It("refuses a URL with no host", func() {
			// when
			_, err := local.plan(webhookTarget("http:///hook"))

			// then
			Expect(err).To(MatchError(ContainSubstring("no host")))
		})

		DescribeTable("accepts a host that can only be local",
			func(url string) {
				// when
				_, err := local.plan(webhookTarget(url))

				// then
				Expect(err).NotTo(HaveOccurred())
			},
			Entry("loopback address", "http://127.0.0.1:3000/hook"),
			Entry("IPv6 loopback", "http://[::1]:3000/hook"),
			Entry("localhost", "http://localhost/hook"),
			Entry("a private address", "http://10.1.2.3/hook"),
			Entry("a single-label name, as on a Docker network", "http://app:3000/hook"),
			Entry("the Docker host alias", "http://host.docker.internal:3000/hook"),
			Entry("a reserved local suffix", "http://api.internal/hook"),
		)

		It("refuses a remote host, naming the flag that would allow it", func() {
			// when
			_, err := local.plan(webhookTarget("https://example.com/hook"))

			// then
			Expect(err).To(MatchError(ContainSubstring("--webhook-allow-remote")))
		})

		DescribeTable("refuses the cloud metadata endpoint even in local mode",
			// 169.254.169.254 is link-local, so the local allowlist would otherwise
			// wave it through — and a POST there with attacker-chosen headers is a
			// blind-SSRF read of instance credentials.
			func(url string) {
				// when
				_, err := local.plan(webhookTarget(url))

				// then
				Expect(err).To(HaveOccurred())
			},
			Entry("IMDS v4", "http://169.254.169.254/latest/meta-data/"),
			Entry("IMDS IPv6", "http://[fd00:ec2::254]/latest/meta-data/"),
			// By name too: these resolve to the metadata IP but would otherwise pass
			// as a .internal suffix or a bare single-label host.
			Entry("GCP metadata FQDN", "http://metadata.google.internal/computeMetadata/v1/"),
			Entry("GCP metadata short name", "http://metadata/computeMetadata/v1/"),
			Entry("GCP metadata.goog", "http://metadata.goog/computeMetadata/v1/"),
		)

		It("accepts a remote host once widened", func() {
			// when
			_, err := newWebhookTransport(true).plan(webhookTarget("https://example.com/hook"))

			// then
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Describe("send", func() {
		var (
			transport *webhookTransport
			requests  chan *http.Request
			bodies    chan []byte
			status    int
			endpoint  string
		)

		BeforeEach(func() {
			transport = newWebhookTransport(false)
			requests, bodies, status = make(chan *http.Request, 1), make(chan []byte, 1), http.StatusOK

			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, _ := io.ReadAll(r.Body)
				requests <- r
				bodies <- body
				w.WriteHeader(status)
			}))
			DeferCleanup(server.Close)
			endpoint = server.URL + "/hook"
		})

		It("POSTs the envelope as JSON with the target's headers", func() {
			// given
			planned, err := transport.plan(map[string]any{
				"type":        targetWebhook,
				"callbackUrl": endpoint,
				"headers": []any{
					map[string]any{"key": "Authorization", "value": "Basic dXNlcg=="},
					map[string]any{"key": "X-Tenant", "value": "acme"},
				},
			})
			Expect(err).NotTo(HaveOccurred())

			// when
			err = planned.send(context.Background(), "ORDER_CREATED", []byte(`{"event":"ORDER_CREATED"}`))

			// then
			Expect(err).To(Succeed())
			request := <-requests
			Expect(request.Method).To(Equal(http.MethodPost))
			Expect(request.Header.Get("Content-Type")).To(Equal("application/json"))
			Expect(request.Header.Get("Authorization")).To(Equal("Basic dXNlcg=="))
			Expect(request.Header.Get("X-Tenant")).To(Equal("acme"))
			Expect(<-bodies).To(MatchJSON(`{"event":"ORDER_CREATED"}`))
		})

		It("reports a non-2xx answer as a failed delivery", func() {
			// given
			status = http.StatusInternalServerError
			planned, err := transport.plan(webhookTarget(endpoint))
			Expect(err).NotTo(HaveOccurred())

			// when
			err = planned.send(context.Background(), "ORDER_CREATED", []byte(`{}`))

			// then
			Expect(err).To(MatchError(ContainSubstring("500")))
		})

		// The local-host check is worth nothing if a local endpoint can answer 302 and
		// have the delivery walked to a remote host, so the refusal to follow redirects
		// is asserted rather than left to a comment.
		It("does not follow a redirect out of the local network", func() {
			// given
			var remote atomic.Int64
			elsewhere := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
				remote.Add(1)
			}))
			DeferCleanup(elsewhere.Close)

			bounce := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, elsewhere.URL+"/hook", http.StatusFound)
			}))
			DeferCleanup(bounce.Close)
			planned, err := transport.plan(webhookTarget(bounce.URL + "/hook"))
			Expect(err).NotTo(HaveOccurred())

			// when
			err = planned.send(context.Background(), "ORDER_CREATED", []byte(`{}`))

			// then
			Expect(err).To(MatchError(ContainSubstring("302")))
			Expect(remote.Load()).To(BeZero())
		})
	})

	// allowDial is the dial-time backstop: it judges the resolved ip:port, so a name
	// that resolves to a forbidden address (or an alternate IP encoding) is caught
	// even when the textual isLocalHost check did not.
	Describe("allowDial", func() {
		DescribeTable("in local mode",
			func(address string, allowed bool) {
				// when
				err := newWebhookTransport(false).allowDial(address)

				// then
				if allowed {
					Expect(err).NotTo(HaveOccurred())
				} else {
					Expect(err).To(HaveOccurred())
				}
			},
			Entry("loopback is allowed", "127.0.0.1:80", true),
			Entry("a private address is allowed", "10.1.2.3:8080", true),
			Entry("the metadata IP is refused", "169.254.169.254:80", false),
			Entry("the IPv6 metadata address is refused", "[fd00:ec2::254]:80", false),
			Entry("a public address is refused", "8.8.8.8:443", false),
		)

		It("still refuses the metadata endpoint even when widened", func() {
			// when
			err := newWebhookTransport(true).allowDial("169.254.169.254:80")

			// then
			Expect(err).To(HaveOccurred())
		})

		It("allows a public address once widened", func() {
			// when
			err := newWebhookTransport(true).allowDial("8.8.8.8:443")

			// then
			Expect(err).NotTo(HaveOccurred())
		})
	})
})
