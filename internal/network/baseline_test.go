package network_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// keyedRules are the rules whose findings are told apart by evidence, and so
// refuse a baseline that lacks it.
var keyedRules = []string{
	network.RuleExpect, network.RuleDuplicateEdge,
	network.RuleConnectionNeverDelivers, network.RuleConnectionNoCutoff, network.RuleConnectionCostOutlier,
	network.RuleStrategyCategory, network.RuleStrategyInactive, network.RuleStrategyExpired,
	network.RuleStrategyFallback, network.RuleStrategyNoRating, network.RuleToolkitHardcodeID,
}

// baselineWorld is a network with a finding of every kind the baseline has to
// tell apart: a gap, an offline reference, duplicate connections, and two dead
// connections of one source.
func baselineWorld() *world {
	all := []string{"MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY"}
	w := newWorld().hub("HUB-01").supplier("SUP-01").
		facility("OLD-01", network.TypeManaged, "OFFLINE", "DE").stores("BER", "DE", 11)
	w.edge("h1", "HUB-01", except(network.TypeManaged, "BER-11")).
		edge("s1", "SUP-01", network.Target{Type: network.TypeManaged}).
		edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
		edge("d1", "BER-01", network.Target{Type: network.TypeCustomer}).
		edge("d2", "BER-01", network.Target{Type: network.TypeCustomer}).
		edge("x1", "BER-02", network.Target{Type: network.TypeCustomer}).
		edge("x2", "BER-02", network.Target{Type: network.TypeSupplier})
	return w.nonDelivery("x1", weekdays(all...)).nonDelivery("x2", weekdays(all...))
}

// baselineConfig declares two expectations about the same stores.
func baselineConfig() network.Config {
	cfg := network.DefaultConfig()
	for _, name := range []string{"two-hubs", "three-hubs"} {
		cfg.Expect = append(cfg.Expect, network.Expectation{Name: name,
			For:           network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 2}})
	}
	return cfg
}

func writeBaseline(content string) string {
	GinkgoHelper()
	path := filepath.Join(GinkgoT().TempDir(), "check.json")
	Expect(os.WriteFile(path, []byte(content), 0o600)).To(Succeed())
	return path
}

func marshal(v any) string {
	GinkgoHelper()
	b, err := json.MarshalIndent(v, "", "  ")
	Expect(err).NotTo(HaveOccurred())
	return string(b)
}

// held is a baseline made of findings in memory.
func held(fs ...network.Finding) *network.Baseline {
	return &network.Baseline{Path: "check.json", Findings: fs}
}

func peerGap(subject string, profiles ...string) network.Finding {
	return network.Finding{Rule: network.RulePeerCoverage, Subject: subject, Profiles: profiles,
		Detail: "no hub reaches it"}
}

func statuses(c network.Comparison) []string {
	out := []string{}
	for _, f := range c.Findings {
		out = append(out, f.Baseline+" "+f.Rule+" "+f.Subject)
	}
	return out
}

