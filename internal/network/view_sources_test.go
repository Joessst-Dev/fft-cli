package network_test

import (
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// perHub is two hubs and a supplier over eleven Berlin and ten Vienna stores.
// HUB-01 serves every store, so "some hub" reaches all of them, while HUB-02
// leaves out BER-09 to BER-11: the gap only a matrix of HUB-02 alone shows. The
// supplier serves bulky orders only.
func perHub() *world {
	fixture := newWorld().hub("HUB-01").hub("HUB-02").supplier("SUP-01").
		stores("BER", "DE", 11).stores("VIE", "AT", 10).
		edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
		edge("h2", "HUB-02", except(network.TypeManaged, "BER-09", "BER-10", "BER-11")).
		edge("s1", "SUP-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "bulky")).
		edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
	fixture.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
	}
	return fixture
}

// laneConfig is a config with a role of its own, xd, holding HUB-02 and the
// supplier, and three expectations: two name the supplier, one by id and one
// by type, and the third names the hubs by role.
func laneConfig() network.Config {
	config := network.DefaultConfig()
	config.Custom = map[string]*network.Selector{"xd": {Facilities: []string{"HUB-02", "SUP-01"}}}
	stores := network.ExpectFor{Role: string(network.KindStore)}
	config.Expect = []network.Expectation{
		{Name: "bulky-lane", For: stores, ReachableFrom: &network.ExpectFrom{Facilities: []string{"SUP-01"}, AtLeast: 1}},
		{Name: "any-supplier", For: stores, ReachableFrom: &network.ExpectFrom{Type: network.TypeSupplier, AtLeast: 1}},
		{Name: "hubs", For: stores, ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1}},
	}
	return config
}

func sourceMatrix(view network.View, source string) network.CoverageMatrix {
	GinkgoHelper()
	for _, matrix := range view.Coverage {
		if matrix.Source == source {
			return matrix
		}
	}
	Fail("no matrix for " + source)
	return network.CoverageMatrix{}
}

func sourcesOf(view network.View) []string {
	out := []string{}
	for _, matrix := range view.Coverage {
		out = append(out, matrix.Source)
	}
	return out
}

// haveOf is a matrix's Have, cell by cell.
func haveOf(matrix network.CoverageMatrix) [][]int {
	out := make([][]int, len(matrix.Cells))
	for groupIndex, row := range matrix.Cells {
		for _, cell := range row {
			out[groupIndex] = append(out[groupIndex], cell.Have)
		}
	}
	return out
}

