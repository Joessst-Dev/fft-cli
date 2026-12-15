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
func otherTenant(fixture *world) *network.Snapshot {
	GinkgoHelper()
	raw, err := json.Marshal(&fixture.s)
	Expect(err).NotTo(HaveOccurred())
	out := &network.Snapshot{}
	Expect(json.Unmarshal([]byte(strings.ReplaceAll(string(raw), `"id-`, `"b-`)), out)).To(Succeed())
	return out
}

// bid is a platform id on the other tenant.
func bid(label string) string { return "b-" + label }

func diffOf(base, other *network.Snapshot, opts ...network.DiffOptions) network.SnapshotDiff {
	GinkgoHelper()
	return diffWith(base, other, network.DefaultConfig(), network.DefaultConfig(), opts...)
}

func diffWith(base, other *network.Snapshot, baseConfig, otherConfig network.Config, opts ...network.DiffOptions) network.SnapshotDiff {
	GinkgoHelper()
	var options network.DiffOptions
	if len(opts) > 0 {
		options = opts[0]
	}
	diff, err := network.Diff(network.New(base), network.New(other), baseConfig, otherConfig, options)
	Expect(err).NotTo(HaveOccurred())
	return diff
}

func facilityNamed(captured *network.Snapshot, label string) *network.Facility {
	GinkgoHelper()
	for i := range captured.Facilities {
		if captured.Facilities[i].Label() == label {
			return &captured.Facilities[i]
		}
	}
	Fail("no facility " + label)
	return nil
}

func edgeNamed(captured *network.Snapshot, id string) *network.Edge {
	GinkgoHelper()
	for i := range captured.Edges {
		if captured.Edges[i].ID == id {
			return &captured.Edges[i]
		}
	}
	Fail("no edge " + id)
	return nil
}

// valueSet interns values the way a crawl does and returns their index.
func valueSet(captured *network.Snapshot, values ...string) int {
	captured.ValueSets = append(captured.ValueSets, values)
	return len(captured.ValueSets) - 1
}

