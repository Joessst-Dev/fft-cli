package network_test

import (
	"errors"
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// coverageWorld is two hubs over three German and two Austrian stores, for two
// kinds of order. What each hub reaches is written out below, because every
// number a spec asserts follows from it:
//
//	HUB-01, restock: every store but VIE-02 in a day; VIE-02, with no transit time
//	HUB-01, express: BER-01 in a day, BER-02 in two; VIE-02, with no transit time
//	HUB-02, either:  every store in four days
func coverageWorld() *world {
	w := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 3).stores("VIE", "AT", 2).
		edge("h1-restock", "HUB-01", except(network.TypeManaged, "VIE-02"), in(network.ContextTag, "restock")).
		edge("h1-express-1", "HUB-01", to(id("BER-01")), in(network.ContextTag, "express")).
		edge("h1-express-2", "HUB-01", to(id("BER-02")), in(network.ContextTag, "express")).
		edge("h1-vie-2", "HUB-01", to(id("VIE-02"))).
		edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})
	timed := map[string]network.Transit{
		"h1-restock": {Min: 1, Max: 1}, "h1-express-1": {Min: 1, Max: 1},
		"h1-express-2": {Min: 2, Max: 2}, "h2": {Min: 3, Max: 4},
	}
	for k := range w.s.Edges {
		if t, ok := timed[w.s.Edges[k].ID]; ok {
			w.s.Edges[k].Transit = &t
		}
	}
	return w
}

// coverageConfig pins the hubs and declares the two kinds of order, named.
func coverageConfig() network.Config {
	cfg := network.DefaultConfig()
	cfg.Hub = &network.Selector{Facilities: []string{"HUB-01", "HUB-02"}}
	restock, express := profile("restock"), profile("express")
	restock.Alias, express.Alias = "restock", "express"
	cfg.Declared = []network.Profile{restock, express}
	return cfg
}

func fromHubs() network.ConnectionEnd { return network.ConnectionEnd{Role: "hub"} }

// measure runs a query and fails the spec when it is refused.
func measure(w *world, cfg network.Config, q network.CoverageQuery) network.CoverageTable {
	GinkgoHelper()
	t, err := network.New(&w.s).MeasureCoverage(cfg, q)
	Expect(err).NotTo(HaveOccurred())
	return t
}

// rowOf finds the row of one source, group and profile.
func rowOf(t network.CoverageTable, source, group, profile string) network.CoverageRow {
	GinkgoHelper()
	for _, r := range t.Rows {
		if r.Source == source && r.Group == group && r.Profile == profile {
			return r
		}
	}
	Fail(fmt.Sprintf("no row for %s, %s, %s in %d rows", source, group, profile, len(t.Rows)))
	return network.CoverageRow{}
}

func days(d float64) *float64 { return &d }

