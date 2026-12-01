package network_test

import (
	"fmt"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// crossdockLegs is six suppliers, each with a free leg into the crossdock XD-01 and
// two legs to the stores at 5 EUR. The legs are wildcards, as most connections
// are: the crossdock leg narrowed to XD-01 by a FACILITY entry, the store legs
// by excluding XD-01. Every zero is an outlier against the store legs, which is
// the deliberate decision a connection suppression is for.
func crossdockLegs() *world {
	w := newWorld().hub("XD-01").stores("BER", "DE", 3)
	for i := 1; i <= 6; i++ {
		sup := fmt.Sprintf("SUP-%02d", i)
		w.supplier(sup).
			edge(sup+"-xd", sup, network.Target{Type: network.TypeManaged}, in(network.ContextFacility, id("XD-01"))).
			cost(sup+"-xd", 0, "EUR").
			edge(sup+"-a", sup, except(network.TypeManaged, "XD-01")).cost(sup+"-a", 5, "EUR").
			edge(sup+"-b", sup, except(network.TypeManaged, "XD-01")).cost(sup+"-b", 5, "EUR")
	}
	return w
}

// connections is the ids of the connections a list of findings is about.
func connections(fs []network.Finding) []string {
	out := []string{}
	for _, f := range fs {
		out = append(out, f.Evidence["connection"].(string))
	}
	return out
}

var xdLegs = []string{"SUP-01-xd", "SUP-02-xd", "SUP-03-xd", "SUP-04-xd", "SUP-05-xd", "SUP-06-xd"}

var _ = Describe("suppressing connection-* findings by connection", func() {
	check := func(w *world, text string) network.Report {
		GinkgoHelper()
		// Only the connection rules: the store legs of a supplier are the same
		// connection twice, which duplicate-edge would report.
		lf, err := parse(strings.Replace(text, "version: 1\n",
			"version: 1\nrules: [connection-never-delivers, connection-no-cutoff, connection-cost-outlier]\n", 1))
		Expect(err).NotTo(HaveOccurred())
		return network.New(&w.s).Check(lf.Settings(today))
	}
	// suppress is a file with one cost-outlier suppression whose connection is
	// match, a YAML flow mapping.
	suppress := func(match string) string {
		return "version: 1\nsuppress:\n  - rule: connection-cost-outlier\n    connection: " + match +
			"\n    reason: crossdock legs are priced at zero by design\n    until: 2027-03-31\n"
	}
	none := "version: 1\n"

	It("reports the free crossdock legs when nothing suppresses them", func() {
		r := check(crossdockLegs(), none)

		Expect(connections(r.Findings)).To(ConsistOf(xdLegs))
	})

	It("silences exactly the connections into the target, and still reports the source's other connections", func() {
		w := crossdockLegs()
		w.edgeByID("SUP-01-b").Costs[0].Amount = 50

		r := check(w, suppress("{to: {facilities: [XD-01]}}"))

		Expect(connections(r.Findings)).To(Equal([]string{"SUP-01-b"}), "a decimal point gone astray on SUP-01")
		Expect(connections(r.Suppressed)).To(ConsistOf(xdLegs))
	})

	It("matches a wildcard only when every facility it can lead to is a target the entry names", func() {
		// The store legs reach BER-01 to BER-03: naming one of them is not enough.
		w := crossdockLegs()
		w.edgeByID("SUP-01-b").Costs[0].Amount = 50

		Expect(connections(check(w, suppress("{to: {facilities: [BER-01]}}")).Findings)).To(ContainElement("SUP-01-b"))
		Expect(connections(check(w, suppress("{to: {facilities: [BER-01, BER-02, BER-03]}}")).Findings)).
			NotTo(ContainElement("SUP-01-b"))
	})

	It("never matches a connection to customers by its target, which is no facility", func() {
		r := check(lanes(append([]string{"z"}, numbered("p", 6)...)...).cost("z", 0, "EUR").
			cost("p1", 5, "EUR").cost("p2", 5, "EUR").cost("p3", 5, "EUR").
			cost("p4", 5, "EUR").cost("p5", 5, "EUR").cost("p6", 5, "EUR"),
			suppress("{to: {type: MANAGED_FACILITY}}"))

		Expect(connections(r.Findings)).To(Equal([]string{"z"}))
	})

	It("narrows by source", func() {
		r := check(crossdockLegs(), suppress("{from: {facilities: [SUP-01, SUP-02]}, to: {facilities: [XD-01]}}"))

		Expect(connections(r.Suppressed)).To(ConsistOf("SUP-01-xd", "SUP-02-xd"))
		Expect(connections(r.Findings)).To(ConsistOf("SUP-03-xd", "SUP-04-xd", "SUP-05-xd", "SUP-06-xd"))
	})

	It("takes a role for either end", func() {
		r := check(crossdockLegs(), "version: 1\nroles:\n  crossdock: {facilities: [XD-01]}\nsuppress:\n"+
			"  - {rule: connection-cost-outlier, connection: {from: {role: supplier}, to: {role: crossdock}}, reason: r, until: 2027-03-31}\n")

		Expect(r.Findings).To(BeEmpty())
		Expect(connections(r.Suppressed)).To(ConsistOf(xdLegs))
	})

	Describe("when the connection's reach includes an offline facility", func() {
		// The xd legs are narrowed to XD-01 and XD-02, and XD-02 is closed: a
		// closed facility is not one a connection can lead to, and no role holds
		// it, so naming only XD-01 has to be enough.
		withOfflineXD := func() *world {
			w := crossdockLegs()
			w.facility("XD-02", network.TypeManaged, "OFFLINE", "DE")
			w.s.ValueSets = append(w.s.ValueSets, []string{id("XD-01"), id("XD-02")})
			at := len(w.s.ValueSets) - 1
			for _, leg := range xdLegs {
				w.edgeByID(leg).Context[0].Values = at
			}
			return w
		}

		It("matches a role that holds the online facility only", func() {
			r := check(withOfflineXD(), "version: 1\nroles:\n  crossdock: {facilities: [XD-01, XD-02]}\nsuppress:\n"+
				"  - {rule: connection-cost-outlier, connection: {to: {role: crossdock}}, reason: r, until: 2027-03-31}\n")

			Expect(r.Findings).To(BeEmpty())
			Expect(connections(r.Suppressed)).To(ConsistOf(xdLegs))
		})

		It("matches a selector that names the online facility only", func() {
			r := check(withOfflineXD(), suppress("{to: {facilities: [XD-01]}}"))

			Expect(r.Findings).To(BeEmpty())
			Expect(connections(r.Suppressed)).To(ConsistOf(xdLegs))
		})

		It("still matches nothing when the connection reaches only closed facilities", func() {
			w := withOfflineXD()
			w.s.ValueSets = append(w.s.ValueSets, []string{id("XD-02")})
			at := len(w.s.ValueSets) - 1
			w.edgeByID("SUP-01-xd").Context[0].Values = at

			r := check(w, "version: 1\nroles:\n  crossdock: {facilities: [XD-01]}\nsuppress:\n"+
				"  - {rule: connection-cost-outlier, connection: {to: {role: crossdock}}, reason: r, until: 2027-03-31}\n")

			Expect(connections(r.Suppressed)).NotTo(ContainElement("SUP-01-xd"))
			Expect(connections(r.Findings)).To(ContainElement("SUP-01-xd"))
		})

		It("matches a connection that leads only to a closed facility the end names", func() {
			// The finding names the closed target, so the suppression written
			// from its text has to work: dropping the closed facility before
			// consulting to would make it silently do nothing.
			w := withOfflineXD()
			w.s.ValueSets = append(w.s.ValueSets, []string{id("XD-02")})
			at := len(w.s.ValueSets) - 1
			for _, leg := range xdLegs {
				w.edgeByID(leg).Context[0].Values = at
			}

			r := check(w, suppress("{to: {facilities: [XD-02]}}"))

			Expect(r.Findings).To(BeEmpty())
			Expect(connections(r.Suppressed)).To(ConsistOf(xdLegs))
		})
	})

	Describe("by category", func() {
		// tagged gives the crossdock legs of SUP-01 and SUP-02 a CATEGORY entry, the
		// first naming the category, the second keeping it out.
		tagged := func() *world {
			w := crossdockLegs()
			w.s.ValueSets = append(w.s.ValueSets, []string{"CROSSDOCK"})
			at := len(w.s.ValueSets) - 1
			e1, e2 := w.edgeByID("SUP-01-xd"), w.edgeByID("SUP-02-xd")
			e1.Context = append(e1.Context, network.ContextEntry{Type: network.ContextCategory, Values: at})
			e2.Context = append(e2.Context, network.ContextEntry{Type: network.ContextCategory, Operator: network.OperatorNot, Values: at})
			return w
		}

		It("matches a connection limited to one of the categories, and not one that keeps it out", func() {
			r := check(tagged(), suppress("{categories: [CROSSDOCK, OTHER]}"))

			Expect(connections(r.Suppressed)).To(Equal([]string{"SUP-01-xd"}))
			Expect(connections(r.Findings)).To(ContainElement("SUP-02-xd"))
		})

		It("needs every key it gives to hold", func() {
			r := check(tagged(), suppress("{from: {facilities: [SUP-02]}, categories: [CROSSDOCK]}"))

			Expect(r.Suppressed).To(BeEmpty())
		})
	})

	It("suppresses nothing once it has expired", func() {
		r := check(crossdockLegs(), strings.Replace(suppress("{to: {facilities: [XD-01]}}"), "2027-03-31", "2026-11-01", 1))

		Expect(r.Suppressed).To(BeEmpty())
		Expect(r.Findings).To(HaveLen(6))
	})

	It("accepts only the rule it names", func() {
		w := crossdockLegs()
		for _, sup := range []string{"SUP-01", "SUP-02", "SUP-03", "SUP-04", "SUP-05"} {
			w.cutoff(sup+"-xd", cutoffMonday).cutoff(sup+"-a", cutoffMonday).cutoff(sup+"-b", cutoffMonday)
		}
		w.cutoff("SUP-06-a", cutoffMonday).cutoff("SUP-06-b", cutoffMonday)

		r := check(w, strings.Replace(suppress("{to: {facilities: [XD-01]}}"),
			"connection-cost-outlier", "connection-no-cutoff", 1))

		Expect(connections(r.Suppressed)).To(Equal([]string{"SUP-06-xd"}))
		Expect(subjects(r, network.RuleConnectionCostOutlier)).To(HaveLen(6))
	})
})

var _ = Describe("the target of a connection-* finding", func() {
	It("names the facility a wildcard is narrowed to, and * for one that reaches several", func() {
		w := crossdockLegs()
		w.edgeByID("SUP-01-b").Costs[0].Amount = 50

		r := w.check(network.RuleConnectionCostOutlier)

		xd := finding(r, network.RuleConnectionCostOutlier, "SUP-02")
		Expect(xd.Evidence).To(HaveKeyWithValue("target", "XD-01"))
		Expect(xd.Detail).To(HavePrefix("connection SUP-02-xd of SUP-02 to XD-01 has a fallback cost of 0 EUR"))
		for _, f := range r.Findings {
			if f.Evidence["connection"] == "SUP-01-b" {
				Expect(f.Evidence).To(HaveKeyWithValue("target", "*"))
				Expect(f.Detail).To(HavePrefix("connection SUP-01-b of SUP-01 to any MANAGED_FACILITY has"))
			}
		}
	})

	It("names the facility a connection names, by its tenant id, or as written when it is not in the snapshot", func() {
		all := []string{"MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY"}
		w := newWorld().hub("HUB-01").stores("BER", "DE", 1).
			edge("named", "HUB-01", to(id("BER-01"))).nonDelivery("named", weekdays(all...)).
			edge("gone", "HUB-01", to("urn:fft:facility:tenantFacilityId:OLD-01")).nonDelivery("gone", weekdays(all...))

		r := w.check(network.RuleConnectionNeverDelivers)

		byConn := map[string]any{}
		for _, f := range r.Findings {
			byConn[f.Evidence["connection"].(string)] = f.Evidence["target"]
		}
		Expect(byConn).To(Equal(map[string]any{"named": "BER-01", "gone": "urn:fft:facility:tenantFacilityId:OLD-01"}))
	})

	It("is on every finding of all three rules", func() {
		w := crossdockLegs()
		for _, sup := range []string{"SUP-01", "SUP-02", "SUP-03", "SUP-04", "SUP-05", "SUP-06"} {
			w.cutoff(sup+"-a", cutoffMonday).cutoff(sup+"-b", cutoffMonday)
			if sup != "SUP-02" {
				w.cutoff(sup+"-xd", cutoffMonday)
			}
		}
		w.nonDelivery("SUP-03-a", weekdays("MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY"))

		r := w.check()

		rules := map[string]bool{}
		for _, f := range r.Findings {
			if strings.HasPrefix(f.Rule, "connection-") {
				rules[f.Rule] = true
				Expect(f.Evidence).To(HaveKey("target"), "%s %s", f.Rule, f.Detail)
			}
		}
		Expect(rules).To(HaveLen(3))
	})
})

var _ = Describe("a connection suppression in the config file", func() {
	const valid = "{rule: connection-cost-outlier, connection: {to: {facilities: [XD-01]}, categories: [CROSSDOCK]}, " +
		"reason: r, until: 2027-03-31}"
	file := func(entry string) string { return "version: 1\nsuppress:\n  - " + entry + "\n" }

	It("is read, and accepted by the decoder and the schema", func() {
		lf, err := parse(file(valid))

		Expect(err).NotTo(HaveOccurred())
		Expect(lf.Suppress[0].Connection.To.Facilities).To(Equal([]string{"XD-01"}))
		Expect(lf.Suppress[0].Connection.Categories).To(Equal(network.CategoryList{"CROSSDOCK"}))
		Expect(schemaValidates(file(valid))).To(Succeed())
	})

	It("is accepted on each connection rule, with a role at either end", func() {
		for _, rule := range []string{"connection-never-delivers", "connection-no-cutoff", "connection-cost-outlier"} {
			text := file("{rule: " + rule + ", connection: {from: {role: supplier}, to: {where: {address.country: DE}}}, reason: r, until: 2027-03-31}")
			Expect(parseErr(text)).NotTo(HaveOccurred(), rule)
			Expect(schemaValidates(text)).To(Succeed(), rule)
		}
	})

	DescribeTable("is refused, by validate and by the schema",
		func(entry, path, want string) {
			text := file(entry)
			_, err := parse(text)

			Expect(err).To(HaveOccurred())
			ps := problems(err)
			Expect(ps).To(HaveLen(1), "%v", ps)
			Expect(ps[0].Path).To(Equal(path))
			Expect(ps[0].Message).To(ContainSubstring(want))
			Expect(schemaValidates(text)).NotTo(Succeed())
		},
		Entry("on a rule that is not about a connection",
			"{rule: offline-ref, connection: {to: {facilities: [XD-01]}}, reason: r, until: 2027-03-31}",
			"suppress[0].connection", "offline-ref findings are not about a connection"),
		Entry("beside a facility",
			"{rule: connection-cost-outlier, facility: SUP-01, connection: {to: {facilities: [XD-01]}}, reason: r, until: 2027-03-31}",
			"suppress[0]", "not several"),
		Entry("beside a where",
			"{rule: connection-cost-outlier, where: {address.country: DE}, connection: {to: {facilities: [XD-01]}}, reason: r, until: 2027-03-31}",
			"suppress[0]", "not several"),
		Entry("empty",
			"{rule: connection-cost-outlier, connection: {}, reason: r, until: 2027-03-31}",
			"suppress[0].connection", "is empty"),
		Entry("with an empty category list",
			"{rule: connection-cost-outlier, connection: {categories: []}, reason: r, until: 2027-03-31}",
			"suppress[0].connection.categories", "is empty"),
		Entry("with a blank category",
			"{rule: connection-cost-outlier, connection: {categories: [\"\"]}, reason: r, until: 2027-03-31}",
			"suppress[0].connection.categories[0]", "is empty"),
		Entry("with an end that names nothing",
			"{rule: connection-cost-outlier, connection: {to: {}}, reason: r, until: 2027-03-31}",
			"suppress[0].connection.to", "name the target"),
		Entry("with an end that is both a role and a selector",
			"{rule: connection-cost-outlier, connection: {from: {role: supplier, type: SUPPLIER}}, reason: r, until: 2027-03-31}",
			"suppress[0].connection.from", "not both"),
		Entry("with a type that is none",
			"{rule: connection-cost-outlier, connection: {to: {type: CUSTOMER}}, reason: r, until: 2027-03-31}",
			"suppress[0].connection.to.type", "must be MANAGED_FACILITY or SUPPLIER"),
		Entry("with a field that is none",
			"{rule: connection-cost-outlier, connection: {to: {where: {colour: red}}}, reason: r, until: 2027-03-31}",
			"suppress[0].connection.to.where.colour", "unknown field"),
	)

	It("is refused on an expectation's name, whose findings are about stores", func() {
		_, err := parse("version: 1\nexpect:\n  - {name: two-hubs, for: {role: store}, reachableFrom: {role: hub, atLeast: 2}}\n" +
			"suppress:\n  - {rule: two-hubs, connection: {to: {facilities: [XD-01]}}, reason: r, until: 2027-03-31}\n")

		ps := problems(err)
		Expect(ps).To(HaveLen(1))
		Expect(ps[0].Message).To(HavePrefix("two-hubs findings are not about a connection"))
	})

	It("says only once that a rule it does not know is wrong", func() {
		_, err := parse(file("{rule: connection-cost-outlire, connection: {to: {facilities: [XD-01]}}, reason: r, until: 2027-03-31}"))

		ps := problems(err)
		Expect(ps).To(HaveLen(1))
		Expect(ps[0].Path).To(Equal("suppress[0].rule"))
	})

	It("is refused with an unknown role, naming the line it is on", func() {
		_, err := parse("version: 1\nsuppress:\n  - rule: connection-cost-outlier\n    connection:\n      to:\n" +
			"        role: crossdock\n    reason: r\n    until: 2027-03-31\n")

		ps := problems(err)
		Expect(ps).To(HaveLen(1))
		Expect(ps[0]).To(Equal(network.Problem{Line: 6, Path: "suppress[0].connection.to.role",
			Message: `must be one of hub, store, supplier, not "crossdock"`}))
	})

	Describe("given a snapshot", func() {
		unmatched := func(text string) []network.Problem {
			GinkgoHelper()
			lf, err := parse(text)
			Expect(err).NotTo(HaveOccurred())
			return lf.Unmatched(network.New(&crossdockLegs().s))
		}
		paths := func(ps []network.Problem) []string {
			out := []string{}
			for _, p := range ps {
				out = append(out, p.Path+": "+p.Message)
			}
			return out
		}

		It("is quiet when everything it names is in the network", func() {
			w := crossdockLegs()
			w.s.ValueSets = append(w.s.ValueSets, []string{"CROSSDOCK"})
			e := w.edgeByID("SUP-01-xd")
			e.Context = append(e.Context, network.ContextEntry{Type: network.ContextCategory, Values: len(w.s.ValueSets) - 1})
			lf, err := parse(file(valid))
			Expect(err).NotTo(HaveOccurred())

			Expect(lf.Unmatched(network.New(&w.s))).To(BeEmpty())
		})

		It("names a facility, a selector, a role and a category that match nothing", func() {
			got := unmatched("version: 1\nroles:\n  crossdock: {where: {customAttributes.kind: crossdock}}\nsuppress:\n" +
				"  - {rule: connection-cost-outlier, connection: {from: {facilities: [SUP-99]}, to: {role: crossdock}, " +
				"categories: [CROSSDOCK]}, reason: r, until: 2027-03-31}\n")

			Expect(paths(got)).To(ConsistOf(
				"suppress[0].connection.from.facilities[0]: SUP-99 is not a facility in the snapshot",
				"suppress[0].connection.from: selects no facility in the snapshot",
				"suppress[0].connection.to.role: no facility in the snapshot plays crossdock",
				"suppress[0].connection.categories[0]: CROSSDOCK is not named by any connection's CATEGORY entry in the snapshot",
				"roles.crossdock: selects no facility in the snapshot",
			))
		})

		It("does not count a category only a NOT entry names, which no connection is limited to", func() {
			w := crossdockLegs()
			w.s.ValueSets = append(w.s.ValueSets, []string{"CROSSDOCK"})
			e := w.edgeByID("SUP-01-xd")
			e.Context = append(e.Context, network.ContextEntry{Type: network.ContextCategory, Operator: network.OperatorNot,
				Values: len(w.s.ValueSets) - 1})
			lf, err := parse(file("{rule: connection-cost-outlier, connection: {categories: [CROSSDOCK]}, reason: r, until: 2027-03-31}"))
			Expect(err).NotTo(HaveOccurred())

			Expect(lf.Unmatched(network.New(&w.s))).To(HaveLen(1))
		})
	})
})
