package network_test

import (
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

var _ = Describe("a check on a snapshot of scope managed", func() {
	// scoped is the specs' network as --scope managed reads it: the supplier is
	// a facility in it, and its connections are not.
	scoped := func(specs ...spec) *network.Snapshot {
		captured := snapshot(specs...)
		captured.Scope = network.ScopeManaged
		return captured
	}
	// The hub reaches BER-01 and not BER-02: on a complete snapshot, BER-02 has
	// no source.
	hubToBer1 := spec{target: to(ber1ID)}

	skippedRules := func(report network.Report) []string {
		out := []string{}
		for _, skipped := range report.Skipped {
			out = append(out, skipped.Rule)
		}
		return out
	}
	rulesOf := func(findings []network.Finding) []string {
		out := []string{}
		for _, issue := range findings {
			out = append(out, issue.Rule)
		}
		return out
	}

	It("classifies every rule by what a scope does to it", func() {
		// when / then
		for _, id := range network.RuleIDs() {
			_, ok := network.RuleScope(id)
			Expect(ok).To(BeTrue(), "rule %s has no entry in ruleScope: decide what a scoped snapshot does to it", id)
		}
		Expect(network.RuleScopeLen()).To(Equal(len(network.RuleIDs())), "ruleScope names a rule that does not exist")
	})

	It("knows which facilities' connections it does not hold", func() {
		// given
		graph := network.New(scoped(hubToBer1))

		// when
		unread := graph.Unread()

		// then
		Expect(labels(graph, unread)).To(Equal([]string{"SUP-01"}))
	})

	When("the store reached by nobody may be reached by a supplier", func() {
		It("skips no-source instead of reporting the store", func() {
			// given
			full := network.New(snapshot(hubToBer1)).Check(network.DefaultConfig())
			Expect(rulesOf(full.Findings)).To(ContainElement(network.RuleNoSource),
				"the complete snapshot reports BER-02: the spec's premise")

			// when
			report := network.New(scoped(hubToBer1)).Check(network.DefaultConfig())

			// then
			Expect(rulesOf(report.Findings)).NotTo(ContainElement(network.RuleNoSource))
			Expect(report.Skipped).To(ContainElement(SatisfyAll(
				HaveField("Rule", network.RuleNoSource),
				HaveField("Partial", false),
				HaveField("Reason", ContainSubstring("--scope managed")))))
		})
	})

	It("skips supplier peer-coverage and keeps the hub's, with no supplier coverage line", func() {
		// when
		report := network.New(scoped(hubToBer1)).Check(network.DefaultConfig())

		// then
		Expect(skippedRules(report)).To(ContainElement(network.RulePeerCoverage + " (supplier)"))
		Expect(skippedRules(report)).NotTo(ContainElement(network.RulePeerCoverage + " (hub)"))
		for _, coverage := range report.Coverage {
			Expect(coverage.Kind).NotTo(Equal(network.KindSupplier))
		}
	})

	It("still finds a problem in a connection it read, and says what it did not read", func() {
		// given
		const gone = "00000000-0000-4000-8000-000000000000"

		// when
		report := network.New(scoped(spec{target: to(gone)})).Check(network.DefaultConfig())

		// then
		Expect(rulesOf(report.Findings)).To(ContainElement(network.RuleDanglingRef))
		Expect(report.Skipped).To(ContainElement(SatisfyAll(
			HaveField("Rule", network.RuleDanglingRef),
			HaveField("Partial", true),
			HaveField("Reason", ContainSubstring("supplier")))))
	})

	When("a role selector puts an unread supplier among the hubs", func() {
		// The hub peer group is then HUB-01's connections and not SUP-01's, which
		// the crawl never read: a share or a median over it is a guess. Peers are
		// grouped by source kind, so the rules skip the kind instead of judging it.
		mixedHubs := func() (*network.Network, network.Config) {
			fixture := newWorld().hub("HUB-01").supplier("SUP-01").stores("BER", "DE", 1)
			for _, edge := range numbered("p", 6) {
				fixture.edge(edge, "HUB-01", network.Target{Type: network.TypeCustomer}).cutoff(edge, cutoffMonday).
					cost(edge, 10, "EUR")
			}
			fixture.edge("odd", "HUB-01", network.Target{Type: network.TypeCustomer}).cost("odd", 1000, "EUR")
			fixture.s.Scope = network.ScopeManaged
			config := network.DefaultConfig()
			config.Rules = []string{network.RuleConnectionNoCutoff, network.RuleConnectionCostOutlier}
			config.Hub = &network.Selector{Facilities: []string{"HUB-01", "SUP-01"}}
			return network.New(&fixture.s), config
		}

		It("judges neither connection-no-cutoff nor connection-cost-outlier on that peer group, and says so", func() {
			// given
			graph, config := mixedHubs()

			// when
			report := graph.Check(config)

			// then
			Expect(report.Findings).To(BeEmpty())
			for _, rule := range []string{network.RuleConnectionNoCutoff, network.RuleConnectionCostOutlier} {
				Expect(report.Skipped).To(ContainElement(SatisfyAll(
					HaveField("Rule", rule+" (hub)"),
					HaveField("Partial", false),
					HaveField("Reason", ContainSubstring("did not read the connections of 1 supplier")))))
			}
		})

		It("judges them again once the unread supplier is not among the hubs", func() {
			// given
			graph, config := mixedHubs()
			config.Hub = nil

			// when
			full := graph.Check(config)

			// then
			Expect(rulesOf(full.Findings)).To(ConsistOf(network.RuleConnectionNoCutoff, network.RuleConnectionCostOutlier),
				"the spec's premise: HUB-01's connections are findings once its peer group is whole")
		})
	})

	DescribeTable("an expectation",
		func(from network.ExpectFrom, skipped bool) {
			// given
			config := network.DefaultConfig()
			config.Expect = []network.Expectation{{Name: "reached",
				For: network.ExpectFor{Role: string(network.KindStore)}, ReachableFrom: &from}}

			// when
			report := network.New(scoped(hubToBer1)).Check(config)

			// then
			if skipped {
				Expect(skippedRules(report)).To(ContainElement("reached"))
				Expect(rulesOf(report.Findings)).NotTo(ContainElement(network.RuleExpect))
			} else {
				Expect(skippedRules(report)).NotTo(ContainElement("reached"))
				Expect(rulesOf(report.Findings)).To(ContainElement(network.RuleExpect), "BER-02 is not reached by the hub")
			}
		},
		Entry("from the suppliers is skipped: their connections were not read",
			network.ExpectFrom{Role: string(network.KindSupplier), AtLeast: 1}, true),
		Entry("from a set naming a supplier is skipped",
			network.ExpectFrom{Facilities: []string{"HUB-01", "SUP-01"}, AtLeast: 1}, true),
		Entry("from the hubs is judged: every hub's connections were read",
			network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1}, false),
	)

	It("skips config-drift's verdict on a pinned hub whose connections it did not read", func() {
		// given
		config := network.DefaultConfig()
		config.FromFile = true
		config.Hub = &network.Selector{Facilities: []string{"HUB-01", "SUP-01"}}

		// when
		report := network.New(scoped(hubToBer1)).Check(config)

		// then
		for _, issue := range report.Findings {
			if issue.Rule == network.RuleConfigDrift {
				Expect(issue.Subject).NotTo(Equal("SUP-01"), "it reaches nobody only because it was not read")
			}
		}
		Expect(skippedRules(report)).To(ContainElement(network.RuleConfigDrift + " (pinned hubs)"))
	})

	DescribeTable("never lets a rule report clean on connections it did not read",
		func(id string) {
			// given
			effect, _ := network.RuleScope(id)
			config := network.DefaultConfig()
			config.Rules = []string{id}
			config.FromFile = true
			if id == network.RuleConfigDrift {
				// What config-drift cannot judge is a pinned hub it did not read.
				// Pinned everywhere else, SUP-01 would be a hub and no supplier.
				config.Hub = &network.Selector{Facilities: []string{"HUB-01", "SUP-01"}}
			}
			config.Expect = []network.Expectation{{Name: "from-suppliers",
				For:           network.ExpectFor{Role: string(network.KindStore)},
				ReachableFrom: &network.ExpectFrom{Role: string(network.KindSupplier), AtLeast: 1}}}

			// when
			report := network.New(scoped(hubToBer1)).Check(config)

			// then
			named := scopeSpecSkipsRule(report.Skipped, id)
			if effect == network.ScopeUnaffected {
				Expect(named).To(BeFalse(), "%s reads no connections, and has nothing to skip", id)
			} else {
				Expect(named).To(BeTrue(), "%s ran on a snapshot missing what it reads, and said nothing", id)
			}
		},
		ruleEntries(),
	)

	It("says nothing about scope on a complete snapshot", func() {
		// when
		report := network.New(snapshot(hubToBer1)).Check(network.DefaultConfig())

		// then
		for _, skipped := range report.Skipped {
			Expect(skipped.Reason).NotTo(ContainSubstring("--scope"))
		}
	})

	It("draws no supplier and no any-source column in the report", func() {
		// when
		view := network.New(scoped(hubToBer1)).View(network.DefaultConfig(), network.ViewOptions{})

		// then
		Expect(view.Scope).To(Equal(network.ScopeManaged))
		for _, matrix := range view.Coverage {
			Expect(matrix.Kind).To(Equal(network.KindHub))
		}
	})
})

func ruleEntries() []TableEntry {
	var out []TableEntry
	for _, id := range network.RuleIDs() {
		out = append(out, Entry(id, id))
	}
	return out
}

// scopeSpecSkipsRule reports whether a check says it skipped the rule, or for
// expect the specs' from-suppliers expectation.
func scopeSpecSkipsRule(skips []network.Skipped, rule string) bool {
	named := false
	for _, skipped := range skips {
		named = named || strings.HasPrefix(skipped.Rule, rule) || (rule == network.RuleExpect && skipped.Rule == "from-suppliers")
	}
	return named
}
