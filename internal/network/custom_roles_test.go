package network_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// attrs gives a facility its customAttributes, as the snapshot carries them.
func (w *world) attrs(label, raw string) *world {
	for i := range w.s.Facilities {
		if w.s.Facilities[i].TenantFacilityID == label {
			w.s.Facilities[i].CustomAttributes = json.RawMessage(raw)
		}
	}
	return w
}

// shopNetwork is eleven branches and three webshops under two hubs. No hub
// reaches WEB-02 or the branch BER-11, and WEB-03 is offline.
func shopNetwork() *world {
	fixture := newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 11)
	for _, label := range []string{"WEB-01", "WEB-02"} {
		fixture.facility(label, network.TypeManaged, network.StatusOnline, "DE").attrs(label, `{"kind":"online"}`)
	}
	fixture.facility("WEB-03", network.TypeManaged, "OFFLINE", "DE").attrs("WEB-03", `{"kind":"online"}`)
	for i := range fixture.s.Facilities {
		if facility := &fixture.s.Facilities[i]; len(facility.TenantFacilityID) > 3 && facility.TenantFacilityID[:3] == "BER" {
			facility.CustomAttributes = json.RawMessage(`{"kind":"branch"}`)
		}
	}
	return fixture.
		edge("h1", "HUB-01", except(network.TypeManaged, "BER-11", "WEB-02")).
		edge("h2", "HUB-02", except(network.TypeManaged, "BER-11", "WEB-02"))
}

const shopRoles = `version: 1
roles:
  store:   {type: MANAGED_FACILITY, where: {customAttributes.kind: branch}}
  webshop: {type: MANAGED_FACILITY, where: {customAttributes.kind: online}}
`

const webshopsReachable = `expect:
  - name: webshops-reachable
    for: {role: webshop}
    reachableFrom: {role: hub, atLeast: 1}
`

