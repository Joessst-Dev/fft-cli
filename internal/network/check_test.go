package network_test

import (
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// world builds a network for the check specs. Facilities are named by tenant id;
// their platform id is the name with "id-" in front.
type world struct{ s network.Snapshot }

func newWorld() *world { return &world{s: network.Snapshot{SchemaVersion: network.SchemaVersion}} }

func id(label string) string { return "id-" + label }

func (w *world) facility(label, typ, status, country string) *world {
	w.s.Facilities = append(w.s.Facilities, network.Facility{
		ID: id(label), TenantFacilityID: label, Type: typ, Status: status, Country: country})
	return w
}

func (w *world) hub(label string) *world {
	return w.facility(label, network.TypeManaged, network.StatusOnline, "DE")
}

func (w *world) supplier(label string) *world {
	return w.facility(label, network.TypeSupplier, network.StatusOnline, "DE")
}

// stores adds count online stores in country, named <prefix>-01, <prefix>-02, ...
func (w *world) stores(prefix, country string, count int) *world {
	for i := 1; i <= count; i++ {
		w.facility(fmt.Sprintf("%s-%02d", prefix, i), network.TypeManaged, network.StatusOnline, country)
	}
	return w
}

func (w *world) edge(edgeID, source string, target network.Target, context ...entry) *world {
	edge := network.Edge{ID: edgeID, Source: id(source), Target: target}
	for _, contextEntry := range context {
		setIndex := slices.IndexFunc(w.s.ValueSets, func(set []string) bool { return slices.Equal(set, contextEntry.values) })
		if setIndex < 0 {
			setIndex = len(w.s.ValueSets)
			w.s.ValueSets = append(w.s.ValueSets, contextEntry.values)
		}
		operator := ""
		if contextEntry.not {
			operator = network.OperatorNot
		}
		edge.Context = append(edge.Context, network.ContextEntry{Type: contextEntry.typ, Operator: operator, Values: setIndex})
	}
	w.s.Edges = append(w.s.Edges, edge)
	return w
}

func (w *world) check(rules ...string) network.Report {
	config := network.DefaultConfig()
	config.Rules = rules
	return network.New(&w.s).Check(config)
}

func except(typ string, labels ...string) network.Target {
	target := network.Target{Type: typ}
	for _, label := range labels {
		target.ExcludedFacilities = append(target.ExcludedFacilities, id(label))
	}
	return target
}

func subjects(report network.Report, rule string) []string {
	out := []string{}
	for _, issue := range report.Findings {
		if issue.Rule == rule {
			out = append(out, issue.Subject)
		}
	}
	return out
}

func finding(report network.Report, rule, subject string) network.Finding {
	GinkgoHelper()
	for _, issue := range report.Findings {
		if issue.Rule == rule && issue.Subject == subject {
			return issue
		}
	}
	Fail(fmt.Sprintf("no %s finding for %s in %v", rule, subject, report.Findings))
	return network.Finding{}
}

// germany is two hubs and a supplier serving eleven stores. HUB-01 reaches
// every store; HUB-02 every store but BER-11; the supplier every store.
func germany() *world {
	return newWorld().hub("HUB-01").hub("HUB-02").supplier("SUP-01").stores("BER", "DE", 11).
		edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
		edge("h2", "HUB-02", except(network.TypeManaged, "BER-11")).
		edge("s1", "SUP-01", network.Target{Type: network.TypeManaged}).
		edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
}

// catchAlls is two hubs with a named connection to each of 12 stores, 1-2 days
// each, and three fallbacks, SHIP-07 to SHIP-09, that reach the same 12 stores
// through one connection each to their group, North, at 9-12 days. By reach
// all five stand 12× above the one store that ships to a neighbour.
func catchAlls() *world {
	fixture := newWorld().hub("HUB-01").hub("HUB-02").hub("SHIP-07").hub("SHIP-08").hub("SHIP-09").stores("BER", "DE", 12)
	group := network.Group{ID: "grp-north", TenantID: "G", Name: "North"}
	for i := 1; i <= 12; i++ {
		store := fmt.Sprintf("BER-%02d", i)
		group.Members = append(group.Members, id(store))
		to := network.Target{Type: network.TypeManaged, FacilityRef: id(store)}
		fixture.edge(fmt.Sprintf("h1-%d", i), "HUB-01", to).edge(fmt.Sprintf("h2-%d", i), "HUB-02", to)
	}
	fixture.s.Groups = []network.Group{group}
	fixture.withTransit(1, 2)
	for _, ship := range []string{"SHIP-07", "SHIP-08", "SHIP-09"} {
		fixture.edge("wide-"+ship, ship, network.Target{Type: network.TypeManaged}, in(network.ContextFacilityGroup, "G"))
	}
	fixture.withTransit(9, 12, "SHIP-07", "SHIP-08", "SHIP-09")
	return fixture.edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
}

// storeIDs are the platform ids of BER-01 to BER-<count>.
func storeIDs(count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = id(fmt.Sprintf("BER-%02d", i+1))
	}
	return out
}