var _ = Describe("ReadBaseline", func() {
	It("reads the array fft network check -o json prints", func() {
		r := baselineWorld().check()
		Expect(r.Findings).NotTo(BeEmpty())

		b, err := network.ReadBaseline(writeBaseline(marshal(r.Findings)))

		Expect(err).NotTo(HaveOccurred())
		Expect(b.Findings).To(HaveLen(len(r.Findings)))
	})

	It("reads the array of a check that found nothing", func() {
		b, err := network.ReadBaseline(writeBaseline("[]"))

		Expect(err).NotTo(HaveOccurred())
		Expect(b.Findings).To(BeEmpty())
	})

	It("reads the document check --baseline -o json prints, so a comparison can be the next baseline", func() {
		r := baselineWorld().check()
		first := network.Compare(r, network.DefaultConfig(), held())
		Expect(first.Counts.New).To(Equal(len(r.Findings)), "the spec's premise: against nothing, all is new")

		b, err := network.ReadBaseline(writeBaseline(marshal(first)))

		Expect(err).NotTo(HaveOccurred())
		Expect(b.Findings).To(HaveLen(len(r.Findings)))
		again := network.Compare(r, network.DefaultConfig(), b)
		Expect(again.Counts).To(Equal(network.BaselineCounts{Unchanged: len(r.Findings)}))
	})

	It("says there is no such file, and how to write one", func() {
		_, err := network.ReadBaseline(filepath.Join(GinkgoT().TempDir(), "missing.json"))

		var be *network.BaselineError
		Expect(errors.As(err, &be)).To(BeTrue())
		Expect(be.ExitCode()).To(Equal(exitcode.Config))
		Expect(be.Hint()).To(ContainSubstring("fft network check -o json"))
	})

	DescribeTable("refuses a file it cannot match, with exit 3 and a hint to run the check again",
		func(content string) {
			_, err := network.ReadBaseline(writeBaseline(content))

			var be *network.BaselineError
			Expect(errors.As(err, &be)).To(BeTrue(), "got %v", err)
			Expect(be.ExitCode()).To(Equal(exitcode.Config))
			Expect(be.Hint()).To(ContainSubstring("fft network check -o json"))
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Config))
		},
		Entry("not JSON", "this is not json"),
		Entry("empty", ""),
		Entry("an object without findings", `{"baselineFormat":1}`),
		Entry("an object that is not a check's output", `{"findings":[]}`),
		Entry("a baselineFormat from a newer fft", `{"baselineFormat":2,"findings":[]}`),
		Entry("a baselineFormat of 0", `{"baselineFormat":0,"findings":[]}`),
		Entry("an array of strings", `["no-source"]`),
		Entry("a null among the findings", `[null]`),
		Entry("something after the findings", `[] []`),
		Entry("a finding without a rule", `[{"subject":"BER-01"}]`),
		Entry("a finding without a subject", `[{"rule":"no-source"}]`),
		Entry("a rule this fft does not know", `[{"rule":"from-the-future","subject":"BER-01"}]`),
		Entry("a document with such a rule", `{"baselineFormat":1,"findings":[{"rule":"gone","subject":"x"}]}`),
	)

	DescribeTable("refuses a finding that lacks the evidence its rule is matched by",
		func(rule string) {
			_, err := network.ReadBaseline(writeBaseline(`[{"rule":"` + rule + `","subject":"x","evidence":{"unrelated":1}}]`))

			var be *network.BaselineError
			Expect(errors.As(err, &be)).To(BeTrue(), "got %v", err)
			Expect(be.Error()).To(ContainSubstring("evidence."))
			Expect(be.Hint()).To(ContainSubstring("fft network check -o json"))
		},
		func() []TableEntry {
			var out []TableEntry
			for _, r := range keyedRules {
				out = append(out, Entry(r, r))
			}
			return out
		}(),
	)
})

