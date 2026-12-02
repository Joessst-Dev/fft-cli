package network_test

import (
	"encoding/json"
	"fmt"
	"slices"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// compared draws w's view against b, beside the check and the comparison
// 'fft network check --baseline' would make of the same inputs.
func compared(w *world, cfg network.Config, b *network.Baseline) (network.View, network.Comparison) {
	n := network.New(&w.s)
	v := n.View(cfg, network.ViewOptions{Baseline: b, BaselineSource: "check.json"})
	return v, network.Compare(n.Check(cfg), cfg, b)
}

func marks(v network.View) []string {
	out := []string{}
	for _, f := range v.FindingList {
		out = append(out, f.Baseline+" "+f.Rule+" "+f.Subject)
	}
	return out
}

func offlineRef(subject string) network.Finding {
	return network.Finding{Rule: network.RuleOfflineRef, Subject: subject, Detail: "it is offline"}
}

var _ = Describe("a view compared with a baseline", func() {
	When("no baseline is given", func() {
		It("carries no baseline, no mark on a finding and no count on an expectation", func() {
			v, _ := drawExpectations(expectations)
			Expect(v.FindingList).NotTo(BeEmpty(), "the spec's premise: there are findings to leave unmarked")
			Expect(v.Expectations).NotTo(BeEmpty())

			raw, err := json.Marshal(v)

			Expect(err).NotTo(HaveOccurred())
			// -o json is a documented interface: a report drawn without
			// --baseline is the one it was before the flag existed.
			Expect(string(raw)).NotTo(ContainSubstring(`"baseline"`))
			Expect(string(raw)).NotTo(ContainSubstring(`"resolved`))
		})
	})

	When("the baseline is this very check", func() {
		It("marks every finding unchanged and resolves none", func() {
			w := baselineWorld()
			r := w.check()

			v, c := compared(w, network.DefaultConfig(), held(r.Findings...))

			Expect(v.FindingList).To(HaveLen(len(r.Findings)))
			for _, f := range v.FindingList {
				Expect(f.Baseline).To(Equal(network.BaselineUnchanged), f.Rule+" "+f.Subject)
			}
			Expect(v.Baseline.Counts).To(Equal(network.BaselineCounts{Unchanged: len(r.Findings)}))
			Expect(v.Baseline.Counts).To(Equal(c.Counts))
			Expect(v.Baseline.Source).To(Equal("check.json"))
			raw, err := json.Marshal(v.Baseline)
			Expect(err).NotTo(HaveOccurred())
			// [], never null, as 'check --baseline -o json' prints it.
			Expect(string(raw)).To(ContainSubstring(`"resolved":[]`))
		})
	})

	When("a finding is new and another is gone", func() {
		var (
			v    network.View
			c    network.Comparison
			gone network.Finding
		)
		BeforeEach(func() {
			w := baselineWorld()
			r := w.check()
			Expect(len(r.Findings)).To(BeNumerically(">", 1))
			// VIE-05 is a facility the view would not otherwise name: the
			// resolved finding is the only reason the page can put a name to it.
			w.stores("VIE", "AT", 6)
			gone = offlineRef("VIE-05")
			gone.Facilities = []string{"VIE-05", "VIE-06"}
			v, c = compared(w, network.DefaultConfig(), held(append(slices.Clone(r.Findings[1:]), gone)...))
		})

		It("marks each finding of the list as 'check --baseline' marks it, in the same order", func() {
			Expect(marks(v)).To(Equal(statuses(c)))
			Expect(v.FindingList[0].Baseline).To(Equal(network.BaselineNew))
			Expect(v.FindingList[1].Baseline).To(Equal(network.BaselineUnchanged))
		})

		It("counts what 'check --baseline' counts", func() {
			Expect(v.Baseline.Counts).To(Equal(c.Counts))
			Expect(v.Baseline.Counts.New).To(Equal(1))
			Expect(v.Baseline.Counts.Resolved).To(Equal(1))
		})

		It("lists the resolved finding as the baseline had it, and names its facilities", func() {
			Expect(v.Baseline.Resolved).To(HaveLen(1))
			Expect(v.Baseline.Resolved[0].Finding).To(Equal(gone))
			Expect(v.Baseline.Resolved[0].Baseline).To(BeEmpty(), "a resolved finding is listed apart, not marked")
			Expect(v.Facilities).To(HaveKey("VIE-05"))
			Expect(v.Facilities).To(HaveKey("VIE-06"), "every facility the finding lists, as for a current one")
		})
	})

	It("says how many of the baseline's findings it did not compare, or the config now accepts", func() {
		w := baselineWorld()
		r := w.check()
		cfg := network.DefaultConfig()
		cfg.Rules = []string{network.RuleOfflineRef}
		cfg.Suppress = []network.Suppression{{Rule: network.RuleOfflineRef, Facility: "OLD-01", Reason: "closing"}}

		v, c := compared(w, cfg, held(r.Findings...))

		Expect(c.NotCompared).To(BeNumerically(">", 0), "the spec's premise")
		Expect(c.NowSuppressed).To(Equal(1), "the spec's premise")
		Expect(v.Baseline.NotCompared).To(Equal(c.NotCompared))
		Expect(v.Baseline.NowSuppressed).To(Equal(c.NowSuppressed))
	})

	It("keeps at most MaxResolvedPerRule resolved findings of a rule, and counts the rest", func() {
		w := baselineWorld()
		var base []network.Finding
		for i := range network.MaxResolvedPerRule + 5 {
			base = append(base, offlineRef(fmt.Sprintf("GONE-%03d", i)))
		}
		base = append(base, peerGap("GONE-PEER"))

		v, c := compared(w, network.DefaultConfig(), held(base...))

		Expect(c.Counts.Resolved).To(Equal(network.MaxResolvedPerRule+6), "the spec's premise")
		Expect(v.Baseline.Counts.Resolved).To(Equal(network.MaxResolvedPerRule+6), "the count is the comparison's, not the list's")
		Expect(v.Baseline.Resolved).To(HaveLen(network.MaxResolvedPerRule + 1))
		Expect(v.Baseline.ResolvedCut).To(Equal(map[string]int{network.RuleOfflineRef: 5}))
		Expect(v.Baseline.Resolved[network.MaxResolvedPerRule].Subject).To(Equal("GONE-PEER"),
			"one rule's many do not crowd out another's")
	})

	Describe("on the expectations", func() {
		It("counts each expectation's findings new, unchanged and resolved", func() {
			lf, err := parse(expectations)
			Expect(err).NotTo(HaveOccurred())
			cfg := lf.Settings(today)
			w := europe()
			r := network.New(&w.s).Check(cfg)
			first := slices.IndexFunc(r.Findings, func(f network.Finding) bool { return f.Rule == network.RuleExpect })
			Expect(first).To(BeNumerically(">=", 0), "the spec's premise: an expect finding to leave out of the baseline")
			dropped := r.Findings[first]
			base := slices.Delete(slices.Clone(r.Findings), first, first+1)
			fixed := network.Finding{Rule: network.RuleExpect, Subject: "VIE-01", Detail: "supplied: no supplier reaches it",
				Evidence: map[string]any{"expectation": "supplied", "reach": 0}}

			v, c := compared(w, cfg, held(append(base, fixed)...))

			name := dropped.Evidence["expectation"].(string)
			fails := 0
			for _, f := range r.Findings {
				if f.Rule == network.RuleExpect && f.Evidence["expectation"] == name {
					fails++
				}
			}
			Expect(expectationNamed(v, name).Baseline).To(Equal(&network.BaselineCounts{New: 1, Unchanged: fails - 1}))
			Expect(expectationNamed(v, "supplied").Baseline).To(Equal(&network.BaselineCounts{Resolved: 1}))
			Expect(c.Counts.Resolved).To(Equal(1), "the spec's premise: the made-up finding reads as resolved")

			total := network.BaselineCounts{}
			for _, e := range v.Expectations {
				Expect(e.Baseline).NotTo(BeNil(), "an expectation with nothing to count says zero, not nothing: "+e.Name)
				total.New += e.Baseline.New
				total.Unchanged += e.Baseline.Unchanged
				total.Resolved += e.Baseline.Resolved
			}
			expects := network.BaselineCounts{}
			for _, f := range c.Findings {
				if f.Rule != network.RuleExpect {
					continue
				}
				if f.Baseline == network.BaselineNew {
					expects.New++
				} else {
					expects.Unchanged++
				}
			}
			expects.Resolved = 1
			Expect(total).To(Equal(expects), "the expectations add up to the expect rule's share of the comparison")
		})
	})
})
