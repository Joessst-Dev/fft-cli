package network_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/testsupport"
)

// fakeTenant serves every endpoint a crawl reads, from the specs' network, and
// records what it was sent. fail, when set, answers a request instead.
type fakeTenant struct {
	*httptest.Server

	mu   sync.Mutex
	sent []string
	fail func(r *http.Request) (int, bool)
	// failBody is the body a failure carries; empty means a generic refusal.
	failBody string
	// extra are facilities, with their connections, a spec adds to the network.
	extra            []any
	extraConnections map[string][]any
}

// withSupplier adds an online supplier with one connection to the network.
func (t *fakeTenant) withSupplier() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.extra = append(t.extra, rawFacility(supID, "SUP-01", network.TypeSupplier, network.StatusOnline))
	t.extraConnections = map[string][]any{
		supID: {rawConnection("c9", supID, map[string]any{"type": network.TypeManaged, "facilityRef": ber1ID})},
	}
}

func (t *fakeTenant) requests() []string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]string(nil), t.sent...)
}

// connectionsOf is how many connection walks the tenant served for a facility.
func (t *fakeTenant) connectionsOf(id string) int {
	count := 0
	for _, request := range t.requests() {
		if request == "GET /api/facilities/"+id+"/connections" {
			count++
		}
	}
	return count
}

func rawFacility(id, tenantID, typ, status string) map[string]any {
	return map[string]any{"id": id, "tenantFacilityId": tenantID, "type": typ, "status": status,
		"address": map[string]any{"country": "DE", "postalCode": "10115"}, "version": 3}
}

func rawConnection(id, source string, target map[string]any, context ...map[string]any) map[string]any {
	connection := map[string]any{"id": id, "sourceFacilityRef": source, "type": target["type"], "target": target,
		"fallbackTransitTime": map[string]any{"minTransitDays": 1, "maxTransitDays": 2}}
	if len(context) > 0 {
		connection["context"] = context
	}
	return connection
}

// detailed adds to a raw connection the fields a check reads beyond routing.
func detailed(connection map[string]any, extra map[string]any) map[string]any {
	for key, value := range extra {
		connection[key] = value
	}
	return connection
}

func newFakeTenant() *fakeTenant {
	tenant := &fakeTenant{}
	facilities := crawlSpecFacilities()
	connections := crawlSpecConnections()

	tenant.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tenant.mu.Lock()
		tenant.sent = append(tenant.sent, r.Method+" "+r.URL.Path)
		fail, failBody := tenant.fail, tenant.failBody
		facilities := append(append([]any{}, facilities...), tenant.extra...)
		connections := maps.Clone(connections)
		maps.Copy(connections, tenant.extraConnections)
		tenant.mu.Unlock()

		if crawlSpecRefused(w, r, fail, failBody) {
			return
		}
		crawlSpecServe(w, r, facilities, connections)
	}))
	DeferCleanup(tenant.Close)
	return tenant
}

// crawlSpecFacilities are the facilities of the specs' network.
func crawlSpecFacilities() []any {
	return []any{
		rawFacility(hubID, "HUB-01", network.TypeManaged, network.StatusOnline),
		rawFacility(ber1ID, "BER-01", network.TypeManaged, network.StatusOnline),
		rawFacility(ber2ID, "BER-02", network.TypeManaged, network.StatusOnline),
		rawFacility(offID, "OFF-01", network.TypeManaged, "OFFLINE"),
	}
}

