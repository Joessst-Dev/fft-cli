package network_test

import (
	"encoding/json"
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// compared draws fixture's view against baseline, beside the check and the comparison
// 'fft network check --baseline' would make of the same inputs.
func compared(fixture *world, config network.Config, baseline *network.Baseline) (network.View, network.Comparison) {
	graph := network.New(&fixture.s)
	view := graph.View(config, network.ViewOptions{Baseline: baseline, BaselineSource: "check.json"})
	return view, network.Compare(graph.Check(config), config, baseline)
}

func marks(view network.View) []string {
	out := []string{}
	for _, issue := range view.FindingList {
		out = append(out, issue.Baseline+" "+issue.Rule+" "+issue.Subject)
	}
	return out
}

func offlineRef(subject string) network.Finding {
	return network.Finding{Rule: network.RuleOfflineRef, Subject: subject, Detail: "it is offline"}
}

var _ = Describe("a view compared with a baseline", func() {
	When("no baseline is given", func() {
		It("carries no baseline, no mark on a finding and no count on an expectation", func() {
			// given
			view, _ := drawExpectations(expectations)
			Expect(view.FindingList).NotTo(BeEmpty(), "the spec's premise: there are findings to leave unmarked")
			Expect(view.Expectations).NotTo(BeEmpty())

			// when
			raw, err := json.Marshal(view)

			// then
			Expect(err).NotTo(HaveOccurred())
			// -o json is a documented interface: a report drawn without
			// --baseline is the one it was before the flag existed.
			Expect(string(raw)).NotTo(ContainSubstring(`"baseline"`))
			Expect(string(raw)).NotTo(ContainSubstring(`"resolved`))
		})
	})

	When("the baseline is this very check", func() {
		It("marks every finding unchanged and resolves none", func() {
			// given
			fixture := baselineWorld()
			report := fixture.check()

			// when
			view, comparison := compared(fixture, network.DefaultConfig(), held(report.Findings...))

			// then
			Expect(view.FindingList).To(HaveLen(len(report.Findings)))
			for _, issue := range view.FindingList {
				Expect(issue.Baseline).To(Equal(network.BaselineUnchanged), issue.Rule+" "+issue.Subject)
			}
			Expect(view.Baseline.Counts).To(Equal(network.BaselineCounts{Unchanged: len(report.Findings)}))
			Expect(view.Baseline.Counts).To(Equal(comparison.Counts))
			Expect(view.Baseline.Source).To(Equal("check.json"))
			// [], never null, as 'check --baseline -o json' prints it.
			Expect(json.Marshal(view.Baseline)).To(ContainSubstring(`"resolved":[]`))
		})
	})

	When("a finding is new and another is gone", func() {
		var (
			view       network.View
			comparison network.Comparison
			gone       network.Finding
		)
		BeforeEach(func() {
			fixture := baselineWorld()
			report := fixture.check()
			Expect(len(report.Findings)).To(BeNumerically(">", 1))
			// VIE-05 is a facility the view would not otherwise name: the
			// resolved finding is the only reason the page can put a name to it.
			fixture.stores("VIE", "AT", 6)
			gone = offlineRef("VIE-05")
			gone.Facilities = []string{"VIE-05", "VIE-06"}
			view, comparison = compared(fixture, network.DefaultConfig(), held(append(slices.Clone(report.Findings[1:]), gone)...))
		})

		It("marks each finding of the list as 'check --baseline' marks it, in the same order", func() {
			// when
			marked := marks(view)

			// then
			Expect(marked).To(Equal(statuses(comparison)))
			Expect(view.FindingList[0].Baseline).To(Equal(network.BaselineNew))
			Expect(view.FindingList[1].Baseline).To(Equal(network.BaselineUnchanged))
		})

		It("counts what 'check --baseline' counts", func() {
			// when
			counts := view.Baseline.Counts

			// then
			Expect(counts).To(Equal(comparison.Counts))
			Expect(counts.New).To(Equal(1))
			Expect(counts.Resolved).To(Equal(1))
		})

		It("lists the resolved finding as the baseline had it, and names its facilities", func() {
			// when
			resolved := view.Baseline.Resolved

			// then
			Expect(resolved).To(HaveLen(1))
			Expect(resolved[0].Finding).To(Equal(gone))
			Expect(resolved[0].Baseline).To(BeEmpty(), "a resolved finding is listed apart, not marked")
			Expect(view.Facilities).To(HaveKey("VIE-05"))
			Expect(view.Facilities).To(HaveKey("VIE-06"), "every facility the finding lists, as for a current one")
		})
	})

	It("says how many of the baseline's findings it did not compare, or the config now accepts", func() {
		// given
		fixture := baselineWorld()
		report := fixture.check()
		config := network.DefaultConfig()
		config.Rules = []string{network.RuleOfflineRef}
		config.Suppress = []network.Suppression{{Rule: network.RuleOfflineRef, Facility: "OLD-01", Reason: "closing"}}

		// when
		view, comparison := compared(fixture, config, held(report.Findings...))

		// then
		Expect(comparison.NotCompared).To(BeNumerically(">", 0), "the spec's premise")
		Expect(comparison.NowSuppressed).To(Equal(1), "the spec's premise")
		Expect(view.Baseline.NotCompared).To(Equal(comparison.NotCompared))
		Expect(view.Baseline.NowSuppressed).To(Equal(comparison.NowSuppressed))
	})

	It("keeps at most MaxResolvedPerRule resolved findings of a rule, and counts the rest", func() {
		// given
		fixture := baselineWorld()
		var base []network.Finding
		for i := range network.MaxResolvedPerRule + 5 {
			base = append(base, offlineRef(fmt.Sprintf("GONE-%03d", i)))
		}
		base = append(base, peerGap("GONE-PEER"))

		// when
		view, comparison := compared(fixture, network.DefaultConfig(), held(base...))

		// then
		Expect(comparison.Counts.Resolved).To(Equal(network.MaxResolvedPerRule+6), "the spec's premise")
		Expect(view.Baseline.Counts.Resolved).To(Equal(network.MaxResolvedPerRule+6), "the count is the comparison's, not the list's")
		Expect(view.Baseline.Resolved).To(HaveLen(network.MaxResolvedPerRule + 1))
		Expect(view.Baseline.ResolvedCut).To(Equal(map[string]int{network.RuleOfflineRef: 5}))
		Expect(view.Baseline.Resolved[network.MaxResolvedPerRule].Subject).To(Equal("GONE-PEER"),
			"one rule's many do not crowd out another's")
	})

	Describe("on the expectations", func() {
		It("counts each expectation's findings new, unchanged and resolved", func() {
			// given
			loaded, err := parse(expectations)
			Expect(err).NotTo(HaveOccurred())
			config := loaded.Settings(today)
			fixture := europe()
			report := network.New(&fixture.s).Check(config)
			first := slices.IndexFunc(report.Findings, func(issue network.Finding) bool { return issue.Rule == network.RuleExpect })
			Expect(first).To(BeNumerically(">=", 0), "the spec's premise: an expect finding to leave out of the baseline")
			dropped := report.Findings[first]
			base := slices.Delete(slices.Clone(report.Findings), first, first+1)
			fixed := network.Finding{Rule: network.RuleExpect, Subject: "VIE-01", Detail: "supplied: no supplier reaches it",
				Evidence: map[string]any{"expectation": "supplied", "reach": 0}}

			// when
			// The findings are counted after the comparison: the baseline shares
			// their evidence maps, so a comparison that rewrote which expectation a
			// finding is of would show here.
			view, comparison := compared(fixture, config, held(append(base, fixed)...))
			name := dropped.Evidence["expectation"].(string)
			fails := 0
			for _, issue := range report.Findings {
				if issue.Rule == network.RuleExpect && issue.Evidence["expectation"] == name {
					fails++
				}
			}

			// then
			Expect(expectationNamed(view, name).Baseline).To(Equal(&network.BaselineCounts{New: 1, Unchanged: fails - 1}))
			Expect(expectationNamed(view, "supplied").Baseline).To(Equal(&network.BaselineCounts{Resolved: 1}))
			Expect(comparison.Counts.Resolved).To(Equal(1), "the spec's premise: the made-up finding reads as resolved")
			Expect(viewBaselineSpecTotal(view)).To(Equal(viewBaselineSpecExpectShare(comparison, 1)),
				"the expectations add up to the expect rule's share of the comparison")
		})
	})
})

// viewBaselineSpecTotal adds up the counts of every expectation of a view.
func viewBaselineSpecTotal(view network.View) network.BaselineCounts {
	GinkgoHelper()
	total := network.BaselineCounts{}
	for _, expectation := range view.Expectations {
		Expect(expectation.Baseline).NotTo(BeNil(), "an expectation with nothing to count says zero, not nothing: "+expectation.Name)
		total.New += expectation.Baseline.New
		total.Unchanged += expectation.Baseline.Unchanged
		total.Resolved += expectation.Baseline.Resolved
	}
	return total
}

// viewBaselineSpecExpectShare counts the expect rule's findings of a
// comparison; resolved findings are not in its list, so the caller says how
// many there are.
func viewBaselineSpecExpectShare(comparison network.Comparison, resolved int) network.BaselineCounts {
	expects := network.BaselineCounts{}
	for _, issue := range comparison.Findings {
		if issue.Rule != network.RuleExpect {
			continue
		}
		if issue.Baseline == network.BaselineNew {
			expects.New++
		} else {
			expects.Unchanged++
		}
	}
	expects.Resolved = resolved
	return expects
}
