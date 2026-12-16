package network_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// scopedWorld is a store a hub reaches within a day for restock orders and
// only in three days for online orders, with both kinds of order routed.
func scopedWorld() *world {
	fixture := newWorld().hub("HUB-01").stores("STO", "DE", 1).
		edge("restock", "HUB-01", to(id("STO-01")), in(network.ContextTag, "restock")).
		edge("online", "HUB-01", wildcard(network.TypeManaged), in(network.ContextTag, "online"))
	fixture.s.Edges[0].Transit = &network.Transit{Min: 1, Max: 1}
	fixture.s.Edges[1].Transit = &network.Transit{Min: 2, Max: 3}
	fixture.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "restock"}}, Orders: 8},
		{Tags: []network.TagValue{{ID: "orderType", Value: "online"}}, Orders: 5},
	}
	return fixture
}

const pinnedHub = "version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n"

func oneDay(profiles string) string {
	return pinnedHub + "expect:\n  - name: one-day\n    for: {role: store}\n" + profiles +
		"    reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}\n"
}

func checkWith(fixture *world, text string) network.Report {
	GinkgoHelper()
	loaded, err := parse(text)
	Expect(err).NotTo(HaveOccurred())
	return network.New(&fixture.s).Check(loaded.Settings(today))
}

// tagged is the plain matcher on one tag.
func tagged(id string, values ...string) network.ProfileMatcher {
	return network.ProfileMatcher{Tags: map[string]network.OneOrMany{id: values}}
}

