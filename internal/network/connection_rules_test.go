package network_test

import (
	"encoding/json"
	"fmt"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// lanes is a network of one store, BER-01, sending to customers over the edges
// it is given. Every connection is from the same kind of source to the same type
// of target, so all of them are each other's peers.
func lanes(ids ...string) *world {
	fixture := newWorld().stores("BER", "DE", 1)
	for _, edgeID := range ids {
		fixture.edge(edgeID, "BER-01", network.Target{Type: network.TypeCustomer})
	}
	return fixture
}

// numbered is the ids prefix1..prefixN.
func numbered(prefix string, count int) []string {
	out := make([]string, count)
	for i := range out {
		out[i] = fmt.Sprintf("%s%d", prefix, i+1)
	}
	return out
}

func (w *world) edgeByID(edgeID string) *network.Edge {
	GinkgoHelper()
	for i := range w.s.Edges {
		if w.s.Edges[i].ID == edgeID {
			return &w.s.Edges[i]
		}
	}
	Fail("no edge " + edgeID)
	return nil
}

// schedule interns a schedule as a crawl would, and returns its index.
func (w *world) schedule(raw string) *int {
	GinkgoHelper()
	Expect(json.Valid([]byte(raw))).To(BeTrue(), raw)
	for i, schedule := range w.s.Schedules {
		if string(schedule) == raw {
			return &i
		}
	}
	w.s.Schedules = append(w.s.Schedules, json.RawMessage(raw))
	i := len(w.s.Schedules) - 1
	return &i
}

func (w *world) cost(edgeID string, amount float64, currency string) *world {
	edge := w.edgeByID(edgeID)
	edge.Costs = append(edge.Costs, network.Cost{Amount: amount, Currency: currency})
	return w
}

func (w *world) cutoff(edgeID, raw string) *world {
	w.edgeByID(edgeID).Cutoffs = w.schedule(raw)
	return w
}

func (w *world) nonDelivery(edgeID, raw string) *world {
	w.edgeByID(edgeID).NonDelivery = w.schedule(raw)
	return w
}

const (
	cutoffMonday = `{"weekdays":[{"day":"MONDAY","cutoffConfigurations":[{"time":"12:00"}]}],"overwrites":[]}`
	// A weekday with no configuration is a day without a cut-off, not a cut-off.
	cutoffEmptyDay  = `{"weekdays":[{"day":"MONDAY","cutoffConfigurations":[]}],"overwrites":[]}`
	cutoffOverwrite = `{"weekdays":[],"overwrites":[{"date":"2026-12-24","cutoffConfigurations":[{"time":"09:00"}]}]}`
)

func weekdays(days ...string) string {
	encoded, err := json.Marshal([]map[string]any{{"country": "DE", "recurringNonDeliveryWeekdays": days,
		"nonDeliveryDays": []any{}, "nonDeliveryDaysPerProvince": []any{}}})
	Expect(err).NotTo(HaveOccurred())
	return string(encoded)
}

var _ = Describe("the connection rules", func() {
	Describe("connection-never-delivers", func() {
		all := []string{"MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY"}

		It("reports a connection whose recurring non-delivery weekdays cover all seven days", func() {
			// given
			fixture := lanes("dead", "weekdays-closed", "fine").
				nonDelivery("dead", weekdays(all...)).
				nonDelivery("weekdays-closed", weekdays(all[:6]...))

			// when
			report := fixture.check(network.RuleConnectionNeverDelivers)

			// then
			Expect(subjects(report, network.RuleConnectionNeverDelivers)).To(Equal([]string{"BER-01"}))
			issue := finding(report, network.RuleConnectionNeverDelivers, "BER-01")
			Expect(issue.Detail).To(Equal("connection dead of BER-01 to customers never delivers to DE: all seven weekdays are non-delivery days"))
			Expect(issue.Evidence).To(HaveKeyWithValue("connection", "dead"))
			Expect(issue.Evidence).To(HaveKeyWithValue("target", "*"))
			Expect(issue.Evidence).To(HaveKeyWithValue("targetType", network.TypeCustomer))
			Expect(issue.Evidence).To(HaveKeyWithValue("countries", []string{"DE"}))
			Expect(issue.Next).NotTo(BeEmpty())
		})

		It("stays silent for single dates, however many, which leave the other days open", func() {
			// given
			dates := make([]map[string]any, 0, 400)
			for range 400 {
				dates = append(dates, map[string]any{"nonDeliveryDay": "2026-12-25", "nonDeliveryType": "RECURRING"})
			}
			raw, err := json.Marshal([]map[string]any{{"country": "DE", "recurringNonDeliveryWeekdays": []any{},
				"nonDeliveryDays": dates, "nonDeliveryDaysPerProvince": []any{}}})
			Expect(err).NotTo(HaveOccurred())

			// when
			report := lanes("holidays").nonDelivery("holidays", string(raw)).check(network.RuleConnectionNeverDelivers)

			// then
			Expect(report.Findings).To(BeEmpty())
		})

		It("stays silent for a connection with no non-delivery days, or whose table it cannot read", func() {
			// given
			fixture := lanes("none", "odd").nonDelivery("odd", `{"unexpected":true}`)

			// when
			report := fixture.check(network.RuleConnectionNeverDelivers)

			// then
			Expect(report.Findings).To(BeEmpty())
		})

		It("names every country that is closed, once, for one connection", func() {
			// given
			raw, err := json.Marshal([]map[string]any{
				{"country": "DE", "recurringNonDeliveryWeekdays": all},
				{"country": "AT", "recurringNonDeliveryWeekdays": all[:2]},
				{"country": "CH", "recurringNonDeliveryWeekdays": all},
			})
			Expect(err).NotTo(HaveOccurred())

			// when
			report := lanes("x").nonDelivery("x", string(raw)).check(network.RuleConnectionNeverDelivers)

			// then
			Expect(finding(report, network.RuleConnectionNeverDelivers, "BER-01").Evidence).To(
				HaveKeyWithValue("countries", []string{"CH", "DE"}))
		})
	})

	Describe("connection-no-cutoff", func() {
		// withCutoffs is peers many connections that have a cut-off, and one, "odd",
		// that has none.
		withCutoffs := func(peers int) *world {
			fixture := lanes(append(numbered("p", peers), "odd")...)
			for _, connectionID := range numbered("p", peers) {
				fixture.cutoff(connectionID, cutoffMonday)
			}
			return fixture
		}

		It("reports a connection with none where its peers have one", func() {
			// when
			report := withCutoffs(6).check(network.RuleConnectionNoCutoff)

			// then
			Expect(subjects(report, network.RuleConnectionNoCutoff)).To(Equal([]string{"BER-01"}))
			issue := finding(report, network.RuleConnectionNoCutoff, "BER-01")
			Expect(issue.Detail).To(Equal("connection odd of BER-01 to customers has no cut-off time on any day, " +
				"though 100% of the other store connections to a CUSTOMER do"))
			Expect(issue.Evidence).To(HaveKeyWithValue("connection", "odd"))
			Expect(issue.Evidence).To(HaveKeyWithValue("peers", 6))
			Expect(issue.Evidence).To(HaveKeyWithValue("peersWithCutoff", 6))
			Expect(report.Findings).To(HaveLen(1), "the connections that have a cut-off stay silent")
		})

		It("treats a weekday without a configuration as no cut-off, and an overwrite as one", func() {
			// given
			fixture := withCutoffs(6)
			fixture.cutoff("odd", cutoffEmptyDay)

			// when / then
			Expect(fixture.check(network.RuleConnectionNoCutoff).Findings).To(HaveLen(1))

			fixture.cutoff("odd", cutoffOverwrite)

			Expect(fixture.check(network.RuleConnectionNoCutoff).Findings).To(BeEmpty())
		})

		It("stays silent where the peers are split, because two ways of working are not a mistake", func() {
			// given
			fixture := lanes(numbered("p", 8)...)
			for _, connectionID := range numbered("p", 5) {
				fixture.cutoff(connectionID, cutoffMonday)
			}

			// when
			report := fixture.check(network.RuleConnectionNoCutoff)

			// then
			Expect(report.Findings).To(BeEmpty(), "5 of 7 peers is 71%, under the 80% bar")
		})

		It("reports where exactly 80% of the peers have one", func() {
			// when / then
			report := withCutoffs(4).check(network.RuleConnectionNoCutoff)
			Expect(report.Findings).To(BeEmpty(), "4 peers are too few to say anything")

			fixture := lanes(numbered("p", 6)...)
			for _, connectionID := range numbered("p", 4) {
				fixture.cutoff(connectionID, cutoffMonday)
			}
			Expect(fixture.check(network.RuleConnectionNoCutoff).Findings).To(HaveLen(2),
				"the two without one each have 4 of 5 peers (80%) with one")
		})

		It("compares only connections of the same kind of source and the same type of target", func() {
			// given
			fixture := withCutoffs(6)
			fixture.edge("to-store", "BER-01", network.Target{Type: network.TypeManaged})

			// when
			report := fixture.check(network.RuleConnectionNoCutoff)

			// then
			Expect(report.Findings).To(HaveLen(1))
			Expect(report.Findings[0].Evidence).To(HaveKeyWithValue("connection", "odd"))
		})

		It("stays silent where everything lacks one", func() {
			// when
			report := lanes(numbered("p", 10)...).check(network.RuleConnectionNoCutoff)

			// then
			Expect(report.Findings).To(BeEmpty())
		})
	})

	Describe("connection-cost-outlier", func() {
		typical := []float64{4.5, 4.8, 5, 5.2, 5.5, 5}

		// priced is one connection per amount, p1.., all in EUR.
		priced := func(amounts ...float64) *world {
			fixture := lanes(numbered("p", len(amounts))...)
			for i, amount := range amounts {
				fixture.cost(fmt.Sprintf("p%d", i+1), amount, "EUR")
			}
			return fixture
		}
		check := func(fixture *world) network.Report { return fixture.check(network.RuleConnectionCostOutlier) }

		It("reports a cost of zero where its peers cost something", func() {
			// when
			report := check(priced(append([]float64{0}, typical...)...))

			// then
			Expect(report.Findings).To(HaveLen(1))
			issue := finding(report, network.RuleConnectionCostOutlier, "BER-01")
			Expect(issue.Detail).To(Equal("connection p1 of BER-01 to customers has a fallback cost of 0 EUR, which is zero (median 5 over 6 peers)"))
			Expect(issue.Evidence).To(HaveKeyWithValue("connection", "p1"))
			Expect(issue.Evidence).To(HaveKeyWithValue("cost", 0.0))
			Expect(issue.Evidence).To(HaveKeyWithValue("peerMedian", 5.0))
			Expect(issue.Evidence).To(HaveKeyWithValue("peers", 6))
		})

		It("reports a cost far above or far below the median, and not one that is merely different", func() {
			// when
			report := check(priced(append([]float64{50, 0.5, 9, 1.2}, typical...)...))

			// then
			ids := []string{}
			for _, issue := range report.Findings {
				ids = append(ids, issue.Evidence["connection"].(string))
			}
			Expect(ids).To(Equal([]string{"p1", "p2"}), "9 and 1.2 are within 5× of the median")
			Expect(report.Findings[0].Detail).To(ContainSubstring("is 10.0× the peer median"))
			Expect(report.Findings[1].Detail).To(ContainSubstring("is 10.0× below the peer median"))
		})

		It("stays silent where the connections cost about the same", func() {
			// when
			report := check(priced(typical...))

			// then
			Expect(report.Findings).To(BeEmpty())
		})

		It("stays silent where the peers are all free, because pricing nothing is a choice", func() {
			// when
			report := check(priced(0, 0, 0, 0, 0, 0, 0, 0))

			// then
			Expect(report.Findings).To(BeEmpty())
		})

		It("stays silent for a group too small to have a median", func() {
			// when / then
			Expect(check(priced(0, 5, 5, 5, 5)).Findings).To(BeEmpty(), "4 peers")
			Expect(check(priced(0, 5, 5, 5, 5, 5)).Findings).To(HaveLen(1), "5 peers")
		})

		It("compares one currency only with itself", func() {
			// given
			fixture := priced(append([]float64{}, typical...)...)
			fixture.edge("pounds", "BER-01", network.Target{Type: network.TypeCustomer}).cost("pounds", 500, "GBP")

			// when
			report := check(fixture)

			// then
			Expect(report.Findings).To(BeEmpty())
		})

		It("counts connections as peers, not their costs", func() {
			// given
			// p1 carries two EUR costs and has four other connections: one short
			// of minPeers, though its own second cost would make it five samples.
			fixture := priced(0, 5, 5, 5, 5)
			fixture.cost("p1", 0, "EUR")

			Expect(check(fixture).Findings).To(BeEmpty(), "4 other connections")

			fixture.edge("p6", "BER-01", network.Target{Type: network.TypeCustomer}).cost("p6", 5, "EUR")

			// when
			report := check(fixture)

			// then
			Expect(report.Findings).To(HaveLen(2), "both zero costs of p1, now with 5 other connections")
			Expect(report.Findings[0].Evidence).To(HaveKeyWithValue("peers", 5))
			Expect(report.Findings[0].Evidence).To(HaveKeyWithValue("peerMedian", 5.0))
		})

		It("leaves a connection's own costs out of the median it is judged against", func() {
			// given
			// Counting p1's own three zeros, the median of the group would be 0
			// and nothing could be reported.
			fixture := priced(0, 5, 5, 5, 5, 5)
			fixture.cost("p1", 0, "EUR").cost("p1", 0, "EUR")

			// when
			report := check(fixture)

			// then
			Expect(report.Findings).To(HaveLen(3))
			Expect(report.Findings[0].Evidence).To(HaveKeyWithValue("peerMedian", 5.0))
		})

		It("compares a price per unit only with prices per the same unit", func() {
			// given
			fixture := priced(append([]float64{}, typical...)...)
			edge := fixture.edgeByID("p1")
			edge.Costs = append(edge.Costs, network.Cost{Amount: 90, Currency: "EUR", Unit: "KILOGRAM"})

			// when
			report := check(fixture)

			// then
			Expect(report.Findings).To(BeEmpty())
		})

		It("compares connections to the same target only", func() {
			// given
			fixture := priced(append([]float64{0}, typical...)...)
			fixture.edge("elsewhere", "BER-01", network.Target{Type: network.TypeCustomer, FacilityRef: "somewhere"}).
				cost("elsewhere", 100, "EUR")

			// when
			report := check(fixture)

			// then
			Expect(report.Findings).To(HaveLen(1))
			Expect(report.Findings[0].Evidence).To(HaveKeyWithValue("connection", "p1"))
		})
	})

	Describe("on a snapshot that predates these fields", func() {
		old := func() *world {
			fixture := lanes(numbered("p", 8)...)
			for i, connectionID := range numbered("p", 8) {
				fixture.cost(connectionID, float64(i), "EUR")
			}
			fixture.s.SchemaVersion = 1
			return fixture
		}

		It("runs none of them, and names each as skipped", func() {
			// when
			report := old().check()

			// then
			for _, issue := range report.Findings {
				Expect(issue.Rule).NotTo(HavePrefix("connection-"), "the details it would judge are not there")
			}
			Expect(report.Skipped).To(ConsistOf(
				HaveField("Rule", network.RuleConnectionNeverDelivers),
				HaveField("Rule", network.RuleConnectionNoCutoff),
				HaveField("Rule", network.RuleConnectionCostOutlier)))
			Expect(report.Skipped[0].Reason).To(ContainSubstring("take a new one with fft network snapshot"))
		})

		It("names only the ones that were asked for", func() {
			// when
			report := old().check(network.RuleConnectionNoCutoff, network.RulePeerCoverage)

			// then
			Expect(report.Skipped).To(ConsistOf(HaveField("Rule", network.RuleConnectionNoCutoff)))
		})

		It("skips nothing on a current snapshot", func() {
			// given
			fixture := old()
			fixture.s.SchemaVersion = network.SchemaVersion

			// when
			report := fixture.check()

			// then
			Expect(report.Skipped).To(BeEmpty())
		})

		It("tells a snapshot that has the details from one that predates them", func() {
			// when / then
			Expect((&network.Snapshot{SchemaVersion: 1}).HasConnectionDetails()).To(BeFalse())
			Expect((&network.Snapshot{SchemaVersion: 2}).HasConnectionDetails()).To(BeTrue())
		})
	})

	It("lists the rules in RuleIDs, before config-drift", func() {
		// when
		ids := network.RuleIDs()

		// then
		Expect(ids).To(ContainElements(network.RuleConnectionNeverDelivers, network.RuleConnectionNoCutoff,
			network.RuleConnectionCostOutlier))
		Expect(ids[len(ids)-1]).To(Equal(network.RuleConfigDrift))
	})
})
