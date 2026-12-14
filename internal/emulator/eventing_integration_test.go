package emulator

// These specs drive event publishing over a real socket, with a recording publisher
// in place of a real Pub/Sub emulator. They prove the wiring the unit tests cannot:
// that a CRUD mutation on the HTTP surface reaches the emitter, that the subscription
// store the create handler wrote is the one the emitter reads, and that the manual
// /_emulator/emit route publishes.

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("emulator eventing over HTTP", func() {
	var (
		baseURL  string
		recorder *recordingTransport
	)

	BeforeEach(func() {
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())

		recorder = recordingPubSub()
		server, err := New(Config{transports: map[string]transport{targetGoogleCloudPubSub: recorder}})
		Expect(err).NotTo(HaveOccurred())

		go func() { _ = server.app.Listener(listener) }()
		DeferCleanup(func() { _ = server.app.Shutdown() })

		baseURL = "http://" + listener.Addr().String()
		waitReady(baseURL)
	})

	It("publishes ORDER_CREATED when an order is created and a subscription matches", func() {
		// given
		registerPubSubSub(baseURL, "ORDER_CREATED", "local", "orders", nil)

		// when
		createOrder(baseURL, map[string]any{"tenantOrderId": "t"})

		// then
		messages := recorder.messages()
		Expect(messages).To(HaveLen(1))
		Expect(messages[0].label).To(Equal("local/orders"))

		var event webHookEvent
		Expect(json.Unmarshal(messages[0].data, &event)).To(Succeed())
		Expect(event.Event).To(Equal("ORDER_CREATED"))
		Expect(event.EventID).NotTo(BeEmpty())
	})

	It("publishes nothing when no subscription is registered", func() {
		// when
		createOrder(baseURL, map[string]any{"tenantOrderId": "t"})

		// then
		Expect(recorder.count()).To(Equal(0))
	})

	It("skips an event whose contexts the entity does not satisfy", func() {
		// given
		registerPubSubSub(baseURL, "ORDER_CREATED", "local", "orders", []any{
			map[string]any{"type": "FACILITY", "values": []any{"BER-01"}},
		})

		// when
		createOrder(baseURL, map[string]any{"tenantOrderId": "t"}) // references no facility

		// then
		Expect(recorder.count()).To(Equal(0))
	})

	It("publishes a manually emitted event through /_emulator/emit", func() {
		// given
		registerPubSubSub(baseURL, "PICK_JOB_PICKING_COMMENCED", "local", "pick", nil)

		// when
		status, body := postJSON(baseURL, "/_emulator/emit", map[string]any{
			"event":   "PICK_JOB_PICKING_COMMENCED",
			"payload": map[string]any{"id": "pj1"},
		})

		// then
		Expect(status).To(Equal(http.StatusOK))

		var result struct {
			Published int      `json:"published"`
			Topics    []string `json:"topics"`
		}
		Expect(json.Unmarshal(body, &result)).To(Succeed())
		Expect(result.Published).To(Equal(1))
		Expect(result.Topics).To(ConsistOf("local/pick"))

		Expect(recorder.messages()).To(HaveLen(1))
		Expect(recorder.messages()[0].label).To(Equal("local/pick"))
	})

	It("rejects an emit with no event name", func() {
		// when
		status, _ := postJSON(baseURL, "/_emulator/emit", map[string]any{"payload": map[string]any{}})

		// then
		Expect(status).To(Equal(http.StatusBadRequest))
	})

	It("rejects an emit whose payload is not a JSON object", func() {
		// when
		status, _ := postJSON(baseURL, "/_emulator/emit", map[string]any{
			"event":   "PICK_JOB_PICKING_COMMENCED",
			"payload": []any{"not", "an", "object"},
		})

		// then
		Expect(status).To(Equal(http.StatusBadRequest))
		Expect(recorder.count()).To(Equal(0))
	})
})

