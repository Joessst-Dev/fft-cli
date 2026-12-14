package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// facility is what a command decodes a search result into: the fields it renders,
// not the polymorphic union underneath. The generic takes whatever T it is given,
// which is the whole point of it.
type facility struct {
	Name             string `json:"name"`
	TenantFacilityID string `json:"tenantFacilityId"`
	Version          int    `json:"version"`
}

// searched is a search body, decoded far enough to assert on the cursor, the page
// size and the sort.
type searched struct {
	After   *string         `json:"after"`
	Size    *int            `json:"size"`
	Sort    []any           `json:"sort"`
	Query   json.RawMessage `json:"query"`
	Options *struct {
		WithTotal *bool `json:"withTotal"`
	} `json:"options"`
}

func fixture(name string) string {
	GinkgoHelper()

	data, err := os.ReadFile(filepath.Join("testdata", name))
	Expect(err).NotTo(HaveOccurred())
	return string(data)
}

// serve answers every request with the named fixture.
func serve(name string) *tenant {
	return newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
		fmt.Fprint(w, fixture(name))
	})
}

// unauthenticated is the client the search specs use: the token is auth's business
// and is tested there, so a search spec that had to mint one would be testing two
// things at once.
func unauthenticated(fakeTenant *tenant) *client.Client {
	GinkgoHelper()

	apiClient, err := client.New(fakeTenant.URL, client.WithRetry((&noWait{}).retry()))
	Expect(err).NotTo(HaveOccurred())
	return apiClient
}

// headerTimeout is what the transport's ResponseHeaderTimeout produces: it
// matches context.DeadlineExceeded through errors.Is although no context expired.
type headerTimeout struct{}

func (headerTimeout) Error() string        { return "net/http: timeout awaiting response headers" }
func (headerTimeout) Is(target error) bool { return target == context.DeadlineExceeded }
func (headerTimeout) Timeout() bool        { return true }

// stallAfterFirst answers the first request from the tenant and fails every later
// one the way a stalled server does, while the caller's context stays live.
type stallAfterFirst struct {
	next http.RoundTripper
	n    int
}

func (s *stallAfterFirst) RoundTrip(r *http.Request) (*http.Response, error) {
	s.n++
	if s.n > 1 {
		return nil, headerTimeout{}
	}
	return s.next.RoundTrip(r)
}

// stalledClient is a client whose second request dies of a per-request header
// timeout, with no --timeout anywhere near expiring.
func stalledClient(fakeTenant *tenant) *client.Client {
	GinkgoHelper()

	apiClient, err := client.New(fakeTenant.URL,
		client.WithHTTPClient(&http.Client{Transport: &stallAfterFirst{next: http.DefaultTransport}}),
		client.WithRetry((&noWait{}).retry()))
	Expect(err).NotTo(HaveOccurred())
	return apiClient
}

var facilities = client.FacilitySearch[facility]

