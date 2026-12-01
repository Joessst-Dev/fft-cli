package network_test

import (
	"encoding/json"
	"slices"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// otherTenant is the same network on another tenant: every platform id differs
// ("id-BER-01" becomes "b-BER-01"), and everything a person named stays.
func otherTenant(w *world) *network.Snapshot {
	GinkgoHelper()
	raw, err := json.Marshal(&w.s)
	Expect(err).NotTo(HaveOccurred())
	out := &network.Snapshot{}
	Expect(json.Unmarshal([]byte(strings.ReplaceAll(string(raw), `"id-`, `"b-`)), out)).To(Succeed())
	return out
}

// bid is a platform id on the other tenant.
func bid(label string) string { return "b-" + label }

func diffOf(base, other *network.Snapshot, opts ...network.DiffOptions) network.Comparison {
	GinkgoHelper()
	return diffWith(base, other, network.DefaultConfig(), network.DefaultConfig(), opts...)
}

func diffWith(base, other *network.Snapshot, bc, oc network.Config, opts ...network.DiffOptions) network.Comparison {
	GinkgoHelper()
	var o network.DiffOptions
	if len(opts) > 0 {
		o = opts[0]
	}
	d, err := network.Diff(network.New(base), network.New(other), bc, oc, o)
	Expect(err).NotTo(HaveOccurred())
	return d
}

func facilityNamed(s *network.Snapshot, label string) *network.Facility {
	GinkgoHelper()
	for i := range s.Facilities {
		if s.Facilities[i].Label() == label {
			return &s.Facilities[i]
		}
	}
	Fail("no facility " + label)
	return nil
}

func edgeNamed(s *network.Snapshot, id string) *network.Edge {
	GinkgoHelper()
	for i := range s.Edges {
		if s.Edges[i].ID == id {
			return &s.Edges[i]
		}
	}
	Fail("no edge " + id)
	return nil
}

// valueSet interns values the way a crawl does and returns their index.
func valueSet(s *network.Snapshot, values ...string) int {
	s.ValueSets = append(s.ValueSets, values)
	return len(s.ValueSets) - 1
}

var _ = Describe("Diff", func() {
	Describe("facilities", func() {
		Context("when the snapshots are of two tenants whose platform ids all differ", func() {
			It("matches every facility by tenant id and finds no difference in an identical network", func() {
				w := germany()

				d := diffOf(&w.s, otherTenant(w))

				Expect(d.Empty()).To(BeTrue())
				Expect(d.Facilities).To(BeEmpty())
				Expect(d.Connections).To(BeEmpty())
				Expect(d.Reach).To(BeEmpty())
			})
		})

		It("reports a facility only one side has", func() {
			w := germany()
			other := otherTenant(w)
			other.Facilities = append(other.Facilities, network.Facility{ID: bid("BER-12"), TenantFacilityID: "BER-12",
				Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
			other.Facilities = other.Facilities[1:] // HUB-01 is gone

			d := diffOf(&w.s, other)

			Expect(d.Facilities).To(Equal([]network.FacilityDiff{
				{Facility: "BER-12", Change: network.DiffOnlyOther},
				{Facility: "HUB-01", Change: network.DiffOnlyBase},
			}))
		})

		It("reports a changed status and type with both sides' values", func() {
			w := germany()
			other := otherTenant(w)
			facilityNamed(other, "BER-03").Status = "OFFLINE"
			facilityNamed(other, "BER-04").Type = network.TypeSupplier

			d := diffOf(&w.s, other)

			Expect(d.Facilities).To(Equal([]network.FacilityDiff{
				{Facility: "BER-03", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "status", Base: "ONLINE", Other: "OFFLINE"}}},
				{Facility: "BER-04", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "type", Base: network.TypeManaged, Other: network.TypeSupplier}}},
			}))
		})

		It("compares the fields Fields names instead of the default ones", func() {
			w := germany()
			other := otherTenant(w)
			facilityNamed(other, "BER-03").Status = "OFFLINE"
			facilityNamed(other, "BER-05").Name = "Berlin Five"
			facilityNamed(other, "BER-06").CustomAttributes = json.RawMessage(`{"kind":"flagship"}`)

			d := diffOf(&w.s, other, network.DiffOptions{Fields: []string{"name", "customAttributes.kind"}})

			Expect(d.Facilities).To(Equal([]network.FacilityDiff{
				{Facility: "BER-05", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "name", Base: "", Other: "Berlin Five"}}},
				{Facility: "BER-06", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "customAttributes.kind", Base: "", Other: "flagship"}}},
			}))
		})

		It("refuses a field it cannot read, as a bad query", func() {
			w := germany()

			_, err := network.Diff(network.New(&w.s), network.New(otherTenant(w)), network.DefaultConfig(), network.DefaultConfig(),
				network.DiffOptions{Fields: []string{"colour"}})

			Expect(err).To(MatchError(network.ErrBadQuery))
		})

		It("matches a facility without a tenant id by its platform id", func() {
			// One tenant, two points in time: the facility has no tenant id, and its
			// platform id is the only name it has.
			base := &network.Snapshot{SchemaVersion: network.SchemaVersion, Facilities: []network.Facility{
				{ID: "plain-1", Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"}}}
			later := &network.Snapshot{SchemaVersion: network.SchemaVersion, Facilities: []network.Facility{
				{ID: "plain-1", Type: network.TypeManaged, Status: "OFFLINE", Country: "DE"}}}

			d := diffOf(base, later)

			Expect(d.Facilities).To(Equal([]network.FacilityDiff{{Facility: "plain-1", Change: network.DiffChanged,
				Fields: []network.FieldDiff{{Field: "status", Base: "ONLINE", Other: "OFFLINE"}}}}))
		})

		It("keeps the first of two facilities sharing a tenant id, and says so", func() {
			w := germany()
			w.s.Facilities = append(w.s.Facilities, network.Facility{ID: "id-twin", TenantFacilityID: "BER-01",
				Type: network.TypeManaged, Status: "OFFLINE", Country: "DE"})

			d := diffOf(&w.s, otherTenant(germany()))

			Expect(d.Facilities).To(BeEmpty())
			Expect(d.Warnings).To(ConsistOf(ContainSubstring("two facilities of the base snapshot are called BER-01")))
		})
	})

	Describe("connections", func() {
		It("matches a connection by source, target and context shape, not by its id", func() {
			w := germany()
			other := otherTenant(w)
			for i := range other.Edges {
				other.Edges[i].ID = "renamed-" + other.Edges[i].ID
			}

			d := diffOf(&w.s, other)

			Expect(d.Connections).To(BeEmpty())
		})

		Context("when a FACILITY list is shorter on one side", func() {
			It("names the facilities only the other side lists, by tenant id", func() {
				w := newWorld().hub("HUB-01").stores("BER", "DE", 4).
					edge("whitelist", "HUB-01", network.Target{Type: network.TypeManaged},
						in(network.ContextFacility, id("BER-01"), id("BER-02"), id("BER-03"), id("BER-04")))
				other := otherTenant(w)
				other.ValueSets[0] = []string{bid("BER-01"), bid("BER-02")}

				d := diffOf(&w.s, other)

				Expect(d.Connections).To(HaveLen(1))
				src := d.Connections[0]
				Expect(src).To(And(HaveField("Source", "HUB-01"), HaveField("Base", 1), HaveField("Other", 1)))
				Expect(src.Connections).To(HaveLen(1))
				c := src.Connections[0]
				Expect(c.Change).To(Equal(network.DiffChanged))
				Expect(c.Differs).To(Equal([]string{"context FACILITY"}))
				Expect(c.Sets).To(Equal([]network.SetDiff{{Field: "context FACILITY",
					OnlyBase: []string{"BER-03", "BER-04"}, OnlyOther: []string{}}}))
				Expect(c.Base.Context[0].Values).To(Equal([]string{"BER-01", "BER-02", "BER-03", "BER-04"}))
				Expect(c.Other.Context[0].Values).To(Equal([]string{"BER-01", "BER-02"}))
			})
		})

		It("reports a changed transit time with both values", func() {
			w := germany()
			edgeNamed(&w.s, "h1").Transit = &network.Transit{Min: 1, Max: 2}
			other := otherTenant(w)
			edgeNamed(other, "h1").Transit = &network.Transit{Min: 3, Max: 4}

			d := diffOf(&w.s, other)

			Expect(d.Connections).To(HaveLen(1))
			c := d.Connections[0].Connections[0]
			Expect(c.Differs).To(Equal([]string{"transit"}))
			Expect(c.Sets).To(BeEmpty())
			Expect(c.Base.Transit).To(Equal(&network.Transit{Min: 1, Max: 2}))
			Expect(c.Other.Transit).To(Equal(&network.Transit{Min: 3, Max: 4}))
		})

		It("reports a transit time one side has and the other lacks", func() {
			w := germany()
			other := otherTenant(w)
			edgeNamed(other, "h1").Transit = &network.Transit{Min: 3, Max: 4}

			d := diffOf(&w.s, other)

			Expect(d.Connections[0].Connections[0].Differs).To(Equal([]string{"transit"}))
		})

		It("reports a connection only one side has, with each source's connection count", func() {
			w := germany()
			other := otherTenant(w)
			other.Edges = append(other.Edges, network.Edge{ID: "extra", Source: bid("HUB-01"),
				Target: network.Target{Type: network.TypeManaged, FacilityRef: bid("BER-03")}})

			d := diffOf(&w.s, other)

			Expect(d.Connections).To(HaveLen(1))
			src := d.Connections[0]
			Expect(src).To(And(HaveField("Source", "HUB-01"), HaveField("Base", 1), HaveField("Other", 2)))
			Expect(src.Connections).To(HaveLen(1))
			c := src.Connections[0]
			Expect(c).To(And(HaveField("Change", network.DiffOnlyOther), HaveField("TargetType", network.TypeManaged),
				HaveField("Target", "BER-03"), HaveField("Base", BeNil())))
			Expect(c.Other.ID).To(Equal("extra"))
		})

		It("lists a source whose connection count differs, though no connection is unmatched", func() {
			// Two identical connections on one side, one on the other: as a multiset
			// one is left over, so the count and the connection both show.
			w := germany()
			other := otherTenant(w)
			other.Edges = append(other.Edges, other.Edges[0])
			other.Edges[len(other.Edges)-1].ID = "twin"

			d := diffOf(&w.s, other)

			Expect(d.Connections).To(HaveLen(1))
			Expect(d.Connections[0].Connections).To(ConsistOf(HaveField("Change", network.DiffOnlyOther)))
		})

		Context("when a source has several connections of the same shape", func() {
			It("pairs each with the one it shares most values with", func() {
				w := newWorld().hub("HUB-01").stores("BER", "DE", 2).
					edge("express", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "restock", "express")).
					edge("online", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "online"))
				other := otherTenant(w)
				// Listed the other way round, and each changed a little.
				other.Edges[0], other.Edges[1] = other.Edges[1], other.Edges[0]
				edgeNamed(other, "express").Context[0].Values = valueSet(other, "restock")
				edgeNamed(other, "online").Context[0].Values = valueSet(other, "online", "transfer")

				d := diffOf(&w.s, other)

				Expect(d.Connections).To(HaveLen(1))
				var sets []network.SetDiff
				for _, c := range d.Connections[0].Connections {
					Expect(c.Change).To(Equal(network.DiffChanged))
					sets = append(sets, c.Sets...)
				}
				Expect(sets).To(ConsistOf(
					network.SetDiff{Field: "context TAG_REFERENCE", OnlyBase: []string{"express"}, OnlyOther: []string{}},
					network.SetDiff{Field: "context TAG_REFERENCE", OnlyBase: []string{}, OnlyOther: []string{"transfer"}},
				))
			})
		})

		It("compares FACILITY_GROUP values and excluded groups by the group's tenant id", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 2).
				edge("grp", "HUB-01", network.Target{Type: network.TypeManaged, ExcludedGroups: []string{id("north")}},
					in(network.ContextFacilityGroup, id("north"), id("south")))
			w.s.Groups = []network.Group{
				{ID: id("north"), TenantID: "NORTH", Members: []string{id("BER-01")}},
				{ID: id("south"), TenantID: "SOUTH", Members: []string{id("BER-02")}}}
			other := otherTenant(w)

			Expect(diffOf(&w.s, other).Connections).To(BeEmpty())

			other.Groups[1].TenantID = "SOUTH-EAST"
			d := diffOf(&w.s, other)
			Expect(d.Connections[0].Connections[0].Sets).To(Equal([]network.SetDiff{{Field: "context FACILITY_GROUP",
				OnlyBase: []string{"SOUTH"}, OnlyOther: []string{"SOUTH-EAST"}}}))
		})

		It("compares a CATEGORY value by its tenantCategoryId", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 2).
				edge("cat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, id("cat-1"))).
				withItemCategories(id("cat-1"), dangerousGoods)
			other := otherTenant(w)

			Expect(diffOf(&w.s, other).Connections).To(BeEmpty())

			other.ItemCategories[0].TenantID = "other-goods"
			d := diffOf(&w.s, other)
			Expect(d.Connections[0].Connections[0].Sets).To(Equal([]network.SetDiff{{Field: "context CATEGORY",
				OnlyBase: []string{"tenant:" + dangerousGoods}, OnlyOther: []string{"tenant:other-goods"}}}))
		})

		When("one side has no item categories", func() {
			var base *world

			BeforeEach(func() {
				base = newWorld().hub("HUB-01").stores("BER", "DE", 2).
					edge("cat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, id("cat-1"))).
					withItemCategories(id("cat-1"), dangerousGoods)
			})

			// A snapshot taken without CATEGORY_READ left its values as platform ids while
			// the other side's became tenant: ids, so the same tenant looked changed.
			It("does not report a CATEGORY connection of one tenant, over time, as changed", func() {
				earlier := otherTenantKeepingIDs(base)
				earlier.ItemCategories, earlier.ItemCategoriesRead = nil, false

				d := diffOf(earlier, &base.s)

				Expect(d.Connections).To(BeEmpty())
				Expect(d.Warnings).To(ConsistOf(And(ContainSubstring("base snapshot has no item categories"),
					ContainSubstring("CATEGORY"))))
			})

			It("warns, naming both sides, when neither read them", func() {
				a, b := otherTenantKeepingIDs(base), otherTenantKeepingIDs(base)
				a.ItemCategories, a.ItemCategoriesRead = nil, false
				b.ItemCategories, b.ItemCategoriesRead = nil, false

				d := diffOf(a, b)

				Expect(d.Warnings).To(ConsistOf(ContainSubstring("base and other snapshot has no item categories")))
			})

			It("says nothing when no connection names a category", func() {
				w := newWorld().hub("HUB-01").stores("BER", "DE", 2).
					edge("all", "HUB-01", network.Target{Type: network.TypeManaged})
				w.s.ItemCategoriesRead = false

				Expect(diffOf(&w.s, otherTenant(w)).Warnings).To(BeEmpty())
			})
		})

		Context("when a snapshot has no item categories", func() {
			// Mapping one side's CATEGORY values to tenant ids while the other stays on
			// platform ids reported every such connection as changed, without a word.
			It("compares CATEGORY values by platform id on both sides, and warns", func() {
				w := newWorld().hub("HUB-01").stores("BER", "DE", 2).
					edge("cat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, id("cat-1"))).
					withItemCategories(id("cat-1"), dangerousGoods)
				base := &w.s
				// The same tenant, an older snapshot taken before categories were read.
				raw, err := json.Marshal(base)
				Expect(err).NotTo(HaveOccurred())
				older := &network.Snapshot{}
				Expect(json.Unmarshal(raw, older)).To(Succeed())
				older.ItemCategories = nil
				older.ItemCategoriesRead = false

				d := diffOf(base, older)

				Expect(d.Connections).To(BeEmpty())
				Expect(d.Warnings).To(ConsistOf(ContainSubstring("the other snapshot has no item categories")))
			})

			It("stays quiet when no connection uses a CATEGORY value", func() {
				w := germany()
				other := otherTenant(w)
				other.ItemCategories = nil
				other.ItemCategoriesRead = false

				Expect(diffOf(&w.s, other).Warnings).To(BeEmpty())
			})
		})

		It("compares excluded facilities by tenant id", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 3).
				edge("all", "HUB-01", except(network.TypeManaged, "BER-03"))
			other := otherTenant(w)
			edgeNamed(other, "all").Target.ExcludedFacilities = []string{bid("BER-02")}

			d := diffOf(&w.s, other)

			Expect(d.Connections[0].Connections[0].Sets).To(Equal([]network.SetDiff{{Field: "excludedFacilities",
				OnlyBase: []string{"BER-03"}, OnlyOther: []string{"BER-02"}}}))
		})

		Context("when one side's scope left a source's connections unread", func() {
			It("does not compare them, and says so in Skipped", func() {
				w := germany()
				other := otherTenant(w)
				other.Scope = network.ScopeManaged
				other.Edges = slicesDeleteSource(other.Edges, bid("SUP-01"))

				d := diffOf(&w.s, other)

				Expect(d.Connections).To(BeEmpty())
				Expect(d.Skipped).To(ContainElement(And(HaveField("Rule", "connections"),
					HaveField("Reason", ContainSubstring("the other snapshot has --scope managed")))))
			})
		})
	})

	Describe("reach", func() {
		It("names the source, peer group, profile and the stores only one side reaches", func() {
			w := germany()
			other := otherTenant(w)
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11")}

			d := diffOf(&w.s, other)

			Expect(d.Reach).To(HaveLen(1))
			r := d.Reach[0]
			Expect(r).To(And(HaveField("Source", "HUB-01"), HaveField("Group", "DE"),
				HaveField("Profile", "(no tags)"), HaveField("Change", network.DiffChanged)))
			Expect(r.OnlyBase).To(Equal([]string{"BER-11"}))
			Expect(r.OnlyOther).To(BeEmpty())
			Expect(r.Base).To(And(HaveField("Reached", 11), HaveField("Size", 11), HaveField("Missing", BeEmpty())))
			Expect(r.Other).To(And(HaveField("Reached", 10), HaveField("Size", 11)))
		})

		It("reports a changed transit range", func() {
			w := germany()
			edgeNamed(&w.s, "h1").Transit = &network.Transit{Min: 1, Max: 2}
			other := otherTenant(w)
			edgeNamed(other, "h1").Transit = &network.Transit{Min: 1, Max: 4}

			d := diffOf(&w.s, other)

			Expect(d.Reach).To(HaveLen(1))
			// Coverage's transit is the ceilings that reach stores, so a 1-2 day
			// connection reads as 2 days.
			Expect(d.Reach[0].Base.Transit).To(Equal(&network.Transit{Min: 2, Max: 2}))
			Expect(d.Reach[0].Other.Transit).To(Equal(&network.Transit{Min: 4, Max: 4}))
			Expect(d.Reach[0].OnlyBase).To(BeEmpty())
			Expect(d.Reach[0].OnlyOther).To(BeEmpty())
		})

		It("agrees with MeasureCoverage on each side", func() {
			w := germany()
			other := otherTenant(w)
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11"), bid("BER-10")}

			d := diffOf(&w.s, other)

			cfg := network.DefaultConfig()
			want := func(s *network.Snapshot) network.CoverageRow {
				t, err := network.New(s).MeasureCoverage(cfg, network.CoverageQuery{From: fromHubs()})
				Expect(err).NotTo(HaveOccurred())
				return rowOf(t, "HUB-01", "DE", "(no tags)")
			}
			Expect(d.Reach).To(HaveLen(1))
			Expect(d.Reach[0].Base.Reached).To(Equal(want(&w.s).Reached))
			Expect(d.Reach[0].Other.Reached).To(Equal(want(other).Reached))
			Expect(d.Reach[0].OnlyBase).To(Equal([]string{"BER-10", "BER-11"}))
		})

		It("measures the hubs of either side on both, when only one side has a hub", func() {
			base := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 5).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged})
			other := otherTenant(base)
			other.Edges = append(other.Edges, network.Edge{ID: "h2", Source: bid("HUB-02"),
				Target: network.Target{Type: network.TypeManaged}})

			d := diffOf(&base.s, other)

			var hub2 *network.ReachDiff
			for i := range d.Reach {
				if d.Reach[i].Source == "HUB-02" {
					hub2 = &d.Reach[i]
				}
			}
			Expect(hub2).NotTo(BeNil(), "HUB-02 is a hub on the other side only, and still has a row")
			Expect(hub2.Base.Reached).To(Equal(0))
			Expect(hub2.Other.Reached).To(Equal(5))
			Expect(hub2.OnlyOther).To(Equal([]string{"BER-01", "BER-02", "BER-03", "BER-04", "BER-05"}))
		})

		It("measures only the sources From names", func() {
			w := germany()
			other := otherTenant(w)
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11")}
			edgeNamed(other, "h2").Target.ExcludedFacilities = []string{bid("BER-11"), bid("BER-10")}

			d := diffOf(&w.s, other, network.DiffOptions{From: network.ConnectionEnd{Facilities: []string{"HUB-02"}}})

			Expect(d.Reach).To(HaveLen(1))
			Expect(d.Reach[0].Source).To(Equal("HUB-02"))
		})

		It("refuses a role nobody defined, as a bad query", func() {
			w := germany()

			_, err := network.Diff(network.New(&w.s), network.New(otherTenant(w)), network.DefaultConfig(), network.DefaultConfig(),
				network.DiffOptions{From: network.ConnectionEnd{Role: "depot"}})

			Expect(err).To(MatchError(network.ErrBadQuery))
		})

		It("skips a source whose connections either side did not read, and says so", func() {
			w := germany()
			other := otherTenant(w)
			other.Scope = network.ScopeManaged
			other.Edges = slicesDeleteSource(other.Edges, bid("SUP-01"))
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11")}

			d := diffOf(&w.s, other, network.DiffOptions{From: network.ConnectionEnd{Facilities: []string{"HUB-01", "SUP-01"}}})

			Expect(d.Reach).To(ConsistOf(HaveField("Source", "HUB-01")))
			Expect(d.Skipped).To(ContainElement(And(HaveField("Rule", "reach"),
				HaveField("Reason", ContainSubstring("did not read the connections of 1 supplier")))))
		})

		Context("without declared profiles", func() {
			It("compares both sides on the union of their kinds of order", func() {
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("restock", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "restock"))
				base.s.Tags = []network.Tag{{ID: "orderType", AllowedValues: []string{"restock", "online"}}}
				other := otherTenant(base)
				edgeNamed(other, "restock").Context[0].Values = valueSet(other, "online")

				d := diffOf(&base.s, other)

				// Each side is measured on both kinds of order, which it alone would not.
				Expect(d.Reach).To(HaveLen(2))
				byProfile := map[string]network.ReachDiff{}
				for _, r := range d.Reach {
					byProfile[r.Profile] = r
				}
				Expect(byProfile).To(HaveKey("orderType=restock"))
				Expect(byProfile).To(HaveKey("orderType=online"))
				Expect(byProfile["orderType=restock"].Base.Reached).To(Equal(5))
				Expect(byProfile["orderType=restock"].Other.Reached).To(Equal(0))
				Expect(byProfile["orderType=online"].Base.Reached).To(Equal(0))
				Expect(byProfile["orderType=online"].Other.Reached).To(Equal(5))
			})
		})

		Context("with declared profiles", func() {
			declared := func(w *world, text string) network.Config {
				GinkgoHelper()
				lf, err := parse(text)
				Expect(err).NotTo(HaveOccurred())
				Expect(lf.ResolveCategories(network.New(&w.s))).To(BeEmpty())
				return lf.Settings(today)
			}

			It("pairs them by position and names a row by the profile's name", func() {
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("restock", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "restock"))
				other := otherTenant(base)
				edgeNamed(other, "restock").Context[0].Values = valueSet(other, "online")
				text := declaredFile("{name: Restock, tags: {orderType: restock}}", "{name: Online, tags: {orderType: online}}")

				d := diffWith(&base.s, other, declared(base, text), declared(&world{s: *other}, text))

				Expect(d.Reach).To(HaveLen(2))
				Expect(d.Reach[0]).To(And(HaveField("Profile", "Restock"), HaveField("Base.Profile", "orderType=restock")))
				Expect(d.Reach[1]).To(And(HaveField("Profile", "Online"), HaveField("Other.Profile", "orderType=online")))
			})

			It("resolves a tenant: category on each side to that side's own category", func() {
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("hazmat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "HAZMAT-BASE")).
					withItemCategories("HAZMAT-BASE", dangerousGoods)
				other := otherTenant(base)
				edgeNamed(other, "hazmat").Context[0].Values = valueSet(other, "HAZMAT-OTHER")
				other.ItemCategories = []network.ItemCategory{{ID: "HAZMAT-OTHER", TenantID: dangerousGoods}}
				text := declaredFile("{name: Hazmat, categories: [tenant:" + dangerousGoods + "]}")
				baseCfg, otherCfg := declared(base, text), declared(&world{s: *other}, text)

				d := diffWith(&base.s, other, baseCfg, otherCfg)

				// The same kind of order reaches the same stores, though the ids differ.
				Expect(d.Reach).To(BeEmpty())
				t, err := network.New(&base.s).MeasureCoverage(baseCfg, network.CoverageQuery{From: fromHubs()})
				Expect(err).NotTo(HaveOccurred())
				Expect(t.Rows).To(ConsistOf(HaveField("Reached", 5)), "the spec would pass for nothing if the profile reached no store")
			})

			It("labels an unnamed profile by its tenant: category, not a platform id", func() {
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("hazmat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "HAZMAT-BASE")).
					withItemCategories("HAZMAT-BASE", dangerousGoods)
				other := otherTenant(base)
				edgeNamed(other, "hazmat").Context[0].Values = valueSet(other, "HAZMAT-OTHER")
				other.ItemCategories = []network.ItemCategory{{ID: "HAZMAT-OTHER", TenantID: dangerousGoods}}
				edgeNamed(other, "hazmat").Target.ExcludedFacilities = []string{bid("BER-01")}
				text := declaredFile("{categories: [tenant:" + dangerousGoods + "]}")

				d := diffWith(&base.s, other, declared(base, text), declared(&world{s: *other}, text))

				Expect(d.Reach).NotTo(BeEmpty())
				Expect(d.Reach[0].Profile).To(ContainSubstring("tenant:" + dangerousGoods))
				Expect(d.Reach[0].Profile).NotTo(ContainSubstring("HAZMAT-BASE"))
			})

			It("refuses configs that declare a different number of profiles", func() {
				w := germany()
				one := network.DefaultConfig()
				one.Declared = []network.Profile{profile("restock")}

				_, err := network.Diff(network.New(&w.s), network.New(otherTenant(w)), one, network.DefaultConfig(), network.DiffOptions{})

				Expect(err).To(MatchError(network.ErrBadQuery))
			})
		})
	})
})

