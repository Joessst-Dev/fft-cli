package network_test

import (
	"encoding/json"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// strategyJSON is a strategy as the API writes it: root → [express, bulky (inactive),
// sameday (its node inactive)], express → [weekend]. Every id is a placeholder.
const strategyJSON = `{
  "id": "s1", "nameLocalized": {"en_US": "Default"}, "inUse": true, "revision": 7,
  "rootNode": {
    "id": "root", "name": "Root", "active": true, "categoryRef": "cat-1",
    "config": {
      "fences": [{"type": "StandardFence", "implementation": "STOCK", "active": true}],
      "ratings": [{"type": "StandardRating", "implementation": "DISTANCE", "active": true},
                  {"type": "ToolkitRating", "referenceId": "r-prio", "name": "Priority", "active": true}],
      "fallbackFacility": {"active": true, "facilityRefs": ["urn:fft:facility:tenantFacilityId:HUB-01"], "fallbackAfterTime": "PT2H"}
    },
    "nextCondition": {
      "id": "c-express", "name": "Express", "active": true,
      "rule": {"predicateConnector": "AND", "predicates": [{"propertyPath": "tags.orderType", "entityOperator": "EQUALS", "expectedValue": "express"}]},
      "nextNode": {
        "id": "n-express", "name": "Express node", "active": true, "categoryRef": "cat-gone",
        "config": {"ratings": [{"type": "StandardRating", "implementation": "DISTANCE", "active": false},
                               {"type": "ToolkitRating", "referenceId": "r-prio", "name": "Priority", "active": false}]},
        "nextCondition": {
          "id": "c-weekend", "name": "Weekend", "active": true,
          "activationTimeFrames": [{"activeFrom": "2020-01-01T00:00:00Z", "activeUntil": "2020-02-01T00:00:00Z", "recurrence": "NONRECURRING"}],
          "nextNode": {"id": "n-weekend", "name": "Weekend node", "active": true}
        }
      },
      "nextCondition": {
        "id": "c-bulky", "name": "Bulky", "active": false,
        "nextNode": {"id": "n-bulky", "name": "Bulky node", "active": true,
          "nextCondition": {"id": "c-x", "name": "X", "active": true, "nextNode": {"id": "n-x", "name": "X node", "active": true}}},
        "nextCondition": {
          "id": "c-sameday", "name": "Same day", "active": true,
          "rule": {"predicates": [{"propertyPath": "$.customAttributes.hubs[?(@.tenantFacilityId == 'GONE-01')].prio", "entityOperator": "GREATER_THAN", "expectedValue": 3},
                                  {"propertyPath": "facility.tenantFacilityId", "entityOperator": "EQUALS", "expectedValue": "GONE-02"},
                                  {"propertyPath": "facility.tenantFacilityId", "entityOperator": "EQUALS", "expectedValue": "BER-01"}]},
          "nextNode": {"id": "n-sameday", "name": "Same day node", "active": false}
        }
      }
    }
  }
}`

func strategyWorld(strategies ...string) *world {
	fixture := germany()
	for _, strategyText := range strategies {
		fixture.s.Strategies = append(fixture.s.Strategies, json.RawMessage(strategyText))
	}
	fixture.s.Categories = []network.Category{{ID: "cat-1"}}
	fixture.s.CategoriesRead = true
	fixture.s.CreatedAt = time.Date(2026, 11, 27, 0, 0, 0, 0, time.UTC)
	return fixture
}

var _ = Describe("a routing strategy", func() {
	It("reads the linked list of conditions as ordered children", func() {
		// when
		strategy, err := network.ParseStrategy(json.RawMessage(strategyJSON))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(strategy.Name).To(Equal("Default"))
		Expect(strategy.InUse).To(BeTrue())
		Expect(strategySpecConditionNames(strategy)).To(Equal([]string{"Express", "Bulky", "Same day"}))
		Expect(strategy.Root.Conditions[0].Next.Conditions[0].Next.Name).To(Equal("Weekend node"))
		Expect(strategy.Root.Count()).To(Equal(6))
	})

	It("merges config along a path: a child's item replaces its parent's with the same key", func() {
		// given
		strategy, err := network.ParseStrategy(json.RawMessage(strategyJSON))
		Expect(err).NotTo(HaveOccurred())

		// when
		merged := network.Merge([]*network.StrategyNode{strategy.Root, strategy.Root.Conditions[0].Next})

		// then
		Expect(merged.Fences).To(HaveLen(1), "inherited from the root")
		Expect(merged.Ratings).To(HaveLen(2))
		for _, rating := range merged.Ratings {
			Expect(rating.Active).To(BeFalse(), rating.Label())
		}
		Expect(merged.Fallback.Facilities).To(ConsistOf("urn:fft:facility:tenantFacilityId:HUB-01"))
	})

	It("refuses a document nested deeper than any real strategy", func() {
		// given
		doc := `{"id":"deep","rootNode":`
		for range 300 {
			doc += `{"id":"n","nextCondition":{"id":"c","nextNode":`
		}
		doc += `{"id":"leaf"}`
		for range 300 {
			doc += `}}`
		}
		doc += `}`

		// when
		_, err := network.ParseStrategy(json.RawMessage(doc))

		// then
		Expect(err).To(MatchError(ContainSubstring("levels deep")))
	})
})

var _ = Describe("the strategy rules", func() {
	check := func(fixture *world, rule string) network.Report {
		config := network.DefaultConfig()
		config.Rules = []string{rule}
		return network.New(&fixture.s).Check(config)
	}

	DescribeTable("report what makes part of the strategy in use dead or wrong",
		func(rule string, want []string, detail string) {
			// when
			report := check(strategyWorld(strategyJSON), rule)

			// then
			Expect(subjects(report, rule)).To(Equal(want))
			if detail != "" {
				Expect(report.Findings[0].Detail).To(Equal(detail))
			}
		},
		Entry("a categoryRef that names no category", network.RuleStrategyCategory,
			[]string{"Default › Express node"}, "the node's categoryRef cat-gone names no node config category"),
		Entry("an inactive condition with nodes below it, and an inactive node", network.RuleStrategyInactive,
			[]string{"Default › Bulky", "Default › Same day node"}, "the condition is inactive, and with it the 2 nodes below it"),
		Entry("a condition whose time frames have all ended", network.RuleStrategyExpired,
			[]string{"Default › Weekend"}, ""),
		Entry("a path whose merged config has no active rating", network.RuleStrategyNoRating,
			[]string{"Default › Express node", "Default › Weekend node"},
			"an order that ends here (Root › Express node) is routed with no active rating"),
		Entry("a facility id hard-coded in a toolkit rule that names nothing, in a filter or as a compared value",
			network.RuleToolkitHardcodeID, []string{"GONE-01", "GONE-02"}, ""),
	)

	It("does not take a number compared next to a JSONPath filter for a facility id", func() {
		// when
		report := check(strategyWorld(strategyJSON), network.RuleToolkitHardcodeID)

		// then
		Expect(subjects(report, network.RuleToolkitHardcodeID)).NotTo(ContainElement("3"))
	})

	It("reports a fallback facility that is offline", func() {
		// given
		fixture := strategyWorld(strategyJSON)
		fixture.s.Facilities[0].Status = "OFFLINE"

		// when
		report := check(fixture, network.RuleStrategyFallback)

		// then
		Expect(report.Findings).To(HaveLen(1))
		Expect(report.Findings[0].Detail).To(Equal("the fallback facility HUB-01 is offline"))
	})

	It("does not judge categories in a snapshot taken before fft read them", func() {
		// given
		fixture := strategyWorld(strategyJSON)
		fixture.s.CategoriesRead = false

		// when
		report := check(fixture, network.RuleStrategyCategory)

		// then
		Expect(report.Findings).To(BeEmpty())
	})

	DescribeTable("strategy-in-use reports anything but exactly one live strategy",
		func(live int, detail string) {
			// given
			var docs []string
			for i := range 2 {
				docs = append(docs, `{"id":"s`+string(rune('a'+i))+`","name":"S`+string(rune('A'+i))+
					`","inUse":`+map[bool]string{true: "true", false: "false"}[i < live]+`,"rootNode":{"id":"r","name":"R"}}`)
			}

			// when
			report := check(strategyWorld(docs...), network.RuleStrategyInUse)

			// then
			if detail == "" {
				Expect(report.Findings).To(BeEmpty())
				return
			}
			Expect(report.Findings).To(HaveLen(1))
			Expect(report.Findings[0].Detail).To(Equal(detail))
		},
		Entry("none", 0, "no routing strategy is in use"),
		Entry("one", 1, ""),
		Entry("two", 2, "2 routing strategies are in use at once: SA, SB"),
	)
	// The API writes recurrence as YEARLY or NONRECURRING and never omits it; a
	// fixture that left it out once hid that NONRECURRING was read as recurring.
	DescribeTable("strategy-expired judges a frame that ended in the past by its recurrence",
		func(recurrence string, reported bool) {
			// given
			doc := `{"id":"s1","name":"S","inUse":true,"rootNode":{"id":"r","name":"R",
				"nextCondition":{"id":"c","name":"C","activationTimeFrames":[{"activeFrom":"2020-01-01T00:00:00Z",
				"activeUntil":"2020-02-01T00:00:00Z","recurrence":"` + recurrence + `"}],
				"nextNode":{"id":"n","name":"N"}}}}`

			// when
			report := check(strategyWorld(doc), network.RuleStrategyExpired)

			// then
			if reported {
				Expect(subjects(report, network.RuleStrategyExpired)).To(Equal([]string{"S › C"}))
			} else {
				Expect(report.Findings).To(BeEmpty())
			}
		},
		Entry("a one-off frame has ended", "NONRECURRING", true),
		Entry("a yearly frame comes round again", "YEARLY", false),
		Entry("a value the API adds later is not assumed to end", "SOMETIMES", false),
	)

	When("the strategy in use cannot be decoded", func() {
		// A fence's active flag that is not a bool stands for any shape change in
		// the versionless spec.
		const unreadable = `{"id":"live","name":"Live","inUse":true,"rootNode":{"id":"r","name":"R",
			"config":{"fences":[{"type":"StandardFence","active":"yes"}]}}}`
		const draft = `{"id":"d","name":"Draft","inUse":false,"rootNode":{"id":"r","name":"R",
			"nextCondition":{"id":"c","name":"C","active":false,"nextNode":{"id":"n","name":"N"}}}}`

		It("does not report that no routing strategy is in use", func() {
			// when
			report := check(strategyWorld(unreadable, draft), network.RuleStrategyInUse)

			// then
			Expect(report.Findings).To(BeEmpty())
		})

		It("does not judge the drafts in its place, and says it could not read the live one", func() {
			// when
			report := check(strategyWorld(unreadable, draft), network.RuleStrategyInactive)

			// then
			Expect(report.Findings).To(HaveLen(1))
			Expect(report.Findings[0].Subject).To(Equal("Live"))
			Expect(report.Findings[0].Detail).To(ContainSubstring("cannot read this routing strategy's tree"))
		})
	})
})

// strategySpecConditionNames is the names of the conditions under a
// strategy's root, in order.
func strategySpecConditionNames(strategy *network.Strategy) []string {
	names := []string{}
	for _, condition := range strategy.Root.Conditions {
		names = append(names, condition.Name)
	}
	return names
}