// crawlSpecConnections are the connections of the specs' network, by source.
func crawlSpecConnections() map[string][]any {
	stores := []any{berlinGroup}
	shared := map[string]any{"type": network.ContextFacilityGroup, "values": stores}
	return map[string][]any{
		hubID: {
			detailed(rawConnection("c1", hubID, map[string]any{"type": network.TypeManaged}, shared,
				map[string]any{"type": network.ContextTag, "operator": "NOT", "values": []any{"bulky"}}),
				map[string]any{
					"cutoffTimes": json.RawMessage(`{"weekdays":[{"day":"MONDAY","cutoffConfigurations":[{"time":"12:00","capacity":5}]}],"overwrites":[]}`),
					"nonDeliveryDays": []any{map[string]any{"country": "DE", "recurringNonDeliveryWeekdays": []any{"SUNDAY"},
						"nonDeliveryDays": []any{}, "nonDeliveryDaysPerProvince": []any{}}},
					"fallbackCosts": []any{map[string]any{"value": 450, "currency": "EUR", "decimalPlaces": 2}},
				}),
			// The same cut-off table as c1's, with its keys in another order: one
			// entry in the snapshot, not two.
			detailed(rawConnection("c2", hubID, map[string]any{"type": network.TypeManaged, "facilityRef": ber2ID}),
				map[string]any{
					"cutoffTimes": json.RawMessage(`{"overwrites":[],"weekdays":[{"cutoffConfigurations":[{"capacity":5,"time":"12:00"}],"day":"MONDAY"}]}`),
					"fallbackCosts": []any{map[string]any{"value": 1250, "currency": "GBP", "decimalPlaces": 3,
						"deliveryCostCoefficient": map[string]any{"measurementUnit": "KILOGRAM", "value": 1.5}}},
					"packagingUnitsByContexts": []any{map[string]any{"context": []any{}, "packagingUnits": []any{map[string]any{"name": "box"}}}},
				}),
		},
		ber1ID: {
			// No cut-off, said the way the API says it.
			detailed(rawConnection("c3", ber1ID, map[string]any{"type": network.TypeCustomer}, shared),
				map[string]any{"cutoffTimes": json.RawMessage(`{"weekdays":[],"overwrites":[]}`), "nonDeliveryDays": []any{}, "fallbackCosts": []any{}}),
		},
	}
}

// crawlSpecRefused answers the request with the tenant's failure, when its fail
// claims it, and says whether it did.
func crawlSpecRefused(w http.ResponseWriter, r *http.Request, fail func(*http.Request) (int, bool), failBody string) bool {
	if fail == nil {
		return false
	}
	status, ok := fail(r)
	if !ok {
		return false
	}
	w.WriteHeader(status)
	if failBody == "" {
		failBody = `[{"summary":"refused"}]`
	}
	fmt.Fprint(w, failBody)
	return true
}

// crawlSpecServe answers a request from the network the tenant holds.
func crawlSpecServe(w http.ResponseWriter, r *http.Request, listedFacilities []any, bySource map[string][]any) {
	answer := func(body any) {
		w.Header().Set("Content-Type", "application/json")
		Expect(json.NewEncoder(w).Encode(body)).To(Succeed())
	}
	last := map[string]any{"hasNextPage": false}
	path := r.URL.Path
	switch {
	case r.Method == http.MethodPost && path == "/api/facilities/search":
		answer(map[string]any{"facilities": listedFacilities, "pageInfo": last})
	case r.Method == http.MethodGet && strings.HasSuffix(path, "/connections"):
		id := strings.Split(path, "/")[3]
		listed := bySource[id]
		if r.URL.Query().Get("startAfterId") != "" {
			listed = nil
		}
		answer(map[string]any{"interFacilityConnections": append([]any{}, listed...), "total": len(bySource[id])})
	case r.Method == http.MethodPost && path == "/api/facilitygroups/search":
		answer(map[string]any{"facilityGroups": []any{
			map[string]any{"id": berlinGroup, "name": "Berlin", "facilityRefs": []any{ber1ID, ber2ID}},
		}, "pageInfo": last})
	case r.Method == http.MethodGet && path == "/api/tags":
		answer(map[string]any{"tags": []any{map[string]any{"id": "orderType", "allowedValues": []any{"bulky", "express"}}}, "total": 1})
	case r.Method == http.MethodGet && path == "/api/routing/strategies":
		answer(map[string]any{"routingStrategies": []any{map[string]any{"id": "s1", "inUse": true, "rootNode": map[string]any{}}}, "total": 1})
	case r.Method == http.MethodGet && path == "/api/categories":
		// A bare array, no envelope: the endpoint answers that way.
		cats := []any{map[string]any{"id": "0190d6e8-7f1a-4c55-9a2b-3c4d5e6f7a81", "tenantCategoryId": "books-general",
			"nameLocalized": map[string]any{"de_DE": "Bücher"}, "version": 1}}
		if r.URL.Query().Get("startAfterId") != "" {
			cats = []any{}
		}
		answer(cats)
	case r.Method == http.MethodGet && path == "/api/routing/nodeconfigcategories":
		answer(map[string]any{"routingStrategyNodeConfigCategories": []any{map[string]any{"id": "cat-1"}}, "total": 1})
	case r.Method == http.MethodGet && path == "/api/routing/decisionlogs":
		log := func(id, order string) map[string]any {
			return map[string]any{
				"id": id, "relatedRefs": map[string]any{"orderRef": order},
				"routingStrategyEvaluationResult": map[string]any{"evaluatedPath": []any{}},
				"sourcingOptions": []any{map[string]any{"transfers": []any{
					map[string]any{"facilityConnectionRef": "c1"}, map[string]any{"facilityConnectionRef": "c3"},
				}}},
			}
		}
		answer(map[string]any{"decisionLogs": []any{log("l1", "o1"), log("l2", "o2"), log("l3", "o3"), log("l4", "gone")}, "total": 4})
	case r.Method == http.MethodGet && path == "/api/orders/gone":
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprint(w, `[{"summary":"not found"}]`)
	case r.Method == http.MethodGet && strings.HasPrefix(path, "/api/orders/"):
		value := "express"
		if path == "/api/orders/o3" {
			value = "bulky"
		}
		answer(map[string]any{"id": strings.TrimPrefix(path, "/api/orders/"),
			"tags": []any{map[string]any{"id": "orderType", "value": value}}})
	default:
		w.WriteHeader(http.StatusNotFound)
		fmt.Fprintf(w, `[{"summary":"no route for %s %s"}]`, r.Method, path)
	}
}

