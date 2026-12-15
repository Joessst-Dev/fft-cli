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
	fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 3).stores("VIE", "AT", 2).
		edge("h1-restock", "HUB-01", except(network.TypeManaged, "VIE-02"), in(network.ContextTag, "restock")).
		edge("h1-express-1", "HUB-01", to(id("BER-01")), in(network.ContextTag, "express")).
		edge("h1-express-2", "HUB-01", to(id("BER-02")), in(network.ContextTag, "express")).
		edge("h1-vie-2", "HUB-01", to(id("VIE-02"))).
		edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})
	timed := map[string]network.Transit{
		"h1-restock": {Min: 1, Max: 1}, "h1-express-1": {Min: 1, Max: 1},
		"h1-express-2": {Min: 2, Max: 2}, "h2": {Min: 3, Max: 4},
	}
	for edgeIndex := range fixture.s.Edges {
		if transit, ok := timed[fixture.s.Edges[edgeIndex].ID]; ok {
			fixture.s.Edges[edgeIndex].Transit = &transit
		}
	}
	return fixture
}

// coverageConfig pins the hubs and declares the two kinds of order, named.
func coverageConfig() network.Config {
	config := network.DefaultConfig()
	config.Hub = &network.Selector{Facilities: []string{"HUB-01", "HUB-02"}}
	restock, express := profile("restock"), profile("express")
	restock.Alias, express.Alias = "restock", "express"
	config.Declared = []network.Profile{restock, express}
	return config
}

func fromHubs() network.ConnectionEnd { return network.ConnectionEnd{Role: "hub"} }

// measure runs a query and fails the spec when it is refused.
func measure(fixture *world, config network.Config, query network.CoverageQuery) network.CoverageTable {
	GinkgoHelper()
	table, err := network.New(&fixture.s).MeasureCoverage(config, query)
	Expect(err).NotTo(HaveOccurred())
	return table
}

// rowOf finds the row of one source, group and profile.
func rowOf(table network.CoverageTable, source, group, profile string) network.CoverageRow {
	GinkgoHelper()
	for _, row := range table.Rows {
		if row.Source == source && row.Group == group && row.Profile == profile {
			return row
		}
	}
	Fail(fmt.Sprintf("no row for %s, %s, %s in %d rows", source, group, profile, len(table.Rows)))
	return network.CoverageRow{}
}

func days(value float64) *float64 { return &value }

