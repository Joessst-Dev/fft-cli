package emulator

// These specs drive the *real* client against a *real* emulator over a real socket.
// The unit tests prove the store and the paginators in isolation; this proves the
// thing that actually matters — that the envelopes the emulator writes are the ones
// the client decodes. A wrong items-key or a cursor that does not advance passes
// every unit test and fails here.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/client"
)

var _ = Describe("driving the real client against the emulator", func() {
	var (
		apiClient *client.Client
		baseURL   string
		ctx       context.Context
	)

	BeforeEach(func() {
		ctx = context.Background()

		listener, err := net.Listen("tcp", "127.0.0.1:0")
		Expect(err).NotTo(HaveOccurred())

		server, err := New(Config{})
		Expect(err).NotTo(HaveOccurred())

		go func() { _ = server.app.Listener(listener) }()
		DeferCleanup(func() { _ = server.app.Shutdown() })

		baseURL = "http://" + listener.Addr().String()
		waitReady(baseURL)

		apiClient, err = client.New(baseURL, client.WithTokenSource(auth.StaticTokenSource("emulator")))
		Expect(err).NotTo(HaveOccurred())
	})

	It("walks a cursor search across pages", func() {
		// given
		for range 5 {
			createOrder(baseURL, map[string]any{"tenantOrderId": "t"})
		}

		// Size 2 forces three pages (2, 2, 1); SearchAll must follow the cursor to the
		// end without looping.
		size := 2
		payload := client.OrderSearchPayload{Size: &size}

		// when / then
		var got []json.RawMessage
		for item, err := range client.SearchAll(ctx, apiClient, client.OrderSearch[json.RawMessage](), payload) {
			Expect(err).NotTo(HaveOccurred())
			got = append(got, item)
		}
		Expect(got).To(HaveLen(5))
	})

	It("walks a startAfterId list across pages, terminating on the total", func() {
		// given
		for range 5 {
			createOrder(baseURL, map[string]any{"tenantOrderId": "t"})
		}

		// when / then
		var listed []json.RawMessage
		for item, err := range client.ListAll(ctx, apiClient, client.Orders("", ""), 2) {
			Expect(err).NotTo(HaveOccurred())
			listed = append(listed, item)
		}
		Expect(listed).To(HaveLen(5))
	})

	It("returns an empty page, not an error, for a collection with nothing in it", func() {
		// when / then
		var got []json.RawMessage
		for item, err := range client.SearchAll(ctx, apiClient, client.OrderSearch[json.RawMessage](), client.OrderSearchPayload{}) {
			Expect(err).NotTo(HaveOccurred())
			got = append(got, item)
		}
		Expect(got).To(BeEmpty())
	})

	It("answers a stale update with the 409 the client decodes into a conflict", func() {
		// given
		created := createOrder(baseURL, map[string]any{"tenantOrderId": "t"})
		id, _ := created["id"].(string)

		// when
		// A PATCH carrying the wrong version — orders update by PATCH. The store holds
		// version 1.
		status, body := patchJSON(baseURL, "/api/orders/"+id, map[string]any{"version": 99})

		// then
		Expect(status).To(Equal(http.StatusConflict))

		err := client.Check(status, body)
		var apiErr *client.APIError
		Expect(errors.As(err, &apiErr)).To(BeTrue())

		sent, current, ok := apiErr.Conflict()
		Expect(ok).To(BeTrue(), "the 409 envelope must carry requestVersion and version")
		Expect(sent).To(Equal(int64(99)))
		Expect(current).To(Equal(int64(1)))
	})

	It("shapes an error as the JSON array the client decodes, not an object", func() {
		// when
		// An object envelope decodes into APIError.Errors as empty and the CLI prints
		// nothing — so the array shape is the contract, even for a plain 404.
		status, body := getJSON(baseURL, "/api/orders/does-not-exist")

		// then
		Expect(status).To(Equal(http.StatusNotFound))

		var items []map[string]any
		Expect(json.Unmarshal(body, &items)).To(Succeed(), "the error body must be a JSON array: %s", body)
		Expect(items).NotTo(BeEmpty())
		Expect(items[0]).To(HaveKey("summary"))
	})

	It("ignores a caller-supplied id and version on a live create, unlike a seed load", func() {
		// when
		status, body := postJSON(baseURL, "/api/orders", map[string]any{
			"id":            "attacker-chosen-id",
			"version":       99,
			"tenantOrderId": "abc",
		})

		// then
		Expect(status).To(Equal(http.StatusCreated))

		var got map[string]any
		Expect(json.Unmarshal(body, &got)).To(Succeed())
		Expect(got).NotTo(HaveKeyWithValue("id", "attacker-chosen-id"))
		Expect(got).NotTo(HaveKeyWithValue("version", BeNumerically("==", 99)))
		Expect(got).To(HaveKeyWithValue("version", BeNumerically("==", 1)))
	})

	It("reflects a create in a subsequent get", func() {
		// given
		created := createOrder(baseURL, map[string]any{"tenantOrderId": "abc"})
		id, _ := created["id"].(string)

		// when
		status, body := getJSON(baseURL, "/api/orders/"+id)

		// then
		Expect(status).To(Equal(http.StatusOK))

		var got map[string]any
		Expect(json.Unmarshal(body, &got)).To(Succeed())
		Expect(got).To(HaveKeyWithValue("tenantOrderId", "abc"))
		Expect(got).To(HaveKeyWithValue("id", id))
	})

	// /api/status looks like a collection and is not one. Served from the store it
	// answered the list envelope {items, total}, which `fft ping` — the first command
	// anyone points at the emulator — could not decode at all.
	It("answers the health endpoint with the status object, not a list envelope", func() {
		// when
		status, err := client.Fetch[api.Status](ctx, apiClient, "reach the emulator",
			func(ctx context.Context) (*http.Response, error) { return apiClient.API().Status(ctx) })

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(status.Status).To(Equal(api.StatusStatusUP))
	})
})