var _ = Describe("a view's matrices per source", func() {
	It("shows a gap at one hub that the hubs' matrix covers with the other", func() {
		// when
		view := perHub().view()

		// then
		Expect(haveOf(matrixOf(view, network.KindHub))).To(Equal([][]int{{11, 11}, {10, 10}}))
		hub2 := sourceMatrix(view, "hub:HUB-02")
		Expect(hub2.Label).To(Equal("HUB-02"))
		Expect(hub2.Group).To(Equal(network.SourceGroupHubs))
		Expect(hub2.Kind).To(BeEmpty(), "select(.kind == \"hub\") still finds the hubs' matrix alone")
		Expect(hub2.Cells[0][0]).To(Equal(network.Cell{Have: 8, Missing: []string{"BER-09", "BER-10", "BER-11"}}))
		Expect(hub2.Cells[1][0]).To(Equal(network.Cell{Have: 10}))
		Expect(haveOf(sourceMatrix(view, "hub:HUB-01"))).To(Equal([][]int{{11, 11}, {10, 10}}))
		Expect(view.Facilities).To(HaveKey("BER-09"))
	})

	It("keeps the kinds' matrices first and alone in carrying a kind", func() {
		// when
		view := perHub().view()

		// then
		Expect(sourcesOf(view)).To(Equal([]string{"kind:hub", "kind:supplier", "kind:any", "hub:HUB-01", "hub:HUB-02"}))
		Expect(viewSourcesSpecKinds(view)).To(Equal([]network.Kind{network.KindHub, network.KindSupplier, network.KindAny}))
		Expect(matrixOf(view, network.KindAny).Label).To(Equal("Any source"))
	})

	It("counts each hub as 'fft network coverage --from' does, cell for cell", func() {
		// given
		fixture := perHub()
		graph := network.New(&fixture.s)
		config := network.DefaultConfig()
		// The reference runs on a network of its own: View must be the first call
		// on its graph, so a cold cache stays cold for the concurrent path.
		reference := network.New(&fixture.s)
		hub1Coverage := viewSourcesSpecCoverageFrom(reference, config, "HUB-01")
		hub2Coverage := viewSourcesSpecCoverageFrom(reference, config, "HUB-02")

		// when
		view := graph.View(config, network.ViewOptions{})

		// then
		viewSourcesSpecExpectHub(view, "HUB-01", hub1Coverage)
		viewSourcesSpecExpectHub(view, "HUB-02", hub2Coverage)
	})

	It("counts a store a role reaches when some member reaches it, as each member's coverage rows add up", func() {
		// given
		fixture := perHub()
		graph := network.New(&fixture.s)
		config := laneConfig()

		// when
		view := graph.View(config, network.ViewOptions{})
		table, err := graph.MeasureCoverage(config, network.CoverageQuery{
			From: network.ConnectionEnd{Role: "xd"}, Missing: true})

		// then
		Expect(err).NotTo(HaveOccurred())
		crossdockMatrix := sourceMatrix(view, "role:xd")
		Expect(crossdockMatrix.Group).To(Equal(network.SourceGroupRoles))
		Expect(crossdockMatrix.Sources).To(Equal([]string{"HUB-02", "SUP-01"}))
		Expect(crossdockMatrix.SourceCount).To(Equal(2))
		// A standard order is HUB-02's alone; the supplier closes the gap for a
		// bulky one.
		Expect(crossdockMatrix.Cells[0][0].Missing).To(Equal([]string{"BER-09", "BER-10", "BER-11"}))
		Expect(crossdockMatrix.Cells[0][1]).To(Equal(network.Cell{Have: 11}))
		for cellKey, want := range viewSourcesSpecMissedByAll(view, table) {
			Expect(crossdockMatrix.Cells[cellKey[0]][cellKey[1]].Missing).To(ConsistOf(want), "%v", cellKey)
		}
	})

	It("has a matrix per set of sources the expectations name, called by every expectation that names it", func() {
		// when
		view := network.New(&perHub().s).View(laneConfig(), network.ViewOptions{})

		// then
		Expect(sourcesOf(view)).To(Equal([]string{"kind:hub", "kind:supplier", "kind:any",
			"hub:HUB-01", "hub:HUB-02", "role:xd", "expect:bulky-lane"}),
			"the expectation that names the hubs by role is the hubs' matrix")
		lane := sourceMatrix(view, "expect:bulky-lane")
		Expect(lane.Label).To(Equal("bulky-lane, any-supplier"))
		Expect(lane.Group).To(Equal(network.SourceGroupExpectations))
		Expect(lane.Sources).To(Equal([]string{"SUP-01"}))
		Expect(haveOf(lane)).To(Equal([][]int{{0, 11}, {0, 10}}))
		Expect(lane.Cells[1][0].Missing).To(HaveLen(10))
	})

	It("counts a member of the set that is itself a store as missed unless another member reaches it", func() {
		// given
		config := network.DefaultConfig()
		config.Expect = []network.Expectation{{Name: "neighbour", For: network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"BER-01"}, AtLeast: 1}}}
		fixture := perHub().edge("self", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")})

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		cell := sourceMatrix(view, "expect:neighbour").Cells[0][0]
		Expect(cell.Have).To(Equal(1), "BER-02 only")
		Expect(cell.Missing).To(ContainElement("BER-01"))
	})

	When("there is no config", func() {
		It("still has a matrix per inferred hub, and none for roles or expectations", func() {
			// when
			view := perHub().view()

			// then
			Expect(sourcesOf(view)).To(Equal([]string{"kind:hub", "kind:supplier", "kind:any", "hub:HUB-01", "hub:HUB-02"}))
			Expect(view.SourcesOmitted).To(BeEmpty())
		})
	})

	When("the network has one hub", func() {
		It("draws no matrix for it beside the hubs' own", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 11).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
				edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})

			// when
			view := fixture.view()

			// then
			Expect(sourcesOf(view)).To(Equal([]string{"kind:hub", "kind:any"}))
		})
	})

	When("there are more sources than a page should carry", func() {
		It("keeps the expectations' and the roles' matrices, and names the hubs it leaves out", func() {
			// given
			fixture := perHub()
			extra := network.MaxSourceMatrices
			for i := 1; i <= extra; i++ {
				hub := fmt.Sprintf("HUB-X%02d", i)
				fixture.hub(hub).edge("hx"+hub, hub, network.Target{Type: network.TypeManaged})
			}

			// when
			view := network.New(&fixture.s).View(laneConfig(), network.ViewOptions{})

			// then
			Expect(viewSourcesSpecPerSource(view)).To(Equal(network.MaxSourceMatrices))
			Expect(sourcesOf(view)).To(ContainElements("role:xd", "expect:bulky-lane", "hub:HUB-01"))
			// 52 hubs, a role and a set compete for 50 places: the last four hubs
			// by label lose them.
			Expect(view.SourcesOmitted).To(Equal([]network.LeftOutSource{
				{Label: "HUB-X47", Group: network.SourceGroupHubs, From: "HUB-X47"},
				{Label: "HUB-X48", Group: network.SourceGroupHubs, From: "HUB-X48"},
				{Label: "HUB-X49", Group: network.SourceGroupHubs, From: "HUB-X49"},
				{Label: "HUB-X50", Group: network.SourceGroupHubs, From: "HUB-X50"},
			}))
		})
	})

	When("a role is among the sources left out", func() {
		It("names it as role:<name>, the form --from reads, not by its bare label", func() {
			// given
			fixture := perHub()
			config := network.DefaultConfig()
			config.Custom = map[string]*network.Selector{}
			for i := 0; i <= network.MaxSourceMatrices; i++ {
				config.Custom[fmt.Sprintf("lane%02d", i)] = &network.Selector{Facilities: []string{"HUB-02"}}
			}

			// when
			view := network.New(&fixture.s).View(config, network.ViewOptions{})

			// then
			Expect(view.SourcesOmitted).To(Equal([]network.LeftOutSource{
				{Label: "lane50", Group: network.SourceGroupRoles, From: "role:lane50"},
				{Label: "HUB-01", Group: network.SourceGroupHubs, From: "HUB-01"},
				{Label: "HUB-02", Group: network.SourceGroupHubs, From: "HUB-02"},
			}))
		})
	})

	It("leaves --from empty for a hub whose id --from would read as a selector, rather than name another source", func() {
		// given
		fixture := perHub().hub("REGION=EU")
		fixture.edge("hx", "REGION=EU", network.Target{Type: network.TypeManaged})

		// when
		view := network.New(&fixture.s).View(network.DefaultConfig(), network.ViewOptions{})

		// then
		Expect(sourceMatrix(view, "hub:REGION=EU").From).To(BeEmpty())
		Expect(sourceMatrix(view, "hub:HUB-01").From).To(Equal("HUB-01"))
	})

	It("names at most MaxSourceMissing stores in a per-source cell, the first by label, and counts the rest", func() {
		// given
		fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("PAR", "FR", network.MaxSourceMissing+5).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
			edge("h2", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("PAR-01")})
		config := network.DefaultConfig()
		config.Hub = &network.Selector{Facilities: []string{"HUB-01", "HUB-02"}}

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		cell := sourceMatrix(view, "hub:HUB-02").Cells[0][0]
		Expect(cell.Have).To(Equal(1))
		Expect(cell.Missing).To(HaveLen(network.MaxSourceMissing))
		Expect(cell.Missing[0]).To(Equal("PAR-02"))
		Expect(cell.More).To(Equal(4))
	})

	When("the snapshot's scope left a source's connections unread", func() {
		It("draws no matrix for it and says so", func() {
			// given
			fixture := perHub()
			fixture.s.Scope = network.ScopeManaged

			// when
			view := network.New(&fixture.s).View(laneConfig(), network.ViewOptions{})

			// then
			Expect(sourcesOf(view)).To(Equal([]string{"kind:hub", "hub:HUB-01", "hub:HUB-02"}))
			Expect(view.SourcesUnread).To(Equal([]network.LeftOutSource{
				{Label: "xd", Group: network.SourceGroupRoles, From: "role:xd"},
				{Label: "bulky-lane, any-supplier", Group: network.SourceGroupExpectations, From: "SUP-01"},
			}))
		})
	})

	It("explains the stores a per-source cell lists, though no finding and no kind's cell names them", func() {
		// given
		fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 11).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
			edge("h2", "HUB-02", except(network.TypeManaged, "BER-09", "BER-10", "BER-11"))

		// when
		view := fixture.view()

		// then
		Expect(view.Findings).To(BeEmpty())
		Expect(view.Neighbourhoods).To(HaveLen(3))
		Expect(view.Neighbourhoods).To(HaveKey("BER-09"))
	})
})

