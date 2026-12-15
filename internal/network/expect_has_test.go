package network_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

const (
	supplierPath = "customAttributes.suppliers[].tenantFacilityId"

	// crossdockListed is the example of the issue: the stores that take part in
	// the crossdock must list XD-01 among their suppliers.
	crossdockListed = `version: 1
expect:
  - name: crossdock-supplier-listed
    for: {role: store, where: {address.country: DE, customAttributes.crossdockEnabled: true}}
    has:
      customAttributes.suppliers[].tenantFacilityId: {contains: XD-01}
`
)

// crossdockWorld is the stores of germany with the supplier lists that feed a
// crossdock's connections: BER-01 lists XD-01, BER-02 lists another supplier,
// BER-03 lists none, and BER-04 does not take part.
func crossdockWorld() *world {
	return germany().
		attrs("BER-01", `{"crossdockEnabled":true,"suppliers":[{"tenantFacilityId":"XD-01"},{"tenantFacilityId":"SUP-01"}]}`).
		attrs("BER-02", `{"crossdockEnabled":true,"suppliers":[{"tenantFacilityId":"SUP-01"}]}`).
		attrs("BER-03", `{"crossdockEnabled":true}`).
		attrs("BER-04", `{"crossdockEnabled":false,"suppliers":[]}`)
}

// hasBlock is an expectation with only a has, written as a block, in front of
// which the file puts `version: 1`. Line 6 is the field.
func hasBlock(field string) string {
	return "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    has:\n      " + field + "\n"
}

// emptyReach and hasDE are an expectation's reachableFrom written with nothing
// in it, and a has to put beside it.
const (
	emptyReach = "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    reachableFrom: {}\n"
	hasDE      = "    has:\n      address.country: {equals: DE}\n"
)