// withTransit gives the connections of the named sources, or every connection
// when none is named, a transit of min to max days.
func (w *world) withTransit(minDays, maxDays float64, sources ...string) *world {
	for edgeIndex := range w.s.Edges {
		edge := &w.s.Edges[edgeIndex]
		if len(sources) == 0 || slices.ContainsFunc(sources, func(source string) bool { return id(source) == edge.Source }) {
			edge.Transit = &network.Transit{Min: minDays, Max: maxDays}
		}
	}
	return w
}

// setAside is what a report set aside as hubs, by label and reason.
func setAside(fixture *world, report network.Report) map[string]string {
	graph := network.New(&fixture.s)
	out := map[string]string{}
	for _, aside := range report.Roles.HubsSetAside {
		out[graph.Facility(aside.Index).Label()] = aside.Reason
	}
	return out
}

var _ = Describe("checking a network", func() {
	Describe("the roles it infers", func() {
		It("takes the facilities whose reach stands far above the rest as hubs", func() {
			// when
			report := germany().check()

			// then
			graph := network.New(&germany().s)
			hubs := []string{}
			report.Roles.Hubs.Each(func(i int) { hubs = append(hubs, graph.Facility(i).Label()) })
			Expect(hubs).To(Equal([]string{"HUB-01", "HUB-02"}))
			Expect(report.Roles.Stores.Count()).To(Equal(11))
			Expect(report.Roles.Suppliers.Count()).To(Equal(1))
			Expect(report.Roles.HubCut).To(Equal(11))
		})

		It("infers no hub tier when no facility stands out", func() {
			// when
			report := newWorld().stores("BER", "DE", 3).
				edge("a", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")}).
				edge("b", "BER-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-03")}).
				check()

			// then
			Expect(report.Roles.Hubs.Empty()).To(BeTrue())
			Expect(report.Roles.Stores.Count()).To(Equal(3))
		})

		It("does not take ship-from-store stores for hubs because they stand above stores that reach nobody", func() {
			// given
			// A real hub tier (reach 41) above four stores that each ship to 8 neighbours
			// above stores that reach nobody. Measured against the zero-reach tier, the
			// stores' own drop (8/1) would beat the hubs' (41/8).
			fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 40).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
				edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})
			for store := 1; store <= 4; store++ {
				for target := 0; target < 8; target++ {
					fixture.edge(fmt.Sprintf("s%d-%d", store, target), fmt.Sprintf("BER-%02d", store),
						network.Target{Type: network.TypeManaged, FacilityRef: id(fmt.Sprintf("BER-%02d", 10+store*8+target))})
				}
			}

			// when
			report := fixture.check()

			// then
			graph := network.New(&fixture.s)
			hubs := []string{}
			report.Roles.Hubs.Each(func(i int) { hubs = append(hubs, graph.Facility(i).Label()) })
			Expect(hubs).To(Equal([]string{"HUB-01", "HUB-02"}))
			Expect(report.Roles.Stores.Count()).To(Equal(40))
		})

		Describe("a facility that reaches as far as a hub through one slow connection", func() {
			hubs := func(fixture *world, report network.Report) []string {
				return labels(network.New(&fixture.s), report.Roles.Hubs)
			}

			It("is set aside, with the connection as the reason, and the hubs are the rest", func() {
				// given
				fixture := catchAlls()

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(setAside(fixture, report)).To(Equal(map[string]string{
					"SHIP-07": "one connection to group North, 9-12 days, over 2× the hubs' median of 2 days",
					"SHIP-08": "one connection to group North, 9-12 days, over 2× the hubs' median of 2 days",
					"SHIP-09": "one connection to group North, 9-12 days, over 2× the hubs' median of 2 days",
				}))
				Expect(labels(network.New(&fixture.s), report.Roles.Stores)).To(ContainElements("SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(report.Roles.HubCut).To(Equal(12))
			})

			It("takes the cut again without it, when it reaches further than the hubs", func() {
				// given
				// Unnarrowed, the fallbacks reach 16 (every other facility): the first cut
				// is 12/1 under all five; without them the hubs stand 12× above the store.
				fixture := catchAlls()
				for edgeIndex := range fixture.s.Edges {
					fixture.s.Edges[edgeIndex].Context = nil
				}

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(setAside(fixture, report)).To(HaveKeyWithValue("SHIP-07",
					"one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days"))
				Expect(report.Roles.HubCut).To(Equal(12))
				Expect(report.Roles.HubJump).To(Equal(12.0))
			})

			It("stays a hub when its transit is at most twice the hubs' median", func() {
				// given
				fixture := catchAlls().withTransit(3, 4, "SHIP-07", "SHIP-08", "SHIP-09")

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(report.Roles.HubsSetAside).To(BeEmpty())
			})

			It("stays a hub when a second connection adds to its reach, however slow", func() {
				// given
				fixture := catchAlls().edge("more", "SHIP-07", network.Target{Type: network.TypeManaged, FacilityRef: id("HUB-01")}).
					withTransit(9, 12, "SHIP-07")

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"))
				Expect(setAside(fixture, report)).To(HaveLen(2))
			})

			It("is set aside when a second connection adds nothing to its reach", func() {
				// given
				// BER-01 is inside group North already: the lane to it is redundant, so
				// SHIP-07..09 still reach everything through their one wide connection.
				// Counting connections would keep all three as hubs, and let their
				// 9-12 days into the yardstick.
				fixture := catchAlls()
				for _, ship := range []string{"SHIP-07", "SHIP-08", "SHIP-09"} {
					fixture.edge("lane-"+ship, ship, network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")}).
						withTransit(9, 12, ship)
				}

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(setAside(fixture, report)).To(HaveLen(3))
			})

			DescribeTable("judges the fastest of several connections that each reach everything, whatever order the API lists them in",
				func(fastFirst bool) {
					// given
					// SHIP-07 has a 9-12 day connection and a 1-2 day one to the same group.
					// Judging whichever came first set it aside or kept it by edge order,
					// and quoted the slow connection in the reason.
					fixture := catchAlls()
					slow := fixture.s.Edges[slices.IndexFunc(fixture.s.Edges, func(edge network.Edge) bool { return edge.ID == "wide-SHIP-07" })]
					fixture.s.Edges = slices.DeleteFunc(fixture.s.Edges, func(edge network.Edge) bool { return edge.ID == "wide-SHIP-07" })
					fast := slow
					fast.ID = "fast-SHIP-07"
					fast.Transit = &network.Transit{Min: 1, Max: 2}
					if fastFirst {
						fixture.s.Edges = append(fixture.s.Edges, fast, slow)
					} else {
						fixture.s.Edges = append(fixture.s.Edges, slow, fast)
					}

					// when
					report := fixture.check()

					// then
					Expect(hubs(fixture, report)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"))
					Expect(setAside(fixture, report)).To(HaveLen(2))
				},
				Entry("fast connection first", true),
				Entry("slow connection first", false),
			)

			DescribeTable("quotes the fastest connection when every one that reaches everything is slow, whatever order the API lists them in",
				func(quickerFirst bool) {
					// given
					// The reason must name the 7-8 day connection, not the 9-12 day one
					// that happens to be listed first: first-wins selection quoted the
					// slow one whenever it came earlier in the snapshot.
					fixture := catchAlls()
					quicker := fixture.s.Edges[slices.IndexFunc(fixture.s.Edges, func(edge network.Edge) bool { return edge.ID == "wide-SHIP-07" })]
					quicker.ID = "quicker-SHIP-07"
					quicker.Transit = &network.Transit{Min: 7, Max: 8}
					if quickerFirst {
						fixture.s.Edges = append([]network.Edge{quicker}, fixture.s.Edges...)
					} else {
						fixture.s.Edges = append(fixture.s.Edges, quicker)
					}

					// when
					report := fixture.check()

					// then
					Expect(setAside(fixture, report)).To(HaveKeyWithValue("SHIP-07", And(ContainSubstring("7-8 days"), Not(ContainSubstring("9-12")))))
				},
				Entry("quicker connection first", true),
				Entry("slower connection first", false),
			)

			It("is a documented limit: fallbacks that reach further than the real hubs by the hub ratio stay hubs", func() {
				// given
				// 30 stores; two regional hubs of six named connections each, and three
				// unnarrowed fallbacks. The first cut falls between the fallbacks and the
				// hubs, so no hub is above it to measure them by. Ranking the several-
				// connection facilities among themselves to find a yardstick would take
				// ship-from-store stores for the hubs (next spec): a catch-all left among
				// the hubs is a false positive to review, a real hub set aside inverts
				// the network.
				fixture := newWorld().hub("HUB-01").hub("HUB-02").hub("SHIP-07").hub("SHIP-08").hub("SHIP-09").stores("BER", "DE", 30)
				for _, hub := range []string{"HUB-01", "HUB-02"} {
					for store := 1; store <= 6; store++ {
						fixture.edge(fmt.Sprintf("%s-%d", hub, store), hub, network.Target{Type: network.TypeManaged, FacilityRef: id(fmt.Sprintf("BER-%02d", store))})
					}
				}
				fixture.withTransit(1, 2)
				for _, ship := range []string{"SHIP-07", "SHIP-08", "SHIP-09"} {
					fixture.edge("wide-"+ship, ship, network.Target{Type: network.TypeManaged}).withTransit(9, 12, ship)
				}

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(ConsistOf("SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(report.Roles.HubsSetAside).To(BeEmpty())
			})

			It("never sets the real hubs aside because a store has several lanes", func() {
				// given
				// Each hub reaches all 30 stores through one wildcard connection at 3 days;
				// BER-01 ships to six neighbours at 1 day. The store's lanes are not a hub
				// tier to measure the hubs by: before this was fixed, both hubs were set
				// aside and the store became the only hub.
				fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 30).
					edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(30)...)).
					edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(30)...)).
					withTransit(3, 3)
				for store := 2; store <= 7; store++ {
					fixture.edge(fmt.Sprintf("st-%d", store), "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id(fmt.Sprintf("BER-%02d", store))})
				}
				fixture.withTransit(1, 1, "BER-01")

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(report.Roles.HubsSetAside).To(BeEmpty())
			})

			It("stays a hub when the transit times are unknown, as before", func() {
				// given
				fixture := catchAlls()
				for edgeIndex := range fixture.s.Edges {
					fixture.s.Edges[edgeIndex].Transit = nil
				}

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(report.Roles.HubsSetAside).To(BeEmpty())
			})

			It("is not judged when no hub has more than one connection to measure it by", func() {
				// given
				// Every facility above the cut has one connection: no yardstick, so
				// SHIP-07's 12 days is not held against HUB-01's and HUB-02's 2.
				fixture := newWorld().hub("HUB-01").hub("HUB-02").hub("SHIP-07").stores("BER", "DE", 12).
					edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(12)...)).
					edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(12)...)).
					withTransit(1, 2).
					edge("wide", "SHIP-07", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(12)...)).
					withTransit(9, 12, "SHIP-07").
					edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})

				// when
				report := fixture.check()

				// then
				Expect(hubs(fixture, report)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"))
				Expect(report.Roles.HubsSetAside).To(BeEmpty())
			})
		})

		It("groups the stores by country, largest group first", func() {
			// when
			report := germany().stores("VIE", "AT", 2).check()

			// then
			Expect(report.Peers).To(HaveLen(2))
			Expect(report.Peers[0].Key).To(Equal("DE"))
			Expect(report.Peers[0].Size).To(Equal(11))
			Expect(report.Peers[1].Key).To(Equal("AT"))
		})
	})

	Describe("the order profiles it compares", func() {
		It("takes them from the routed orders, keeping only the tags a connection reads", func() {
			// given
			fixture := germany().edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			fixture.s.OrderProfiles = []network.OrderProfile{
				{Tags: []network.TagValue{{ID: "orderType", Value: "express"}, {ID: "channel", Value: "web"}}, Orders: 3},
				{Tags: []network.TagValue{{ID: "orderType", Value: "express"}, {ID: "channel", Value: "app"}}, Orders: 2},
				{Tags: []network.TagValue{{ID: "channel", Value: "web"}}, Orders: 4},
			}

			// when
			inferred := network.New(&fixture.s).InferProfiles(network.DefaultConfig())

			// then
			Expect(inferred).To(HaveLen(2))
			Expect(inferred[0].Profile.String()).To(Equal("orderType=express"))
			Expect(inferred[0].Orders).To(Equal(5))
			Expect(inferred[1].Profile.String()).To(Equal("(no tags)"))
			Expect(inferred[1].Orders).To(Equal(4))
		})

		It("falls back to one profile per tag value a connection asks for", func() {
			// given
			fixture := germany().
				edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "sameday", "express")).
				edge("y", "HUB-02", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "bulky"))
			fixture.s.Tags = []network.Tag{{ID: "orderType", AllowedValues: []string{"express", "sameday", "bulky"}}}

			// when
			inferred := network.New(&fixture.s).InferProfiles(network.DefaultConfig())

			// then
			names := []string{}
			for _, counted := range inferred {
				names = append(names, counted.Profile.String())
			}
			Expect(names).To(Equal([]string{"orderType=express", "orderType=sameday"}))
		})

		It("does not let a NOT entry met first hide the positive entry for the same value", func() {
			// given
			// Crawl order is not meaningful: the same network must give the same profiles.
			names := func(fixture *world) []string {
				out := []string{}
				for _, counted := range network.New(&fixture.s).InferProfiles(network.DefaultConfig()) {
					out = append(out, counted.Profile.String())
				}
				return out
			}
			notFirst := germany().
				edge("a", "HUB-01", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "express")).
				edge("b", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			positiveFirst := germany().
				edge("b", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express")).
				edge("a", "HUB-01", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "express"))
			notFirst.s.Tags = []network.Tag{{ID: "orderType", AllowedValues: []string{"express"}}}
			positiveFirst.s.Tags = notFirst.s.Tags

			// when / then
			Expect(names(notFirst)).To(Equal([]string{"orderType=express"}))
			Expect(names(positiveFirst)).To(Equal(names(notFirst)))
		})
	})

	Describe("no-source", func() {
		It("reports a store no online source reaches, for the profiles it holds for", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-06"))

			// when
			report := fixture.check(network.RuleNoSource)

			// then
			Expect(subjects(report, network.RuleNoSource)).To(Equal([]string{"BER-06"}))
			issue := finding(report, network.RuleNoSource, "BER-06")
			Expect(issue.Profiles).To(Equal([]string{"(no tags)"}))
			Expect(issue.Detail).To(ContainSubstring("for 1 of 1 order profiles"))
		})

		It("reports a store only a tag shuts out, for that profile only", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-01"), not(network.ContextTag, "bulky")).
				edge("h2", "HUB-01", except(network.TypeManaged, "BER-02"))
			fixture.s.OrderProfiles = []network.OrderProfile{
				{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 1},
				{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 1},
			}

			// when
			report := fixture.check(network.RuleNoSource)

			// then
			Expect(subjects(report, network.RuleNoSource)).To(Equal([]string{"BER-02"}))
			Expect(finding(report, network.RuleNoSource, "BER-02").Profiles).To(Equal([]string{"orderType=bulky"}))
			Expect(report.Profiles).To(HaveLen(2))
		})

		It("does not count an offline source", func() {
			// given
			fixture := newWorld().hub("HUB-01").facility("HUB-02", network.TypeManaged, "OFFLINE", "DE").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-06")).
				edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})

			// when
			report := fixture.check(network.RuleNoSource)

			// then
			Expect(subjects(report, network.RuleNoSource)).To(Equal([]string{"BER-06"}))
		})

		It("does not count a connection that only applies to some items, and says it is there", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-06")).
				edge("h2", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "dangerous-goods"))

			// when
			issue := finding(fixture.check(network.RuleNoSource), network.RuleNoSource, "BER-06")

			// then
			Expect(issue.Detail).To(ContainSubstring("except connections that depend on an item's category"))
		})
	})

	Describe("peer-coverage", func() {
		It("reports a store that lacks a hub nearly all of its peers have", func() {
			// when
			report := germany().check(network.RulePeerCoverage)

			// then
			Expect(subjects(report, network.RulePeerCoverage)).To(BeEmpty(), "HUB-01 still reaches BER-11")
		})

		It("reports the store when no hub reaches it but a supplier does", func() {
			// given
			fixture := germany()
			fixture.s.Edges[0].Target = except(network.TypeManaged, "BER-11")

			// when
			report := fixture.check(network.RulePeerCoverage, network.RuleNoSource)

			// then
			Expect(subjects(report, network.RulePeerCoverage)).To(Equal([]string{"BER-11"}))
			Expect(subjects(report, network.RuleNoSource)).To(BeEmpty())
			issue := finding(report, network.RulePeerCoverage, "BER-11")
			Expect(issue.Detail).To(Equal("no hub reaches it, though one reaches 90% of its peers in DE"))
			Expect(issue.Evidence).To(HaveKeyWithValue("kind", "hub"))
		})

		It("does not call a store unreached when a hub reaches it only for some items, and says so", func() {
			// given
			fixture := germany().
				edge("c1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-11")},
					in(network.ContextCategory, "dangerous-goods"))
			fixture.s.Edges[0].Target = except(network.TypeManaged, "BER-11")

			// when
			issue := finding(fixture.check(network.RulePeerCoverage), network.RulePeerCoverage, "BER-11")

			// then
			Expect(issue.Detail).To(ContainSubstring("except connections that depend on an item's category"))
			Expect(issue.Evidence).To(HaveKeyWithValue("conditional", true))
		})

		It("says nothing of conditional reach when no connection of that kind reaches the store", func() {
			// given
			fixture := germany()
			fixture.s.Edges[0].Target = except(network.TypeManaged, "BER-11")

			// when
			issue := finding(fixture.check(network.RulePeerCoverage), network.RulePeerCoverage, "BER-11")

			// then
			Expect(issue.Detail).To(Equal("no hub reaches it, though one reaches 90% of its peers in DE"))
			Expect(issue.Evidence).To(HaveKeyWithValue("conditional", false))
		})

		It("compares no store with a peer group below the minimum size, but still reports its coverage", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("VIE", "AT", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "VIE-06"))

			// when
			report := fixture.check(network.RulePeerCoverage)

			// then
			Expect(subjects(report, network.RulePeerCoverage)).To(BeEmpty())
			Expect(report.Coverage).To(ContainElement(network.Coverage{
				Kind: network.KindHub, Group: "AT", Have: 5, Size: 6, Profile: "(no tags)"}))
		})

		It("reports a gap most of the peer group shares as coverage, not as outliers", func() {
			// given
			fixture := germany()
			// HUB-01 now reaches only BER-01..05 and HUB-02, which reaches nobody any
			// more and so is a store: half of DE lacks a hub, and no outlier rule can
			// call half an outlier.
			fixture.s.Edges[0].Target = except(network.TypeManaged, "BER-06", "BER-07", "BER-08", "BER-09", "BER-10", "BER-11")
			fixture.s.Edges[1].Target = network.Target{Type: network.TypeManaged, FacilityRef: id("GONE-01")}

			// when
			report := fixture.check(network.RulePeerCoverage)

			// then
			Expect(subjects(report, network.RulePeerCoverage)).To(BeEmpty())
			Expect(report.Coverage).To(ContainElement(network.Coverage{
				Kind: network.KindHub, Group: "DE", Have: 6, Size: 12, Profile: "(no tags)"}))
		})
	})

	Describe("dangling-ref", func() {
		It("reports every reference to something the network does not have, once per reference", func() {
			// given
			fixture := germany().
				edge("d1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("GONE-01")}).
				edge("d2", "HUB-01", network.Target{Type: network.TypeManaged, ExcludedGroups: []string{"no-such-group"}},
					in(network.ContextFacility, id("BER-01"), id("GONE-01")),
					in(network.ContextTag, "expres"))
			fixture.s.Tags = []network.Tag{{ID: "orderType", AllowedValues: []string{"express"}}}

			// when
			report := fixture.check(network.RuleDanglingRef)

			// then
			Expect(subjects(report, network.RuleDanglingRef)).To(ConsistOf("expres", id("GONE-01"), id("GONE-01"), "no-such-group"))
			issue := finding(report, network.RuleDanglingRef, "expres")
			Expect(issue.Detail).To(Equal("the TAG_REFERENCE context value expres names nothing in the network, in 1 connection"))
			Expect(issue.Facilities).To(Equal([]string{"HUB-01"}))
		})

		It("does not judge tag values when the snapshot has no tags to judge them by", func() {
			// given
			fixture := germany().edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "anything"))

			// when
			report := fixture.check(network.RuleDanglingRef)

			// then
			Expect(subjects(report, network.RuleDanglingRef)).To(BeEmpty())
		})
	})

	Describe("offline-ref", func() {
		It("reports an offline facility connections still lead to, once however many do", func() {
			// given
			fixture := germany().facility("OLD-01", network.TypeManaged, "OFFLINE", "DE").
				edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
				edge("o2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, id("OLD-01"), id("BER-01"))).
				edge("o3", "HUB-02", network.Target{Type: network.TypeManaged}, not(network.ContextFacility, id("OLD-01")))

			// when
			report := fixture.check(network.RuleOfflineRef)

			// then
			Expect(subjects(report, network.RuleOfflineRef)).To(Equal([]string{"OLD-01"}))
			issue := finding(report, network.RuleOfflineRef, "OLD-01")
			Expect(issue.Detail).To(Equal("it is offline, and 2 connections still lead to it"))
			Expect(issue.Evidence).To(HaveKeyWithValue("connections", ConsistOf("o1", "o2")))
		})
	})

	Describe("duplicate-edge", func() {
		It("reports connections of one source that differ only in the order of their context", func() {
			// given
			fixture := germany().
				edge("a", "HUB-01", network.Target{Type: network.TypeManaged},
					in(network.ContextTag, "express", "sameday"), not(network.ContextFacility, id("BER-01"))).
				edge("b", "HUB-01", network.Target{Type: network.TypeManaged},
					not(network.ContextFacility, id("BER-01")), in(network.ContextTag, "sameday", "express")).
				edge("c", "HUB-02", network.Target{Type: network.TypeManaged},
					in(network.ContextTag, "express", "sameday"), not(network.ContextFacility, id("BER-01")))

			// when
			report := fixture.check(network.RuleDuplicateEdge)

			// then
			Expect(subjects(report, network.RuleDuplicateEdge)).To(Equal([]string{"HUB-01"}))
			Expect(finding(report, network.RuleDuplicateEdge, "HUB-01").Evidence).To(HaveKeyWithValue("connections", []string{"a", "b"}))
		})

		It("says so when the duplicates differ in their transit time, so the user keeps the right one", func() {
			// given
			fixture := germany().
				edge("a", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express")).
				edge("b", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			fixture.s.Edges[len(fixture.s.Edges)-2].Transit = &network.Transit{Min: 1, Max: 2}
			fixture.s.Edges[len(fixture.s.Edges)-1].Transit = &network.Transit{Min: 3, Max: 4}

			// when
			issue := finding(fixture.check(network.RuleDuplicateEdge), network.RuleDuplicateEdge, "HUB-01")

			// then
			Expect(issue.Detail).To(ContainSubstring("transit"))
			Expect(issue.Evidence).To(HaveKey("transit"))
			Expect(issue.Next).NotTo(HavePrefix("Keep one."))
		})
	})

	It("runs only the rules it is asked to", func() {
		// given
		fixture := germany().facility("OLD-01", network.TypeManaged, "OFFLINE", "DE").
			edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
			edge("d1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("GONE-01")})

		// when
		report := fixture.check(network.RuleOfflineRef)

		// then
		Expect(report.Findings).To(HaveLen(1))
		Expect(report.Findings[0].Rule).To(Equal(network.RuleOfflineRef))
	})

	It("reports a clean network as clean", func() {
		// when
		report := germany().check()

		// then
		Expect(report.Findings).To(BeEmpty())
	})
})

var _ = Describe("reaching one facility", func() {
	It("lists every connection that could lead to it, applying ones first, with the reason for each", func() {
		// given
		fixture := germany().
			edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "bulky")).
			edge("y", "SUP-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "dangerous-goods")).
			edge("z", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")})
		graph := network.New(&fixture.s)
		config := network.DefaultConfig()
		facilityIndex, ok := graph.Locate("BER-11")
		Expect(ok).To(BeTrue())

		// when
		rows := graph.ReachTo(facilityIndex, profile("bulky"), graph.InferRoles(config))

		// then
		got := []string{}
		for _, row := range rows {
			got = append(got, row.Connection+" "+row.Result)
		}
		Expect(got).To(Equal([]string{"h1 applies", "s1 applies", "y conditional", "x excluded", "h2 excluded"}))
		Expect(rows[3].Reason).To(Equal("context[0] TAG_REFERENCE NOT: the order carries bulky"))
		Expect(rows[3].Entry).To(Equal(0))
		Expect(rows[4].Reason).To(Equal("the target's excludedFacilityRefs lists it"))
	})

	It("finds a facility by tenant id, platform id or URN", func() {
		// given
		graph := network.New(&germany().s)

		// when / then
		for _, ref := range []string{"BER-01", id("BER-01"), "urn:fft:facility:tenantFacilityId:BER-01"} {
			facilityIndex, ok := graph.Locate(ref)
			Expect(ok).To(BeTrue(), ref)
			Expect(graph.Facility(facilityIndex).Label()).To(Equal("BER-01"))
		}
	})
})

var _ = Describe("attributing a suppressed finding", func() {
	// germany leaves BER-11 with one hub, so an expectation of two fails for it
	// alone. Both suppressions below accept that finding.
	const twoHubs = "version: 1\nexpect:\n" +
		"  - name: two-hubs\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2}\n"

	checkWith := func(suppress string) network.Report {
		GinkgoHelper()
		loaded, err := parse(twoHubs + "suppress:\n" + suppress)
		Expect(err).NotTo(HaveOccurred())
		return network.New(&germany().s).Check(loaded.Settings(today))
	}

	It("names the first suppression in the file that accepts it", func() {
		// when
		report := checkWith("  - {rule: dangling-ref, facility: BER-11, reason: unrelated, until: 2027-01-15}\n" +
			"  - {rule: two-hubs, where: {address.country: DE}, reason: one hub for now, until: 2027-01-15}\n" +
			"  - {rule: two-hubs, facility: BER-11, reason: second hub at go-live, until: 2027-01-15}\n")

		// then
		Expect(report.Suppressed).To(HaveLen(1))
		Expect(report.SuppressedBy).To(Equal([]int{1}))
	})

	It("indexes the suppressions in force, after the expired ones are left out", func() {
		// when
		report := checkWith("  - {rule: two-hubs, facility: BER-11, reason: long gone, until: 2026-11-01}\n" +
			"  - {rule: two-hubs, facility: BER-11, reason: second hub at go-live, until: 2027-01-15}\n")

		// then
		Expect(report.SuppressedBy).To(Equal([]int{0}), "the index is into the config's Suppress, which holds the live one alone")
	})
})