func indexOfPeer(view network.View, key string) int {
	GinkgoHelper()
	for i, peer := range view.Peers {
		if peer.Key == key {
			return i
		}
	}
	Fail("no peer group " + key)
	return -1
}

func indexOfProfile(view network.View, name string) int {
	GinkgoHelper()
	for i, viewProfile := range view.Profiles {
		if viewProfile.Name == name {
			return i
		}
	}
	Fail("no profile " + name)
	return -1
}

// viewSourcesSpecKinds is the kinds the kinds' matrices carry, in order, once
// it has held each of them to the kinds' group.
func viewSourcesSpecKinds(view network.View) []network.Kind {
	GinkgoHelper()
	kinds := []network.Kind{}
	for _, matrix := range view.Coverage {
		if matrix.Kind != "" {
			kinds = append(kinds, matrix.Kind)
			Expect(matrix.Group).To(Equal(network.SourceGroupKinds))
		}
	}
	return kinds
}

// viewSourcesSpecCoverageFrom is the table 'fft network coverage --from'
// gives for one hub, missing stores included.
func viewSourcesSpecCoverageFrom(graph *network.Network, config network.Config, hub string) network.CoverageTable {
	GinkgoHelper()
	table, err := graph.MeasureCoverage(config, network.CoverageQuery{
		From: network.ConnectionEnd{Facilities: []string{hub}}, Missing: true})
	Expect(err).NotTo(HaveOccurred())
	return table
}