var _ = Describe("Diff reach sources measured on one side only", func() {
	It("does not count a hub as one-sided when only a group of stores differs", func() {
		base := newWorld().hub("HUB-01").stores("BER", "DE", 11).stores("PAR", "FR", 3).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged})
		other := otherTenant(base)
		other.Facilities = other.Facilities[:12] // the FR stores are not on the other tenant

		d := diffOf(&base.s, other)

		Expect(d.Reach).To(ConsistOf(HaveField("Change", network.DiffOnlyBase)))
		Expect(d.ReachOnlyBase).To(BeEmpty(), "HUB-01 is measured on both sides")
		Expect(d.ReachOnlyOther).To(BeEmpty())
	})

	It("names a hub whose facility the other side does not have", func() {
		base := germany()
		other := otherTenant(base)
		other.Facilities = slices.DeleteFunc(other.Facilities, func(f network.Facility) bool { return f.Label() == "HUB-01" })
		other.Edges = slicesDeleteSource(other.Edges, bid("HUB-01"))

		d := diffOf(&base.s, other)

		Expect(d.ReachOnlyBase).To(Equal([]string{"HUB-01"}))
		Expect(d.ReachOnlyOther).To(BeEmpty())
	})
})

// slicesDeleteSource drops the connections of one source, as a crawl that did
// not read it would have.
func slicesDeleteSource(edges []network.Edge, source string) []network.Edge {
	out := edges[:0:0]
	for _, e := range edges {
		if e.Source != source {
			out = append(out, e)
		}
	}
	return out
}

// otherTenantKeepingIDs is a copy of the snapshot with every platform id intact:
// the same tenant, as a later or earlier snapshot of it.
func otherTenantKeepingIDs(w *world) *network.Snapshot {
	GinkgoHelper()
	raw, err := json.Marshal(&w.s)
	Expect(err).NotTo(HaveOccurred())
	out := &network.Snapshot{}
	Expect(json.Unmarshal(raw, out)).To(Succeed())
	return out
}