var _ = Describe("searching by cursor", func() {
	var ctx context.Context

	BeforeEach(func() { ctx = context.Background() })

	Describe("one page", func() {
		It(`sends {"query":{}} for an unfiltered search, which the API reads as everything`, func() {
			// given
			fakeTenant := serve("facilities_page1.json")

			// when
			_, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(), client.FacilitySearchPayload{})

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(fakeTenant.sent(0).Query)).To(Equal("{}"))
		})

		It("decodes the entities into whatever type the caller asked for", func() {
			// given
			fakeTenant := serve("facilities_page1.json")

			// when
			page, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(), client.FacilitySearchPayload{})

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(page.Items).To(HaveLen(2))
			Expect(page.Items[0].Name).To(Equal("Berlin Mitte"))
			Expect(page.Items[0].TenantFacilityID).To(Equal("BER-01"))
			Expect(page.PageInfo.HasNextPage).To(BeTrue())
			Expect(page.PageInfo.EndCursor).To(Equal("cursor-1"))
		})
	})

	Describe("a page the gateway failed to answer", func() {
		// A search is a POST, and a POST is never retried on a 5xx because it may have
		// created something. A search creates nothing, and a crawl of every facility
		// meets the odd 502 from a throttling gateway: failing it outright would end a
		// walk of thousands of pages on one hiccup.
		flaky := func() *tenant {
			return newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					w.WriteHeader(http.StatusBadGateway)
					return
				}
				fmt.Fprint(w, fixture("facilities_page3.json"))
			})
		}

		It("retries it, because the spec classifies the search as a read", func() {
			// given
			fakeTenant := flaky()

			// when
			page, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(), client.FacilitySearchPayload{})

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(page.Items).NotTo(BeEmpty())
			Expect(fakeTenant.seen()).To(Equal([]string{http.MethodPost, http.MethodPost}))
		})

		It("sends it once when the operation is not known to be a read", func() {
			// given
			fakeTenant := flaky()
			operation := facilities()
			operation.ID = ""

			// when
			_, err := client.Search(ctx, unauthenticated(fakeTenant), operation, client.FacilitySearchPayload{})

			// then
			Expect(err).To(MatchError(ContainSubstring("502")))
			Expect(fakeTenant.hits()).To(Equal(1))
		})

		It("sends it once when the operationId names a write", func() {
			// given
			fakeTenant := flaky()
			operation := facilities()
			operation.ID = "addFacility"

			// when
			_, err := client.Search(ctx, unauthenticated(fakeTenant), operation, client.FacilitySearchPayload{})

			// then
			Expect(err).To(HaveOccurred())
			Expect(fakeTenant.hits()).To(Equal(1))
		})
	})

	Describe("the total", func() {
		// `total` is absent unless the search asked for it. A command that renders 0
		// for "the API did not count" is telling the user something false.
		It("is nil when the API was not asked to count", func() {
			// given
			fakeTenant := serve("facilities_page1.json")

			// when
			page, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(), client.FacilitySearchPayload{})

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(page.Total).To(BeNil())
		})

		It("is a pointer to zero when the API counted and found nothing", func() {
			// given
			fakeTenant := serve("facilities_empty.json")

			// when
			page, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(),
				client.FacilitySearchPayload{}.WithTotal())

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(page.Items).To(BeEmpty())
			Expect(page.Total).NotTo(BeNil())
			Expect(*page.Total).To(Equal(0))
			Expect(*fakeTenant.sent(0).Options.WithTotal).To(BeTrue())
		})

		It("is the count the API reported when it was asked for one", func() {
			// given
			fakeTenant := serve("facilities_total.json")

			// when
			page, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(),
				client.FacilitySearchPayload{}.WithTotal())

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(*page.Total).To(Equal(2133))
		})
	})

	Describe("a payload the API would refuse with an opaque 400", func() {
		// The schema says minItems: 1, maxItems: 1. An empty array comes back as a 400
		// with nothing in it, so the request is not worth sending.
		DescribeTable("refuses a sort that is not exactly one field, before any request is sent",
			func(sort []api.FacilitySort) {
				// given
				fakeTenant := newTenant(func(http.ResponseWriter, *http.Request, int) {
					Fail("the request should never have been sent")
				})

				// when
				_, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(),
					client.FacilitySearchPayload{Sort: sort})

				// then
				Expect(err).To(MatchError(ContainSubstring("exactly one sort field")))
				Expect(exitcode.FromError(err)).To(Equal(exitcode.Usage))
				Expect(fakeTenant.hits()).To(BeZero())
			},
			Entry("an empty sort array", []api.FacilitySort{}),
			Entry("two sort fields", []api.FacilitySort{{}, {}}),
		)

		It("omits the field entirely when no sort is given, and sorts by the server's default", func() {
			// given
			fakeTenant := serve("facilities_page1.json")

			// when
			_, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(), client.FacilitySearchPayload{})

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(fakeTenant.sent(0).Sort).To(BeNil())
		})

		DescribeTable("refuses a page size the API does not allow",
			func(size int) {
				// given
				fakeTenant := newTenant(func(http.ResponseWriter, *http.Request, int) {
					Fail("the request should never have been sent")
				})

				// when
				_, err := client.Search(ctx, unauthenticated(fakeTenant), facilities(),
					client.FacilitySearchPayload{Size: &size})

				// then
				Expect(err).To(MatchError(ContainSubstring("between 1 and 250")))
				Expect(exitcode.FromError(err)).To(Equal(exitcode.Usage))
			},
			Entry("zero", 0),
			Entry("negative", -1),
			Entry("above the maximum of 250", 251),
		)
	})
})