// viewSourcesSpecExpectHub holds one hub's matrix to the rows 'fft network
// coverage --from' gives for that hub.
func viewSourcesSpecExpectHub(view network.View, hub string, table network.CoverageTable) {
	GinkgoHelper()
	// The report's rows are the coverage table's groups, and its columns
	// the table's profiles, in the same order.
	groups := []string{}
	for _, group := range table.Groups {
		groups = append(groups, group.Key)
	}
	Expect(groups).To(Equal([]string{view.Peers[0].Key, view.Peers[1].Key}))
	Expect(table.Profiles).To(HaveLen(len(view.Profiles)))

	matrix := sourceMatrix(view, "hub:"+hub)
	Expect(table.Rows).To(HaveLen(len(view.Peers) * len(view.Profiles)))
	for _, row := range table.Rows {
		groupIndex := indexOfPeer(view, row.Group)
		profileIndex := indexOfProfile(view, row.Profile)
		cell := matrix.Cells[groupIndex][profileIndex]
		Expect(cell.Have).To(Equal(row.Reached), "%s %s %s", hub, row.Group, row.Profile)
		Expect(row.Size).To(Equal(view.Peers[groupIndex].Size))
		Expect(cell.Missing).To(Equal(row.Missing), "%s %s %s", hub, row.Group, row.Profile)
	}
}

// viewSourcesSpecMissedByAll is, for each cell, the stores every source of a
// coverage table misses.
func viewSourcesSpecMissedByAll(view network.View, table network.CoverageTable) map[[2]int][]string {
	missedByAll := map[[2]int]map[string]int{}
	for _, row := range table.Rows {
		cellKey := [2]int{indexOfPeer(view, row.Group), indexOfProfile(view, row.Profile)}
		if missedByAll[cellKey] == nil {
			missedByAll[cellKey] = map[string]int{}
		}
		for _, source := range row.Missing {
			missedByAll[cellKey][source]++
		}
	}
	missed := map[[2]int][]string{}
	for cellKey, counts := range missedByAll {
		missed[cellKey] = viewSourcesSpecMissedByEvery(counts, len(table.Sources))
	}
	return missed
}

func viewSourcesSpecMissedByEvery(counts map[string]int, sources int) []string {
	want := []string{}
	for source, count := range counts {
		if count == sources {
			want = append(want, source)
		}
	}
	return want
}

// viewSourcesSpecPerSource counts a view's matrices that are not the kinds'.
func viewSourcesSpecPerSource(view network.View) int {
	perSource := 0
	for _, matrix := range view.Coverage {
		if matrix.Group != network.SourceGroupKinds {
			perSource++
		}
	}
	return perSource
}
