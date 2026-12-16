package network_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// Every id here is a placeholder.
const (
	hazmat = "HAZMAT"
	bulky  = "BULKY"
)

// declaring is a profile that declares what the order has.
func declaring(categories []string, country string, tags ...string) network.Profile {
	var recipient *network.Recipient
	if country != "" {
		recipient = &network.Recipient{Country: country}
	}
	return profile(tags...).With(categories, recipient)
}

// crossDock is a hub whose only connection to six stores carries a category (or
// a recipient) condition: a whole lane that is conditional for a tag profile.
func crossDock(entries ...entry) *world {
	return newWorld().hub("HUB-01").stores("BER", "DE", 6).
		edge("lane", "HUB-01", network.Target{Type: network.TypeManaged}, entries...)
}

// checkDeclared runs a check whose profiles are declared in the file text.
func checkDeclared(fixture *world, declared string, rules ...string) network.Report {
	GinkgoHelper()
	loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" + declared)
	Expect(err).NotTo(HaveOccurred())
	config := loaded.Settings(today)
	config.Rules = rules
	return network.New(&fixture.s).Check(config)
}

var _ = Describe("a profile that declares categories and a recipient", func() {
	Describe("its name", func() {
		DescribeTable("says everything that can change a verdict, and is deterministic",
			func(orderProfile network.Profile, want string) {
				// when
				spelled := orderProfile.String()

				// then
				Expect(spelled).To(Equal(want))
			},
			Entry("tags only, as before", profile("restock"), "orderType=restock"),
			Entry("no tags, as before", profile(), "(no tags)"),
			Entry("a category", declaring([]string{hazmat}, "", "restock"), "orderType=restock category=HAZMAT"),
			Entry("categories sorted and deduplicated", declaring([]string{"B", "A", "B"}, "", "restock"),
				"orderType=restock category=A,B"),
			Entry("a recipient", declaring(nil, "DE", "restock"), "orderType=restock recipient.country=DE"),
			Entry("both", declaring([]string{hazmat}, "DE", "restock"),
				"orderType=restock category=HAZMAT recipient.country=DE"),
			Entry("without tags", declaring([]string{hazmat}, "DE"), "category=HAZMAT recipient.country=DE"),
		)

		It("keeps two profiles of the same tags apart, and the tags alone recoverable", func() {
			// given
			hazmatProfile, bulkyProfile := declaring([]string{hazmat}, "", "restock"), declaring([]string{bulky}, "", "restock")

			// when
			hazmatName, bulkyName := hazmatProfile.String(), bulkyProfile.String()
			hazmatTags := hazmatProfile.TagKey()

			// then
			Expect(hazmatName).NotTo(Equal(bulkyName))
			Expect(hazmatTags).To(Equal("orderType=restock"))
		})
	})

	DescribeTable("a connection is decided by the entries the profile declares",
		func(edgeSpec spec, orderProfile network.Profile, verdict network.Verdict, why string) {
			// given
			graph := network.New(snapshot(edgeSpec))
			edge := &graph.Snapshot().Edges[0]

			// when
			// The store is looked up after Applies, on the same graph, so an Applies
			// that disturbed the graph's index would lose it.
			applied, _ := graph.Applies(edge, orderProfile)
			ber, ok := graph.Locate("BER-01")
			reason := graph.Explain(edge, ber, orderProfile)

			// then
			Expect(ok).To(BeTrue())
			Expect(applied).To(Equal(verdict))
			// Applies and Explain must give the same answer.
			Expect(reason.Conditional).To(Equal(verdict == network.Conditional))
			Expect(reason.Applies).To(Equal(verdict != network.Excluded))
			Expect(reason.Why).To(ContainSubstring(why))
		},
		Entry("a CATEGORY entry the profile does not declare stays conditional",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextCategory, hazmat)}},
			profile(), network.Conditional, "depends on the order line or the recipient"),
		Entry("a CATEGORY entry listing a declared category applies",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextCategory, hazmat, bulky)}},
			declaring([]string{bulky}, ""), network.Applies, "every context entry passes"),
		Entry("a CATEGORY entry listing none of the declared categories excludes",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextCategory, hazmat)}},
			declaring([]string{bulky}, ""), network.Excluded, "context[0] CATEGORY: the order line is in none of HAZMAT"),
		Entry("a CATEGORY NOT entry naming a declared category excludes, with the reason",
			spec{target: wildcard(network.TypeManaged), context: []entry{not(network.ContextCategory, hazmat)}},
			declaring([]string{hazmat}, ""), network.Excluded, "context[0] CATEGORY NOT: the order line is in category HAZMAT"),
		Entry("a CATEGORY NOT entry naming another category applies",
			spec{target: wildcard(network.TypeManaged), context: []entry{not(network.ContextCategory, hazmat)}},
			declaring([]string{bulky}, ""), network.Applies, "every context entry passes"),
		// CATEGORY is a property of the item: with several categories declared,
		// an entry naming only some of them is true for some items and false for
		// the rest, so it must not count as coverage (or as an exclusion).
		Entry("a CATEGORY entry listing only some of several declared categories is conditional",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextCategory, hazmat)}},
			declaring([]string{hazmat, bulky}, ""), network.Conditional,
			"context[0] CATEGORY: only HAZMAT of the order's categories is listed"),
		Entry("a CATEGORY NOT entry naming only some of several declared categories is conditional",
			spec{target: wildcard(network.TypeManaged), context: []entry{not(network.ContextCategory, hazmat)}},
			declaring([]string{hazmat, bulky}, ""), network.Conditional,
			"context[0] CATEGORY NOT: only HAZMAT of the order's categories is listed"),
		Entry("a CATEGORY entry listing every one of several declared categories applies",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextCategory, hazmat, bulky, "OTHER")}},
			declaring([]string{hazmat, bulky}, ""), network.Applies, "every context entry passes"),
		Entry("a CATEGORY NOT entry naming every one of several declared categories excludes",
			spec{target: wildcard(network.TypeManaged), context: []entry{not(network.ContextCategory, hazmat, bulky)}},
			declaring([]string{hazmat, bulky}, ""), network.Excluded,
			"context[0] CATEGORY NOT: the order lines are in categories BULKY, HAZMAT"),
		Entry("a CATEGORY entry listing none of several declared categories excludes",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextCategory, "OTHER")}},
			declaring([]string{hazmat, bulky}, ""), network.Excluded, "context[0] CATEGORY: the order line is in none of OTHER"),
		Entry("a CATEGORY NOT entry naming none of several declared categories applies",
			spec{target: wildcard(network.TypeManaged), context: []entry{not(network.ContextCategory, "OTHER")}},
			declaring([]string{hazmat, bulky}, ""), network.Applies, "every context entry passes"),
		Entry("categories do not decide a TARGET_COUNTRY entry",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextTargetCountry, "DE")}},
			declaring([]string{hazmat}, ""), network.Conditional, "depends on the order line or the recipient"),
		Entry("a TARGET_COUNTRY entry the profile does not declare stays conditional",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextTargetCountry, "DE")}},
			profile(), network.Conditional, "depends on the order line or the recipient"),
		Entry("a TARGET_COUNTRY entry listing the recipient's country applies",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextTargetCountry, "AT", "DE")}},
			declaring(nil, "DE"), network.Applies, "every context entry passes"),
		Entry("a TARGET_COUNTRY entry reads the connection's code in either case",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextTargetCountry, "de")}},
			declaring(nil, "DE"), network.Applies, "every context entry passes"),
		Entry("a TARGET_COUNTRY entry not listing the country excludes",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextTargetCountry, "AT")}},
			declaring(nil, "DE"), network.Excluded, "context[0] TARGET_COUNTRY: the recipient is in DE, not in AT"),
		Entry("a TARGET_COUNTRY NOT entry naming the country excludes, with the reason",
			spec{target: wildcard(network.TypeManaged), context: []entry{not(network.ContextTargetCountry, "DE")}},
			declaring(nil, "DE"), network.Excluded, "context[0] TARGET_COUNTRY NOT: the recipient is in DE"),
		Entry("a TARGET_POSTALCODE entry stays conditional even for a declared recipient",
			spec{target: wildcard(network.TypeManaged), context: []entry{in(network.ContextTargetPostcode, "10115")}},
			declaring([]string{hazmat}, "DE"), network.Conditional, "depends on the order line or the recipient"),
		Entry("an entry the profile cannot decide does not hide one it can",
			spec{target: wildcard(network.TypeManaged), context: []entry{
				in(network.ContextTargetPostcode, "10115"), in(network.ContextCategory, hazmat)}},
			declaring([]string{bulky}, ""), network.Excluded, "context[1] CATEGORY"),
	)

	Describe("checking a lane that only category-conditional connections serve", func() {
		It("does not count a lane as covered when the connection names only some of a profile's categories", func() {
			// when
			report := checkDeclared(crossDock(in(network.ContextCategory, hazmat)),
				"    - tags: {orderType: restock}\n      categories: [HAZMAT, BULKY]\n", network.RuleNoSource)

			// then
			// The BULKY items have no source: the check must not fail open.
			Expect(subjects(report, network.RuleNoSource)).To(HaveLen(6))
		})

		It("reports the stores as unreached, saying a conditional connection exists, as before", func() {
			// when
			report := checkDeclared(crossDock(in(network.ContextCategory, hazmat)), "    - {orderType: restock}\n", network.RuleNoSource)

			// then
			Expect(subjects(report, network.RuleNoSource)).To(HaveLen(6))
			Expect(finding(report, network.RuleNoSource, "BER-01").Detail).
				To(ContainSubstring("except connections that depend on an item's category"))
		})

		It("covers the stores for the matching category", func() {
			// when
			report := checkDeclared(crossDock(in(network.ContextCategory, hazmat)),
				"    - tags: {orderType: restock}\n      categories: [HAZMAT]\n", network.RuleNoSource)

			// then
			Expect(subjects(report, network.RuleNoSource)).To(BeEmpty())
		})

		It("excludes the stores for another category, with no mention of a conditional connection", func() {
			// when
			report := checkDeclared(crossDock(in(network.ContextCategory, hazmat)),
				"    - tags: {orderType: restock}\n      categories: [BULKY]\n", network.RuleNoSource)

			// then
			Expect(subjects(report, network.RuleNoSource)).To(HaveLen(6))
			Expect(finding(report, network.RuleNoSource, "BER-01").Detail).NotTo(ContainSubstring("depend on"))
		})

		It("excludes the stores when NOT names the declared category, and reach says why", func() {
			// given
			fixture := crossDock(not(network.ContextCategory, hazmat))

			// when / then
			report := checkDeclared(fixture, "    - categories: [HAZMAT]\n", network.RuleNoSource)
			graph := network.New(&fixture.s)
			ber, ok := graph.Locate("BER-01")
			Expect(ok).To(BeTrue())

			Expect(subjects(report, network.RuleNoSource)).To(HaveLen(6))
			Expect(finding(report, network.RuleNoSource, "BER-01").Profiles).To(Equal([]string{"category=HAZMAT"}))
			rows := graph.ReachTo(ber, declaring([]string{hazmat}, ""), graph.InferRoles(network.DefaultConfig()))
			Expect(rows).To(HaveLen(1))
			Expect(rows[0].Result).To(Equal(network.ResultExcluded))
			Expect(rows[0].Reason).To(Equal("context[0] CATEGORY NOT: the order line is in category HAZMAT"))
		})
	})

	Describe("checking a lane that only recipient-conditional connections serve", func() {
		It("covers the stores for a recipient in the country, and not for one elsewhere", func() {
			// given
			fixture := crossDock(in(network.ContextTargetCountry, "DE"))

			// when / then
			Expect(subjects(checkDeclared(fixture, "    - recipient: {country: DE}\n", network.RuleNoSource), network.RuleNoSource)).
				To(BeEmpty())
			Expect(subjects(checkDeclared(fixture, "    - recipient: {country: AT}\n", network.RuleNoSource), network.RuleNoSource)).
				To(HaveLen(6))
			Expect(subjects(checkDeclared(fixture, "    - {orderType: restock}\n", network.RuleNoSource), network.RuleNoSource)).
				To(HaveLen(6), "without a recipient the lane is still only conditional")
		})

		It("excludes the stores when NOT names the recipient's country", func() {
			// given
			fixture := crossDock(not(network.ContextTargetCountry, "DE"))

			// when
			report := checkDeclared(fixture, "    - recipient: {country: DE}\n", network.RuleNoSource)

			// then
			Expect(subjects(report, network.RuleNoSource)).To(HaveLen(6))
		})
	})

	It("does not report a routed profile as drift when a declared one has its tags and more", func() {
		// given
		fixture := crossDock(in(network.ContextTag, "restock"))
		fixture.s.OrderProfiles = []network.OrderProfile{{Tags: []network.TagValue{{ID: "orderType", Value: "restock"}}, Orders: 3}}

		// when
		report := checkDeclared(fixture, "    - tags: {orderType: restock}\n      categories: [HAZMAT]\n", network.RuleConfigDrift)

		// then
		Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
	})

	It("spells the flags that rebuild the profile in the report's command", func() {
		// given
		fixture := crossDock(in(network.ContextCategory, hazmat))
		loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" +
			"    - tags: {orderType: restock}\n      categories: [HAZMAT, 'SPACE ODDITY']\n      recipient: {country: DE}\n")
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&fixture.s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		Expect(view.Profiles).To(HaveLen(1))
		Expect(view.Profiles[0].Name).To(Equal("orderType=restock category=HAZMAT,SPACE ODDITY recipient.country=DE"))
		Expect(view.Profiles[0].ReachFlags).To(Equal(
			" --tag orderType=restock --category HAZMAT --category 'SPACE ODDITY' --recipient-country DE"))
		// The name is ambiguous for an id with a space or a comma, so the view
		// carries the declaration itself.
		Expect(view.Profiles[0].Categories).To(Equal([]string{"HAZMAT", "SPACE ODDITY"}))
		Expect(view.Profiles[0].Recipient).To(Equal(&network.Recipient{Country: "DE"}))
	})
})