var _ = Describe("Network.MeasureCoverage", func() {
	It("counts the stores of each group a source reaches, per profile", func() {
		// when
		table := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()})

		// then
		Expect(table.Sources).To(Equal([]string{"HUB-01", "HUB-02"}))
		Expect(table.Rows).To(HaveLen(2 * 2 * 2))

		// Every row is the source's, the group's and the profile's, in that order.
		Expect(table.Rows[0]).To(HaveField("Source", "HUB-01"))
		Expect(table.Rows[0]).To(HaveField("Group", "DE"), "the largest group first")
		Expect(table.Rows[0]).To(HaveField("Profile", "orderType=restock"))
		Expect(table.Rows[0]).To(HaveField("Name", "restock"))

		counts := func(source, group, profile string) string {
			row := rowOf(table, source, group, profile)
			return fmt.Sprintf("%d/%d", row.Reached, row.Size)
		}
		Expect(counts("HUB-01", "DE", "orderType=restock")).To(Equal("3/3"))
		Expect(counts("HUB-01", "AT", "orderType=restock")).To(Equal("2/2"))
		Expect(counts("HUB-01", "DE", "orderType=express")).To(Equal("2/3"))
		Expect(counts("HUB-01", "AT", "orderType=express")).To(Equal("1/2"))
		Expect(counts("HUB-02", "DE", "orderType=express")).To(Equal("3/3"))
		Expect(counts("HUB-02", "AT", "orderType=restock")).To(Equal("2/2"))
	})

	It("gives the smallest and largest transit ceiling among the reached stores", func() {
		// when
		table := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()})

		// then
		Expect(rowOf(table, "HUB-01", "DE", "orderType=express").Transit).To(Equal(&network.Transit{Min: 1, Max: 2}))
		Expect(rowOf(table, "HUB-01", "DE", "orderType=restock").Transit).To(Equal(&network.Transit{Min: 1, Max: 1}))
		// A transit time is the longest one the connection declares, which is what
		// maxTransitDays compares: a 3-to-4-day connection is a 4-day one.
		Expect(rowOf(table, "HUB-02", "DE", "orderType=restock").Transit).To(Equal(&network.Transit{Min: 4, Max: 4}))
	})

	It("counts a store reached only through a connection without transit as untimed", func() {
		// when
		table := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()})

		// then
		// VIE-01 is a day away for restock, VIE-02 is reached with no transit time.
		restock := rowOf(table, "HUB-01", "AT", "orderType=restock")
		Expect(restock.Reached).To(Equal(2))
		Expect(restock.Untimed).To(Equal(1))
		Expect(restock.Transit).To(Equal(&network.Transit{Min: 1, Max: 1}))

		// For express, the only store reached is that one: there is no transit.
		express := rowOf(table, "HUB-01", "AT", "orderType=express")
		Expect(express.Reached).To(Equal(1))
		Expect(express.Untimed).To(Equal(1))
		Expect(express.Transit).To(BeNil())

		Expect(rowOf(table, "HUB-01", "DE", "orderType=restock").Untimed).To(BeZero())
	})

	It("leaves the source out of its own group", func() {
		// given
		fixture := coverageWorld()
		fixture.edge("st", "BER-01", to(id("BER-02")))

		// when
		table := measure(fixture, coverageConfig(), network.CoverageQuery{From: network.ConnectionEnd{Facilities: []string{"BER-01"}}})

		// then
		row := rowOf(table, "BER-01", "DE", "orderType=restock")
		Expect(row.Size).To(Equal(2), "BER-02 and BER-03")
		Expect(row.Reached).To(Equal(1), "BER-02")
	})

	It("names the missing stores only when asked", func() {
		// given
		fixture, config := coverageWorld(), coverageConfig()

		Expect(rowOf(measure(fixture, config, network.CoverageQuery{From: fromHubs()}), "HUB-01", "DE", "orderType=express").Missing).
			To(BeEmpty())

		// when
		table := measure(fixture, config, network.CoverageQuery{From: fromHubs(), Missing: true})

		// then
		Expect(rowOf(table, "HUB-01", "DE", "orderType=express").Missing).To(Equal([]string{"BER-03"}))
		Expect(rowOf(table, "HUB-01", "AT", "orderType=express").Missing).To(Equal([]string{"VIE-01"}))
		Expect(rowOf(table, "HUB-01", "DE", "orderType=restock").Missing).To(BeEmpty())
	})

	It("lists every store as missing for a source with no connection", func() {
		// given
		fixture := coverageWorld()
		fixture.hub("HUB-03")
		config := coverageConfig()
		config.Hub.Facilities = append(config.Hub.Facilities, "HUB-03")

		// when
		table := measure(fixture, config, network.CoverageQuery{From: fromHubs(), Missing: true})

		// then
		row := rowOf(table, "HUB-03", "DE", "orderType=restock")
		Expect(row).To(HaveField("Reached", 0))
		Expect(row).To(HaveField("Size", 3))
		Expect(row.Missing).To(Equal([]string{"BER-01", "BER-02", "BER-03"}))
		Expect(row.Transit).To(BeNil())
	})

	Describe("--max-transit-days", func() {
		DescribeTable("counts only connections that arrive in time",
			func(maxDays float64, group, profile string, reached int, transit *network.Transit) {
				// when
				table := measure(coverageWorld(), coverageConfig(),
					network.CoverageQuery{From: fromHubs(), MaxTransitDays: &maxDays})

				// then
				row := rowOf(table, "HUB-01", group, profile)
				Expect(row.Reached).To(Equal(reached))
				Expect(row.Transit).To(Equal(transit))
				Expect(row.Untimed).To(BeZero(), "a connection without a transit time never arrives in time")
			},
			Entry("one day, express to Germany", 1.0, "DE", "orderType=express", 1, &network.Transit{Min: 1, Max: 1}),
			Entry("two days, express to Germany", 2.0, "DE", "orderType=express", 2, &network.Transit{Min: 1, Max: 2}),
			Entry("one day, express to Austria", 1.0, "AT", "orderType=express", 0, nil),
			Entry("one day, restock to Austria", 1.0, "AT", "orderType=restock", 1, &network.Transit{Min: 1, Max: 1}),
		)
	})

	When("--profiles narrows the profiles", func() {
		It("evaluates only the matching ones", func() {
			// when
			table := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{
				From: fromHubs(), Profiles: []network.ProfileMatcher{tagged("orderType", "express")}})

			// then
			Expect(table.Profiles).To(HaveLen(1))
			Expect(table.Rows).To(HaveLen(2 * 2))
			for _, row := range table.Rows {
				Expect(row.Profile).To(Equal("orderType=express"))
			}
		})

		It("refuses a matcher that matches none, naming the profiles there are", func() {
			// when
			_, err := network.New(&coverageWorld().s).MeasureCoverage(coverageConfig(), network.CoverageQuery{
				From: fromHubs(), Profiles: []network.ProfileMatcher{tagged("orderType", "bulky")}})

			// then
			Expect(errors.Is(err, network.ErrBadQuery)).To(BeTrue())
			Expect(err).To(MatchError(ContainSubstring("orderType=restock; orderType=express")))
		})
	})

	Describe("--for", func() {
		It("counts only the facilities the query is about", func() {
			// when
			table := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs(),
				For: network.ExpectFor{Role: "store", Where: map[string]string{"address.country": "AT"}}})

			// then
			Expect(table.Groups).To(HaveLen(1))
			Expect(table.Groups[0].Key).To(Equal("AT"))
		})

		It("groups by the field asked for", func() {
			// given
			fixture := coverageWorld()
			fixture.s.Facilities[2].PostalCode = "10115"

			// when
			table := measure(fixture, coverageConfig(), network.CoverageQuery{From: fromHubs(), By: "address.postalCode"})

			// then
			keys := []string{}
			for _, group := range table.Groups {
				keys = append(keys, fmt.Sprintf("%s:%d", group.Key, group.Size))
			}
			Expect(keys).To(Equal([]string{"(none):4", "10115:1"}))
		})
	})

	Context("a selector that picks an offline facility", func() {
		It("lists it as offline and gives it no rows", func() {
			// given
			fixture := coverageWorld().facility("OLD-01", network.TypeManaged, "OFFLINE", "DE")

			// when
			table := measure(fixture, coverageConfig(), network.CoverageQuery{
				From: network.ConnectionEnd{Facilities: []string{"HUB-01", "OLD-01"}}})

			// then
			Expect(table.Sources).To(Equal([]string{"HUB-01"}))
			Expect(table.Offline).To(Equal([]string{"OLD-01"}))
			for _, row := range table.Rows {
				Expect(row.Source).To(Equal("HUB-01"))
			}
		})
	})

	Context("a scoped snapshot", func() {
		It("drops sources whose connections were not read, and says why", func() {
			// given
			fixture := coverageWorld().supplier("SUP-01")
			fixture.s.Scope = network.ScopeManaged

			// when
			table := measure(fixture, coverageConfig(), network.CoverageQuery{
				From: network.ConnectionEnd{Facilities: []string{"HUB-01", "SUP-01"}}})

			// then
			Expect(table.Sources).To(Equal([]string{"HUB-01"}))
			Expect(table.Unread).To(And(ContainSubstring("--scope managed"), ContainSubstring("1 supplier")))
		})

		It("says nothing on a complete snapshot", func() {
			// when
			table := measure(coverageWorld(), coverageConfig(), network.CoverageQuery{From: fromHubs()})

			// then
			Expect(table.Unread).To(BeEmpty())
		})
	})

	It("groups the stores as InferPeers does", func() {
		// given
		fixture, config := coverageWorld(), coverageConfig()
		fixture.facility("NOV-01", network.TypeManaged, network.StatusOnline, "")
		fixture.stores("PAR", "FR", 3)
		graph := network.New(&fixture.s)

		// when / then
		for _, by := range []string{"", "address.postalCode"} {
			copied := config
			copied.PeerBy = by
			table, err := graph.MeasureCoverage(config, network.CoverageQuery{From: fromHubs(), By: by})
			Expect(err).NotTo(HaveOccurred())

			peers := graph.InferPeers(copied, table.Roles)
			Expect(table.Groups).To(HaveLen(len(peers)))
			for i, group := range peers {
				Expect(table.Groups[i].Key).To(Equal(group.Key))
				Expect(table.Groups[i].Size).To(Equal(group.Size))
			}
		}
	})

	It("takes the peer field from the config when the query names none", func() {
		// given
		config := coverageConfig()
		config.PeerBy = "address.postalCode"

		// when
		table := measure(coverageWorld(), config, network.CoverageQuery{From: fromHubs()})

		// then
		Expect(table.By).To(Equal("address.postalCode"))
	})

	It("makes a row's key out of its source, group and profile", func() {
		// given
		row := network.CoverageRow{Source: "HUB-01", Group: "DE", Profile: "orderType=restock", Reached: 3}
		unreached := network.CoverageRow{Source: "HUB-01", Group: "DE", Profile: "orderType=restock"}

		// when
		key := row.Key()
		unreachedKey := unreached.Key()

		// then
		Expect(key).To(Equal("HUB-01\x00DE\x00orderType=restock"))
		Expect(unreachedKey).To(Equal(key))
	})

	DescribeTable("refuses a query it cannot run",
		func(query network.CoverageQuery, message string) {
			// when
			_, err := network.New(&coverageWorld().s).MeasureCoverage(coverageConfig(), query)

			// then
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
			// given
			fixture, config := coverageWorld(), coverageConfig()
			graph := network.New(&fixture.s)

			// when
			table, err := graph.MeasureCoverage(config, network.CoverageQuery{From: fromHubs(), MaxTransitDays: maxDays, Missing: true})
			// The expectation each row stands in for can only be written from the row.
			expected := make([][]network.Finding, len(table.Rows))
			for i, row := range table.Rows {
				_, value, _ := strings.Cut(row.Profile, "=")
				check := config
				check.Rules = []string{network.RuleExpect}
				check.Expect = []network.Expectation{{
					Name:     "equivalent",
					For:      network.ExpectFor{Role: "store", Where: map[string]string{"address.country": row.Group}},
					Profiles: []network.ProfileMatcher{tagged("orderType", value)},
					ReachableFrom: &network.ExpectFrom{Facilities: []string{row.Source}, AtLeast: 1,
						MaxTransitDays: maxDays},
				}}
				expected[i] = graph.Check(check).Findings
			}

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(table.Rows).NotTo(BeEmpty())

			for i, row := range table.Rows {
				findings := expected[i]
				subjects := []string{}
				for _, issue := range findings {
					subjects = append(subjects, issue.Subject)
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
		// given
		fixture, config := coverageWorld(), coverageConfig()
		fixture.edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
		graph := network.New(&fixture.s)
		from := network.ConnectionEnd{Facilities: []string{"BER-01"}}
		restock := []network.ProfileMatcher{tagged("orderType", "restock")}
		check := config
		check.Rules = []string{network.RuleExpect}
		check.Expect = []network.Expectation{{
			Name:          "equivalent",
			For:           network.ExpectFor{Role: "store", Where: map[string]string{"address.country": "DE"}},
			Profiles:      restock,
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"BER-01"}, AtLeast: 1},
		}}

		// when
		// The expectation reads the same graph after the table, as base had it: that
		// also proves MeasureCoverage leaves the network intact for whoever is next.
		table, err := graph.MeasureCoverage(config, network.CoverageQuery{From: from, Profiles: restock, Missing: true})
		subjects := []string{}
		for _, issue := range graph.Check(check).Findings {
			subjects = append(subjects, issue.Subject)
		}

		// then
		Expect(err).NotTo(HaveOccurred())
		row := rowOf(table, "BER-01", "DE", "orderType=restock")
		Expect(row.Size).To(Equal(2), "BER-02 and BER-03: the source is not counted")
		Expect(row.Reached).To(Equal(1))
		Expect(row.Missing).To(Equal([]string{"BER-03"}))
		Expect(subjects).To(ConsistOf("BER-01", "BER-03"), "the expectation also reports the source itself")
		Expect(row.Size - row.Reached).To(Equal(len(subjects) - 1))
	})
})