var _ = Describe("searching every page", func() {
	var ctx context.Context

	BeforeEach(func() { ctx = context.Background() })

	// pages serves three pages, the third of which reports no next page.
	pages := func() *tenant {
		return newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
			fmt.Fprint(w, fixture(fmt.Sprintf("facilities_page%d.json", attempt)))
		})
	}

	// collect drains the iterator, stopping at the first error as a command would.
	collect := func(seq func(func(facility, error) bool)) ([]facility, error) {
		var (
			items []facility
			last  error
		)
		for item, err := range seq {
			if err != nil {
				last = err
				break
			}
			items = append(items, item)
		}
		return items, last
	}

	It("follows the cursor across three pages and stops when there is no next one", func() {
		// given
		fakeTenant := pages()

		// when
		items, err := collect(client.SearchAll(ctx, unauthenticated(fakeTenant), facilities(),
			client.FacilitySearchPayload{}))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(fakeTenant.hits()).To(Equal(3))
		Expect(items).To(HaveLen(5))
		Expect(items[4].TenantFacilityID).To(Equal("MUC-01"))
	})

	It("names --timeout and how far it got when the deadline cuts the walk short", func() {
		// given
		fakeTenant := newTenant(func(w http.ResponseWriter, r *http.Request, attempt int) {
			if attempt == 1 {
				fmt.Fprint(w, `{"facilities":[{"name":"A"}],"pageInfo":{"hasNextPage":true,"endCursor":"cursor-1"}}`)
				return
			}
			<-r.Context().Done()
		})
		short, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
		DeferCleanup(cancel)

		// when
		items, err := collect(client.SearchAll(short, unauthenticated(fakeTenant), facilities(),
			client.FacilitySearchPayload{}))

		// then
		Expect(items).To(HaveLen(1))
		var timedOut *client.WalkTimeoutError
		Expect(errors.As(err, &timedOut)).To(BeTrue())
		Expect(timedOut.Pages).To(Equal(1))
		Expect(timedOut.Items).To(Equal(1))
		Expect(errors.Is(err, context.DeadlineExceeded)).To(BeTrue())
		Expect(err).To(MatchError(ContainSubstring("after 1 page (1 item)")))
	})

	// The transport's header timeout also matches DeadlineExceeded. Blaming --timeout
	// for it would advise raising a flag that never expired and hide the real cause.
	It("does not blame --timeout for a page that stalled while the walk's deadline was live", func() {
		// given
		fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, _ int) {
			fmt.Fprint(w, `{"facilities":[{"name":"A"}],"pageInfo":{"hasNextPage":true,"endCursor":"cursor-1"}}`)
		})

		// when
		_, err := collect(client.SearchAll(ctx, stalledClient(fakeTenant), facilities(),
			client.FacilitySearchPayload{}))

		// then
		var timedOut *client.WalkTimeoutError
		Expect(errors.As(err, &timedOut)).To(BeFalse())
		Expect(err).To(MatchError(ContainSubstring("timeout awaiting response headers")))
	})

	It("sends each page's endCursor as the next page's after", func() {
		// given
		fakeTenant := pages()

		// when
		_, err := collect(client.SearchAll(ctx, unauthenticated(fakeTenant), facilities(),
			client.FacilitySearchPayload{}))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(fakeTenant.sent(0).After).To(BeNil())
		Expect(*fakeTenant.sent(1).After).To(Equal("cursor-1"))
		Expect(*fakeTenant.sent(2).After).To(Equal("cursor-2"))
	})

	It("asks for a page size that does not cost a round trip per twenty entities", func() {
		// given
		fakeTenant := pages()

		// when
		_, err := collect(client.SearchAll(ctx, unauthenticated(fakeTenant), facilities(),
			client.FacilitySearchPayload{}))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(*fakeTenant.sent(0).Size).To(Equal(client.PageSize))
	})

	When("there are more matches than the cap allows", func() {
		// A runaway cursor must not be able to hang a terminal — and a list that was
		// cut short must never look like a complete one.
		It("stops at the cap and says that it did", func() {
			// given
			fakeTenant := pages()

			// when
			items, err := collect(client.SearchAll(ctx, unauthenticated(fakeTenant), facilities(),
				client.FacilitySearchPayload{}, client.MaxItems(3)))

			// then
			Expect(items).To(HaveLen(3))

			var truncated *client.TruncatedError
			Expect(errors.As(err, &truncated)).To(BeTrue())
			Expect(truncated.MaxItems).To(Equal(3))
			Expect(err).To(MatchError(ContainSubstring("there are more results")))
		})

		It("does not claim truncation when the cap is exactly the number of matches", func() {
			// given
			fakeTenant := pages()

			// when
			items, err := collect(client.SearchAll(ctx, unauthenticated(fakeTenant), facilities(),
				client.FacilitySearchPayload{}, client.MaxItems(5)))

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(items).To(HaveLen(5))
		})
	})

	When("the API reports another page but gives no cursor to it", func() {
		It("stops, rather than fetching the same page until the user gives up", func() {
			// given
			fakeTenant := serve("facilities_no_cursor.json")

			// when
			items, err := collect(client.SearchAll(ctx, unauthenticated(fakeTenant), facilities(),
				client.FacilitySearchPayload{}))

			// then
			Expect(items).To(HaveLen(1))
			Expect(err).To(MatchError(ContainSubstring("no new cursor")))
			Expect(fakeTenant.hits()).To(Equal(1))
		})
	})

	When("a page fails", func() {
		It("yields the error and stops, keeping the items it already had", func() {
			// given
			fakeTenant := newTenant(func(w http.ResponseWriter, _ *http.Request, attempt int) {
				if attempt == 1 {
					fmt.Fprint(w, fixture("facilities_page1.json"))
					return
				}
				w.WriteHeader(http.StatusForbidden)
				fmt.Fprint(w, `[{"summary":"missing the FACILITIES_READ permission"}]`)
			})

			// when
			items, err := collect(client.SearchAll(ctx, unauthenticated(fakeTenant), facilities(),
				client.FacilitySearchPayload{}))

			// then
			Expect(items).To(HaveLen(2))
			Expect(err).To(MatchError(ContainSubstring("FACILITIES_READ")))
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Forbidden))
		})
	})
})