// waitReady blocks until the emulator answers, so a spec never races the listener.
func waitReady(baseURL string) {
	Eventually(func() error {
		response, err := http.Get(baseURL + "/api/orders")
		if err != nil {
			return err
		}
		return response.Body.Close()
	}, 2*time.Second, 10*time.Millisecond).Should(Succeed())
}

func createOrder(baseURL string, body map[string]any) map[string]any {
	GinkgoHelper()
	status, raw := postJSON(baseURL, "/api/orders", body)
	Expect(status).To(Equal(http.StatusCreated))

	var out map[string]any
	Expect(json.Unmarshal(raw, &out)).To(Succeed())
	return out
}

func postJSON(baseURL, path string, body map[string]any) (int, []byte) {
	return sendJSON(http.MethodPost, baseURL+path, body)
}

func patchJSON(baseURL, path string, body map[string]any) (int, []byte) {
	return sendJSON(http.MethodPatch, baseURL+path, body)
}

func getJSON(baseURL, path string) (int, []byte) {
	return sendJSON(http.MethodGet, baseURL+path, nil)
}

func sendJSON(method, url string, body map[string]any) (int, []byte) {
	GinkgoHelper()

	var reader *bytes.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		Expect(err).NotTo(HaveOccurred())
		reader = bytes.NewReader(encoded)
	} else {
		reader = bytes.NewReader(nil)
	}

	request, err := http.NewRequest(method, url, reader)
	Expect(err).NotTo(HaveOccurred())
	request.Header.Set("Content-Type", "application/json")

	response, err := http.DefaultClient.Do(request)
	Expect(err).NotTo(HaveOccurred())
	defer func() { _ = response.Body.Close() }()

	out := &bytes.Buffer{}
	_, err = out.ReadFrom(response.Body)
	Expect(err).NotTo(HaveOccurred())
	return response.StatusCode, out.Bytes()
}
