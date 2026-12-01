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
	w := newWorld().hub("HUB-01").hub("HUB-02").supplier("SUP-01").
		stores("BER", "DE", 11).stores("VIE", "AT", 10).
		edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
		edge("h2", "HUB-02", except(network.TypeManaged, "BER-09", "BER-10", "BER-11")).
		edge("s1", "SUP-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "bulky")).
		edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
	w.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
	}
	return w
}

// laneConfig is a config with a role of its own, xd, holding HUB-02 and the
// supplier, and three expectations: two name the supplier, one by id and one
// by type, and the third names the hubs by role.
func laneConfig() network.Config {
	cfg := network.DefaultConfig()
	cfg.Custom = map[string]*network.Selector{"xd": {Facilities: []string{"HUB-02", "SUP-01"}}}
	stores := network.ExpectFor{Role: string(network.KindStore)}
	cfg.Expect = []network.Expectation{
		{Name: "bulky-lane", For: stores, ReachableFrom: &network.ExpectFrom{Facilities: []string{"SUP-01"}, AtLeast: 1}},
		{Name: "any-supplier", For: stores, ReachableFrom: &network.ExpectFrom{Type: network.TypeSupplier, AtLeast: 1}},
		{Name: "hubs", For: stores, ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1}},
	}
	return cfg
}

func sourceMatrix(v network.View, source string) network.CoverageMatrix {
	GinkgoHelper()
	for _, m := range v.Coverage {
		if m.Source == source {
			return m
		}
	}
	Fail("no matrix for " + source)
	return network.CoverageMatrix{}
}

func sourcesOf(v network.View) []string {
	out := []string{}
	for _, m := range v.Coverage {
		out = append(out, m.Source)
	}
	return out
}

// haveOf is a matrix's Have, cell by cell.
func haveOf(m network.CoverageMatrix) [][]int {
	out := make([][]int, len(m.Cells))
	for g, row := range m.Cells {
		for _, c := range row {
			out[g] = append(out[g], c.Have)
		}
	}
	return out
}