var _ = Describe("crawling a network", func() {
	var (
		ctx    context.Context
		tenant *fakeTenant
		out    string
		slept  []time.Duration
		source network.Source
	)

	BeforeEach(func() {
		ctx = context.Background()
		tenant = newFakeTenant()
		out = filepath.Join(GinkgoT().TempDir(), "network", "spec.snapshot.json.gz")
		slept = nil
		source = network.Source{Project: "spec", BaseURL: tenant.URL}
	})

	newClient := func() *client.Client {
		apiClient, err := client.New(tenant.URL, client.WithRetry(client.Retry{
			Sleep: func(context.Context, time.Duration) error { return nil },
		}))
		Expect(err).NotTo(HaveOccurred())
		return apiClient
	}

	crawl := func(change ...func(*network.CrawlOptions)) (*network.Snapshot, error) {
		options := network.CrawlOptions{
			Source: source, FFTVersion: "v0.0.0-spec", Out: out,
			DecisionLogs: 250, Orders: true, Concurrency: 2,
			Progress: io.Discard,
			Sleep: func(_ context.Context, delay time.Duration) error {
				slept = append(slept, delay)
				return nil
			},
		}
		for _, option := range change {
			option(&options)
		}
		return network.Crawl(ctx, newClient(), options)
	}

	It("writes every facility, connection, group, tag, strategy and decision log to the snapshot", func() {
		// given
		captured, err := crawl()
		Expect(err).NotTo(HaveOccurred())

		// when
		loaded, err := network.Load(out)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.SchemaVersion).To(Equal(network.SchemaVersion))
		Expect(loaded.Source).To(Equal(source))
		Expect(loaded.Facilities).To(HaveLen(4))
		Expect(loaded.Facilities[1]).To(Equal(network.Facility{ID: ber1ID, TenantFacilityID: "BER-01",
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE", PostalCode: "10115"}))
		Expect(loaded.Edges).To(HaveLen(3))
		Expect(loaded.Groups).To(HaveLen(1))
		Expect(loaded.Groups[0].Members).To(ConsistOf(ber1ID, ber2ID))
		Expect(loaded.Tags).To(HaveLen(1))
		Expect(loaded.Strategies).To(HaveLen(1))
		Expect(loaded.CategoriesRead).To(BeTrue())
		Expect(loaded.Categories).To(Equal([]network.Category{{ID: "cat-1"}}))
		Expect(loaded.ItemCategoriesRead).To(BeTrue())
		Expect(loaded.ItemCategories).To(Equal([]network.ItemCategory{
			{ID: "0190d6e8-7f1a-4c55-9a2b-3c4d5e6f7a81", TenantID: "books-general", Names: map[string]string{"de_DE": "Bücher"}}}))
		Expect(loaded.DecisionLogs).To(HaveLen(4))
		Expect(loaded.DecisionLogs[0].OrderRef).To(Equal("o1"))
		Expect(loaded.DecisionLogs[0].Connections).To(Equal([]string{"c1", "c3"}))
		Expect(captured.Stats.Pauses).To(BeZero())
	})

	It("stores a context value list shared by several connections once", func() {
		// when
		captured, err := crawl()

		// then
		Expect(err).NotTo(HaveOccurred())

		Expect(captured.ValueSets).To(HaveLen(2))
		var first, third network.Edge
		for _, edge := range captured.Edges {
			switch edge.ID {
			case "c1":
				first = edge
			case "c3":
				third = edge
			}
		}
		Expect(first.Source).To(Equal(hubID))
		Expect(third.Source).To(Equal(ber1ID))
		Expect(first.Context[0].Values).To(Equal(third.Context[0].Values))
		Expect(first.Context[1]).To(Equal(network.ContextEntry{Type: network.ContextTag, Operator: "NOT", Values: 1}))
	})

	Describe("the connection details", func() {
		edge := func(captured *network.Snapshot, id string) network.Edge {
			GinkgoHelper()
			for _, candidate := range captured.Edges {
				if candidate.ID == id {
					return candidate
				}
			}
			Fail("no edge " + id)
			return network.Edge{}
		}

		It("snapshots cut-off times, costs, non-delivery days and packaging units", func() {
			// given
			captured, err := crawl()
			Expect(err).NotTo(HaveOccurred())

			// when
			first, second := edge(captured, "c1"), edge(captured, "c2")

			// then
			Expect(captured.HasConnectionDetails()).To(BeTrue())
			Expect(first.Cutoffs).NotTo(BeNil())
			Expect(string(captured.Schedules[*first.Cutoffs])).To(ContainSubstring(`"cutoffConfigurations":[{"capacity":5,"time":"12:00"}]`))
			Expect(first.NonDelivery).NotTo(BeNil())
			Expect(string(captured.Schedules[*first.NonDelivery])).To(ContainSubstring(`"recurringNonDeliveryWeekdays":["SUNDAY"]`))
			Expect(first.Costs).To(Equal([]network.Cost{{Amount: 4.5, Currency: "EUR"}}))
			Expect(second.Packaging).NotTo(BeNil())
			Expect(string(captured.Schedules[*second.Packaging])).To(ContainSubstring(`"packagingUnits"`))
		})

		It("reads a cost in major units, by its own decimal places, and keeps what it is charged per", func() {
			// when
			captured, err := crawl()

			// then
			Expect(err).NotTo(HaveOccurred())

			Expect(edge(captured, "c2").Costs).To(Equal([]network.Cost{{Amount: 1.25, Currency: "GBP", Unit: "KILOGRAM"}}))
		})

		It("stores a table shared by several connections once, whatever order its keys come in", func() {
			// when
			captured, err := crawl()

			// then
			Expect(err).NotTo(HaveOccurred())

			Expect(edge(captured, "c1").Cutoffs).To(Equal(edge(captured, "c2").Cutoffs))
			// c1's cut-offs, c1's non-delivery days, c2's packaging units.
			Expect(captured.Schedules).To(HaveLen(3))
		})

		It("keeps a connection without a cut-off, or non-delivery days, as having none", func() {
			// given
			captured, err := crawl()
			Expect(err).NotTo(HaveOccurred())

			// when
			third := edge(captured, "c3")

			// then
			Expect(third.Cutoffs).To(BeNil(), "an empty table is no table")
			Expect(third.NonDelivery).To(BeNil())
			Expect(third.Costs).To(BeEmpty())
		})

		It("reads back what it saved", func() {
			// given
			captured, err := crawl()
			Expect(err).NotTo(HaveOccurred())

			// when
			loaded, err := network.Load(out)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Schedules).To(Equal(captured.Schedules))
			Expect(loaded.Edges).To(Equal(captured.Edges))
		})
	})

	It("counts the order profiles of the routed orders, most common first, skipping deleted orders", func() {
		// when
		captured, err := crawl()

		// then
		Expect(err).NotTo(HaveOccurred())

		Expect(captured.OrderProfiles).To(Equal([]network.OrderProfile{
			{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 2},
			{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 1},
		}))
	})

	It("says how far it has got while it pages through the facilities", func() {
		// given
		var progress strings.Builder
		clock := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

		// when
		_, err := crawl(func(options *network.CrawlOptions) {
			options.Progress = &progress
			options.Now = func() time.Time {
				clock = clock.Add(11 * time.Second)
				return clock
			}
		})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(progress.String()).To(ContainSubstring("facilities: 1 so far"))
	})

	It("walks offline facilities too, since connections may point at them", func() {
		// when
		_, err := crawl()

		// then
		Expect(err).NotTo(HaveOccurred())

		Expect(tenant.connectionsOf(offID)).To(Equal(1))
	})

	It("sends nothing but GETs and searches", func() {
		// when
		_, err := crawl()

		// then
		Expect(err).NotTo(HaveOccurred())

		for _, request := range tenant.requests() {
			method, path, _ := strings.Cut(request, " ")
			if method == http.MethodPost {
				Expect(path).To(HaveSuffix("/search"), request)
			} else {
				Expect(method).To(Equal(http.MethodGet), request)
			}
		}
	})

	It("skips the decision logs and the orders when asked to", func() {
		// when
		captured, err := crawl(func(options *network.CrawlOptions) { options.DecisionLogs = 0 })

		// then
		Expect(err).NotTo(HaveOccurred())

		Expect(captured.DecisionLogs).To(BeEmpty())
		Expect(tenant.requests()).NotTo(ContainElement(HavePrefix("GET /api/routing/decisionlogs")))
		Expect(tenant.requests()).NotTo(ContainElement(HavePrefix("GET /api/orders/")))
	})

	It("writes the snapshot for its owner only and removes the journal", func() {
		// when
		_, err := crawl()

		// then
		Expect(err).NotTo(HaveOccurred())

		testsupport.ExpectOwnerOnlyFile(out)
		Expect(out + network.JournalSuffix).NotTo(BeAnExistingFile())
	})

	When("a gateway throttles", func() {
		It("pauses, longer each time, and carries on", func() {
			// given
			// Six failures: the client's own three attempts, twice over, so the crawl
			// pauses twice before the seventh gets through.
			count := 0
			tenant.fail = func(r *http.Request) (int, bool) {
				if r.URL.Path == "/api/facilities/"+ber2ID+"/connections" && count < 6 {
					count++
					return http.StatusBadGateway, true
				}
				return 0, false
			}

			// when
			captured, err := crawl(func(options *network.CrawlOptions) { options.Pause = time.Second })

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(slept).To(Equal([]time.Duration{time.Second, 2 * time.Second}))
			Expect(captured.Stats.Pauses).To(Equal(2))
		})

		It("gives up after the last pause, keeps the journal and says how to resume", func() {
			// given
			tenant.fail = func(r *http.Request) (int, bool) {
				return http.StatusServiceUnavailable, r.URL.Path == "/api/facilities/"+ber2ID+"/connections"
			}

			// when
			_, err := crawl(func(options *network.CrawlOptions) { options.MaxPauses = 2; options.Concurrency = 1 })

			// then
			var crawlErr *network.CrawlError
			Expect(errors.As(err, &crawlErr)).To(BeTrue())
			Expect(crawlErr.Hint()).To(ContainSubstring("--resume"))
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Unavailable))
			Expect(slept).To(HaveLen(2))
			Expect(out + network.JournalSuffix).To(BeAnExistingFile())
			Expect(out).NotTo(BeAnExistingFile())
		})
	})

	When("a facility is deleted after the facility search", func() {
		It("finishes without it: a 404 on its connections is a facility with none", func() {
			// given
			tenant.fail = func(r *http.Request) (int, bool) {
				return http.StatusNotFound, r.URL.Path == "/api/facilities/"+ber2ID+"/connections"
			}

			// when
			captured, err := crawl()

			// then
			// The walk used to stop here with exit 6, though --resume would have
			// recovered it: a routine deletion should not need a re-run.
			Expect(err).NotTo(HaveOccurred())
			Expect(captured.Edges).NotTo(BeEmpty())
			Expect(tenant.connectionsOf(hubID)).To(Equal(1))
			Expect(tenant.connectionsOf(ber1ID)).To(Equal(1))
			Expect(slept).To(BeEmpty())
			Expect(out + network.JournalSuffix).NotTo(BeAnExistingFile())
		})
	})

	When("the API refuses a search as 'Query too complex'", func() {
		BeforeEach(func() {
			tenant.failBody = `[{"summary":"Query too complex - please simplify your search criteria or reduce the result set size"}]`
		})

		// It is a refusal of the query, not throttling: waiting a minute and asking the
		// same question again cannot change the answer.
		expectRefused := func(err error) {
			GinkgoHelper()

			var tooComplex *client.QueryTooComplexError
			Expect(errors.As(err, &tooComplex)).To(BeTrue())
			Expect(exitcode.FromError(err)).To(Equal(exitcode.General))
			Expect(slept).To(BeEmpty())
			Expect(out).NotTo(BeAnExistingFile())
			Expect(out + network.JournalSuffix).To(BeAnExistingFile())
		}

		It("stops at once on the facility search, without pausing, and keeps the journal", func() {
			// given
			tenant.fail = func(r *http.Request) (int, bool) {
				return http.StatusBadRequest, r.URL.Path == "/api/facilities/search"
			}
			var notes strings.Builder

			// when
			_, err := crawl(func(options *network.CrawlOptions) { options.Progress = &notes })

			// then
			expectRefused(err)
			Expect(notes.String()).NotTo(ContainSubstring("pausing"))
			Expect(tenant.requests()).To(HaveLen(1))
		})

		It("stops at once on the facility group search, and the resume hint still names the journal", func() {
			// given
			tenant.fail = func(r *http.Request) (int, bool) {
				return http.StatusBadRequest, r.URL.Path == "/api/facilitygroups/search"
			}

			// when
			_, err := crawl()

			// then
			expectRefused(err)
			var crawlErr *network.CrawlError
			Expect(errors.As(err, &crawlErr)).To(BeTrue())
			Expect(crawlErr.Hint()).To(ContainSubstring("--resume"))
		})
	})

	When("the user may not read the item categories", func() {
		BeforeEach(func() {
			tenant.fail = func(r *http.Request) (int, bool) {
				return http.StatusForbidden, r.URL.Path == "/api/categories"
			}
		})

		It("still writes the snapshot, says it has no categories, and why", func() {
			// given
			var progress strings.Builder

			// when
			captured, err := crawl(func(options *network.CrawlOptions) { options.Progress = &progress })

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(captured.ItemCategoriesRead).To(BeFalse())
			Expect(captured.ItemCategories).To(BeEmpty())
			Expect(captured.Edges).To(HaveLen(3))
			Expect(progress.String()).To(ContainSubstring("CATEGORY_READ"))
		})

		It("fails as before when a proxy, not the tenant, refuses", func() {
			// given
			tenant.failBody = "<html>forbidden</html>"

			// when
			_, err := crawl()

			// then
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Forbidden))
		})
	})

	When("the session is refused", func() {
		It("stops at once with the auth exit code, without pausing", func() {
			// given
			tenant.fail = func(r *http.Request) (int, bool) {
				return http.StatusUnauthorized, strings.HasSuffix(r.URL.Path, "/connections")
			}

			// when
			_, err := crawl()

			// then
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Auth))
			Expect(slept).To(BeEmpty())
		})
	})

	Describe("resuming", func() {
		// interrupted runs a crawl in which BER-02's connections never arrive,
		// one facility at a time, so the journal holds exactly the ones before it.
		interrupted := func() {
			tenant.fail = func(r *http.Request) (int, bool) {
				return http.StatusForbidden, r.URL.Path == "/api/facilities/"+ber2ID+"/connections"
			}
			_, err := crawl(func(options *network.CrawlOptions) { options.Concurrency = 1 })
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Forbidden))
			tenant.fail = nil
		}

		It("does not walk the facilities the journal already holds", func() {
			// given
			interrupted()

			// when
			captured, err := crawl(func(options *network.CrawlOptions) { options.Resume = true })

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(tenant.connectionsOf(hubID)).To(Equal(1))
			Expect(tenant.connectionsOf(ber2ID)).To(Equal(2))
			Expect(captured.Stats.Resumed).To(Equal(2))
			Expect(captured.Edges).To(HaveLen(3))
			Expect(captured.ValueSets).To(HaveLen(2))
		})

		It("keeps the connection details of the facilities the journal already holds", func() {
			// given
			interrupted()

			// when
			captured, err := crawl(func(options *network.CrawlOptions) { options.Resume = true })

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(captured.Schedules).To(HaveLen(3))
			var first, second network.Edge
			for _, edge := range captured.Edges {
				switch edge.ID {
				case "c1":
					first = edge
				case "c2":
					second = edge
				}
			}
			Expect(first.Cutoffs).To(Equal(second.Cutoffs))
			Expect(first.Costs).To(Equal([]network.Cost{{Amount: 4.5, Currency: "EUR"}}))
			Expect(string(captured.Schedules[*first.NonDelivery])).To(ContainSubstring("SUNDAY"))
		})

		It("refuses a journal an earlier fft wrote, which has none of the connection details", func() {
			// given
			interrupted()
			journal := out + network.JournalSuffix
			data, err := os.ReadFile(journal)
			Expect(err).NotTo(HaveOccurred())
			Expect(strings.Replace(string(data), `{"journal":2,`, `{"journal":1,`, 1)).NotTo(Equal(string(data)))
			Expect(os.WriteFile(journal, []byte(strings.Replace(string(data), `{"journal":2,`, `{"journal":1,`, 1)), 0o600)).To(Succeed())

			// when
			_, err = crawl(func(options *network.CrawlOptions) { options.Resume = true })

			// then
			Expect(err).To(MatchError(ContainSubstring("not a journal this fft wrote")))
		})

		It("starts over without --resume, and says it is discarding the journal", func() {
			// given
			interrupted()
			var progress strings.Builder

			// when
			captured, err := crawl(func(options *network.CrawlOptions) { options.Progress = &progress })

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(tenant.connectionsOf(hubID)).To(Equal(2))
			Expect(captured.Stats.Resumed).To(BeZero())
			Expect(progress.String()).To(ContainSubstring("starting over"))
		})

		It("survives a journal whose last line was cut short", func() {
			// given
			interrupted()
			journal := out + network.JournalSuffix
			journalFile, err := os.OpenFile(journal, os.O_APPEND|os.O_WRONLY, 0o600)
			Expect(err).NotTo(HaveOccurred())
			_, err = journalFile.WriteString(`{"facility":"` + ber2ID + `","edges":[{"id":"c`)
			Expect(err).NotTo(HaveOccurred())
			Expect(journalFile.Close()).To(Succeed())

			// when
			captured, err := crawl(func(options *network.CrawlOptions) { options.Resume = true })

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(captured.Edges).To(HaveLen(3))
		})

		It("refuses a journal written for another tenant", func() {
			// given
			interrupted()
			source = network.Source{Project: "other", BaseURL: "https://other.example"}

			// when
			_, err := crawl(func(options *network.CrawlOptions) { options.Resume = true })

			// then
			Expect(err).To(MatchError(ContainSubstring(`written for project "spec"`)))
		})

		It("refuses a journal written with another scope, before sending anything", func() {
			// given
			interrupted()
			before := len(tenant.requests())

			// when
			_, err := crawl(func(options *network.CrawlOptions) {
				options.Resume = true
				options.Scope = network.ScopeManaged
			})

			// then
			Expect(err).To(MatchError(ContainSubstring("--scope all, not --scope managed")))
			Expect(tenant.requests()[before:]).To(BeEmpty())
		})
	})

	When("the scope is managed", func() {
		BeforeEach(func() { tenant.withSupplier() })

		It("reads the supplier as a facility and never walks its connections", func() {
			// given
			captured, err := crawl(func(options *network.CrawlOptions) { options.Scope = network.ScopeManaged })

			Expect(err).NotTo(HaveOccurred())
			Expect(tenant.connectionsOf(supID)).To(BeZero())
			Expect(tenant.connectionsOf(hubID)).To(Equal(1))
			Expect(captured.Facilities).To(ContainElement(HaveField("ID", supID)))
			Expect(captured.Edges).NotTo(ContainElement(HaveField("Source", supID)))

			// when
			loaded, err := network.Load(out)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Scope).To(Equal(network.ScopeManaged))
			Expect(loaded.ConnectionsRead(loaded.Facilities[slices.IndexFunc(loaded.Facilities,
				func(facility network.Facility) bool { return facility.ID == supID })])).To(BeFalse())
		})

		It("walks the supplier's connections too without a scope", func() {
			// when
			captured, err := crawl()

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(tenant.connectionsOf(supID)).To(Equal(1))
			Expect(captured.Scope).To(BeEmpty())
			Expect(captured.Edges).To(ContainElement(HaveField("Source", supID)))
		})
	})
})

var _ = Describe("the operations a crawl sends", func() {
	It("are all reads, by the same classification the read-only gate uses", func() {
		// when / then
		for _, operationID := range network.CrawlOperations {
			operation, ok := api.LookupOperation(operationID)
			Expect(ok).To(BeTrue(), "%s is not in the spec", operationID)
			Expect(operation.Mutates()).To(BeFalse(), "%s writes", operationID)
		}
	})
})