var _ = Describe("Diff", func() {
	Describe("facilities", func() {
		Context("when the snapshots are of two tenants whose platform ids all differ", func() {
			It("matches every facility by tenant id and finds no difference in an identical network", func() {
				// given
				fixture := germany()

				// when
				diff := diffOf(&fixture.s, otherTenant(fixture))

				// then
				Expect(diff.Empty()).To(BeTrue())
				Expect(diff.Facilities).To(BeEmpty())
				Expect(diff.Connections).To(BeEmpty())
				Expect(diff.Reach).To(BeEmpty())
			})
		})

		It("reports a facility only one side has", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			other.Facilities = append(other.Facilities, network.Facility{ID: bid("BER-12"), TenantFacilityID: "BER-12",
				Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"})
			other.Facilities = other.Facilities[1:] // HUB-01 is gone

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Facilities).To(Equal([]network.FacilityDiff{
				{Facility: "BER-12", Change: network.DiffOnlyOther},
				{Facility: "HUB-01", Change: network.DiffOnlyBase},
			}))
		})

		It("reports a changed status and type with both sides' values", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			facilityNamed(other, "BER-03").Status = "OFFLINE"
			facilityNamed(other, "BER-04").Type = network.TypeSupplier

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Facilities).To(Equal([]network.FacilityDiff{
				{Facility: "BER-03", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "status", Base: "ONLINE", Other: "OFFLINE"}}},
				{Facility: "BER-04", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "type", Base: network.TypeManaged, Other: network.TypeSupplier}}},
			}))
		})

		It("compares the fields Fields names instead of the default ones", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			facilityNamed(other, "BER-03").Status = "OFFLINE"
			facilityNamed(other, "BER-05").Name = "Berlin Five"
			facilityNamed(other, "BER-06").CustomAttributes = json.RawMessage(`{"kind":"flagship"}`)

			// when
			diff := diffOf(&fixture.s, other, network.DiffOptions{Fields: []string{"name", "customAttributes.kind"}})

			// then
			Expect(diff.Facilities).To(Equal([]network.FacilityDiff{
				{Facility: "BER-05", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "name", Base: "", Other: "Berlin Five"}}},
				{Facility: "BER-06", Change: network.DiffChanged,
					Fields: []network.FieldDiff{{Field: "customAttributes.kind", Base: "", Other: "flagship"}}},
			}))
		})

		It("refuses a field it cannot read, as a bad query", func() {
			// given
			fixture := germany()

			// when
			_, err := network.Diff(network.New(&fixture.s), network.New(otherTenant(fixture)), network.DefaultConfig(), network.DefaultConfig(),
				network.DiffOptions{Fields: []string{"colour"}})

			// then
			Expect(err).To(MatchError(network.ErrBadQuery))
		})

		It("matches a facility without a tenant id by its platform id", func() {
			// given
			// One tenant, two points in time: the facility has no tenant id, and its
			// platform id is the only name it has.
			base := &network.Snapshot{SchemaVersion: network.SchemaVersion, Facilities: []network.Facility{
				{ID: "plain-1", Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE"}}}
			later := &network.Snapshot{SchemaVersion: network.SchemaVersion, Facilities: []network.Facility{
				{ID: "plain-1", Type: network.TypeManaged, Status: "OFFLINE", Country: "DE"}}}

			// when
			diff := diffOf(base, later)

			// then
			Expect(diff.Facilities).To(Equal([]network.FacilityDiff{{Facility: "plain-1", Change: network.DiffChanged,
				Fields: []network.FieldDiff{{Field: "status", Base: "ONLINE", Other: "OFFLINE"}}}}))
		})

		It("keeps the first of two facilities sharing a tenant id, and says so", func() {
			// given
			fixture := germany()
			fixture.s.Facilities = append(fixture.s.Facilities, network.Facility{ID: "id-twin", TenantFacilityID: "BER-01",
				Type: network.TypeManaged, Status: "OFFLINE", Country: "DE"})

			// when
			diff := diffOf(&fixture.s, otherTenant(germany()))

			// then
			Expect(diff.Facilities).To(BeEmpty())
			Expect(diff.Warnings).To(ConsistOf(ContainSubstring("two facilities of the base snapshot are called BER-01")))
		})
	})

	Describe("connections", func() {
		It("matches a connection by source, target and context shape, not by its id", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			for i := range other.Edges {
				other.Edges[i].ID = "renamed-" + other.Edges[i].ID
			}

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Connections).To(BeEmpty())
		})

		Context("when a FACILITY list is shorter on one side", func() {
			It("names the facilities only the other side lists, by tenant id", func() {
				// given
				fixture := newWorld().hub("HUB-01").stores("BER", "DE", 4).
					edge("whitelist", "HUB-01", network.Target{Type: network.TypeManaged},
						in(network.ContextFacility, id("BER-01"), id("BER-02"), id("BER-03"), id("BER-04")))
				other := otherTenant(fixture)
				other.ValueSets[0] = []string{bid("BER-01"), bid("BER-02")}

				// when
				diff := diffOf(&fixture.s, other)

				// then
				Expect(diff.Connections).To(HaveLen(1))
				sourceDiff := diff.Connections[0]
				Expect(sourceDiff).To(And(HaveField("Source", "HUB-01"), HaveField("Base", 1), HaveField("Other", 1)))
				Expect(sourceDiff.Connections).To(HaveLen(1))
				change := sourceDiff.Connections[0]
				Expect(change.Change).To(Equal(network.DiffChanged))
				Expect(change.Differs).To(Equal([]string{"context FACILITY"}))
				Expect(change.Sets).To(Equal([]network.SetDiff{{Field: "context FACILITY",
					OnlyBase: []string{"BER-03", "BER-04"}, OnlyOther: []string{}}}))
				Expect(change.Base.Context[0].Values).To(Equal([]string{"BER-01", "BER-02", "BER-03", "BER-04"}))
				Expect(change.Other.Context[0].Values).To(Equal([]string{"BER-01", "BER-02"}))
			})
		})

		It("reports a changed transit time with both values", func() {
			// given
			fixture := germany()
			edgeNamed(&fixture.s, "h1").Transit = &network.Transit{Min: 1, Max: 2}
			other := otherTenant(fixture)
			edgeNamed(other, "h1").Transit = &network.Transit{Min: 3, Max: 4}

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Connections).To(HaveLen(1))
			change := diff.Connections[0].Connections[0]
			Expect(change.Differs).To(Equal([]string{"transit"}))
			Expect(change.Sets).To(BeEmpty())
			Expect(change.Base.Transit).To(Equal(&network.Transit{Min: 1, Max: 2}))
			Expect(change.Other.Transit).To(Equal(&network.Transit{Min: 3, Max: 4}))
		})

		It("reports a transit time one side has and the other lacks", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			edgeNamed(other, "h1").Transit = &network.Transit{Min: 3, Max: 4}

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Connections[0].Connections[0].Differs).To(Equal([]string{"transit"}))
		})

		It("reports a connection only one side has, with each source's connection count", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			other.Edges = append(other.Edges, network.Edge{ID: "extra", Source: bid("HUB-01"),
				Target: network.Target{Type: network.TypeManaged, FacilityRef: bid("BER-03")}})

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Connections).To(HaveLen(1))
			sourceDiff := diff.Connections[0]
			Expect(sourceDiff).To(And(HaveField("Source", "HUB-01"), HaveField("Base", 1), HaveField("Other", 2)))
			Expect(sourceDiff.Connections).To(HaveLen(1))
			change := sourceDiff.Connections[0]
			Expect(change).To(And(HaveField("Change", network.DiffOnlyOther), HaveField("TargetType", network.TypeManaged),
				HaveField("Target", "BER-03"), HaveField("Base", BeNil())))
			Expect(change.Other.ID).To(Equal("extra"))
		})

		It("lists a source whose connection count differs, though no connection is unmatched", func() {
			// given
			// Two identical connections on one side, one on the other: as a multiset
			// one is left over, so the count and the connection both show.
			fixture := germany()
			other := otherTenant(fixture)
			other.Edges = append(other.Edges, other.Edges[0])
			other.Edges[len(other.Edges)-1].ID = "twin"

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Connections).To(HaveLen(1))
			Expect(diff.Connections[0].Connections).To(ConsistOf(HaveField("Change", network.DiffOnlyOther)))
		})

		Context("when a source has several connections of the same shape", func() {
			It("pairs each with the one it shares most values with", func() {
				// given
				fixture := newWorld().hub("HUB-01").stores("BER", "DE", 2).
					edge("express", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "restock", "express")).
					edge("online", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "online"))
				other := otherTenant(fixture)
				// Listed the other way round, and each changed a little.
				other.Edges[0], other.Edges[1] = other.Edges[1], other.Edges[0]
				edgeNamed(other, "express").Context[0].Values = valueSet(other, "restock")
				edgeNamed(other, "online").Context[0].Values = valueSet(other, "online", "transfer")

				// when
				diff := diffOf(&fixture.s, other)

				// then
				Expect(diff.Connections).To(HaveLen(1))
				var sets []network.SetDiff
				for _, change := range diff.Connections[0].Connections {
					Expect(change.Change).To(Equal(network.DiffChanged))
					sets = append(sets, change.Sets...)
				}
				Expect(sets).To(ConsistOf(
					network.SetDiff{Field: "context TAG_REFERENCE", OnlyBase: []string{"express"}, OnlyOther: []string{}},
					network.SetDiff{Field: "context TAG_REFERENCE", OnlyBase: []string{}, OnlyOther: []string{"transfer"}},
				))
			})
		})

		It("compares FACILITY_GROUP values and excluded groups by the group's tenant id", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 2).
				edge("grp", "HUB-01", network.Target{Type: network.TypeManaged, ExcludedGroups: []string{id("north")}},
					in(network.ContextFacilityGroup, id("north"), id("south")))
			fixture.s.Groups = []network.Group{
				{ID: id("north"), TenantID: "NORTH", Members: []string{id("BER-01")}},
				{ID: id("south"), TenantID: "SOUTH", Members: []string{id("BER-02")}}}
			other := otherTenant(fixture)

			// when / then
			Expect(diffOf(&fixture.s, other).Connections).To(BeEmpty())

			other.Groups[1].TenantID = "SOUTH-EAST"
			diff := diffOf(&fixture.s, other)
			Expect(diff.Connections[0].Connections[0].Sets).To(Equal([]network.SetDiff{{Field: "context FACILITY_GROUP",
				OnlyBase: []string{"SOUTH"}, OnlyOther: []string{"SOUTH-EAST"}}}))
		})

		It("compares a CATEGORY value by its tenantCategoryId", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 2).
				edge("cat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, id("cat-1"))).
				withItemCategories(id("cat-1"), dangerousGoods)
			other := otherTenant(fixture)

			// when / then
			Expect(diffOf(&fixture.s, other).Connections).To(BeEmpty())

			other.ItemCategories[0].TenantID = "other-goods"
			diff := diffOf(&fixture.s, other)
			Expect(diff.Connections[0].Connections[0].Sets).To(Equal([]network.SetDiff{{Field: "context CATEGORY",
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
				// given
				earlier := otherTenantKeepingIDs(base)
				earlier.ItemCategories, earlier.ItemCategoriesRead = nil, false

				// when
				diff := diffOf(earlier, &base.s)

				// then
				Expect(diff.Connections).To(BeEmpty())
				Expect(diff.Warnings).To(ConsistOf(And(ContainSubstring("base snapshot has no item categories"),
					ContainSubstring("CATEGORY"))))
			})

			It("does not report a CATEGORY connection as changed when the other side lacks them", func() {
				// given
				older := otherTenantKeepingIDs(base)
				older.ItemCategories, older.ItemCategoriesRead = nil, false

				// when
				diff := diffOf(&base.s, older)

				// then
				Expect(diff.Connections).To(BeEmpty())
				Expect(diff.Warnings).To(ConsistOf(ContainSubstring("other snapshot has no item categories")))
			})

			It("warns, naming both sides, when neither read them", func() {
				// given
				first, second := otherTenantKeepingIDs(base), otherTenantKeepingIDs(base)
				first.ItemCategories, first.ItemCategoriesRead = nil, false
				second.ItemCategories, second.ItemCategoriesRead = nil, false

				// when
				diff := diffOf(first, second)

				// then
				Expect(diff.Warnings).To(ConsistOf(ContainSubstring("base and other snapshots have no item categories")))
			})

			It("says nothing when no connection names a category", func() {
				// given
				fixture := newWorld().hub("HUB-01").stores("BER", "DE", 2).
					edge("all", "HUB-01", network.Target{Type: network.TypeManaged})
				fixture.s.ItemCategoriesRead = false

				// when
				diff := diffOf(&fixture.s, otherTenant(fixture))

				// then
				Expect(diff.Warnings).To(BeEmpty())
			})
		})

		It("compares excluded facilities by tenant id", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 3).
				edge("all", "HUB-01", except(network.TypeManaged, "BER-03"))
			other := otherTenant(fixture)
			edgeNamed(other, "all").Target.ExcludedFacilities = []string{bid("BER-02")}

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Connections[0].Connections[0].Sets).To(Equal([]network.SetDiff{{Field: "excludedFacilities",
				OnlyBase: []string{"BER-03"}, OnlyOther: []string{"BER-02"}}}))
		})

		Context("when one side's scope left a source's connections unread", func() {
			It("does not compare them, and says so in Skipped", func() {
				// given
				fixture := germany()
				other := otherTenant(fixture)
				other.Scope = network.ScopeManaged
				other.Edges = slicesDeleteSource(other.Edges, bid("SUP-01"))

				// when
				diff := diffOf(&fixture.s, other)

				// then
				Expect(diff.Connections).To(BeEmpty())
				Expect(diff.Skipped).To(ContainElement(And(HaveField("Rule", "connections"),
					HaveField("Reason", ContainSubstring("the other snapshot has --scope managed")))))
			})
		})
	})

	Describe("reach", func() {
		It("names the source, peer group, profile and the stores only one side reaches", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11")}

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Reach).To(HaveLen(1))
			reachDiff := diff.Reach[0]
			Expect(reachDiff).To(And(HaveField("Source", "HUB-01"), HaveField("Group", "DE"),
				HaveField("Profile", "(no tags)"), HaveField("Change", network.DiffChanged)))
			Expect(reachDiff.OnlyBase).To(Equal([]string{"BER-11"}))
			Expect(reachDiff.OnlyOther).To(BeEmpty())
			Expect(reachDiff.Base).To(And(HaveField("Reached", 11), HaveField("Size", 11), HaveField("Missing", BeEmpty())))
			Expect(reachDiff.Other).To(And(HaveField("Reached", 10), HaveField("Size", 11)))
		})

		It("reports a changed transit range", func() {
			// given
			fixture := germany()
			edgeNamed(&fixture.s, "h1").Transit = &network.Transit{Min: 1, Max: 2}
			other := otherTenant(fixture)
			edgeNamed(other, "h1").Transit = &network.Transit{Min: 1, Max: 4}

			// when
			diff := diffOf(&fixture.s, other)

			// then
			Expect(diff.Reach).To(HaveLen(1))
			// Coverage's transit is the ceilings that reach stores, so a 1-2 day
			// connection reads as 2 days.
			Expect(diff.Reach[0].Base.Transit).To(Equal(&network.Transit{Min: 2, Max: 2}))
			Expect(diff.Reach[0].Other.Transit).To(Equal(&network.Transit{Min: 4, Max: 4}))
			Expect(diff.Reach[0].OnlyBase).To(BeEmpty())
			Expect(diff.Reach[0].OnlyOther).To(BeEmpty())
		})

		It("agrees with MeasureCoverage on each side", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11"), bid("BER-10")}
			config := network.DefaultConfig()
			want := func(captured *network.Snapshot) network.CoverageRow {
				table, err := network.New(captured).MeasureCoverage(config, network.CoverageQuery{From: fromHubs()})
				Expect(err).NotTo(HaveOccurred())
				return rowOf(table, "HUB-01", "DE", "(no tags)")
			}

			// when
			// The references read both snapshots after Diff, so a Diff that changed
			// how many stores the hub reaches on either side would show up here.
			diff := diffOf(&fixture.s, other)
			baseRow, otherRow := want(&fixture.s), want(other)

			// then
			Expect(diff.Reach).To(HaveLen(1))
			Expect(diff.Reach[0].Base.Reached).To(Equal(baseRow.Reached))
			Expect(diff.Reach[0].Other.Reached).To(Equal(otherRow.Reached))
			Expect(diff.Reach[0].OnlyBase).To(Equal([]string{"BER-10", "BER-11"}))
		})

		It("measures the hubs of either side on both, when only one side has a hub", func() {
			// given
			base := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 5).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged})
			other := otherTenant(base)
			other.Edges = append(other.Edges, network.Edge{ID: "h2", Source: bid("HUB-02"),
				Target: network.Target{Type: network.TypeManaged}})

			// when
			diff := diffOf(&base.s, other)

			// then
			var hub2 *network.ReachDiff
			for i := range diff.Reach {
				if diff.Reach[i].Source == "HUB-02" {
					hub2 = &diff.Reach[i]
				}
			}
			Expect(hub2).NotTo(BeNil(), "HUB-02 is a hub on the other side only, and still has a row")
			Expect(hub2.Base.Reached).To(Equal(0))
			Expect(hub2.Other.Reached).To(Equal(5))
			Expect(hub2.OnlyOther).To(Equal([]string{"BER-01", "BER-02", "BER-03", "BER-04", "BER-05"}))
		})

		It("measures only the sources From names", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11")}
			edgeNamed(other, "h2").Target.ExcludedFacilities = []string{bid("BER-11"), bid("BER-10")}

			// when
			diff := diffOf(&fixture.s, other, network.DiffOptions{From: network.ConnectionEnd{Facilities: []string{"HUB-02"}}})

			// then
			Expect(diff.Reach).To(HaveLen(1))
			Expect(diff.Reach[0].Source).To(Equal("HUB-02"))
		})

		It("refuses a role nobody defined, as a bad query", func() {
			// given
			fixture := germany()

			// when
			_, err := network.Diff(network.New(&fixture.s), network.New(otherTenant(fixture)), network.DefaultConfig(), network.DefaultConfig(),
				network.DiffOptions{From: network.ConnectionEnd{Role: "depot"}})

			// then
			Expect(err).To(MatchError(network.ErrBadQuery))
		})

		It("skips a source whose connections either side did not read, and says so", func() {
			// given
			fixture := germany()
			other := otherTenant(fixture)
			other.Scope = network.ScopeManaged
			other.Edges = slicesDeleteSource(other.Edges, bid("SUP-01"))
			edgeNamed(other, "h1").Target.ExcludedFacilities = []string{bid("BER-11")}

			// when
			diff := diffOf(&fixture.s, other, network.DiffOptions{From: network.ConnectionEnd{Facilities: []string{"HUB-01", "SUP-01"}}})

			// then
			Expect(diff.Reach).To(ConsistOf(HaveField("Source", "HUB-01")))
			Expect(diff.Skipped).To(ContainElement(And(HaveField("Rule", "reach"),
				HaveField("Reason", ContainSubstring("did not read the connections of 1 supplier")))))
		})

		Context("without declared profiles", func() {
			It("compares both sides on the union of their kinds of order", func() {
				// given
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("restock", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "restock"))
				base.s.Tags = []network.Tag{{ID: "orderType", AllowedValues: []string{"restock", "online"}}}
				other := otherTenant(base)
				edgeNamed(other, "restock").Context[0].Values = valueSet(other, "online")

				// when
				diff := diffOf(&base.s, other)

				// then
				// Each side is measured on both kinds of order, which it alone would not.
				Expect(diff.Reach).To(HaveLen(2))
				byProfile := map[string]network.ReachDiff{}
				for _, reachDiff := range diff.Reach {
					byProfile[reachDiff.Profile] = reachDiff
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
			declared := func(fixture *world, text string) network.Config {
				GinkgoHelper()
				loaded, err := parse(text)
				Expect(err).NotTo(HaveOccurred())
				Expect(loaded.ResolveCategories(network.New(&fixture.s))).To(BeEmpty())
				return loaded.Settings(today)
			}

			It("pairs them by position and names a row by the profile's name", func() {
				// given
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("restock", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "restock"))
				other := otherTenant(base)
				edgeNamed(other, "restock").Context[0].Values = valueSet(other, "online")
				text := declaredFile("{name: Restock, tags: {orderType: restock}}", "{name: Online, tags: {orderType: online}}")

				// when
				diff := diffWith(&base.s, other, declared(base, text), declared(&world{s: *other}, text))

				// then
				Expect(diff.Reach).To(HaveLen(2))
				Expect(diff.Reach[0]).To(And(HaveField("Profile", "Restock"), HaveField("Base.Profile", "orderType=restock")))
				Expect(diff.Reach[1]).To(And(HaveField("Profile", "Online"), HaveField("Other.Profile", "orderType=online")))
			})

			It("resolves a tenant: category on each side to that side's own category", func() {
				// given
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("hazmat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "HAZMAT-BASE")).
					withItemCategories("HAZMAT-BASE", dangerousGoods)
				other := otherTenant(base)
				edgeNamed(other, "hazmat").Context[0].Values = valueSet(other, "HAZMAT-OTHER")
				other.ItemCategories = []network.ItemCategory{{ID: "HAZMAT-OTHER", TenantID: dangerousGoods}}
				text := declaredFile("{name: Hazmat, categories: [tenant:" + dangerousGoods + "]}")
				baseConfig, otherConfig := declared(base, text), declared(&world{s: *other}, text)

				// when
				// Coverage reads the base snapshot after Diff, so a Diff that rewrote
				// it would show up as a profile that reaches nothing.
				diff := diffWith(&base.s, other, baseConfig, otherConfig)
				table, err := network.New(&base.s).MeasureCoverage(baseConfig, network.CoverageQuery{From: fromHubs()})

				// then
				// The same kind of order reaches the same stores, though the ids differ.
				Expect(diff.Reach).To(BeEmpty())
				Expect(err).NotTo(HaveOccurred())
				Expect(table.Rows).To(ConsistOf(HaveField("Reached", 5)), "the spec would pass for nothing if the profile reached no store")
			})

			It("labels an unnamed profile by its tenant: category, not a platform id", func() {
				// given
				base := newWorld().hub("HUB-01").stores("BER", "DE", 5).
					edge("hazmat", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextCategory, "HAZMAT-BASE")).
					withItemCategories("HAZMAT-BASE", dangerousGoods)
				other := otherTenant(base)
				edgeNamed(other, "hazmat").Context[0].Values = valueSet(other, "HAZMAT-OTHER")
				other.ItemCategories = []network.ItemCategory{{ID: "HAZMAT-OTHER", TenantID: dangerousGoods}}
				edgeNamed(other, "hazmat").Target.ExcludedFacilities = []string{bid("BER-01")}
				text := declaredFile("{categories: [tenant:" + dangerousGoods + "]}")

				// when
				diff := diffWith(&base.s, other, declared(base, text), declared(&world{s: *other}, text))

				// then
				Expect(diff.Reach).NotTo(BeEmpty())
				Expect(diff.Reach[0].Profile).To(ContainSubstring("tenant:" + dangerousGoods))
				Expect(diff.Reach[0].Profile).NotTo(ContainSubstring("HAZMAT-BASE"))
			})

			It("refuses configs that declare a different number of profiles", func() {
				// given
				fixture := germany()
				one := network.DefaultConfig()
				one.Declared = []network.Profile{profile("restock")}

				// when
				_, err := network.Diff(network.New(&fixture.s), network.New(otherTenant(fixture)), one, network.DefaultConfig(), network.DiffOptions{})

				// then
				Expect(err).To(MatchError(network.ErrBadQuery))
			})
		})
	})
})