var _ = Describe("scoping an expectation to some order profiles", func() {
	Describe("the file format", func() {
		It("reads a value written as a scalar and as a list", func() {
			// when
			loaded, err := parse(oneDay("    profiles:\n      - {orderType: restock}\n      - {orderType: [online, transfer], channel: web}\n"))

			// then
			Expect(err).NotTo(HaveOccurred())

			Expect(loaded.Expect[0].Profiles).To(Equal([]network.ProfileMatcher{
				{Tags: map[string]network.OneOrMany{"orderType": {"restock"}}},
				{Tags: map[string]network.OneOrMany{"orderType": {"online", "transfer"}, "channel": {"web"}}},
			}))
		})

		It("writes the two forms back, as YAML and as JSON", func() {
			// given
			loaded, err := parse(oneDay("    profiles:\n      - {orderType: [restock], channel: [web, app]}\n"))
			Expect(err).NotTo(HaveOccurred())

			// when / then
			// A sequence of two writes of the same profiles, each checked as it is made.
			asJSON, err := json.Marshal(loaded.Expect[0].Profiles)
			Expect(err).NotTo(HaveOccurred())
			Expect(asJSON).To(MatchJSON(`[{"orderType":"restock","channel":["web","app"]}]`))

			asYAML, err := yaml.Marshal(loaded.Expect[0].Profiles)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(asYAML)).To(Equal("- channel:\n    - web\n    - app\n  orderType: restock\n"))
		})

		DescribeTable("refuses a value that is not a string or a list of strings, naming the line",
			func(value, message string) {
				// when
				_, err := parse(oneDay("    profiles:\n      - {orderType: " + value + "}\n"))

				// then
				Expect(err).To(HaveOccurred())
				Expect(problems(err)).To(ConsistOf(HaveField("Message", ContainSubstring(message))))
				Expect(problems(err)[0].Line).To(Equal(9))
			},
			Entry("a map", "{a: b}", "write a tag value as a string or a list of strings"),
			Entry("a list of lists", "[[a]]", "write a tag value as a string"),
		)
	})

	Describe("which profiles match", func() {
		restock := network.NewProfile([]network.TagValue{{ID: "orderType", Value: "restock"}, {ID: "channel", Value: "web"}})

		DescribeTable("a matcher",
			func(matcher network.ProfileMatcher, want bool) {
				// when
				matches := matcher.Matches(restock)

				// then
				Expect(matches).To(Equal(want))
			},
			Entry("carrying the one value", tagged("orderType", "restock"), true),
			Entry("carrying any listed value", tagged("orderType", "online", "restock"), true),
			Entry("carrying none of the listed values", tagged("orderType", "online", "transfer"), false),
			Entry("needing every tag it lists", network.ProfileMatcher{Tags: map[string]network.OneOrMany{"orderType": {"restock"}, "channel": {"web"}}}, true),
			Entry("failing when one of its tags does not match", network.ProfileMatcher{Tags: map[string]network.OneOrMany{"orderType": {"restock"}, "channel": {"app"}}}, false),
			Entry("naming a tag the profile does not carry", tagged("carrier", "restock"), false),
			Entry("reading the value under another tag's id", tagged("channel", "restock"), false),
			Entry("being empty", network.ProfileMatcher{}, false),
		)

		It("combines the entries of an expectation with OR, and matches everything without any", func() {
			// given
			loaded, err := parse(oneDay("    profiles:\n      - {orderType: online}\n      - {channel: web}\n"))
			Expect(err).NotTo(HaveOccurred())
			profiles := loaded.Expect[0].Profiles
			Expect(profiles).To(HaveLen(2))

			// when
			byOrderType := profiles[0].Matches(restock)
			byChannel := profiles[1].Matches(restock)

			// then
			// restock is not online, but it carries channel=web.
			Expect(byOrderType).To(BeFalse())
			Expect(byChannel).To(BeTrue())
		})
	})

	Describe("the check", func() {
		It("finds nothing when the expectation is scoped to the profile that meets it", func() {
			// when
			report := checkWith(scopedWorld(), oneDay("    profiles:\n      - {orderType: restock}\n"))

			// then
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
		})

		It("finds the store, for the online profile only, when the expectation is not scoped", func() {
			// when
			report := checkWith(scopedWorld(), oneDay(""))

			// then
			issue := finding(report, network.RuleExpect, "STO-01")
			Expect(issue.Profiles).To(Equal([]string{"orderType=online"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("profiles", 1))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 2))
		})

		It("counts in 'of' only the profiles the expectation is scoped to", func() {
			// when
			report := checkWith(scopedWorld(), oneDay("    profiles:\n      - {orderType: online}\n"))

			// then
			issue := finding(report, network.RuleExpect, "STO-01")
			Expect(issue.Profiles).To(Equal([]string{"orderType=online"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 1), "one profile was evaluated, and the store failed it")
		})

		It("evaluates the profiles of every matching entry", func() {
			// when
			report := checkWith(scopedWorld(), oneDay("    profiles:\n      - {orderType: restock}\n      - {orderType: [online]}\n"))

			// then
			Expect(finding(report, network.RuleExpect, "STO-01").Profiles).To(Equal([]string{"orderType=online"}))
		})

		It("yields no finding when no profile matches, rather than failing every store", func() {
			// when
			report := checkWith(scopedWorld(), oneDay("    profiles:\n      - {orderType: transfer}\n"))

			// then
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
		})

		It("leaves another expectation of the same file unscoped", func() {
			// given
			text := oneDay("    profiles:\n      - {orderType: restock}\n") +
				"  - name: also-one-day\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}\n"

			// when
			report := checkWith(scopedWorld(), text)

			// then
			Expect(subjects(report, network.RuleExpect)).To(HaveLen(1))
			Expect(finding(report, network.RuleExpect, "STO-01").Evidence).To(HaveKeyWithValue("expectation", "also-one-day"))
		})

		It("scopes to the profiles a config declares", func() {
			// given
			text := "version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n" +
				"profiles:\n  from: declared\n  declared:\n    - {orderType: restock}\n    - {orderType: online}\n" +
				"expect:\n  - name: one-day\n    for: {role: store}\n    profiles: [{orderType: online}]\n" +
				"    reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}\n"

			// when
			issue := finding(checkWith(scopedWorld(), text), network.RuleExpect, "STO-01")

			// then
			Expect(issue.Profiles).To(Equal([]string{"orderType=online"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 1))
		})
	})

	Describe("validating", func() {
		DescribeTable("rejects what would undo the scoping or can never match",
			func(profiles, path, message string, line int) {
				// when
				_, err := parse(oneDay(profiles))

				// then
				Expect(err).To(HaveOccurred())
				Expect(problems(err)).To(ConsistOf(network.Problem{Line: line, Path: path, Message: message}))
			},
			Entry("an empty entry, which would match every profile",
				"    profiles:\n      - {}\n", "expect[0].profiles[0]",
				"an empty entry matches every profile; drop profiles: instead", 9),
			Entry("an empty list of values",
				"    profiles:\n      - {orderType: []}\n", "expect[0].profiles[0].orderType", "needs at least one value", 9),
			Entry("an empty value",
				"    profiles:\n      - {orderType: \"\"}\n", "expect[0].profiles[0].orderType", "a value must not be empty", 9),
			Entry("an empty value in a list",
				"    profiles:\n      - {orderType: [restock, \"\"]}\n", "expect[0].profiles[0].orderType", "a value must not be empty", 9),
		)

		It("does not check tag ids without a snapshot, which is where the tags are known", func() {
			// when
			_, err := parse(oneDay("    profiles:\n      - {noSuchTag: x}\n"))

			// then
			Expect(err).NotTo(HaveOccurred())
		})

		It("accepts what the JSON Schema accepts, and refuses what it refuses", func() {
			// given
			accepted := oneDay("    profiles:\n      - {orderType: [restock, transfer]}\n      - {channel: web}\n")
			refused := []string{
				"    profiles:\n      - {}\n",
				"    profiles:\n      - {orderType: []}\n",
				"    profiles:\n      - {orderType: \"\"}\n",
				"    profiles:\n      - {orderType: [a, \"\"]}\n",
				"    profiles:\n      - {orderType: 3}\n",
				"    profiles: {orderType: restock}\n",
			}

			// when
			acceptedErr := schemaValidates(accepted)
			refusedErrs := make([]error, len(refused))
			for i, bad := range refused {
				refusedErrs[i] = schemaValidates(oneDay(bad))
			}

			// then
			Expect(acceptedErr).To(Succeed())
			for i, bad := range refused {
				Expect(refusedErrs[i]).NotTo(Succeed(), bad)
			}
		})
	})

	Describe("against a snapshot", func() {
		It("reports a dead entry alone when another entry still selects a profile", func() {
			// given
			loaded, err := parse(oneDay("    profiles:\n      - {orderType: restock}\n      - {orderType: transfer}\n"))
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&scopedWorld().s))

			// then
			// restock is routed, so the expectation still runs for it.
			Expect(got).To(ConsistOf(network.Problem{Line: 10, Path: "expect[0].profiles[1]",
				Message: "matches none of the snapshot's profiles"}))
		})

		It("says the expectation never runs only when every entry is dead", func() {
			// given
			loaded, err := parse(oneDay("    profiles:\n      - {orderType: transfer}\n      - {orderType: express}\n"))
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&scopedWorld().s))

			// then
			Expect(got).To(ConsistOf(
				HaveField("Message", "matches none of the snapshot's profiles, so this expectation never runs"),
				HaveField("Message", "matches none of the snapshot's profiles, so this expectation never runs")))
			Expect(got).To(ConsistOf(
				HaveField("Path", "expect[0].profiles[0]"),
				HaveField("Path", "expect[0].profiles[1]")))
		})

		It("judges an entry against the declared profiles when the file declares them", func() {
			// given
			text := pinnedHub + "profiles:\n  from: declared\n  declared:\n    - {orderType: express}\n" +
				"expect:\n  - name: one-day\n    for: {role: store}\n    profiles: [{orderType: restock}]\n" +
				"    reachableFrom: {role: hub, atLeast: 1}\n"
			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred())

			// when
			// restock is routed in the snapshot, but the file replaced its profiles.
			unresolved := loaded.Unmatched(network.New(&scopedWorld().s))

			// then
			Expect(unresolved).To(ConsistOf(HaveField("Path", "expect[0].profiles[0]")))
		})

		It("says nothing about an entry that matches, or an expectation that has none", func() {
			// given
			matching, err := parse(oneDay("    profiles:\n      - {orderType: [transfer, online]}\n"))
			Expect(err).NotTo(HaveOccurred())
			withNone, err := parse(oneDay(""))
			Expect(err).NotTo(HaveOccurred())

			// when
			forMatching := matching.Unmatched(network.New(&scopedWorld().s))
			forNone := withNone.Unmatched(network.New(&scopedWorld().s))

			// then
			Expect(forMatching).To(BeEmpty())
			Expect(forNone).To(BeEmpty())
		})
	})
})