var _ = Describe("a declared profile in the config file", func() {
	declared := func(text string) []network.DeclaredProfile {
		GinkgoHelper()
		loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" + text)
		Expect(err).NotTo(HaveOccurred())
		return loaded.Profiles.Declared
	}

	It("still reads the plain map of tag id to value", func() {
		// when
		profiles := declared("    - {orderType: restock, channel: web}\n")

		// then
		Expect(profiles).To(HaveLen(1))
		Expect(profiles[0].Tags).To(Equal(map[string]string{"orderType": "restock", "channel": "web"}))
		Expect(profiles[0].Categories).To(BeNil())
		Expect(profiles[0].Recipient).To(BeNil())
		Expect(profiles[0].Profile().String()).To(Equal("channel=web,orderType=restock"))
	})

	It("reads the structured form", func() {
		// when
		profiles := declared("    - tags: {orderType: restock}\n      categories: [HAZMAT]\n      recipient: {country: DE}\n")

		// then
		Expect(profiles[0].Tags).To(Equal(map[string]string{"orderType": "restock"}))
		Expect(profiles[0].Categories).To(Equal([]string{"HAZMAT"}))
		Expect(profiles[0].Recipient).To(Equal(&network.Recipient{Country: "DE"}))
	})

	It("reads the structured form without tags", func() {
		// when
		profiles := declared("    - categories: [HAZMAT]\n")

		// then
		Expect(profiles[0].Tags).To(BeEmpty())
		Expect(profiles[0].Profile().String()).To(Equal("category=HAZMAT"))
	})

	// The two forms are told apart by shape, so a file written for the plain
	// form never changes meaning.
	DescribeTable("reads a plain map whose tags happen to be named like the structured keys",
		func(entry string, want map[string]string) {
			// when
			profiles := declared("    - " + entry + "\n")

			// then
			Expect(profiles[0].Tags).To(Equal(want))
			Expect(profiles[0].Categories).To(BeNil())
			Expect(profiles[0].Recipient).To(BeNil())
		},
		Entry("a tag named tags with a scalar value", "{tags: sale}", map[string]string{"tags": "sale"}),
		Entry("next to another tag", "{tags: sale, orderType: restock}",
			map[string]string{"tags": "sale", "orderType": "restock"}),
		Entry("a tag named categories with a scalar value", "{categories: books}", map[string]string{"categories": "books"}),
		Entry("a tag named recipient with a scalar value", "{recipient: gift}", map[string]string{"recipient": "gift"}),
	)

	It("refuses a recipient field it does not know, as it does everywhere in the file", func() {
		// when
		_, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n    - recipient: {contry: DE}\n")

		// then
		Expect(problems(err)[0].Message).To(ContainSubstring("contry"))
	})

	// An anchor is how a long list of profiles stays readable when they share one
	// category list; the shape is judged on what the alias stands for.
	Describe("written with YAML anchors and aliases", func() {
		It("reads an aliased category list, so both profiles carry the category", func() {
			// when
			profiles := declared("    - tags: {orderType: restock}\n      categories: &ordinary [CAT-1]\n" +
				"    - tags: {orderType: transfer}\n      categories: *ordinary\n")

			// then
			Expect(profiles).To(HaveLen(2))
			Expect(profiles[0].Categories).To(Equal([]string{"CAT-1"}))
			Expect(profiles[1].Categories).To(Equal([]string{"CAT-1"}))
			Expect(profiles[1].Tags).To(Equal(map[string]string{"orderType": "transfer"}))
		})

		It("reads an aliased tags mapping", func() {
			// when
			profiles := declared("    - tags: &restock {orderType: restock}\n      categories: [A]\n" +
				"    - tags: *restock\n      categories: [B]\n")

			// then
			Expect(profiles[1].Tags).To(Equal(map[string]string{"orderType": "restock"}))
			Expect(profiles[1].Categories).To(Equal([]string{"B"}))
		})

		It("reads an aliased recipient mapping", func() {
			// when
			profiles := declared("    - recipient: &de {country: DE}\n    - tags: {a: b}\n      recipient: *de\n")

			// then
			Expect(profiles[1].Recipient).To(Equal(&network.Recipient{Country: "DE"}))
		})

		It("reads an entry that is itself an alias", func() {
			// when
			profiles := declared("    - &base {tags: {orderType: restock}, categories: [A]}\n    - *base\n")

			// then
			Expect(profiles[1].Tags).To(Equal(map[string]string{"orderType": "restock"}))
			Expect(profiles[1].Categories).To(Equal([]string{"A"}))
		})

		It("still refuses an unknown key inside an aliased recipient", func() {
			// when
			_, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" +
				"    - recipient: &r {contry: DE}\n    - recipient: *r\n")

			// then
			Expect(problems(err)[0].Message).To(ContainSubstring("contry"))
		})
	})

	// The plain form's own decoder names one key at a time, and for an alias the
	// anchor's line; an entry that is neither form gets one row at its own line.
	DescribeTable("reports one problem for an entry that is neither form",
		func(text string, line int) {
			// when
			_, err := parse(text)

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("Line", line),
				HaveField("Message", Equal("a declared profile is either a map of tag id to value, or {name, tags, categories, recipient}")))))
		},
		Entry("a list under a key beside a tag",
			"version: 1\nprofiles:\n  from: declared\n  declared:\n    - {orderType: restock, categories: [A], channel: web}\n", 5),
		Entry("an aliased list under an unknown key, at the entry and not the anchor",
			"version: 1\nprofiles:\n  from: declared\n  declared:\n    - tags: {a: b}\n      categories: &c [A]\n"+
				"    - tags: {a: b}\n      cats: *c\n", 7),
		Entry("a nested mapping under a tag name",
			"version: 1\nprofiles:\n  from: declared\n  declared:\n    - {orderType: restock}\n    - orderType: {x: y}\n      other: {z: w}\n", 6),
	)

	// The either-form message is for a shape mismatch only. A duplicate key in
	// an entry that is a valid plain map is a different problem, and the
	// decoder's own words for it are the accurate ones.
	It("leaves a duplicate key in a plain entry to the decoder's own message", func() {
		// when
		_, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n    - {orderType: restock, orderType: transfer}\n")

		// then
		Expect(problems(err)).To(ConsistOf(HaveField("Message", And(
			ContainSubstring(`mapping key "orderType" already defined`),
			Not(ContainSubstring("a declared profile is either"))))))
	})

	DescribeTable("round-trips through JSON in the form it was written",
		func(text string) {
			// given
			profiles := declared(text)

			// when
			encoded, err := json.Marshal(profiles)

			// then
			Expect(err).NotTo(HaveOccurred())
			var back []network.DeclaredProfile
			Expect(json.Unmarshal(encoded, &back)).To(Succeed())

			Expect(back).To(Equal(profiles))
		},
		Entry("plain", "    - {orderType: restock}\n"),
		Entry("plain with a tag named tags", "    - {tags: sale}\n"),
		Entry("structured", "    - tags: {orderType: restock}\n      categories: [HAZMAT]\n      recipient: {country: DE}\n"),
		Entry("structured with categories only", "    - categories: [HAZMAT]\n"),
	)

	It("writes the plain form as a plain object and the structured form as an object of its parts", func() {
		// given
		plainProfiles := declared("    - {orderType: restock}\n")
		structuredProfiles := declared("    - tags: {orderType: restock}\n      recipient: {country: DE}\n")

		// when
		plain, plainErr := json.Marshal(plainProfiles)
		structured, structuredErr := json.Marshal(structuredProfiles)

		// then
		Expect(plainErr).NotTo(HaveOccurred())
		Expect(structuredErr).NotTo(HaveOccurred())
		Expect(string(plain)).To(Equal(`[{"orderType":"restock"}]`))
		Expect(string(structured)).To(Equal(`[{"tags":{"orderType":"restock"},"recipient":{"country":"DE"}}]`))
	})

	DescribeTable("is refused when it says nothing it could mean",
		func(entry, path, message string) {
			// when
			_, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" + entry)

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("Path", path), HaveField("Message", ContainSubstring(message)),
				HaveField("Line", BeNumerically(">", 0)))))
		},
		Entry("an empty category list", "    - {tags: {a: b}, categories: []}\n",
			"profiles.declared[0].categories", "is empty"),
		Entry("an empty category id", "    - {categories: ['']}\n",
			"profiles.declared[0].categories[0]", "name a category id"),
		Entry("an empty recipient", "    - {tags: {a: b}, recipient: {}}\n",
			"profiles.declared[0].recipient", "is empty"),
		Entry("a country in lower case", "    - recipient: {country: de}\n",
			"profiles.declared[0].recipient.country", "two-letter upper-case"),
		Entry("a country that is not two letters", "    - recipient: {country: DEU}\n",
			"profiles.declared[0].recipient.country", "two-letter upper-case"),
	)

	Describe("against a snapshot", func() {
		It("reports a category id that no connection's CATEGORY entry names", func() {
			// given
			loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" +
				"    - categories: [HAZMAT, HAZMTA]\n    - {orderType: restock}\n")
			Expect(err).NotTo(HaveOccurred())
			graph := network.New(&crossDock(in(network.ContextCategory, hazmat, bulky)).s)

			// when
			got := loaded.Unmatched(graph)

			// then
			Expect(got).To(HaveLen(1))
			Expect(got[0].Path).To(Equal("profiles.declared[0].categories[1]"))
			Expect(got[0].Message).To(Equal("HAZMTA is not named by any connection's CATEGORY entry in the snapshot"))
			Expect(got[0].Line).To(BeNumerically(">", 0))
		})

		It("counts a category a NOT entry names, but not one another entry type names", func() {
			// given
			loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n    - categories: [HAZMAT]\n")
			Expect(err).NotTo(HaveOccurred())

			// when
			byNot := loaded.Unmatched(network.New(&crossDock(not(network.ContextCategory, hazmat)).s))
			byTag := loaded.Unmatched(network.New(&crossDock(in(network.ContextTag, hazmat)).s))

			// then
			Expect(byNot).To(BeEmpty())
			Expect(byTag).To(HaveLen(1))
		})
	})

	Describe("its JSON Schema", func() {
		DescribeTable("accepts what the decoder accepts",
			func(entry string) {
				// given
				text := "version: 1\nprofiles:\n  from: declared\n  declared:\n" + entry
				_, decodeErr := parse(text)

				// when
				schemaErr := schemaValidates(text)

				// then
				Expect(decodeErr).NotTo(HaveOccurred())
				Expect(schemaErr).To(Succeed())
			},
			Entry("the plain map", "    - {orderType: restock}\n"),
			Entry("a plain map with a tag named tags", "    - {tags: sale}\n"),
			Entry("the structured form", "    - tags: {orderType: restock}\n      categories: [HAZMAT]\n      recipient: {country: DE}\n"),
			Entry("categories alone", "    - categories: [HAZMAT]\n"),
			Entry("recipient alone", "    - recipient: {country: DE}\n"),
		)

		DescribeTable("refuses what Validate refuses",
			func(entry string) {
				// given
				text := "version: 1\nprofiles:\n  from: declared\n  declared:\n" + entry
				_, decodeErr := parse(text)

				// when
				schemaErr := schemaValidates(text)

				// then
				Expect(decodeErr).To(HaveOccurred())
				Expect(schemaErr).NotTo(Succeed())
			},
			Entry("an empty category list", "    - {tags: {a: b}, categories: []}\n"),
			Entry("an empty recipient", "    - {tags: {a: b}, recipient: {}}\n"),
			Entry("a lower-case country", "    - recipient: {country: de}\n"),
			Entry("an unknown recipient field", "    - recipient: {country: DE, postalCode: '10115'}\n"),
		)
	})
})