var _ = Describe("a view's matrices per source", func() {
	It("shows a gap at one hub that the hubs' matrix covers with the other", func() {
		v := perHub().view()

		Expect(haveOf(matrixOf(v, network.KindHub))).To(Equal([][]int{{11, 11}, {10, 10}}))
		hub2 := sourceMatrix(v, "hub:HUB-02")
		Expect(hub2.Label).To(Equal("HUB-02"))
		Expect(hub2.Group).To(Equal(network.SourceGroupHubs))
		Expect(hub2.Kind).To(BeEmpty(), "select(.kind == \"hub\") still finds the hubs' matrix alone")
		Expect(hub2.Cells[0][0]).To(Equal(network.Cell{Have: 8, Missing: []string{"BER-09", "BER-10", "BER-11"}}))
		Expect(hub2.Cells[1][0]).To(Equal(network.Cell{Have: 10}))
		Expect(haveOf(sourceMatrix(v, "hub:HUB-01"))).To(Equal([][]int{{11, 11}, {10, 10}}))
		Expect(v.Facilities).To(HaveKey("BER-09"))
	})

	It("keeps the kinds' matrices first and alone in carrying a kind", func() {
		v := perHub().view()

		Expect(sourcesOf(v)).To(Equal([]string{"kind:hub", "kind:supplier", "kind:any", "hub:HUB-01", "hub:HUB-02"}))
		kinds := []network.Kind{}
		for _, m := range v.Coverage {
			if m.Kind != "" {
				kinds = append(kinds, m.Kind)
				Expect(m.Group).To(Equal(network.SourceGroupKinds))
			}
		}
		Expect(kinds).To(Equal([]network.Kind{network.KindHub, network.KindSupplier, network.KindAny}))
		Expect(matrixOf(v, network.KindAny).Label).To(Equal("Any source"))
	})

	It("counts each hub as 'fft network coverage --from' does, cell for cell", func() {
		w := perHub()
		n := network.New(&w.s)
		cfg := network.DefaultConfig()
		v := n.View(cfg, network.ViewOptions{})

		for _, hub := range []string{"HUB-01", "HUB-02"} {
			table, err := n.MeasureCoverage(cfg, network.CoverageQuery{
				From: network.ConnectionEnd{Facilities: []string{hub}}, Missing: true})
			Expect(err).NotTo(HaveOccurred())

			// The report's rows are the coverage table's groups, and its columns
			// the table's profiles, in the same order.
			groups := []string{}
			for _, g := range table.Groups {
				groups = append(groups, g.Key)
			}
			Expect(groups).To(Equal([]string{v.Peers[0].Key, v.Peers[1].Key}))
			Expect(table.Profiles).To(HaveLen(len(v.Profiles)))

			m := sourceMatrix(v, "hub:"+hub)
			Expect(table.Rows).To(HaveLen(len(v.Peers) * len(v.Profiles)))
			for _, row := range table.Rows {
				g := indexOfPeer(v, row.Group)
				p := indexOfProfile(v, row.Profile)
				c := m.Cells[g][p]
				Expect(c.Have).To(Equal(row.Reached), "%s %s %s", hub, row.Group, row.Profile)
				Expect(row.Size).To(Equal(v.Peers[g].Size))
				Expect(c.Missing).To(Equal(row.Missing), "%s %s %s", hub, row.Group, row.Profile)
			}
		}
	})

	It("counts a store a role reaches when some member reaches it, as each member's coverage rows add up", func() {
		w := perHub()
		n := network.New(&w.s)
		cfg := laneConfig()
		v := n.View(cfg, network.ViewOptions{})
		xd := sourceMatrix(v, "role:xd")

		Expect(xd.Group).To(Equal(network.SourceGroupRoles))
		Expect(xd.Sources).To(Equal([]string{"HUB-02", "SUP-01"}))
		Expect(xd.SourceCount).To(Equal(2))
		// A standard order is HUB-02's alone; the supplier closes the gap for a
		// bulky one.
		Expect(xd.Cells[0][0].Missing).To(Equal([]string{"BER-09", "BER-10", "BER-11"}))
		Expect(xd.Cells[0][1]).To(Equal(network.Cell{Have: 11}))

		table, err := n.MeasureCoverage(cfg, network.CoverageQuery{
			From: network.ConnectionEnd{Role: "xd"}, Missing: true})
		Expect(err).NotTo(HaveOccurred())
		missedByAll := map[[2]int]map[string]int{}
		for _, row := range table.Rows {
			k := [2]int{indexOfPeer(v, row.Group), indexOfProfile(v, row.Profile)}
			if missedByAll[k] == nil {
				missedByAll[k] = map[string]int{}
			}
			for _, s := range row.Missing {
				missedByAll[k][s]++
			}
		}
		for k, counts := range missedByAll {
			want := []string{}
			for s, c := range counts {
				if c == len(table.Sources) {
					want = append(want, s)
				}
			}
			Expect(xd.Cells[k[0]][k[1]].Missing).To(ConsistOf(want), "%v", k)
		}
	})

	It("has a matrix per set of sources the expectations name, called by every expectation that names it", func() {
		v := network.New(&perHub().s).View(laneConfig(), network.ViewOptions{})

		Expect(sourcesOf(v)).To(Equal([]string{"kind:hub", "kind:supplier", "kind:any",
			"hub:HUB-01", "hub:HUB-02", "role:xd", "expect:bulky-lane"}),
			"the expectation that names the hubs by role is the hubs' matrix")
		lane := sourceMatrix(v, "expect:bulky-lane")
		Expect(lane.Label).To(Equal("bulky-lane, any-supplier"))
		Expect(lane.Group).To(Equal(network.SourceGroupExpectations))
		Expect(lane.Sources).To(Equal([]string{"SUP-01"}))
		Expect(haveOf(lane)).To(Equal([][]int{{0, 11}, {0, 10}}))
		Expect(lane.Cells[1][0].Missing).To(HaveLen(10))
	})

	It("counts a member of the set that is itself a store as missed unless another member reaches it", func() {
		cfg := network.DefaultConfig()
		cfg.Expect = []network.Expectation{{Name: "neighbour", For: network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"BER-01"}, AtLeast: 1}}}
		w := perHub().edge("self", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")})
		v := network.New(&w.s).View(cfg, network.ViewOptions{})

		c := sourceMatrix(v, "expect:neighbour").Cells[0][0]
		Expect(c.Have).To(Equal(1), "BER-02 only")
		Expect(c.Missing).To(ContainElement("BER-01"))
	})

	When("there is no config", func() {
		It("still has a matrix per inferred hub, and none for roles or expectations", func() {
			v := perHub().view()

			Expect(sourcesOf(v)).To(Equal([]string{"kind:hub", "kind:supplier", "kind:any", "hub:HUB-01", "hub:HUB-02"}))
			Expect(v.SourcesOmitted).To(BeEmpty())
		})
	})

	When("the network has one hub", func() {
		It("draws no matrix for it beside the hubs' own", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 11).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
				edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})

			Expect(sourcesOf(w.view())).To(Equal([]string{"kind:hub", "kind:any"}))
		})
	})

	When("there are more sources than a page should carry", func() {
		It("keeps the expectations' and the roles' matrices, and names the hubs it leaves out", func() {
			w := perHub()
			extra := network.MaxSourceMatrices
			for i := 1; i <= extra; i++ {
				hub := fmt.Sprintf("HUB-X%02d", i)
				w.hub(hub).edge("hx"+hub, hub, network.Target{Type: network.TypeManaged})
			}
			v := network.New(&w.s).View(laneConfig(), network.ViewOptions{})

			perSource := 0
			for _, m := range v.Coverage {
				if m.Group != network.SourceGroupKinds {
					perSource++
				}
			}
			Expect(perSource).To(Equal(network.MaxSourceMatrices))
			Expect(sourcesOf(v)).To(ContainElements("role:xd", "expect:bulky-lane", "hub:HUB-01"))
			// 52 hubs, a role and a set compete for 50 places: the last four hubs
			// by label lose them.
			Expect(v.SourcesOmitted).To(Equal([]network.LeftOutSource{
				{Label: "HUB-X47", Group: network.SourceGroupHubs, From: "HUB-X47"},
				{Label: "HUB-X48", Group: network.SourceGroupHubs, From: "HUB-X48"},
				{Label: "HUB-X49", Group: network.SourceGroupHubs, From: "HUB-X49"},
				{Label: "HUB-X50", Group: network.SourceGroupHubs, From: "HUB-X50"},
			}))
		})
	})

	When("a role is among the sources left out", func() {
		It("names it as role:<name>, the form --from reads, not by its bare label", func() {
			w := perHub()
			cfg := network.DefaultConfig()
			cfg.Custom = map[string]*network.Selector{}
			for i := 0; i <= network.MaxSourceMatrices; i++ {
				cfg.Custom[fmt.Sprintf("lane%02d", i)] = &network.Selector{Facilities: []string{"HUB-02"}}
			}
			v := network.New(&w.s).View(cfg, network.ViewOptions{})

			Expect(v.SourcesOmitted).To(Equal([]network.LeftOutSource{
				{Label: "lane50", Group: network.SourceGroupRoles, From: "role:lane50"},
				{Label: "HUB-01", Group: network.SourceGroupHubs, From: "HUB-01"},
				{Label: "HUB-02", Group: network.SourceGroupHubs, From: "HUB-02"},
			}))
		})
	})

	It("leaves --from empty for a hub whose id --from would read as a selector, rather than name another source", func() {
		w := perHub().hub("REGION=EU")
		w.edge("hx", "REGION=EU", network.Target{Type: network.TypeManaged})
		v := network.New(&w.s).View(network.DefaultConfig(), network.ViewOptions{})

		Expect(sourceMatrix(v, "hub:REGION=EU").From).To(BeEmpty())
		Expect(sourceMatrix(v, "hub:HUB-01").From).To(Equal("HUB-01"))
	})

	It("names at most MaxSourceMissing stores in a per-source cell, the first by label, and counts the rest", func() {
		w := newWorld().hub("HUB-01").hub("HUB-02").stores("PAR", "FR", network.MaxSourceMissing+5).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
			edge("h2", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("PAR-01")})
		cfg := network.DefaultConfig()
		cfg.Hub = &network.Selector{Facilities: []string{"HUB-01", "HUB-02"}}
		v := network.New(&w.s).View(cfg, network.ViewOptions{})
		c := sourceMatrix(v, "hub:HUB-02").Cells[0][0]

		Expect(c.Have).To(Equal(1))
		Expect(c.Missing).To(HaveLen(network.MaxSourceMissing))
		Expect(c.Missing[0]).To(Equal("PAR-02"))
		Expect(c.More).To(Equal(4))
	})

	When("the snapshot's scope left a source's connections unread", func() {
		It("draws no matrix for it and says so", func() {
			w := perHub()
			w.s.Scope = network.ScopeManaged
			v := network.New(&w.s).View(laneConfig(), network.ViewOptions{})

			Expect(sourcesOf(v)).To(Equal([]string{"kind:hub", "hub:HUB-01", "hub:HUB-02"}))
			Expect(v.SourcesUnread).To(Equal([]network.LeftOutSource{
				{Label: "xd", Group: network.SourceGroupRoles, From: "role:xd"},
				{Label: "bulky-lane, any-supplier", Group: network.SourceGroupExpectations, From: "SUP-01"},
			}))
		})
	})

	It("explains the stores a per-source cell lists, though no finding and no kind's cell names them", func() {
		w := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 11).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
			edge("h2", "HUB-02", except(network.TypeManaged, "BER-09", "BER-10", "BER-11"))
		v := w.view()

		Expect(v.Findings).To(BeEmpty())
		Expect(v.Neighbourhoods).To(HaveLen(3))
		Expect(v.Neighbourhoods).To(HaveKey("BER-09"))
	})
})

func indexOfPeer(v network.View, key string) int {
	GinkgoHelper()
	for i, p := range v.Peers {
		if p.Key == key {
			return i
		}
	}
	Fail("no peer group " + key)
	return -1
}

func indexOfProfile(v network.View, name string) int {
	GinkgoHelper()
	for i, p := range v.Profiles {
		if p.Name == name {
			return i
		}
	}
	Fail("no profile " + name)
	return -1
}