var _ = Describe("an expectation on facility data (has)", func() {
	Describe("the file format", func() {
		It("reads a field path with [] and its predicate, with no reachableFrom", func() {
			// when
			loaded, err := parse(crossdockListed)

			// then
			Expect(err).NotTo(HaveOccurred())
			want := "XD-01"
			Expect(loaded.Expect[0].Has).To(Equal(map[string]network.Predicate{supplierPath: {Contains: &want}}))
			Expect(loaded.Expect[0].ReachableFrom).To(BeNil())
		})

		It("reads a key with [] written in flow style when it is quoted", func() {
			// when
			loaded, err := parse("version: 1\nexpect:\n  - {name: e, for: {role: store}, has: {\"customAttributes.suppliers[].id\": {contains: XD-01}}}\n")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Expect[0].Has).To(HaveKey("customAttributes.suppliers[].id"))
		})

		It("reads a number and a boolean as the text where would compare them as", func() {
			// when
			loaded, err := parse(hasBlock("customAttributes.n: {in: [5, true, DE]}"))

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Expect[0].Has["customAttributes.n"].In).To(Equal([]string{"5", "true", "DE"}))
		})

		It("writes has back as JSON, without an empty reachableFrom", func() {
			// given
			loaded, err := parse(crossdockListed)
			Expect(err).NotTo(HaveOccurred())

			// when
			encoded, err := json.Marshal(loaded.Expect[0])

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(encoded)).To(MatchJSON(`{
				"name": "crossdock-supplier-listed",
				"for": {"role": "store", "where": {"address.country": "DE", "customAttributes.crossdockEnabled": "true"}},
				"has": {"customAttributes.suppliers[].tenantFacilityId": {"contains": "XD-01"}}
			}`))
		})

		const predicates = "equals, contains, in, exists or notExists"
		onePredicate := "name one predicate: " + predicates

		DescribeTable("names the line and the path of every has it cannot use",
			func(text string, line int, path, message string) {
				// when
				_, err := parse(text)

				// then
				Expect(problems(err)).To(ContainElement(network.Problem{Line: line, Path: path, Message: message}))
			},
			Entry("an unknown predicate", hasBlock("customAttributes.k: {includes: XD-01}"), 6, "",
				`unknown predicate "includes": want `+predicates),
			Entry("a predicate that is not a map", hasBlock("customAttributes.k: XD-01"), 6, "",
				"write what the field must hold as {equals: …}, {contains: …}, {in: […]}, {exists: true} or {notExists: true}"),
			Entry("two predicates on one field", hasBlock("customAttributes.k: {equals: a, contains: b}"), 6,
				"expect[0].has.customAttributes.k", onePredicate),
			Entry("no predicate on a field", hasBlock("customAttributes.k: {}"), 6,
				"expect[0].has.customAttributes.k", onePredicate),
			Entry("an empty in", hasBlock("customAttributes.k: {in: []}"), 6,
				"expect[0].has.customAttributes.k", "in is empty: list the values the field may hold"),
			Entry("exists: false", hasBlock("customAttributes.k: {exists: false}"), 6,
				"expect[0].has.customAttributes.k", "write exists: true; for a field that must not be set, write notExists: true"),
			Entry("notExists: false", hasBlock("customAttributes.k: {notExists: false}"), 6,
				"expect[0].has.customAttributes.k", "write notExists: true; for a field that must be set, write exists: true"),
			Entry("a field outside the address and customAttributes", hasBlock("address.city: {equals: Berlin}"), 6,
				"expect[0].has.address.city",
				"unknown field: want address.country, address.postalCode or customAttributes.<key>; dots go into nested objects and [] takes each element of a list"),
			Entry("a facility group, which only where reads", hasBlock("group: {equals: G}"), 6,
				"expect[0].has.group",
				"unknown field: want address.country, address.postalCode or customAttributes.<key>; dots go into nested objects and [] takes each element of a list"),
			Entry("an index into a list", hasBlock("customAttributes.suppliers[0]: {equals: XD-01}"), 6,
				"expect[0].has.customAttributes.suppliers[0]",
				"unknown field: want address.country, address.postalCode or customAttributes.<key>; dots go into nested objects and [] takes each element of a list"),
			Entry("an empty has", "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    has: {}\n", 5, "expect[0].has",
				"is empty: name a field and what it must hold, or leave has out"),
			Entry("neither reachableFrom nor has", "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n", 3, "expect[0]",
				"say what the facilities must meet: reachableFrom, has, or both"),
			// A written reachableFrom is validated as written, with or without a
			// has beside it, never read as left out.
			Entry("an empty reachableFrom", "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    reachableFrom: {}\n", 5,
				"expect[0].reachableFrom", "name the sources: a role (one of hub, store, supplier), or facilities, where or type"),
			Entry("an empty reachableFrom beside a has", emptyReach+hasDE, 5,
				"expect[0].reachableFrom", "name the sources: a role (one of hub, store, supplier), or facilities, where or type"),
			Entry("an atLeast of 0", "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 0}\n", 5,
				"expect[0].reachableFrom.atLeast", "must be at least 1"),
			Entry("an atLeast of 0 beside a has", "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 0}\n"+hasDE, 5,
				"expect[0].reachableFrom.atLeast", "must be at least 1"),
			Entry("profiles without reachableFrom",
				"version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    profiles: [{orderType: restock}]\n    has:\n      customAttributes.k: {exists: true}\n",
				5, "expect[0].profiles", "scopes reach to order profiles: add reachableFrom, or leave profiles out"),
		)

		// The schema is what an editor tells the user while typing, so it must
		// not accept what the decoder refuses, nor refuse what it accepts.
		refused := map[string]string{
			"an unknown predicate":             hasBlock("customAttributes.k: {includes: XD-01}"),
			"a predicate that is not a map":    hasBlock("customAttributes.k: XD-01"),
			"two predicates on one field":      hasBlock("customAttributes.k: {equals: a, contains: b}"),
			"no predicate on a field":          hasBlock("customAttributes.k: {}"),
			"an empty in":                      hasBlock("customAttributes.k: {in: []}"),
			"exists: false":                    hasBlock("customAttributes.k: {exists: false}"),
			"notExists: false":                 hasBlock("customAttributes.k: {notExists: false}"),
			"a field outside address":          hasBlock("address.city: {equals: Berlin}"),
			"a facility group":                 hasBlock("group: {equals: G}"),
			"an index into a list":             hasBlock("customAttributes.suppliers[0]: {equals: a}"),
			"an empty has":                     "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    has: {}\n",
			"neither reachableFrom nor has":    "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n",
			"profiles without reachableFrom":   "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    profiles: [{orderType: restock}]\n    has:\n      customAttributes.k: {exists: true}\n",
			"an empty reachableFrom, alone":    "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    reachableFrom: {}\n",
			"a key that is not a field path":   hasBlock("customAttributes.: {exists: true}"),
			"a [] that does not end a key":     hasBlock("customAttributes.a[]x: {exists: true}"),
			"a list of values for an equals":   hasBlock("customAttributes.k: {equals: [a, b]}"),
			"a map for a contains":             hasBlock("customAttributes.k: {contains: {a: b}}"),
			"a string where exists wants true": hasBlock("customAttributes.k: {exists: yes please}"),
		}
		accepted := map[string]string{
			"the issue's example":           crossdockListed,
			"has with a nested path":        hasBlock("customAttributes.owner.region: {equals: north}"),
			"has with a country":            hasBlock("address.country: {in: [DE, AT]}"),
			"has with a number":             hasBlock("customAttributes.n: {equals: 5}"),
			"has with a boolean":            hasBlock("customAttributes.b: {contains: true}"),
			"exists":                        hasBlock("customAttributes.k: {exists: true}"),
			"notExists":                     hasBlock("customAttributes.k: {notExists: true}"),
			"a quoted [] key in flow style": "version: 1\nexpect:\n  - {name: e, for: {role: store}, has: {\"customAttributes.suppliers[].id\": {contains: XD-01}}}\n",
			"has with reachableFrom": "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n" +
				"    reachableFrom: {role: hub, atLeast: 1}\n    has:\n      customAttributes.k: {exists: true}\n",
			"profiles with reachableFrom and has": "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    profiles: [{orderType: restock}]\n" +
				"    reachableFrom: {role: hub, atLeast: 1}\n    has:\n      customAttributes.k: {exists: true}\n",
			"reachableFrom alone": "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 1}\n",
		}

		for name, text := range refused {
			It("is refused by the decoder and by its JSON Schema: "+name, func() {
				// when
				_, err := parse(text)
				schemaErr := schemaValidates(text)

				// then
				Expect(err).To(HaveOccurred(), "the decoder")
				Expect(schemaErr).NotTo(Succeed(), "the schema")
			})
		}
		for name, text := range accepted {
			It("is accepted by the decoder and by its JSON Schema: "+name, func() {
				// when
				_, err := parse(text)
				schemaErr := schemaValidates(text)

				// then
				Expect(err).NotTo(HaveOccurred(), "the decoder")
				Expect(schemaErr).To(Succeed(), "the schema")
			})
		}
	})

	Describe("checking", func() {
		It("reports one finding for a store whose field lacks the value, naming the field and its value", func() {
			// when
			report := checkWith(crossdockWorld(), crossdockListed)

			// then
			Expect(subjects(report, network.RuleExpect)).To(ConsistOf("BER-02", "BER-03"))
			issue := finding(report, network.RuleExpect, "BER-02")
			Expect(issue.Detail).To(Equal("crossdock-supplier-listed: customAttributes.suppliers[].tenantFacilityId is [SUP-01], and should contain XD-01"))
			Expect(issue.Facilities).To(Equal([]string{"BER-02"}))
			Expect(issue.Profiles).To(BeEmpty())
			Expect(issue.Evidence).To(HaveKeyWithValue("expectation", "crossdock-supplier-listed"))
			Expect(issue.Evidence["has"]).To(Equal([]map[string]any{{
				"field": supplierPath, "predicate": "contains", "want": "XD-01", "value": []string{"SUP-01"},
			}}))
			Expect(issue.Next).To(Equal("Run `fft facility get BER-02` to see its fields and correct the value — or, if the expectation is wrong for it, narrow its 'for'."))
		})

		It("says a field is not set when the facility does not carry it", func() {
			// when
			report := checkWith(crossdockWorld(), crossdockListed)

			// then
			issue := finding(report, network.RuleExpect, "BER-03")
			Expect(issue.Detail).To(Equal("crossdock-supplier-listed: customAttributes.suppliers[].tenantFacilityId is not set, and should contain XD-01"))
			Expect(issue.Evidence["has"]).To(Equal([]map[string]any{{
				"field": supplierPath, "predicate": "contains", "want": "XD-01", "value": []string{},
			}}), "an empty list, not null, so a consumer can always iterate it")
		})

		It("leaves out the facilities for.where does not select", func() {
			// when
			report := checkWith(crossdockWorld(), crossdockListed)

			// then
			Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("BER-04"), "it does not take part")
			Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("BER-05"), "it has no attributes")
		})

		It("words a single value of a field that is not a list as that value", func() {
			// given
			text := "version: 1\nexpect:\n  - name: region\n    for: {role: store, where: {address.country: DE}}\n    has:\n      customAttributes.region: {equals: south}\n"

			// when
			issue := finding(checkWith(crossdockWorld().attrs("BER-01", `{"region":"north"}`), text), network.RuleExpect, "BER-01")

			// then
			Expect(issue.Detail).To(Equal("region: customAttributes.region is north, and should equal south"))
		})

		It("reports one finding per facility however many fields fail, listing each in order", func() {
			// given
			text := "version: 1\nexpect:\n  - name: both\n    for: {role: store, where: {customAttributes.crossdockEnabled: true}}\n    has:\n" +
				"      customAttributes.suppliers[].tenantFacilityId: {contains: XD-01}\n" +
				"      address.country: {in: [AT, CH]}\n"

			// when
			report := checkWith(crossdockWorld(), text)

			// then
			Expect(subjects(report, network.RuleExpect)).To(ConsistOf("BER-01", "BER-02", "BER-03"))
			issue := finding(report, network.RuleExpect, "BER-02")
			Expect(issue.Detail).To(Equal("both: address.country is DE, and should be one of [AT, CH]; " +
				"customAttributes.suppliers[].tenantFacilityId is [SUP-01], and should contain XD-01"))
			Expect(issue.Evidence["has"]).To(HaveLen(2))
			Expect(issue.Evidence["has"].([]map[string]any)[0]).To(HaveKeyWithValue("field", "address.country"))
		})

		DescribeTable("each predicate",
			func(attrs, has string, holds bool) {
				// given
				fixture := germany().attrs("BER-01", attrs)
				text := "version: 1\nexpect:\n  - name: e\n    for: {role: store, where: {customAttributes.mark: x}}\n    has:\n      " + has + "\n"

				// when
				report := checkWith(fixture, text)

				// then
				if holds {
					Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
				} else {
					Expect(subjects(report, network.RuleExpect)).To(ConsistOf("BER-01"))
				}
			},
			Entry("equals on a scalar that is that value", `{"mark":"x","kind":"a"}`, "customAttributes.kind: {equals: a}", true),
			Entry("equals on a scalar that is another value", `{"mark":"x","kind":"b"}`, "customAttributes.kind: {equals: a}", false),
			Entry("equals on a field that is not set", `{"mark":"x"}`, "customAttributes.kind: {equals: a}", false),
			Entry("equals on a list whose every element is that value", `{"mark":"x","tags":["a","a"]}`, "customAttributes.tags[]: {equals: a}", true),
			Entry("equals on a list with another element among them", `{"mark":"x","tags":["a","b"]}`, "customAttributes.tags[]: {equals: a}", false),
			Entry("contains on a list with that element", `{"mark":"x","tags":["a","b"]}`, "customAttributes.tags[]: {contains: b}", true),
			Entry("contains on a list without it", `{"mark":"x","tags":["a","b"]}`, "customAttributes.tags[]: {contains: c}", false),
			Entry("contains on a scalar is equality", `{"mark":"x","kind":"abc"}`, "customAttributes.kind: {contains: abc}", true),
			Entry("contains on a scalar is not a substring match", `{"mark":"x","kind":"abc"}`, "customAttributes.kind: {contains: b}", false),
			Entry("in a list that has the value", `{"mark":"x","kind":"a"}`, "customAttributes.kind: {in: [a, b]}", true),
			Entry("in a list that lacks the value", `{"mark":"x","kind":"c"}`, "customAttributes.kind: {in: [a, b]}", false),
			Entry("in on a list needs every element listed", `{"mark":"x","tags":["a","c"]}`, "customAttributes.tags[]: {in: [a, b]}", false),
			Entry("in on a field that is not set", `{"mark":"x"}`, "customAttributes.kind: {in: [a, b]}", false),
			Entry("exists on a field that is set", `{"mark":"x","kind":"a"}`, "customAttributes.kind: {exists: true}", true),
			Entry("exists on a field that is not set", `{"mark":"x"}`, "customAttributes.kind: {exists: true}", false),
			Entry("exists on a field that is null", `{"mark":"x","kind":null}`, "customAttributes.kind: {exists: true}", false),
			Entry("exists on an empty string, which where reads as not set", `{"mark":"x","kind":""}`, "customAttributes.kind: {exists: true}", false),
			Entry("notExists on a field that is not set", `{"mark":"x"}`, "customAttributes.kind: {notExists: true}", true),
			Entry("notExists on a field that is set", `{"mark":"x","kind":"a"}`, "customAttributes.kind: {notExists: true}", false),
			Entry("an empty list fails exists", `{"mark":"x","tags":[]}`, "customAttributes.tags[]: {exists: true}", false),
			Entry("an empty list passes notExists", `{"mark":"x","tags":[]}`, "customAttributes.tags[]: {notExists: true}", true),
			Entry("a number is compared as where compares it", `{"mark":"x","n":5}`, "customAttributes.n: {equals: 5}", true),
			Entry("a boolean is compared as where compares it", `{"mark":"x","b":true}`, "customAttributes.b: {equals: true}", true),
			Entry("a number is not its text", `{"mark":"x","n":"five"}`, "customAttributes.n: {equals: 5}", false),
			Entry("[] over a value that is not a list reads nothing", `{"mark":"x","tags":"a"}`, "customAttributes.tags[]: {exists: true}", false),
			Entry("[] over a value that is not a list passes notExists", `{"mark":"x","tags":"a"}`, "customAttributes.tags[]: {notExists: true}", true),
			Entry("a path that ends at a list reads its elements", `{"mark":"x","tags":["a","b"]}`, "customAttributes.tags: {contains: a}", true),
			Entry("a dot goes into a nested object", `{"mark":"x","owner":{"region":"north"}}`, "customAttributes.owner.region: {equals: north}", true),
			Entry("a dot into something that is not an object reads nothing", `{"mark":"x","owner":"north"}`, "customAttributes.owner.region: {exists: true}", false),
			Entry("[] then a dot reads each element's field", `{"mark":"x","s":[{"id":"a"},{"other":1},{"id":"b"}]}`, "customAttributes.s[].id: {in: [a, b]}", true),
			Entry("the country of the address", `{"mark":"x"}`, "address.country: {equals: DE}", true),
			Entry("a country that is another", `{"mark":"x"}`, "address.country: {equals: AT}", false),
		)

		Context("with reachableFrom too", func() {
			// BER-11 is the store HUB-02 does not reach; BER-01 lists no XD-01 but
			// both hubs reach it.
			both := "version: 1\nexpect:\n  - name: both\n    for: {role: store, where: {customAttributes.crossdockEnabled: true}}\n" +
				"    reachableFrom: {role: hub, atLeast: 2}\n    has:\n      customAttributes.suppliers[].tenantFacilityId: {contains: XD-01}\n"
			newFixture := func() *world {
				return crossdockWorld().
					attrs("BER-11", `{"crossdockEnabled":true,"suppliers":[]}`)
			}

			It("reports the field and the reach separately, so both must hold", func() {
				// when
				report := checkWith(newFixture(), both)

				// then
				var have, has []string
				for _, issue := range report.Findings {
					if issue.Rule != network.RuleExpect {
						continue
					}
					if _, ok := issue.Evidence["has"]; ok {
						has = append(has, issue.Subject)
					}
					if _, ok := issue.Evidence["have"]; ok {
						have = append(have, issue.Subject)
					}
				}
				Expect(has).To(ConsistOf("BER-02", "BER-03", "BER-11"))
				Expect(have).To(ConsistOf("BER-11"))
				Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("BER-01"), "it lists XD-01 and both hubs reach it")
			})

			It("still checks has when the reach part is skipped", func() {
				// given
				text := "version: 1\nexpect:\n  - name: both\n    for: {role: store, where: {customAttributes.crossdockEnabled: true}}\n" +
					"    reachableFrom: {role: hub, atLeast: 1, maxCost: 5}\n    has:\n      customAttributes.suppliers[].tenantFacilityId: {contains: XD-01}\n"

				// when
				report := checkWith(newFixture(), text)

				// then
				Expect(report.Skipped).To(ConsistOf(HaveField("Rule", "both")))
				Expect(subjects(report, network.RuleExpect)).To(ConsistOf("BER-02", "BER-03", "BER-11"))
			})

			It("lets a suppression by the expectation's name and facility accept both parts", func() {
				// given
				text := both + "suppress:\n  - {rule: both, facility: BER-11, reason: accepted, until: 2999-01-01}\n"

				// when
				report := checkWith(newFixture(), text)

				// then
				Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("BER-11"))
				var accepted []string
				for _, issue := range report.Suppressed {
					accepted = append(accepted, issue.Subject)
				}
				Expect(accepted).To(Equal([]string{"BER-11", "BER-11"}))
			})

			It("lets a where suppression accept a has finding", func() {
				// given
				text := crossdockListed + "suppress:\n  - {rule: crossdock-supplier-listed, where: {customAttributes.crossdockEnabled: true}, reason: accepted, until: 2999-01-01}\n"

				// when
				report := checkWith(crossdockWorld(), text)

				// then
				Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
				Expect(report.Suppressed).To(HaveLen(2))
			})
		})
	})

	Describe("a number or a boolean in customAttributes", func() {
		// An ERP id past 2^53 is not representable as a float64: read through one,
		// it is another id, and a facility that holds the right one fails.
		newFixture := func() *world {
			return germany().attrs("BER-01", `{"erp": 9007199254740993, "ratio": 1.0, "flag": true, "label": "1.0", "version": "2.10", "ref": "1e2", "shout": "TRUE"}`)
		}
		holds := func(field, predicate string) []string {
			GinkgoHelper()
			report := checkWith(newFixture(), "version: 1\nexpect:\n  - name: e\n    for: {role: store, where: {address.country: DE}}\n    has:\n      customAttributes."+
				field+": "+predicate+"\n")
			var failing []string
			for _, issue := range report.Findings {
				if issue.Rule == network.RuleExpect && issue.Subject == "BER-01" {
					failing = append(failing, issue.Detail)
				}
			}
			return failing
		}

		It("keeps the digits of a 64-bit integer", func() {
			// when
			failing := holds("erp", "{equals: 9007199254740993}")

			// then
			Expect(failing).To(BeEmpty())
		})

		It("does not take the neighbouring integer for it", func() {
			// when
			// 9007199254740992 is what a float64 reads the id as.
			failing := holds("erp", "{equals: 9007199254740992}")

			// then
			Expect(failing).To(ConsistOf(
				"e: customAttributes.erp is 9007199254740993, and should equal 9007199254740992"))
		})

		DescribeTable("meets a predicate however the file spells the value",
			func(field, predicate string) {
				// when
				failing := holds(field, predicate)

				// then
				Expect(failing).To(BeEmpty())
			},
			Entry("1.0 for a 1.0", "ratio", "{equals: 1.0}"),
			Entry("1 for a 1.0", "ratio", "{equals: 1}"),
			Entry("1e0 for a 1.0", "ratio", "{equals: 1e0}"),
			Entry("a list holding the number", "ratio", "{in: [2, 1]}"),
			Entry("a contains on the number", "ratio", "{contains: 1.00}"),
			Entry("True for a true", "flag", "{equals: True}"),
			Entry("TRUE in a list for a true", "flag", "{in: [false, TRUE]}"),
			Entry("a string, as the string it is", "label", "{equals: \"1.0\"}"),
		)

		DescribeTable("still refuses a value that is not the one held",
			func(field, predicate string) {
				// when
				failing := holds(field, predicate)

				// then
				Expect(failing).NotTo(BeEmpty())
			},
			Entry("2 for a 1.0", "ratio", "{equals: 2}"),
			Entry("false for a true", "flag", "{equals: False}"),
			Entry("a word for a number", "ratio", "{equals: one}"),
			Entry("a number for a boolean", "flag", "{equals: 1}"),
			// The field holds a string, so it is text: the author quoting "2.1"
			// says so, and a version 2.10 is not 2.1.
			Entry("a quoted 2.1 for the string 2.10", "version", "{equals: \"2.1\"}"),
			Entry("a number for the string 1e2", "ref", "{equals: 100}"),
			Entry("a boolean for the string TRUE", "shout", "{equals: true}"),
			Entry("a contains on the string 2.10", "version", "{contains: 2.1}"),
			Entry("a list of numbers for the string 1e2", "ref", "{in: [100, 1]}"),
		)

		It("reads a number as text of the document, whatever its size", func() {
			// when
			// An exponent big.Rat would expand to hundreds of megabytes is text.
			failing := holds("ratio", "{equals: 1e999999999}")

			// then
			Expect(failing).NotTo(BeEmpty())
		})

		It("selects by value in a where, as has does", func() {
			// when
			// where: {n: 1} must select a facility holding 1.0, or where and has
			// disagree about the same value in one file.
			report := checkWith(newFixture(), "version: 1\nexpect:\n  - name: e\n    for: {role: store, where: {customAttributes.ratio: 1}}\n"+
				"    has:\n      address.country: {equals: AT}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(ConsistOf("BER-01"))
		})

		It("does not select a string by value in a where", func() {
			// when
			report := checkWith(newFixture(), "version: 1\nexpect:\n  - name: e\n    for: {role: store, where: {customAttributes.version: 2.1}}\n"+
				"    has:\n      address.country: {equals: AT}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("BER-01"))
		})

		It("keeps the digits in a where as well", func() {
			// when
			report := checkWith(newFixture(), "version: 1\nexpect:\n  - name: e\n    for: {role: store, where: {customAttributes.erp: 9007199254740993}}\n"+
				"    has:\n      address.country: {equals: AT}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(ConsistOf("BER-01"))
		})
	})

	Describe("against a snapshot", func() {
		const typo = "version: 1\nexpect:\n  - name: e\n    for: {role: store}\n    has:\n      customAttributes.supplier[].tenantFacilityId: {contains: XD-01}\n"

		It("reports a has field no facility in the snapshot carries, with its line", func() {
			// given
			loaded, err := parse(typo)
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&crossdockWorld().s))

			// then
			Expect(got).To(ConsistOf(network.Problem{Line: 6, Path: "expect[0].has.customAttributes.supplier[].tenantFacilityId",
				Message: "no facility in the snapshot carries customAttributes.supplier[].tenantFacilityId, so every facility the expectation is about fails it"}))
		})

		It("says a notExists on such a field always holds", func() {
			// given
			loaded, err := parse(hasBlock("customAttributes.supplier[].id: {notExists: true}"))
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&crossdockWorld().s))

			// then
			Expect(got).To(ConsistOf(HaveField("Message",
				"no facility in the snapshot carries customAttributes.supplier[].id, so this check always holds")))
		})

		It("accepts a field some facility carries", func() {
			// given
			loaded, err := parse(crossdockListed)
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&crossdockWorld().s))

			// then
			Expect(got).To(BeEmpty())
		})

		It("accepts the country of the address", func() {
			// given
			loaded, err := parse(hasBlock("address.country: {equals: DE}"))
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&crossdockWorld().s))

			// then
			Expect(got).To(BeEmpty())
		})
	})
})