var _ = Describe("user-defined roles", func() {
	check := func(fixture *world, text string) network.Report {
		GinkgoHelper()
		loaded, err := parse(text)
		Expect(err).NotTo(HaveOccurred())
		return network.New(&fixture.s).Check(loaded.Settings(today))
	}

	Describe("in the config file", func() {
		It("reads a role of the user's own with the selector shape of the built-in ones", func() {
			// when
			loaded, err := parse(shopRoles)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Roles.Custom).To(HaveKey("webshop"))
			Expect(loaded.Roles.Custom["webshop"].Where).To(Equal(map[string]string{"customAttributes.kind": "online"}))
			Expect(loaded.Roles.Custom).NotTo(HaveKey("store"), "a built-in stays on its own field")
			Expect(loaded.Roles.Store).NotTo(BeNil())
		})

		DescribeTable("still refuses a field a selector does not have",
			func(text, field string) {
				// when
				_, err := parse(text)

				// then
				Expect(problems(err)[0].Message).To(ContainSubstring("field " + field + " not found"))
			},
			Entry("in a custom role", "version: 1\nroles:\n  webshop: {typ: MANAGED_FACILITY}\n", "typ"),
			Entry("in a built-in one", "version: 1\nroles:\n  store: {typ: MANAGED_FACILITY}\n", "typ"),
		)

		It("writes JSON with the custom roles beside the built-in ones, as the YAML does", func() {
			// given
			loaded, err := parse(shopRoles + "  hub: {facilities: [HUB-01]}\n")
			Expect(err).NotTo(HaveOccurred())

			// when
			raw, err := json.Marshal(loaded.File)

			// then
			Expect(err).NotTo(HaveOccurred())

			var got struct{ Roles map[string]map[string]any }
			Expect(json.Unmarshal(raw, &got)).To(Succeed())
			Expect(got.Roles).To(HaveLen(3))
			Expect(got.Roles).To(HaveKey("hub"))
			Expect(got.Roles).To(HaveKey("store"))
			Expect(got.Roles["webshop"]).To(HaveKeyWithValue("type", "MANAGED_FACILITY"))

			var back network.File
			Expect(json.Unmarshal(raw, &back)).To(Succeed())
			Expect(back.Roles).To(Equal(loaded.Roles))
		})

		It("leaves the JSON of a file with built-in roles only as it was", func() {
			// given
			loaded, err := parse("version: 1\nroles:\n  hub: {facilities: [HUB-01]}\n")
			Expect(err).NotTo(HaveOccurred())

			// when
			raw, err := json.Marshal(loaded.File)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).To(Equal(`{"version":1,"roles":{"hub":{"facilities":["HUB-01"]}}}`))
		})

		It("leaves the roles out of the JSON of a file with none", func() {
			// given
			loaded, err := parse("version: 1\n")
			Expect(err).NotTo(HaveOccurred())

			// when
			raw, err := json.Marshal(loaded.File)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(raw)).To(Equal(`{"version":1}`))
		})
	})

	Describe("validating the file", func() {
		DescribeTable("refuses a role name that cannot be a role of its own",
			func(name, message string) {
				// when
				_, err := parse("version: 1\nroles:\n  " + name + ": {type: MANAGED_FACILITY}\n")

				// then
				Expect(problems(err)).To(ContainElement(HaveField("Message", ContainSubstring(message))))
				Expect(problems(err)[0]).To(HaveField("Path", "roles."+name))
				Expect(problems(err)[0]).To(HaveField("Line", 3))
			},
			Entry("a built-in in capitals, which would not name the built-in", "Hub", `role names are lower case, and "Hub" would not name the built-in "hub"`),
			Entry("the coverage matrix's column", "any", "reserved"),
			Entry("a name that is not a slug", "web_shop", "is not a role name"),
			Entry("a name that starts with a digit", "1shop", "is not a role name"),
			Entry("a built-in with two letters swapped", "stroe", `one typo away from the built-in role "store"`),
			Entry("a built-in with a letter added", "stores", `one typo away from the built-in role "store"`),
			Entry("a built-in with a letter missing", "suplier", `one typo away from the built-in role "supplier"`),
			Entry("a built-in with a letter replaced", "storr", `one typo away from the built-in role "store"`),
			Entry("a short built-in with a letter added", "hubs", `one typo away from the built-in role "hub"`),
		)

		DescribeTable("accepts a role name that is clear of the built-in ones",
			func(name string) {
				// when
				_, err := parse("version: 1\nroles:\n  " + name + ": {type: MANAGED_FACILITY}\n")

				// then
				Expect(err).NotTo(HaveOccurred())
			},
			Entry("webshop", "webshop"),
			Entry("with hyphens and digits", "dc-2"),
			Entry("a short word one letter off a short built-in", "pub"),
			Entry("a longer word", "outlet"),
		)

		It("refuses a custom role named like a built-in when the file is built in code", func() {
			// given
			loaded, err := parse("version: 1\n")
			Expect(err).NotTo(HaveOccurred())
			loaded.Roles.Custom = map[string]*network.Selector{"hub": {}}

			// when
			validation := loaded.Validate()

			// then
			Expect(validation).To(ContainElement(HaveField("Message", ContainSubstring(`"hub" is a built-in role`))))
		})

		It("refuses a custom role with no selector", func() {
			// when
			_, err := parse("version: 1\nroles:\n  webshop:\n")

			// then
			Expect(problems(err)).To(ConsistOf(HaveField("Message", ContainSubstring("say which facilities the role is"))))
		})

		It("keeps outDegree for the hub role, as for every other", func() {
			// when
			_, err := parse("version: 1\nroles:\n  webshop: {outDegree: relative}\n")

			// then
			Expect(problems(err)).To(ConsistOf(network.Problem{Line: 3, Path: "roles.webshop.outDegree",
				Message: "only the hub role is chosen by reach"}))
		})

		It("checks the selector of a custom role like any other", func() {
			// when
			_, err := parse("version: 1\nroles:\n  webshop: {type: WAREHOUSE, where: {colour: red}}\n")

			// then
			Expect(problems(err)).To(ConsistOf(
				HaveField("Path", "roles.webshop.type"),
				HaveField("Path", "roles.webshop.where.colour"),
			))
		})

		It("refuses an expectation naming a role nobody defined, listing the roles it could name", func() {
			// when
			_, err := parse(shopRoles + "expect:\n  - name: x\n    for: {role: outlet}\n    reachableFrom: {role: webshop, atLeast: 1}\n")

			// then
			Expect(problems(err)).To(ConsistOf(network.Problem{Line: 7, Path: "expect[0].for.role",
				Message: `must be one of hub, store, supplier, webshop, not "outlet"`}))
		})

		It("refuses the same name as the source of an expectation", func() {
			// when
			_, err := parse("version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: webshop, atLeast: 1}\n")

			// then
			Expect(problems(err)).To(ConsistOf(HaveField("Path", "expect[0].reachableFrom.role")))
		})

		It("accepts a custom role as the subject and as the source of an expectation", func() {
			// when
			_, err := parse(shopRoles + "expect:\n" +
				"  - {name: a, for: {role: webshop}, reachableFrom: {role: hub, atLeast: 1}}\n" +
				"  - {name: b, for: {role: store}, reachableFrom: {role: webshop, atLeast: 1}}\n")

			// then
			Expect(err).NotTo(HaveOccurred())
		})
	})

	Describe("validating the file against a snapshot", func() {
		It("warns about a role that selects no facility, a typo among them", func() {
			// given
			loaded, err := parse("version: 1\nroles:\n  webshop: {where: {customAttributes.kind: online}}\n  outlet: {where: {customAttributes.kind: outlet}}\n")
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&shopNetwork().s))

			// then
			Expect(got).To(ConsistOf(network.Problem{Line: 4, Path: "roles.outlet", Message: "selects no facility in the snapshot"}))
		})

		It("says nothing about a custom role that selects a facility", func() {
			// given
			loaded, err := parse(shopRoles)
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&shopNetwork().s))

			// then
			Expect(got).To(BeEmpty())
		})
	})

	Describe("its JSON Schema", func() {
		DescribeTable("agrees with the decoder about a custom role",
			func(text string, accepted bool) {
				// given
				_, decodeErr := parse(text)

				// when
				schemaErr := schemaValidates(text)

				// then
				Expect(decodeErr == nil).To(Equal(accepted), "decoder: %v", decodeErr)
				Expect(schemaErr == nil).To(Equal(accepted), "schema: %v", schemaErr)
			},
			Entry("a role with the selector shape", shopRoles+webshopsReachable, true),
			Entry("a custom role as the source", shopRoles+"expect:\n  - {name: b, for: {role: store}, reachableFrom: {role: webshop, atLeast: 1}}\n", true),
			Entry("outDegree on a custom role", "version: 1\nroles:\n  webshop: {outDegree: relative}\n", false),
			Entry("a field a selector does not have", "version: 1\nroles:\n  webshop: {typ: SUPPLIER}\n", false),
			Entry("a role name in capitals", "version: 1\nroles:\n  Webshop: {type: SUPPLIER}\n", false),
			Entry("a role named any", "version: 1\nroles:\n  any: {type: SUPPLIER}\n", false),
		)
	})

	Describe("checking a network", func() {
		It("reports the member of a custom role that no hub reaches, and only that one", func() {
			// when
			report := check(shopNetwork(), shopRoles+webshopsReachable)

			// then
			Expect(subjects(report, network.RuleExpect)).To(ConsistOf("WEB-02"))
			Expect(finding(report, network.RuleExpect, "WEB-02").Detail).To(Equal(
				"webshops-reachable: 0 hubs reach it, and at least 1 should"))
		})

		It("counts a custom role's online members only", func() {
			// when
			report := check(shopNetwork(), shopRoles)

			// then
			Expect(report.Roles.Custom).To(HaveLen(1))
			Expect(report.Roles.Custom["webshop"].Count()).To(Equal(2), "WEB-03 is offline")
			Expect(report.Roles.CustomNames()).To(Equal([]string{"webshop"}))
		})

		It("lists the custom roles in name order, whatever order the file wrote them", func() {
			// when
			report := check(shopNetwork(), "version: 1\nroles:\n  zoo: {where: {customAttributes.kind: online}}\n  web: {where: {customAttributes.kind: online}}\n")

			// then
			Expect(report.Roles.CustomNames()).To(Equal([]string{"web", "zoo"}))
		})

		It("lets a custom role be the source an expectation asks for", func() {
			// given
			fixture := shopNetwork().edge("w1", "WEB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")})

			// when
			report := check(fixture, shopRoles+"expect:\n  - {name: from-web, for: {role: store}, reachableFrom: {role: webshop, atLeast: 1}}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("BER-01"))
			Expect(subjects(report, network.RuleExpect)).To(HaveLen(10), "every other branch has no webshop reaching it")
			Expect(finding(report, network.RuleExpect, "BER-02").Detail).To(Equal(
				`from-web: 0 facilities in role "webshop" reach it, and at least 1 should`))
		})

		DescribeTable("words a reachableFrom role without inflecting the user's own word",
			func(role, detail, next string) {
				// given
				configText := "version: 1\nroles:\n  " + role + ": {where: {customAttributes.kind: online}}\n" +
					"expect:\n  - {name: x, for: {role: store}, reachableFrom: {role: " + role + ", atLeast: 1}}\n"

				// when
				issue := finding(check(shopNetwork(), configText), network.RuleExpect, "BER-01")

				// then
				Expect(issue.Detail).To(Equal(detail))
				Expect(issue.Next).To(HavePrefix(next))
			},
			Entry("a role whose name takes no regular s", "branch",
				`x: 0 facilities in role "branch" reach it, and at least 1 should`,
				`Find the facilities in role "branch" whose connections`),
			Entry("a hyphenated slug", "dc-eu",
				`x: 0 facilities in role "dc-eu" reach it, and at least 1 should`,
				`Find the facilities in role "dc-eu" whose connections`),
		)

		// atMost words its findings too, and must not inflect a custom role either.
		It("words an upper bound on a custom role without inflecting it", func() {
			// given
			fixture := shopNetwork().edge("w1", "WEB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")})
			configText := "version: 1\nroles:\n  branch: {where: {customAttributes.kind: online}}\n" +
				"expect:\n  - {name: x, for: {role: store}, reachableFrom: {role: branch, atMost: 0}}\n"

			// when
			issue := finding(check(fixture, configText), network.RuleExpect, "BER-01")

			// then
			Expect(issue.Detail).To(Equal(`x: WEB-01 reaches it, and at most 0 facilities in role "branch" should`))
			Expect(issue.Next).To(ContainSubstring(`should keep the facilities in role "branch" out`))
		})

		// A named set has no role, so the role lookup that guards a custom role
		// must not run for it, or it would report the empty role as undefined.
		It("judges a named set beside custom roles without looking up a role for it", func() {
			// given
			configText := shopRoles + "expect:\n  - {name: from-set, for: {role: webshop}, reachableFrom: {facilities: [HUB-01], atLeast: 1}}\n"

			// when
			report := check(shopNetwork(), configText)

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"WEB-02"}))
			Expect(finding(report, network.RuleExpect, "WEB-02").Evidence).To(HaveKeyWithValue("missing", ConsistOf("HUB-01")))
		})

		It("keeps the built-in noun for a built-in reachableFrom role", func() {
			// when
			issue := finding(check(shopNetwork(), shopRoles+webshopsReachable), network.RuleExpect, "WEB-02")

			// then
			Expect(issue.Next).To(HavePrefix("Find the hubs whose connections"))
		})

		It("narrows a custom role by where, and never widens it", func() {
			// when
			report := check(shopNetwork(), shopRoles+"expect:\n  - {name: w, for: {role: webshop, where: {customAttributes.kind: online}}, reachableFrom: {role: hub, atLeast: 1}}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(ConsistOf("WEB-02"), "a where cannot add facilities the role does not select")
		})

		It("does not change what the rules that find gaps by themselves report", func() {
			// given
			heuristics := func(report network.Report) []network.Finding {
				var out []network.Finding
				for _, issue := range report.Findings {
					if issue.Rule == network.RuleNoSource || issue.Rule == network.RulePeerCoverage {
						out = append(out, issue)
					}
				}
				return out
			}

			// when
			with := check(shopNetwork(), shopRoles+webshopsReachable)
			without := check(shopNetwork(), "version: 1\nroles:\n  store: {type: MANAGED_FACILITY, where: {customAttributes.kind: branch}}\n")

			// then
			Expect(heuristics(with)).To(Equal(heuristics(without)))
			Expect(with.Roles.Hubs).To(Equal(without.Roles.Hubs))
			Expect(with.Roles.Stores).To(Equal(without.Roles.Stores))
			Expect(with.Roles.Suppliers).To(Equal(without.Roles.Suppliers))
			Expect(with.Coverage).To(Equal(without.Coverage))
			Expect(subjects(with, network.RuleNoSource)).To(ConsistOf("BER-11"), "the branches are still judged, and the webshops are not")
		})

		It("keeps a store a store when a custom role selects it too", func() {
			// when
			report := check(shopNetwork(), shopRoles+"  everyone: {type: MANAGED_FACILITY}\n")

			// then
			Expect(report.Roles.Stores.Count()).To(Equal(11))
			Expect(report.Roles.Custom["everyone"].Count()).To(Equal(15), "the hubs, the branches and the online webshops")
		})

		It("reports an expectation naming a role nobody defined, rather than passing it", func() {
			// given
			config := network.DefaultConfig()
			config.Expect = []network.Expectation{{Name: "x", For: network.ExpectFor{Role: "outlet"},
				ReachableFrom: &network.ExpectFrom{Role: "hub", AtLeast: 1}}}

			// when
			report := network.New(&shopNetwork().s).Check(config)

			// then
			Expect(subjects(report, network.RuleExpect)).To(ConsistOf("x"))
			Expect(finding(report, network.RuleExpect, "x").Detail).To(ContainSubstring(`the role "outlet" is neither a built-in role nor defined`))
		})
	})
})