var _ = Describe("Diff reach sources measured on one side only", func() {
	It("does not count a hub as one-sided when only a group of stores differs", func() {
		// given
		base := newWorld().hub("HUB-01").stores("BER", "DE", 11).stores("PAR", "FR", 3).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged})
		other := otherTenant(base)
		other.Facilities = other.Facilities[:12] // the FR stores are not on the other tenant

		// when
		diff := diffOf(&base.s, other)

		// then
		Expect(diff.Reach).To(ConsistOf(HaveField("Change", network.DiffOnlyBase)))
		Expect(diff.ReachOnlyBase).To(BeEmpty(), "HUB-01 is measured on both sides")
		Expect(diff.ReachOnlyOther).To(BeEmpty())
	})

	It("names a hub whose facility the other side does not have", func() {
		// given
		base := germany()
		other := otherTenant(base)
		other.Facilities = slices.DeleteFunc(other.Facilities, func(facility network.Facility) bool { return facility.Label() == "HUB-01" })
		other.Edges = slicesDeleteSource(other.Edges, bid("HUB-01"))

		// when
		diff := diffOf(&base.s, other)

		// then
		Expect(diff.ReachOnlyBase).To(Equal([]string{"HUB-01"}))
		Expect(diff.ReachOnlyOther).To(BeEmpty())
	})
})

// slicesDeleteSource drops the connections of one source, as a crawl that did
// not read it would have.
func slicesDeleteSource(edges []network.Edge, source string) []network.Edge {
	out := edges[:0:0]
	for _, edge := range edges {
		if edge.Source != source {
			out = append(out, edge)
		}
	}
	return out
}

// otherTenantKeepingIDs is a copy of the snapshot with every platform id intact:
// the same tenant, as a later or earlier snapshot of it.
func otherTenantKeepingIDs(fixture *world) *network.Snapshot {
	GinkgoHelper()
	raw, err := json.Marshal(&fixture.s)
	Expect(err).NotTo(HaveOccurred())
	out := &network.Snapshot{}
	Expect(json.Unmarshal(raw, out)).To(Succeed())
	return out
}
