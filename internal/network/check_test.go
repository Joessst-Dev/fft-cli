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

// stores adds n online stores in country, named <prefix>-01, <prefix>-02, ...
func (w *world) stores(prefix, country string, n int) *world {
	for i := 1; i <= n; i++ {
		w.facility(fmt.Sprintf("%s-%02d", prefix, i), network.TypeManaged, network.StatusOnline, country)
	}
	return w
}

func (w *world) edge(edgeID, source string, target network.Target, context ...entry) *world {
	e := network.Edge{ID: edgeID, Source: id(source), Target: target}
	for _, c := range context {
		idx := slices.IndexFunc(w.s.ValueSets, func(v []string) bool { return slices.Equal(v, c.values) })
		if idx < 0 {
			idx = len(w.s.ValueSets)
			w.s.ValueSets = append(w.s.ValueSets, c.values)
		}
		op := ""
		if c.not {
			op = network.OperatorNot
		}
		e.Context = append(e.Context, network.ContextEntry{Type: c.typ, Operator: op, Values: idx})
	}
	w.s.Edges = append(w.s.Edges, e)
	return w
}

func (w *world) check(rules ...string) network.Report {
	cfg := network.DefaultConfig()
	cfg.Rules = rules
	return network.New(&w.s).Check(cfg)
}

func except(typ string, labels ...string) network.Target {
	t := network.Target{Type: typ}
	for _, l := range labels {
		t.ExcludedFacilities = append(t.ExcludedFacilities, id(l))
	}
	return t
}

func subjects(r network.Report, rule string) []string {
	out := []string{}
	for _, f := range r.Findings {
		if f.Rule == rule {
			out = append(out, f.Subject)
		}
	}
	return out
}

func finding(r network.Report, rule, subject string) network.Finding {
	GinkgoHelper()
	for _, f := range r.Findings {
		if f.Rule == rule && f.Subject == subject {
			return f
		}
	}
	Fail(fmt.Sprintf("no %s finding for %s in %v", rule, subject, r.Findings))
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
	w := newWorld().hub("HUB-01").hub("HUB-02").hub("SHIP-07").hub("SHIP-08").hub("SHIP-09").stores("BER", "DE", 12)
	group := network.Group{ID: "grp-north", TenantID: "G", Name: "North"}
	for i := 1; i <= 12; i++ {
		store := fmt.Sprintf("BER-%02d", i)
		group.Members = append(group.Members, id(store))
		to := network.Target{Type: network.TypeManaged, FacilityRef: id(store)}
		w.edge(fmt.Sprintf("h1-%d", i), "HUB-01", to).edge(fmt.Sprintf("h2-%d", i), "HUB-02", to)
	}
	w.s.Groups = []network.Group{group}
	w.withTransit(1, 2)
	for _, ship := range []string{"SHIP-07", "SHIP-08", "SHIP-09"} {
		w.edge("wide-"+ship, ship, network.Target{Type: network.TypeManaged}, in(network.ContextFacilityGroup, "G"))
	}
	w.withTransit(9, 12, "SHIP-07", "SHIP-08", "SHIP-09")
	return w.edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
}

// storeIDs are the platform ids of BER-01 to BER-n.
func storeIDs(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = id(fmt.Sprintf("BER-%02d", i+1))
	}
	return out
}

// withTransit gives the connections of the named sources, or every connection
// when none is named, a transit of min to max days.
func (w *world) withTransit(minDays, maxDays float64, sources ...string) *world {
	for k := range w.s.Edges {
		e := &w.s.Edges[k]
		if len(sources) == 0 || slices.ContainsFunc(sources, func(s string) bool { return id(s) == e.Source }) {
			e.Transit = &network.Transit{Min: minDays, Max: maxDays}
		}
	}
	return w
}

// setAside is what a report set aside as hubs, by label and reason.
func setAside(w *world, r network.Report) map[string]string {
	n := network.New(&w.s)
	out := map[string]string{}
	for _, a := range r.Roles.HubsSetAside {
		out[n.Facility(a.Index).Label()] = a.Reason
	}
	return out
}