var _ = Describe("an upper bound on an expectation scoped to some order profiles", func() {
	// The counts are taken over the scoped profiles only, so the upper bound must
	// be judged over the same list: the report's full list is longer and would
	// read past the end of the counts, or another profile's row.
	It("judges atMost over the scoped profiles, naming the one that breaks it", func() {
		// given
		text := pinnedHub + "expect:\n  - name: online-stays-out\n    for: {role: store}\n" +
			"    profiles:\n      - {orderType: online}\n" +
			"    reachableFrom: {role: hub, atMost: 0}\n"

		// when
		report := checkWith(scopedWorld(), text)

		// then
		issue := finding(report, network.RuleExpect, "STO-01")
		Expect(issue.Profiles).To(Equal([]string{"orderType=online"}))
		Expect(issue.Evidence).To(HaveKeyWithValue("of", 1))
		Expect(issue.Evidence).To(HaveKeyWithValue("connections", ConsistOf("online")))
	})

	It("finds nothing when the scoped profile keeps within the bound", func() {
		// given
		text := pinnedHub + "expect:\n  - name: transfer-stays-out\n    for: {role: store}\n" +
			"    profiles:\n      - {orderType: transfer}\n" +
			"    reachableFrom: {role: hub, atMost: 0}\n"

		// when
		report := checkWith(scopedWorld(), text)

		// then
		Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
	})
})