var _ = Describe("Network.MeasureCoverage", func() {
	It("counts the stores of each group a source reaches, per profile", func() {
		t := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()})

		Expect(t.Sources).To(Equal([]string{"HUB-01", "HUB-02"}))
		Expect(t.Rows).To(HaveLen(2 * 2 * 2))

		// Every row is the source's, the group's and the profile's, in that order.
		Expect(t.Rows[0]).To(HaveField("Source", "HUB-01"))
		Expect(t.Rows[0]).To(HaveField("Group", "DE"), "the largest group first")
		Expect(t.Rows[0]).To(HaveField("Profile", "orderType=restock"))
		Expect(t.Rows[0]).To(HaveField("Name", "restock"))

		counts := func(source, group, profile string) string {
			r := rowOf(t, source, group, profile)
			return fmt.Sprintf("%d/%d", r.Reached, r.Size)
		}
		Expect(counts("HUB-01", "DE", "orderType=restock")).To(Equal("3/3"))
		Expect(counts("HUB-01", "AT", "orderType=restock")).To(Equal("2/2"))
		Expect(counts("HUB-01", "DE", "orderType=express")).To(Equal("2/3"))
		Expect(counts("HUB-01", "AT", "orderType=express")).To(Equal("1/2"))
		Expect(counts("HUB-02", "DE", "orderType=express")).To(Equal("3/3"))
		Expect(counts("HUB-02", "AT", "orderType=restock")).To(Equal("2/2"))
	})

	It("gives the smallest and largest transit ceiling among the reached stores", func() {
		t := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()})

		Expect(rowOf(t, "HUB-01", "DE", "orderType=express").Transit).To(Equal(&network.Transit{Min: 1, Max: 2}))
		Expect(rowOf(t, "HUB-01", "DE", "orderType=restock").Transit).To(Equal(&network.Transit{Min: 1, Max: 1}))
		// A transit time is the longest one the connection declares, which is what
		// maxTransitDays compares: a 3-to-4-day connection is a 4-day one.
		Expect(rowOf(t, "HUB-02", "DE", "orderType=restock").Transit).To(Equal(&network.Transit{Min: 4, Max: 4}))
	})

	It("counts a store reached only through a connection without transit as untimed", func() {
		t := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()})

		// VIE-01 is a day away for restock, VIE-02 is reached with no transit time.
		restock := rowOf(t, "HUB-01", "AT", "orderType=restock")
		Expect(restock.Reached).To(Equal(2))
		Expect(restock.Untimed).To(Equal(1))
		Expect(restock.Transit).To(Equal(&network.Transit{Min: 1, Max: 1}))

		// For express, the only store reached is that one: there is no transit.
		express := rowOf(t, "HUB-01", "AT", "orderType=express")
		Expect(express.Reached).To(Equal(1))
		Expect(express.Untimed).To(Equal(1))
		Expect(express.Transit).To(BeNil())

		Expect(rowOf(t, "HUB-01", "DE", "orderType=restock").Untimed).To(BeZero())
	})

	It("leaves the source out of its own group", func() {
		w := coverageWorld()
		w.edge("st", "BER-01", to(id("BER-02")))
		t := measure(w, coverageConfig(), network.CoverageQuery{From: network.ConnectionEnd{Facilities: []string{"BER-01"}}})

		r := rowOf(t, "BER-01", "DE", "orderType=restock")
		Expect(r.Size).To(Equal(2), "BER-02 and BER-03")
		Expect(r.Reached).To(Equal(1), "BER-02")
	})

	It("names the missing stores only when asked", func() {
		w, cfg := coverageWorld(), coverageConfig()

		Expect(rowOf(measure(w, cfg, network.CoverageQuery{From: fromHubs()}), "HUB-01", "DE", "orderType=express").Missing).
			To(BeEmpty())

		t := measure(w, cfg, network.CoverageQuery{From: fromHubs(), Missing: true})
		Expect(rowOf(t, "HUB-01", "DE", "orderType=express").Missing).To(Equal([]string{"BER-03"}))
		Expect(rowOf(t, "HUB-01", "AT", "orderType=express").Missing).To(Equal([]string{"VIE-01"}))
		Expect(rowOf(t, "HUB-01", "DE", "orderType=restock").Missing).To(BeEmpty())
	})

	It("lists every store as missing for a source with no connection", func() {
		w := coverageWorld()
		w.hub("HUB-03")
		cfg := coverageConfig()
		cfg.Hub.Facilities = append(cfg.Hub.Facilities, "HUB-03")

		t := measure(w, cfg, network.CoverageQuery{From: fromHubs(), Missing: true})

		r := rowOf(t, "HUB-03", "DE", "orderType=restock")
		Expect(r).To(HaveField("Reached", 0))
		Expect(r).To(HaveField("Size", 3))
		Expect(r.Missing).To(Equal([]string{"BER-01", "BER-02", "BER-03"}))
		Expect(r.Transit).To(BeNil())
	})

	Describe("--max-transit-days", func() {
		DescribeTable("counts only connections that arrive in time",
			func(d float64, group, profile string, reached int, transit *network.Transit) {
				t := measure(coverageWorld(), coverageConfig(),
					network.CoverageQuery{From: fromHubs(), MaxTransitDays: &d})

				r := rowOf(t, "HUB-01", group, profile)
				Expect(r.Reached).To(Equal(reached))
				Expect(r.Transit).To(Equal(transit))
				Expect(r.Untimed).To(BeZero(), "a connection without a transit time never arrives in time")
			},
			Entry("one day, express to Germany", 1.0, "DE", "orderType=express", 1, &network.Transit{Min: 1, Max: 1}),
			Entry("two days, express to Germany", 2.0, "DE", "orderType=express", 2, &network.Transit{Min: 1, Max: 2}),
			Entry("one day, express to Austria", 1.0, "AT", "orderType=express", 0, nil),
			Entry("one day, restock to Austria", 1.0, "AT", "orderType=restock", 1, &network.Transit{Min: 1, Max: 1}),
		)
	})

	When("--profiles narrows the profiles", func() {
		It("evaluates only the matching ones", func() {
			t := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{
				From: fromHubs(), Profiles: []network.ProfileMatcher{tagged("orderType", "express")}})

			Expect(t.Profiles).To(HaveLen(1))
			Expect(t.Rows).To(HaveLen(2 * 2))
			for _, r := range t.Rows {
				Expect(r.Profile).To(Equal("orderType=express"))
			}
		})

		It("refuses a matcher that matches none, naming the profiles there are", func() {
			_, err := network.New(&coverageWorld().s).MeasureCoverage(coverageConfig(), network.CoverageQuery{
				From: fromHubs(), Profiles: []network.ProfileMatcher{tagged("orderType", "bulky")}})

			Expect(errors.Is(err, network.ErrBadQuery)).To(BeTrue())
			Expect(err).To(MatchError(ContainSubstring("orderType=restock; orderType=express")))
		})
	})

	Describe("--for", func() {
		It("counts only the facilities the query is about", func() {
			t := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs(),
				For: network.ExpectFor{Role: "store", Where: map[string]string{"address.country": "AT"}}})

			Expect(t.Groups).To(HaveLen(1))
			Expect(t.Groups[0].Key).To(Equal("AT"))
		})

		It("groups by the field asked for", func() {
			w := coverageWorld()
			w.s.Facilities[2].PostalCode = "10115"
			t := measure(w, coverageConfig(), network.CoverageQuery{From: fromHubs(), By: "address.postalCode"})

			keys := []string{}
			for _, g := range t.Groups {
				keys = append(keys, fmt.Sprintf("%s:%d", g.Key, g.Size))
			}
			Expect(keys).To(Equal([]string{"(none):4", "10115:1"}))
		})
	})

	Context("a selector that picks an offline facility", func() {
		It("lists it as offline and gives it no rows", func() {
			w := coverageWorld().facility("OLD-01", network.TypeManaged, "OFFLINE", "DE")

			t := measure(w, coverageConfig(), network.CoverageQuery{
				From: network.ConnectionEnd{Facilities: []string{"HUB-01", "OLD-01"}}})

			Expect(t.Sources).To(Equal([]string{"HUB-01"}))
			Expect(t.Offline).To(Equal([]string{"OLD-01"}))
			for _, r := range t.Rows {
				Expect(r.Source).To(Equal("HUB-01"))
			}
		})
	})

	Context("a scoped snapshot", func() {
		It("drops sources whose connections were not read, and says why", func() {
			w := coverageWorld().supplier("SUP-01")
			w.s.Scope = network.ScopeManaged

			t := measure(w, coverageConfig(), network.CoverageQuery{
				From: network.ConnectionEnd{Facilities: []string{"HUB-01", "SUP-01"}}})

			Expect(t.Sources).To(Equal([]string{"HUB-01"}))
			Expect(t.Unread).To(And(ContainSubstring("--scope managed"), ContainSubstring("1 supplier")))
		})

		It("says nothing on a complete snapshot", func() {
			Expect(measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()}).Unread).To(BeEmpty())
		})
	})

	It("groups the stores as InferPeers does", func() {
		w, cfg := coverageWorld(), coverageConfig()
		w.facility("NOV-01", network.TypeManaged, network.StatusOnline, "")
		w.stores("PAR", "FR", 3)
		n := network.New(&w.s)

		for _, by := range []string{"", "address.postalCode"} {
			c := cfg
			c.PeerBy = by
			table, err := n.MeasureCoverage(cfg, network.CoverageQuery{From: fromHubs(), By: by})
			Expect(err).NotTo(HaveOccurred())

			peers := n.InferPeers(c, table.Roles)
			Expect(table.Groups).To(HaveLen(len(peers)))
			for i, g := range peers {
				Expect(table.Groups[i].Key).To(Equal(g.Key))
				Expect(table.Groups[i].Size).To(Equal(g.Size))
			}
		}
	})

	It("takes the peer field from the config when the query names none", func() {
		cfg := coverageConfig()
		cfg.PeerBy = "address.postalCode"

		Expect(measure(coverageWorld(), cfg, network.CoverageQuery{From: fromHubs()}).By).To(Equal("address.postalCode"))
	})

	It("makes a row's key out of its source, group and profile", func() {
		r := network.CoverageRow{Source: "HUB-01", Group: "DE", Profile: "orderType=restock", Reached: 3}

		Expect(r.Key()).To(Equal("HUB-01\x00DE\x00orderType=restock"))
		Expect(network.CoverageRow{Source: "HUB-01", Group: "DE", Profile: "orderType=restock"}.Key()).To(Equal(r.Key()))
	})

	DescribeTable("refuses a query it cannot run",
		func(q network.CoverageQuery, message string) {
			_, err := network.New(&coverageWorld().s).MeasureCoverage(coverageConfig(), q)

			Expect(errors.Is(err, network.ErrBadQuery)).To(BeTrue(), "%v", err)
			Expect(err).To(MatchError(ContainSubstring(message)))
		},
		Entry("a role mixed with a selector",
			network.CoverageQuery{From: network.ConnectionEnd{Role: "hub", Facilities: []string{"HUB-01"}}}, "not both"),
		Entry("no sources", network.CoverageQuery{}, "name the sources"),
		Entry("an empty facility list",
			network.CoverageQuery{From: network.ConnectionEnd{Facilities: []string{}}}, "empty"),
		Entry("an undefined source role",
			network.CoverageQuery{From: network.ConnectionEnd{Role: "depot"}}, `"depot" is neither a built-in role`),
		Entry("an undefined target role",
			network.CoverageQuery{From: fromHubs(), For: network.ExpectFor{Role: "depot"}}, "fft-network.yaml"),
		Entry("a grouping by group", network.CoverageQuery{From: fromHubs(), By: "group"}, `by "group"`),
		Entry("a grouping by an unknown field", network.CoverageQuery{From: fromHubs(), By: "address.city"}, "address.city"),
		Entry("an unknown source field",
			network.CoverageQuery{From: network.ConnectionEnd{Where: map[string]string{"city": "Berlin"}}}, `unknown field "city"`),
		Entry("an unknown target field",
			network.CoverageQuery{From: fromHubs(), For: network.ExpectFor{Where: map[string]string{"city": "Berlin"}}}, `unknown field "city"`),
		Entry("an unknown source type",
			network.CoverageQuery{From: network.ConnectionEnd{Type: "WAREHOUSE"}}, "WAREHOUSE"),
	)

	// The acceptance criterion: a row is what the expectation that says the same
	// would report, so a table can stand in for writing the expectations.
	DescribeTable("agrees with the equivalent reachableFrom expectation",
		func(maxDays *float64) {
			w, cfg := coverageWorld(), coverageConfig()
			n := network.New(&w.s)
			table, err := n.MeasureCoverage(cfg, network.CoverageQuery{From: fromHubs(), MaxTransitDays: maxDays, Missing: true})
			Expect(err).NotTo(HaveOccurred())
			Expect(table.Rows).NotTo(BeEmpty())

			for _, row := range table.Rows {
				_, value, _ := strings.Cut(row.Profile, "=")
				check := cfg
				check.Rules = []string{network.RuleExpect}
				check.Expect = []network.Expectation{{
					Name:     "equivalent",
					For:      network.ExpectFor{Role: "store", Where: map[string]string{"address.country": row.Group}},
					Profiles: []network.ProfileMatcher{tagged("orderType", value)},
					ReachableFrom: &network.ExpectFrom{Facilities: []string{row.Source}, AtLeast: 1,
						MaxTransitDays: maxDays},
				}}

				findings := n.Check(check).Findings
				subjects := []string{}
				for _, f := range findings {
					subjects = append(subjects, f.Subject)
				}

				Expect(row.Size-row.Reached).To(Equal(len(findings)), "%s", row.Key())
				if len(subjects) == 0 {
					Expect(row.Missing).To(BeEmpty(), "%s", row.Key())
				} else {
					Expect(row.Missing).To(ConsistOf(subjects), "%s", row.Key())
				}
			}
		},
		Entry("without a transit limit", nil),
		Entry("within one day", days(1)),
		Entry("within two days", days(2)),
	)

	// The one place a row and the expectation part: the expectation reports a
	// source that is itself in the group as a target nothing else reaches, the row
	// leaves it out of the count. The stores supplying stores case hits it on every
	// row, so the difference is pinned rather than left to the documentation.
	It("leaves a source out of the group it is in, where the equivalent expectation reports it", func() {
		w, cfg := coverageWorld(), coverageConfig()
		w.edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
		n := network.New(&w.s)
		from := network.ConnectionEnd{Facilities: []string{"BER-01"}}
		restock := []network.ProfileMatcher{tagged("orderType", "restock")}

		table, err := n.MeasureCoverage(cfg, network.CoverageQuery{From: from, Profiles: restock, Missing: true})
		Expect(err).NotTo(HaveOccurred())
		row := rowOf(table, "BER-01", "DE", "orderType=restock")

		check := cfg
		check.Rules = []string{network.RuleExpect}
		check.Expect = []network.Expectation{{
			Name:          "equivalent",
			For:           network.ExpectFor{Role: "store", Where: map[string]string{"address.country": "DE"}},
			Profiles:      restock,
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"BER-01"}, AtLeast: 1},
		}}
		subjects := []string{}
		for _, f := range n.Check(check).Findings {
			subjects = append(subjects, f.Subject)
		}

		Expect(row.Size).To(Equal(2), "BER-02 and BER-03: the source is not counted")
		Expect(row.Reached).To(Equal(1))
		Expect(row.Missing).To(Equal([]string{"BER-03"}))
		Expect(subjects).To(ConsistOf("BER-01", "BER-03"), "the expectation also reports the source itself")
		Expect(row.Size - row.Reached).To(Equal(len(subjects) - 1))
	})
})