var _ = Describe("checking a network", func() {
	Describe("the roles it infers", func() {
		It("takes the facilities whose reach stands far above the rest as hubs", func() {
			r := germany().check()

			n := network.New(&germany().s)
			hubs := []string{}
			r.Roles.Hubs.Each(func(i int) { hubs = append(hubs, n.Facility(i).Label()) })
			Expect(hubs).To(Equal([]string{"HUB-01", "HUB-02"}))
			Expect(r.Roles.Stores.Count()).To(Equal(11))
			Expect(r.Roles.Suppliers.Count()).To(Equal(1))
			Expect(r.Roles.HubCut).To(Equal(11))
		})

		It("infers no hub tier when no facility stands out", func() {
			r := newWorld().stores("BER", "DE", 3).
				edge("a", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")}).
				edge("b", "BER-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-03")}).
				check()

			Expect(r.Roles.Hubs.Empty()).To(BeTrue())
			Expect(r.Roles.Stores.Count()).To(Equal(3))
		})

		It("does not take ship-from-store stores for hubs because they stand above stores that reach nobody", func() {
			// A real hub tier (reach 41) above four stores that each ship to 8 neighbours
			// above stores that reach nobody. Measured against the zero-reach tier, the
			// stores' own drop (8/1) would beat the hubs' (41/8).
			w := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 40).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
				edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})
			for s := 1; s <= 4; s++ {
				for k := 0; k < 8; k++ {
					w.edge(fmt.Sprintf("s%d-%d", s, k), fmt.Sprintf("BER-%02d", s),
						network.Target{Type: network.TypeManaged, FacilityRef: id(fmt.Sprintf("BER-%02d", 10+s*8+k))})
				}
			}

			r := w.check()

			n := network.New(&w.s)
			hubs := []string{}
			r.Roles.Hubs.Each(func(i int) { hubs = append(hubs, n.Facility(i).Label()) })
			Expect(hubs).To(Equal([]string{"HUB-01", "HUB-02"}))
			Expect(r.Roles.Stores.Count()).To(Equal(40))
		})

		Describe("a facility that reaches as far as a hub through one slow connection", func() {
			hubs := func(w *world, r network.Report) []string { return labels(network.New(&w.s), r.Roles.Hubs) }

			It("is set aside, with the connection as the reason, and the hubs are the rest", func() {
				w := catchAlls()

				r := w.check()

				Expect(hubs(w, r)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(setAside(w, r)).To(Equal(map[string]string{
					"SHIP-07": "one connection to group North, 9-12 days, over 2× the hubs' median of 2 days",
					"SHIP-08": "one connection to group North, 9-12 days, over 2× the hubs' median of 2 days",
					"SHIP-09": "one connection to group North, 9-12 days, over 2× the hubs' median of 2 days",
				}))
				Expect(labels(network.New(&w.s), r.Roles.Stores)).To(ContainElements("SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(r.Roles.HubCut).To(Equal(12))
			})

			It("takes the cut again without it, when it reaches further than the hubs", func() {
				// Unnarrowed, the fallbacks reach 16 (every other facility): the first cut
				// is 12/1 under all five; without them the hubs stand 12× above the store.
				w := catchAlls()
				for k := range w.s.Edges {
					w.s.Edges[k].Context = nil
				}

				r := w.check()

				Expect(hubs(w, r)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(setAside(w, r)).To(HaveKeyWithValue("SHIP-07",
					"one connection to any MANAGED_FACILITY, 9-12 days, over 2× the hubs' median of 2 days"))
				Expect(r.Roles.HubCut).To(Equal(12))
				Expect(r.Roles.HubJump).To(Equal(12.0))
			})

			It("stays a hub when its transit is at most twice the hubs' median", func() {
				w := catchAlls().withTransit(3, 4, "SHIP-07", "SHIP-08", "SHIP-09")

				r := w.check()

				Expect(hubs(w, r)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(r.Roles.HubsSetAside).To(BeEmpty())
			})

			It("stays a hub when a second connection adds to its reach, however slow", func() {
				w := catchAlls().edge("more", "SHIP-07", network.Target{Type: network.TypeManaged, FacilityRef: id("HUB-01")}).
					withTransit(9, 12, "SHIP-07")

				r := w.check()

				Expect(hubs(w, r)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"))
				Expect(setAside(w, r)).To(HaveLen(2))
			})

			It("is set aside when a second connection adds nothing to its reach", func() {
				// BER-01 is inside group North already: the lane to it is redundant, so
				// SHIP-07..09 still reach everything through their one wide connection.
				// Counting connections would keep all three as hubs, and let their
				// 9-12 days into the yardstick.
				w := catchAlls()
				for _, ship := range []string{"SHIP-07", "SHIP-08", "SHIP-09"} {
					w.edge("lane-"+ship, ship, network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")}).
						withTransit(9, 12, ship)
				}

				r := w.check()

				Expect(hubs(w, r)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(setAside(w, r)).To(HaveLen(3))
			})

			DescribeTable("judges the fastest of several connections that each reach everything, whatever order the API lists them in",
				func(fastFirst bool) {
					// SHIP-07 has a 9-12 day connection and a 1-2 day one to the same group.
					// Judging whichever came first set it aside or kept it by edge order,
					// and quoted the slow connection in the reason.
					w := catchAlls()
					slow := w.s.Edges[slices.IndexFunc(w.s.Edges, func(e network.Edge) bool { return e.ID == "wide-SHIP-07" })]
					w.s.Edges = slices.DeleteFunc(w.s.Edges, func(e network.Edge) bool { return e.ID == "wide-SHIP-07" })
					fast := slow
					fast.ID = "fast-SHIP-07"
					fast.Transit = &network.Transit{Min: 1, Max: 2}
					if fastFirst {
						w.s.Edges = append(w.s.Edges, fast, slow)
					} else {
						w.s.Edges = append(w.s.Edges, slow, fast)
					}

					r := w.check()

					Expect(hubs(w, r)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"))
					Expect(setAside(w, r)).To(HaveLen(2))
				},
				Entry("fast connection first", true),
				Entry("slow connection first", false),
			)

			DescribeTable("quotes the fastest connection when every one that reaches everything is slow, whatever order the API lists them in",
				func(quickerFirst bool) {
					// The reason must name the 7-8 day connection, not the 9-12 day one
					// that happens to be listed first: first-wins selection quoted the
					// slow one whenever it came earlier in the snapshot.
					w := catchAlls()
					quicker := w.s.Edges[slices.IndexFunc(w.s.Edges, func(e network.Edge) bool { return e.ID == "wide-SHIP-07" })]
					quicker.ID = "quicker-SHIP-07"
					quicker.Transit = &network.Transit{Min: 7, Max: 8}
					if quickerFirst {
						w.s.Edges = append([]network.Edge{quicker}, w.s.Edges...)
					} else {
						w.s.Edges = append(w.s.Edges, quicker)
					}

					r := w.check()

					Expect(setAside(w, r)).To(HaveKeyWithValue("SHIP-07", And(ContainSubstring("7-8 days"), Not(ContainSubstring("9-12")))))
				},
				Entry("quicker connection first", true),
				Entry("slower connection first", false),
			)

			It("is a documented limit: fallbacks that reach further than the real hubs by the hub ratio stay hubs", func() {
				// 30 stores; two regional hubs of six named connections each, and three
				// unnarrowed fallbacks. The first cut falls between the fallbacks and the
				// hubs, so no hub is above it to measure them by. Ranking the several-
				// connection facilities among themselves to find a yardstick would take
				// ship-from-store stores for the hubs (next spec): a catch-all left among
				// the hubs is a false positive to review, a real hub set aside inverts
				// the network.
				w := newWorld().hub("HUB-01").hub("HUB-02").hub("SHIP-07").hub("SHIP-08").hub("SHIP-09").stores("BER", "DE", 30)
				for _, hub := range []string{"HUB-01", "HUB-02"} {
					for k := 1; k <= 6; k++ {
						w.edge(fmt.Sprintf("%s-%d", hub, k), hub, network.Target{Type: network.TypeManaged, FacilityRef: id(fmt.Sprintf("BER-%02d", k))})
					}
				}
				w.withTransit(1, 2)
				for _, ship := range []string{"SHIP-07", "SHIP-08", "SHIP-09"} {
					w.edge("wide-"+ship, ship, network.Target{Type: network.TypeManaged}).withTransit(9, 12, ship)
				}

				r := w.check()

				Expect(hubs(w, r)).To(ConsistOf("SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(r.Roles.HubsSetAside).To(BeEmpty())
			})

			It("never sets the real hubs aside because a store has several lanes", func() {
				// Each hub reaches all 30 stores through one wildcard connection at 3 days;
				// BER-01 ships to six neighbours at 1 day. The store's lanes are not a hub
				// tier to measure the hubs by: before this was fixed, both hubs were set
				// aside and the store became the only hub.
				w := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 30).
					edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(30)...)).
					edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(30)...)).
					withTransit(3, 3)
				for k := 2; k <= 7; k++ {
					w.edge(fmt.Sprintf("st-%d", k), "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id(fmt.Sprintf("BER-%02d", k))})
				}
				w.withTransit(1, 1, "BER-01")

				r := w.check()

				Expect(hubs(w, r)).To(Equal([]string{"HUB-01", "HUB-02"}))
				Expect(r.Roles.HubsSetAside).To(BeEmpty())
			})

			It("stays a hub when the transit times are unknown, as before", func() {
				w := catchAlls()
				for k := range w.s.Edges {
					w.s.Edges[k].Transit = nil
				}

				r := w.check()

				Expect(hubs(w, r)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07", "SHIP-08", "SHIP-09"))
				Expect(r.Roles.HubsSetAside).To(BeEmpty())
			})

			It("is not judged when no hub has more than one connection to measure it by", func() {
				// Every facility above the cut has one connection: no yardstick, so
				// SHIP-07's 12 days is not held against HUB-01's and HUB-02's 2.
				w := newWorld().hub("HUB-01").hub("HUB-02").hub("SHIP-07").stores("BER", "DE", 12).
					edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(12)...)).
					edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(12)...)).
					withTransit(1, 2).
					edge("wide", "SHIP-07", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, storeIDs(12)...)).
					withTransit(9, 12, "SHIP-07").
					edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})

				r := w.check()

				Expect(hubs(w, r)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"))
				Expect(r.Roles.HubsSetAside).To(BeEmpty())
			})
		})

		It("groups the stores by country, largest group first", func() {
			r := germany().stores("VIE", "AT", 2).check()

			Expect(r.Peers).To(HaveLen(2))
			Expect(r.Peers[0].Key).To(Equal("DE"))
			Expect(r.Peers[0].Size).To(Equal(11))
			Expect(r.Peers[1].Key).To(Equal("AT"))
		})
	})

	Describe("the order profiles it compares", func() {
		It("takes them from the routed orders, keeping only the tags a connection reads", func() {
			w := germany().edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			w.s.OrderProfiles = []network.OrderProfile{
				{Tags: []network.TagValue{{ID: "orderType", Value: "express"}, {ID: "channel", Value: "web"}}, Orders: 3},
				{Tags: []network.TagValue{{ID: "orderType", Value: "express"}, {ID: "channel", Value: "app"}}, Orders: 2},
				{Tags: []network.TagValue{{ID: "channel", Value: "web"}}, Orders: 4},
			}

			ps := network.New(&w.s).InferProfiles(network.DefaultConfig())

			Expect(ps).To(HaveLen(2))
			Expect(ps[0].Profile.String()).To(Equal("orderType=express"))
			Expect(ps[0].Orders).To(Equal(5))
			Expect(ps[1].Profile.String()).To(Equal("(no tags)"))
			Expect(ps[1].Orders).To(Equal(4))
		})

		It("falls back to one profile per tag value a connection asks for", func() {
			w := germany().
				edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "sameday", "express")).
				edge("y", "HUB-02", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "bulky"))
			w.s.Tags = []network.Tag{{ID: "orderType", AllowedValues: []string{"express", "sameday", "bulky"}}}

			ps := network.New(&w.s).InferProfiles(network.DefaultConfig())

			names := []string{}
			for _, p := range ps {
				names = append(names, p.Profile.String())
			}
			Expect(names).To(Equal([]string{"orderType=express", "orderType=sameday"}))
		})

		It("does not let a NOT entry met first hide the positive entry for the same value", func() {
			// Crawl order is not meaningful: the same network must give the same profiles.
			names := func(w *world) []string {
				out := []string{}
				for _, p := range network.New(&w.s).InferProfiles(network.DefaultConfig()) {
					out = append(out, p.Profile.String())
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

			Expect(names(notFirst)).To(Equal([]string{"orderType=express"}))
			Expect(names(positiveFirst)).To(Equal(names(notFirst)))
		})
	})

	Describe("no-source", func() {
		It("reports a store no online source reaches, for the profiles it holds for", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-06"))

			r := w.check(network.RuleNoSource)

			Expect(subjects(r, network.RuleNoSource)).To(Equal([]string{"BER-06"}))
			f := finding(r, network.RuleNoSource, "BER-06")
			Expect(f.Profiles).To(Equal([]string{"(no tags)"}))
			Expect(f.Detail).To(ContainSubstring("for 1 of 1 order profiles"))
		})

		It("reports a store only a tag shuts out, for that profile only", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-01"), not(network.ContextTag, "bulky")).
				edge("h2", "HUB-01", except(network.TypeManaged, "BER-02"))
			w.s.OrderProfiles = []network.OrderProfile{
				{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 1},
				{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 1},
			}

			r := w.check(network.RuleNoSource)

			Expect(subjects(r, network.RuleNoSource)).To(Equal([]string{"BER-02"}))
			Expect(finding(r, network.RuleNoSource, "BER-02").Profiles).To(Equal([]string{"orderType=bulky"}))
			Expect(r.Profiles).To(HaveLen(2))
		})

		It("does not count an offline source", func() {
			w := newWorld().hub("HUB-01").facility("HUB-02", network.TypeManaged, "OFFLINE", "DE").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-06")).
				edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})

			Expect(subjects(w.check(network.RuleNoSource), network.RuleNoSource)).To(Equal([]string{"BER-06"}))
		})

		It("does not count a connection that only applies to some items, and says it is there", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-06")).
				edge("h2", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "dangerous-goods"))

			f := finding(w.check(network.RuleNoSource), network.RuleNoSource, "BER-06")

			Expect(f.Detail).To(ContainSubstring("except connections that depend on an item's category"))
		})
	})

	Describe("peer-coverage", func() {
		It("reports a store that lacks a hub nearly all of its peers have", func() {
			r := germany().check(network.RulePeerCoverage)

			Expect(subjects(r, network.RulePeerCoverage)).To(BeEmpty(), "HUB-01 still reaches BER-11")
		})

		It("reports the store when no hub reaches it but a supplier does", func() {
			w := germany()
			w.s.Edges[0].Target = except(network.TypeManaged, "BER-11")

			r := w.check(network.RulePeerCoverage, network.RuleNoSource)

			Expect(subjects(r, network.RulePeerCoverage)).To(Equal([]string{"BER-11"}))
			Expect(subjects(r, network.RuleNoSource)).To(BeEmpty())
			f := finding(r, network.RulePeerCoverage, "BER-11")
			Expect(f.Detail).To(Equal("no hub reaches it, though one reaches 90% of its peers in DE"))
			Expect(f.Evidence).To(HaveKeyWithValue("kind", "hub"))
		})

		It("does not call a store unreached when a hub reaches it only for some items, and says so", func() {
			w := germany().
				edge("c1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-11")},
					in(network.ContextCategory, "dangerous-goods"))
			w.s.Edges[0].Target = except(network.TypeManaged, "BER-11")

			f := finding(w.check(network.RulePeerCoverage), network.RulePeerCoverage, "BER-11")

			Expect(f.Detail).To(ContainSubstring("except connections that depend on an item's category"))
			Expect(f.Evidence).To(HaveKeyWithValue("conditional", true))
		})

		It("says nothing of conditional reach when no connection of that kind reaches the store", func() {
			w := germany()
			w.s.Edges[0].Target = except(network.TypeManaged, "BER-11")

			f := finding(w.check(network.RulePeerCoverage), network.RulePeerCoverage, "BER-11")

			Expect(f.Detail).To(Equal("no hub reaches it, though one reaches 90% of its peers in DE"))
			Expect(f.Evidence).To(HaveKeyWithValue("conditional", false))
		})

		It("compares no store with a peer group below the minimum size, but still reports its coverage", func() {
			w := newWorld().hub("HUB-01").stores("VIE", "AT", 6).
				edge("h1", "HUB-01", except(network.TypeManaged, "VIE-06"))

			r := w.check(network.RulePeerCoverage)

			Expect(subjects(r, network.RulePeerCoverage)).To(BeEmpty())
			Expect(r.Coverage).To(ContainElement(network.Coverage{
				Kind: network.KindHub, Group: "AT", Have: 5, Size: 6, Profile: "(no tags)"}))
		})

		It("reports a gap most of the peer group shares as coverage, not as outliers", func() {
			w := germany()
			// HUB-01 now reaches only BER-01..05 and HUB-02, which reaches nobody any
			// more and so is a store: half of DE lacks a hub, and no outlier rule can
			// call half an outlier.
			w.s.Edges[0].Target = except(network.TypeManaged, "BER-06", "BER-07", "BER-08", "BER-09", "BER-10", "BER-11")
			w.s.Edges[1].Target = network.Target{Type: network.TypeManaged, FacilityRef: id("GONE-01")}

			r := w.check(network.RulePeerCoverage)

			Expect(subjects(r, network.RulePeerCoverage)).To(BeEmpty())
			Expect(r.Coverage).To(ContainElement(network.Coverage{
				Kind: network.KindHub, Group: "DE", Have: 6, Size: 12, Profile: "(no tags)"}))
		})
	})

	Describe("dangling-ref", func() {
		It("reports every reference to something the network does not have, once per reference", func() {
			w := germany().
				edge("d1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("GONE-01")}).
				edge("d2", "HUB-01", network.Target{Type: network.TypeManaged, ExcludedGroups: []string{"no-such-group"}},
					in(network.ContextFacility, id("BER-01"), id("GONE-01")),
					in(network.ContextTag, "expres"))
			w.s.Tags = []network.Tag{{ID: "orderType", AllowedValues: []string{"express"}}}

			r := w.check(network.RuleDanglingRef)

			Expect(subjects(r, network.RuleDanglingRef)).To(ConsistOf("expres", id("GONE-01"), id("GONE-01"), "no-such-group"))
			f := finding(r, network.RuleDanglingRef, "expres")
			Expect(f.Detail).To(Equal("the TAG_REFERENCE context value expres names nothing in the network, in 1 connection"))
			Expect(f.Facilities).To(Equal([]string{"HUB-01"}))
		})

		It("does not judge tag values when the snapshot has no tags to judge them by", func() {
			w := germany().edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "anything"))

			Expect(subjects(w.check(network.RuleDanglingRef), network.RuleDanglingRef)).To(BeEmpty())
		})
	})

	Describe("offline-ref", func() {
		It("reports an offline facility connections still lead to, once however many do", func() {
			w := germany().facility("OLD-01", network.TypeManaged, "OFFLINE", "DE").
				edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
				edge("o2", "HUB-02", network.Target{Type: network.TypeManaged}, in(network.ContextFacility, id("OLD-01"), id("BER-01"))).
				edge("o3", "HUB-02", network.Target{Type: network.TypeManaged}, not(network.ContextFacility, id("OLD-01")))

			r := w.check(network.RuleOfflineRef)

			Expect(subjects(r, network.RuleOfflineRef)).To(Equal([]string{"OLD-01"}))
			f := finding(r, network.RuleOfflineRef, "OLD-01")
			Expect(f.Detail).To(Equal("it is offline, and 2 connections still lead to it"))
			Expect(f.Evidence).To(HaveKeyWithValue("connections", ConsistOf("o1", "o2")))
		})
	})

	Describe("duplicate-edge", func() {
		It("reports connections of one source that differ only in the order of their context", func() {
			w := germany().
				edge("a", "HUB-01", network.Target{Type: network.TypeManaged},
					in(network.ContextTag, "express", "sameday"), not(network.ContextFacility, id("BER-01"))).
				edge("b", "HUB-01", network.Target{Type: network.TypeManaged},
					not(network.ContextFacility, id("BER-01")), in(network.ContextTag, "sameday", "express")).
				edge("c", "HUB-02", network.Target{Type: network.TypeManaged},
					in(network.ContextTag, "express", "sameday"), not(network.ContextFacility, id("BER-01")))

			r := w.check(network.RuleDuplicateEdge)

			Expect(subjects(r, network.RuleDuplicateEdge)).To(Equal([]string{"HUB-01"}))
			Expect(finding(r, network.RuleDuplicateEdge, "HUB-01").Evidence).To(HaveKeyWithValue("connections", []string{"a", "b"}))
		})

		It("says so when the duplicates differ in their transit time, so the user keeps the right one", func() {
			w := germany().
				edge("a", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express")).
				edge("b", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			w.s.Edges[len(w.s.Edges)-2].Transit = &network.Transit{Min: 1, Max: 2}
			w.s.Edges[len(w.s.Edges)-1].Transit = &network.Transit{Min: 3, Max: 4}

			f := finding(w.check(network.RuleDuplicateEdge), network.RuleDuplicateEdge, "HUB-01")

			Expect(f.Detail).To(ContainSubstring("transit"))
			Expect(f.Evidence).To(HaveKey("transit"))
			Expect(f.Next).NotTo(HavePrefix("Keep one."))
		})
	})

	It("runs only the rules it is asked to", func() {
		w := germany().facility("OLD-01", network.TypeManaged, "OFFLINE", "DE").
			edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
			edge("d1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("GONE-01")})

		r := w.check(network.RuleOfflineRef)

		Expect(r.Findings).To(HaveLen(1))
		Expect(r.Findings[0].Rule).To(Equal(network.RuleOfflineRef))
	})

	It("reports a clean network as clean", func() {
		Expect(germany().check().Findings).To(BeEmpty())
	})
})

var _ = Describe("reaching one facility", func() {
	It("lists every connection that could lead to it, applying ones first, with the reason for each", func() {
		w := germany().
			edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "bulky")).
			edge("y", "SUP-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "dangerous-goods")).
			edge("z", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")})
		n := network.New(&w.s)
		cfg := network.DefaultConfig()
		i, ok := n.Locate("BER-11")
		Expect(ok).To(BeTrue())

		rows := n.ReachTo(i, profile("bulky"), n.InferRoles(cfg))

		got := []string{}
		for _, r := range rows {
			got = append(got, r.Connection+" "+r.Result)
		}
		Expect(got).To(Equal([]string{"h1 applies", "s1 applies", "y conditional", "x excluded", "h2 excluded"}))
		Expect(rows[3].Reason).To(Equal("context[0] TAG_REFERENCE NOT: the order carries bulky"))
		Expect(rows[3].Entry).To(Equal(0))
		Expect(rows[4].Reason).To(Equal("the target's excludedFacilityRefs lists it"))
	})

	It("finds a facility by tenant id, platform id or URN", func() {
		n := network.New(&germany().s)

		for _, ref := range []string{"BER-01", id("BER-01"), "urn:fft:facility:tenantFacilityId:BER-01"} {
			i, ok := n.Locate(ref)
			Expect(ok).To(BeTrue(), ref)
			Expect(n.Facility(i).Label()).To(Equal("BER-01"))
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
		lf, err := parse(twoHubs + "suppress:\n" + suppress)
		Expect(err).NotTo(HaveOccurred())
		return network.New(&germany().s).Check(lf.Settings(today))
	}

	It("names the first suppression in the file that accepts it", func() {
		r := checkWith("  - {rule: dangling-ref, facility: BER-11, reason: unrelated, until: 2027-01-15}\n" +
			"  - {rule: two-hubs, where: {address.country: DE}, reason: one hub for now, until: 2027-01-15}\n" +
			"  - {rule: two-hubs, facility: BER-11, reason: second hub at go-live, until: 2027-01-15}\n")

		Expect(r.Suppressed).To(HaveLen(1))
		Expect(r.SuppressedBy).To(Equal([]int{1}))
	})

	It("indexes the suppressions in force, after the expired ones are left out", func() {
		r := checkWith("  - {rule: two-hubs, facility: BER-11, reason: long gone, until: 2026-11-01}\n" +
			"  - {rule: two-hubs, facility: BER-11, reason: second hub at go-live, until: 2027-01-15}\n")

		Expect(r.SuppressedBy).To(Equal([]int{0}), "the index is into the config's Suppress, which holds the live one alone")
	})
})