var _ = Describe("Compare", func() {
	It("decides the key of every rule", func() {
		for _, id := range network.RuleIDs() {
			Expect(network.BaselineKeyed(id)).To(BeTrue(),
				"rule %s has no entry in baselineKeys: decide what tells its findings apart", id)
		}
		Expect(network.BaselineKeyedLen()).To(Equal(len(network.RuleIDs())), "baselineKeys names a rule that does not exist")
	})

	It("finds every finding of a report unchanged against that report's own -o json", func() {
		cfg := baselineConfig()
		r := network.New(&baselineWorld().s).Check(cfg)
		// The premise: the world has a finding of each kind whose key is more than
		// rule and subject, so the round trip through JSON is what is under test.
		rules := map[string]int{}
		for _, f := range r.Findings {
			rules[f.Rule]++
		}
		Expect(rules).To(HaveKey(network.RuleExpect))
		Expect(rules).To(HaveKey(network.RuleDuplicateEdge))
		Expect(rules).To(HaveKey(network.RulePeerCoverage))
		Expect(rules).To(HaveKey(network.RuleOfflineRef))
		Expect(rules[network.RuleConnectionNeverDelivers]).To(Equal(2))

		b, err := network.ReadBaseline(writeBaseline(marshal(r.Findings)))
		Expect(err).NotTo(HaveOccurred())
		c := network.Compare(r, cfg, b)

		Expect(c.Counts).To(Equal(network.BaselineCounts{Unchanged: len(r.Findings)}))
		Expect(c.Resolved).To(BeEmpty())
		Expect(c.NotCompared).To(BeZero())
		for _, f := range c.Findings {
			Expect(f.Baseline).To(Equal(network.BaselineUnchanged), "%s %s", f.Rule, f.Subject)
		}
	})

	It("marks a finding new when the baseline does not hold it for one of its profiles", func() {
		current := network.Report{Findings: []network.Finding{peerGap("BER-11", "a", "b")}}

		c := network.Compare(current, network.DefaultConfig(), held(peerGap("BER-11", "a")))

		Expect(statuses(c)).To(Equal([]string{"new peer-coverage BER-11"}))
		Expect(c.Counts).To(Equal(network.BaselineCounts{New: 1}))
	})

	It("keeps a finding unchanged when it now holds for fewer profiles, and calls nothing resolved", func() {
		current := network.Report{Findings: []network.Finding{peerGap("BER-11", "a")}}

		c := network.Compare(current, network.DefaultConfig(), held(peerGap("BER-11", "a", "b")))

		Expect(statuses(c)).To(Equal([]string{"unchanged peer-coverage BER-11"}))
		Expect(c.Resolved).To(BeEmpty())
	})

	It("keeps a finding unchanged when only its detail or evidence counts changed", func() {
		before := network.Finding{Rule: network.RuleOfflineRef, Subject: "OLD-01", Detail: "1 connection leads to it",
			Evidence: map[string]any{"status": "OFFLINE", "connections": []string{"o1"}}}
		after := before
		after.Detail = "2 connections lead to it"
		after.Evidence = map[string]any{"status": "OFFLINE", "connections": []string{"o1", "o2"}}

		c := network.Compare(network.Report{Findings: []network.Finding{after}}, network.DefaultConfig(), held(before))

		Expect(c.Counts).To(Equal(network.BaselineCounts{Unchanged: 1}))
	})

	It("tells two connection findings of one source apart by their connection", func() {
		w := baselineWorld()
		r := w.check(network.RuleConnectionNeverDelivers)
		Expect(r.Findings).To(HaveLen(2), "the spec's premise: both are findings about BER-02")
		first := r.Findings[:1]

		c := network.Compare(r, network.DefaultConfig(), held(first...))

		Expect(c.Counts.Unchanged).To(Equal(1))
		Expect(c.Counts.New).To(Equal(1))
	})

	It("tells two expectations about one facility apart by name", func() {
		cfg := baselineConfig()
		r := network.New(&baselineWorld().s).Check(cfg)
		var expects []network.Finding
		for _, f := range r.Findings {
			if f.Rule == network.RuleExpect {
				expects = append(expects, f)
			}
		}
		Expect(expects).NotTo(BeEmpty())
		onlyOne := held()
		for _, f := range expects {
			if f.Evidence["expectation"] == "two-hubs" {
				onlyOne.Findings = append(onlyOne.Findings, f)
			}
		}

		c := network.Compare(network.Report{Findings: expects}, cfg, onlyOne)

		Expect(c.Counts.New).To(Equal(len(expects)-len(onlyOne.Findings)), "three-hubs was not in the baseline")
		Expect(c.Counts.New).NotTo(BeZero())
	})

	It("tells an expectation's under-reach from its over-reach of the same facility", func() {
		// atLeast 1, atMost 1: the same expectation, subject and profile can fail
		// from either side, and a store that went from 0 hubs to 2 is not unchanged.
		one := 1
		cfg := network.DefaultConfig()
		// Pinned, so role inference cannot decide the hubs differently in the two worlds.
		cfg.Hub = &network.Selector{Facilities: []string{"HUB-01", "HUB-02"}}
		cfg.Expect = []network.Expectation{{Name: "one-hub",
			For:           network.ExpectFor{Role: string(network.KindStore)},
			ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: 1, AtMost: &one}}}
		expectFor := func(w *world, subject string) network.Finding {
			GinkgoHelper()
			r := network.New(&w.s).Check(cfg)
			for _, f := range r.Findings {
				if f.Rule == network.RuleExpect && f.Subject == subject {
					return f
				}
			}
			Fail("no expect finding for " + subject)
			return network.Finding{}
		}
		under := expectFor(newWorld().hub("HUB-01").stores("BER", "DE", 1), "BER-01")
		over := expectFor(newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 1).
			edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}).
			edge("h2", "HUB-02", network.Target{Type: network.TypeManaged}), "BER-01")
		Expect(under.Evidence).To(HaveKey("want"), "the spec's premise: the lower bound failed")
		Expect(over.Evidence).To(HaveKey("max"), "the spec's premise: the upper bound failed")
		b, err := network.ReadBaseline(writeBaseline(marshal([]network.Finding{under})))
		Expect(err).NotTo(HaveOccurred())

		c := network.Compare(network.Report{Findings: []network.Finding{over}}, cfg, b)

		Expect(statuses(c)).To(Equal([]string{"new expect BER-01"}))
		Expect(c.Resolved).To(HaveLen(1), "the under-reach is gone")
	})

	It("keeps the kind of an expectation's finding in its key even when both carry the same profiles", func() {
		// Today a has finding has no profile and a reach finding has one, so the
		// profile already parts them; the kind must not depend on that.
		reach := network.Finding{Rule: network.RuleExpect, Subject: "BER-01",
			Evidence: map[string]any{"expectation": "dual", "have": 1, "want": 2}}
		has := network.Finding{Rule: network.RuleExpect, Subject: "BER-01",
			Evidence: map[string]any{"expectation": "dual", "has": []any{map[string]any{"field": "customAttributes.tier"}}}}

		c := network.Compare(network.Report{Findings: []network.Finding{reach}}, network.DefaultConfig(), held(reach, has))

		Expect(c.Resolved).To(Equal([]network.Finding{has}))
		Expect(statuses(c)).To(Equal([]string{"unchanged expect BER-01"}))
	})

	// An expectation with both a reach and a has fails a facility twice. The
	// findings share rule, subject, expectation and profile, and are told apart
	// only by the evidence each carries, so this is built from real checks.
	DescribeTable("tells an expectation's has finding from its reach finding about one facility",
		func(fixHas bool) {
			gold := "gold"
			expectation := func(atLeast int) network.Config {
				cfg := network.DefaultConfig()
				cfg.Expect = []network.Expectation{{Name: "dual",
					For:           network.ExpectFor{Role: string(network.KindStore)},
					ReachableFrom: &network.ExpectFrom{Role: string(network.KindHub), AtLeast: atLeast},
					Has:           map[string]network.Predicate{"customAttributes.tier": {Equals: &gold}}}}
				return cfg
			}
			ber1 := func(w *world) *network.Facility {
				for i := range w.s.Facilities {
					if w.s.Facilities[i].TenantFacilityID == "BER-01" {
						return &w.s.Facilities[i]
					}
				}
				Fail("no BER-01")
				return nil
			}
			about := func(r network.Report, key string) []network.Finding {
				var out []network.Finding
				for _, f := range r.Findings {
					if f.Rule == network.RuleExpect && f.Subject == "BER-01" && f.Evidence[key] != nil {
						out = append(out, f)
					}
				}
				return out
			}

			w := baselineWorld()
			ber1(w).CustomAttributes = json.RawMessage(`{"tier":"silver"}`)
			before := network.New(&w.s).Check(expectation(2))
			Expect(about(before, "has")).To(HaveLen(1), "the spec's premise: BER-01 fails the has")
			Expect(about(before, "have")).To(HaveLen(1), "the spec's premise: and the reach")
			b, err := network.ReadBaseline(writeBaseline(marshal(before.Findings)))
			Expect(err).NotTo(HaveOccurred())

			// One is fixed, the other is not.
			cfg := expectation(2)
			if fixHas {
				ber1(w).CustomAttributes = json.RawMessage(`{"tier":"gold"}`)
			} else {
				cfg = expectation(1)
			}
			after := network.New(&w.s).Check(cfg)
			fixed, kept := "has", "have"
			if !fixHas {
				fixed, kept = kept, fixed
			}
			Expect(about(after, fixed)).To(BeEmpty(), "the spec's premise: the %s finding is gone", fixed)
			Expect(about(after, kept)).To(HaveLen(1))

			c := network.Compare(after, cfg, b)

			// The reach fix applies to every store, so look at BER-01 alone.
			var resolved []network.Finding
			for _, f := range c.Resolved {
				if f.Rule == network.RuleExpect && f.Subject == "BER-01" {
					resolved = append(resolved, f)
				}
			}
			Expect(resolved).To(HaveLen(1))
			Expect(resolved[0].Evidence).To(HaveKey(fixed))
			Expect(c.Counts.New).To(BeZero())
			for _, f := range c.Findings {
				if f.Rule == network.RuleExpect && f.Subject == "BER-01" {
					Expect(f.Baseline).To(Equal(network.BaselineUnchanged))
					Expect(f.Evidence).To(HaveKey(kept))
				}
			}
		},
		Entry("when the has is fixed and the reach is not", true),
		Entry("when the reach is fixed and the has is not", false),
	)

	It("lists a baseline finding nothing matches any more as resolved", func() {
		gone := network.Finding{Rule: network.RuleOfflineRef, Subject: "OLD-01", Detail: "it is offline"}

		c := network.Compare(network.Report{}, network.DefaultConfig(), held(gone))

		Expect(c.Resolved).To(Equal([]network.Finding{gone}))
		Expect(c.Counts).To(Equal(network.BaselineCounts{Resolved: 1}))
		Expect(c.Findings).NotTo(BeNil(), "an empty list is [] in JSON, not null")
	})

	When("a rule did not run, was skipped, or ran on part of the network", func() {
		offline := network.Finding{Rule: network.RuleOfflineRef, Subject: "OLD-01"}

		It("does not call its baseline findings resolved when --rule left it out", func() {
			cfg := network.DefaultConfig()
			cfg.Rules = []string{network.RuleNoSource}

			c := network.Compare(network.Report{}, cfg, held(offline))

			Expect(c.Resolved).To(BeEmpty())
			Expect(c.NotCompared).To(Equal(1))
		})

		It("does not call connection findings resolved on a snapshot that predates what they read", func() {
			w := baselineWorld()
			before := w.check()
			w.s.SchemaVersion = 1
			r := w.check()
			Expect(r.Skipped).NotTo(BeEmpty(), "the spec's premise: the old snapshot skips the connection rules")

			c := network.Compare(r, network.DefaultConfig(), held(before.Findings...))

			Expect(c.Resolved).To(BeEmpty())
			Expect(c.NotCompared).To(Equal(2), "the two dead connections of BER-02")
		})

		It("does not call findings resolved that a scoped snapshot could not judge", func() {
			scoped := func() *network.Snapshot {
				s := snapshot(spec{target: to(ber1ID)})
				s.Scope = network.ScopeManaged
				return s
			}
			full := network.New(snapshot(spec{target: to(ber1ID)})).Check(network.DefaultConfig())
			Expect(subjects(full, network.RuleNoSource)).To(ContainElement("BER-02"),
				"the spec's premise: BER-02 is a gap on the complete snapshot")

			r := network.New(scoped()).Check(network.DefaultConfig())
			c := network.Compare(r, network.DefaultConfig(), held(full.Findings...))

			Expect(c.Resolved).To(BeEmpty(), "no-source was skipped: it found nothing because it did not look")
			Expect(c.NotCompared).To(BeNumerically(">=", 1))
		})

		It("does not call an expectation resolved that the check skipped", func() {
			r := network.Report{Skipped: []network.Skipped{{Rule: "two-hubs", Reason: "unread"}}}
			f := network.Finding{Rule: network.RuleExpect, Subject: "BER-01",
				Evidence: map[string]any{"expectation": "two-hubs"}}
			other := network.Finding{Rule: network.RuleExpect, Subject: "BER-01",
				Evidence: map[string]any{"expectation": "three-hubs"}}

			c := network.Compare(r, network.DefaultConfig(), held(f, other))

			Expect(c.NotCompared).To(Equal(1))
			Expect(c.Resolved).To(Equal([]network.Finding{other}), "only the expectation that ran is resolved")
		})

		It("does not call a rule resolved that ran on part of a peer group", func() {
			r := network.Report{Skipped: []network.Skipped{{Rule: network.RulePeerCoverage + " (hub)", Reason: "unread"}}}

			c := network.Compare(r, network.DefaultConfig(), held(peerGap("BER-11")))

			Expect(c.Resolved).To(BeEmpty())
			Expect(c.NotCompared).To(Equal(1))
		})

		It("does not call config-drift resolved when there is no config file to drift from", func() {
			drift := network.Finding{Rule: network.RuleConfigDrift, Subject: "HUB-01"}

			c := network.Compare(network.Report{}, network.DefaultConfig(), held(drift))
			Expect(c.Resolved).To(BeEmpty())
			Expect(c.NotCompared).To(Equal(1))

			cfg := network.DefaultConfig()
			cfg.FromFile = true
			c = network.Compare(network.Report{}, cfg, held(drift))
			Expect(c.Resolved).To(Equal([]network.Finding{drift}), "with a file, the rule ran and found nothing")
		})
	})

	Describe("a duplicate group that changes", func() {
		dup := func(ids ...any) network.Finding {
			return network.Finding{Rule: network.RuleDuplicateEdge, Subject: "BER-01",
				Evidence: map[string]any{"connections": ids}}
		}
		compare := func(now, before network.Finding) network.Comparison {
			return network.Compare(network.Report{Findings: []network.Finding{now}}, network.DefaultConfig(), held(before))
		}

		It("stays unchanged, and resolves nothing, when one copy is deleted and the others remain", func() {
			c := compare(dup("a", "b"), dup("a", "b", "c"))

			Expect(c.Counts).To(Equal(network.BaselineCounts{Unchanged: 1}))
			Expect(c.Resolved).To(BeEmpty())
		})

		It("is new only because of the copy that was added", func() {
			c := compare(dup("a", "b", "c"), dup("a", "b"))

			Expect(c.Counts).To(Equal(network.BaselineCounts{New: 1}))
			Expect(c.Resolved).To(BeEmpty())
		})

		It("does not mind the order the API listed the ids in", func() {
			c := compare(dup("c", "a", "b"), dup([]any{"b", "c", "a"}...))

			Expect(c.Counts).To(Equal(network.BaselineCounts{Unchanged: 1}))
		})

		It("stays unchanged when a group larger than the evidence cap loses its first copy", func() {
			group := func(skip int) network.Finding {
				w := germany()
				for i := range 12 {
					if i != skip {
						w.edge(fmt.Sprintf("c%02d", i), "HUB-01", network.Target{Type: network.TypeManaged},
							in(network.ContextTag, "express"))
					}
				}
				return finding(w.check(network.RuleDuplicateEdge), network.RuleDuplicateEdge, "HUB-01")
			}
			before, now := group(-1), group(0)
			Expect(before.Evidence["connections"]).To(HaveLen(12), "the premise: the group is bigger than the cap")

			c := compare(now, before)

			Expect(c.Counts).To(Equal(network.BaselineCounts{Unchanged: 1}))
			Expect(c.Resolved).To(BeEmpty())
		})

		It("is resolved once no copy of the old group is left", func() {
			c := network.Compare(network.Report{}, network.DefaultConfig(), held(dup("a", "b")))

			Expect(c.Counts).To(Equal(network.BaselineCounts{Resolved: 1}))
		})
	})

	It("keeps a strategy finding unchanged when the strategy and its node are renamed", func() {
		finding := func(subject string) network.Finding {
			return network.Finding{Rule: network.RuleStrategyFallback, Subject: subject,
				Evidence: map[string]any{"strategy": "s1", "node": "n1", "facility": "OLD-01"}}
		}

		c := network.Compare(network.Report{Findings: []network.Finding{finding("Winter › Fallback")}},
			network.DefaultConfig(), held(finding("Summer › Backup")))

		// The ids name the same node as before: only its label moved.
		Expect(c.Counts).To(Equal(network.BaselineCounts{Unchanged: 1}))
		Expect(c.Resolved).To(BeEmpty())
	})

	It("does not call a strategy's baseline findings resolved when its tree cannot be read now", func() {
		before := network.Finding{Rule: network.RuleStrategyInactive, Subject: "Live › Branch",
			Evidence: map[string]any{"strategy": "s1", "node": "n1", "nodes": 2}}
		standIn := network.Finding{Rule: network.RuleStrategyCategory, Subject: "Live",
			Detail:   "fft cannot read this routing strategy's tree, so its tree rules did not run: bad",
			Evidence: map[string]any{"strategy": "s1"}}
		elsewhere := network.Finding{Rule: network.RuleStrategyInactive, Subject: "Draft › Branch",
			Evidence: map[string]any{"strategy": "s2", "node": "n9", "nodes": 1}}

		c := network.Compare(network.Report{Findings: []network.Finding{standIn}}, network.DefaultConfig(),
			held(before, elsewhere))

		Expect(c.NotCompared).To(Equal(1), "the unreadable strategy's finding was not looked at")
		Expect(c.Resolved).To(Equal([]network.Finding{elsewhere}), "another strategy was read, and is clean")
	})

	It("does not call a finding the config now suppresses resolved", func() {
		gap := peerGap("BER-11")

		c := network.Compare(network.Report{Suppressed: []network.Finding{gap}}, network.DefaultConfig(), held(gap))

		Expect(c.Resolved).To(BeEmpty())
		Expect(c.NowSuppressed).To(Equal(1))
	})
})