// These specs drive the webhook transport for real — a stored subscription, a mutation
// on the HTTP surface, an actual HTTP callback — because it is the one transport whose
// whole delivery path can be stood up in a test without a broker.
var _ = Describe("emulator webhook delivery", func() {
	var (
		baseURL   string
		callbacks *callbackRecorder
	)

	// start brings up an emulator with the real webhook transport, left unwidened: a
	// spec that widened it would have to name a remote URL to prove anything, and a spec
	// suite must not make an outbound request. That path is covered in the unit specs.
	start := func() {
		GinkgoHelper()
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())

		server, err := New(Config{})
		Expect(err).NotTo(HaveOccurred())

		go func() { _ = server.app.Listener(listener) }()
		DeferCleanup(func() { _ = server.app.Shutdown() })

		baseURL = "http://" + listener.Addr().String()
		waitReady(baseURL)
	}

	BeforeEach(func() {
		callbacks = &callbackRecorder{}
		hook := httptest.NewServer(callbacks)
		DeferCleanup(hook.Close)
		callbacks.url = hook.URL + "/hook"
	})

	It("POSTs the event envelope to a local callbackUrl", func() {
		// given
		start()
		registerWebhookSub(baseURL, "ORDER_CREATED", callbacks.url,
			[]any{map[string]any{"key": "X-Test", "value": "1"}})

		// when
		createOrder(baseURL, map[string]any{"tenantOrderId": "t"})

		// then
		calls := callbacks.calls()
		Expect(calls).To(HaveLen(1))
		Expect(calls[0].contentType).To(Equal("application/json"))
		Expect(calls[0].testHeader).To(Equal("1"))

		var event webHookEvent
		Expect(json.Unmarshal(calls[0].body, &event)).To(Succeed())
		Expect(event.Event).To(Equal("ORDER_CREATED"))
		Expect(event.EventID).NotTo(BeEmpty())
		Expect(string(event.Payload)).To(ContainSubstring(`"tenantOrderId":"t"`))
	})

	It("refuses a callbackUrl outside the local network", func() {
		// given
		start()
		registerWebhookSub(baseURL, "ORDER_CREATED", "https://example.com/hook", nil)

		// when
		status, body := postJSON(baseURL, "/_emulator/emit", map[string]any{
			"event":   "ORDER_CREATED",
			"payload": map[string]any{},
		})

		// then
		Expect(status).To(Equal(http.StatusOK))

		var result emitResult
		Expect(json.Unmarshal(body, &result)).To(Succeed())
		Expect(result.Enabled).To(BeTrue())
		Expect(result.Published).To(Equal(0))
	})

	DescribeTable("refuses to deliver to the cloud metadata endpoint, end to end",
		// The unit specs prove isLocalHost/plan refuse it; this proves the whole
		// subscription→emit→deliver path does, which is what a real SSRF attempt would
		// drive and what the by-name bypass slipped past.
		func(callbackURL string) {
			// given
			start()
			registerWebhookSub(baseURL, "ORDER_CREATED", callbackURL, nil)

			// when
			status, body := postJSON(baseURL, "/_emulator/emit", map[string]any{
				"event":   "ORDER_CREATED",
				"payload": map[string]any{},
			})

			// then
			Expect(status).To(Equal(http.StatusOK))

			var result emitResult
			Expect(json.Unmarshal(body, &result)).To(Succeed())
			Expect(result.Published).To(Equal(0), "delivery to the metadata endpoint must be refused")
		},
		Entry("by IP", "http://169.254.169.254/latest/meta-data/"),
		Entry("by name", "http://metadata.google.internal/computeMetadata/v1/"),
	)
})

// callbackRecorder is the subscriber a webhook target points at: it answers 200 and
// records what arrived.
type callbackRecorder struct {
	url string

	mu      sync.Mutex
	records []callbackCall
}

type callbackCall struct {
	body        []byte
	contentType string
	testHeader  string
}

func (c *callbackRecorder) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)

	c.mu.Lock()
	defer c.mu.Unlock()
	c.records = append(c.records, callbackCall{
		body:        body,
		contentType: r.Header.Get("Content-Type"),
		testHeader:  r.Header.Get("X-Test"),
	})
	w.WriteHeader(http.StatusOK)
}

func (c *callbackRecorder) calls() []callbackCall {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]callbackCall(nil), c.records...)
}

// registerWebhookSub stores a WEBHOOK subscription through the emulator's own create
// handler, so the specs exercise the same path a user would.
func registerWebhookSub(baseURL, event, callbackURL string, headers []any) {
	GinkgoHelper()
	target := map[string]any{"type": "WEBHOOK", "callbackUrl": callbackURL}
	if headers != nil {
		target["headers"] = headers
	}
	status, _ := postJSON(baseURL, "/api/subscriptions", map[string]any{
		"name": event, "event": event, "target": target,
	})
	Expect(status).To(Equal(http.StatusCreated))
}

// registerPubSubSub stores a GOOGLE_CLOUD_PUB_SUB subscription through the emulator's
// own create handler, so the specs exercise the same path a user would.
func registerPubSubSub(baseURL, event, projectID, topicID string, contexts []any) {
	GinkgoHelper()
	subscription := map[string]any{
		"name":   event,
		"event":  event,
		"target": map[string]any{"type": "GOOGLE_CLOUD_PUB_SUB", "projectId": projectID, "topicId": topicID},
	}
	if contexts != nil {
		subscription["contexts"] = contexts
	}
	status, _ := postJSON(baseURL, "/api/subscriptions", subscription)
	Expect(status).To(Equal(http.StatusCreated))
}
