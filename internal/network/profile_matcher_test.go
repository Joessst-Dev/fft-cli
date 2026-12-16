package network_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// Every id here is a placeholder.
const (
	crossdock = "CROSSDOCK"
	ordinary  = "ORDINARY"
)

// crossDockLane is a cross-dock facility whose only lane to the store carries
// cross-dock items, and an ordinary hub whose lane serves the rest.
func crossDockLane() *world {
	return newWorld().hub("XD-01").hub("HUB-01").stores("STO", "DE", 1).
		edge("lane", "XD-01", to(id("STO-01")), in(network.ContextCategory, crossdock)).
		edge("ordinary", "HUB-01", to(id("STO-01")), in(network.ContextCategory, ordinary))
}

// twoRestockProfiles declares the same tags twice, once per category.
const twoRestockProfiles = "profiles:\n  from: declared\n  declared:\n" +
	"    - {tags: {orderType: restock}, categories: [ORDINARY]}\n" +
	"    - {tags: {orderType: restock}, categories: [CROSSDOCK]}\n"

func crossDockExpectation(profiles string) string {
	return "version: 1\nroles:\n  hub:\n    facilities: [XD-01, HUB-01]\n" + twoRestockProfiles +
		"expect:\n  - name: crossdock-reaches-stores\n    for: {role: store}\n" + profiles +
		"    reachableFrom: {facilities: [XD-01], atLeast: 1}\n"
}

// shape is what a matcher says, without the record of which form it was
// written in, so that it can be compared with a literal.
func shape(matcher network.ProfileMatcher) network.ProfileMatcher {
	return network.ProfileMatcher{Tags: matcher.Tags, Categories: matcher.Categories, Recipient: matcher.Recipient}
}

// matcherOf parses a file whose one expectation has these profile entries and
// returns the first matcher.
func matcherOf(profiles string) network.ProfileMatcher {
	GinkgoHelper()
	loaded, err := parse(oneDay("    profiles:\n" + profiles))
	Expect(err).NotTo(HaveOccurred())
	return loaded.Expect[0].Profiles[0]
}

var _ = Describe("a profile matcher that names categories and the recipient", func() {
	Describe("the check", func() {
		It("judges only the profile carrying the category", func() {
			// given
			text := crossDockExpectation("    profiles:\n      - {tags: {orderType: restock}, categories: [CROSSDOCK]}\n")

			// when
			report := checkWith(crossDockLane(), text)

			// then
			// The lane serves cross-dock items, so the store is reached for them.
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
		})

		It("reports the other profile when the expectation is scoped to it", func() {
			// given
			text := crossDockExpectation("    profiles:\n      - {tags: {orderType: restock}, categories: [ORDINARY]}\n")

			// when
			issue := finding(checkWith(crossDockLane(), text), network.RuleExpect, "STO-01")

			// then
			Expect(issue.Profiles).To(Equal([]string{"orderType=restock category=ORDINARY"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 1))
		})

		It("still selects both profiles by the plain form, which names the tags only", func() {
			// given
			text := crossDockExpectation("    profiles:\n      - {orderType: restock}\n")

			// when
			issue := finding(checkWith(crossDockLane(), text), network.RuleExpect, "STO-01")

			// then
			Expect(issue.Profiles).To(Equal([]string{"orderType=restock category=ORDINARY"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 2))
		})

		It("selects by category alone, written with an empty tags", func() {
			// given
			text := crossDockExpectation("    profiles:\n      - {tags: {}, categories: [ORDINARY]}\n")

			// when
			issue := finding(checkWith(crossDockLane(), text), network.RuleExpect, "STO-01")

			// then
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 1))
		})

		It("selects by the recipient's country", func() {
			// given
			text := "version: 1\nprofiles:\n  from: declared\n  declared:\n" +
				"    - {tags: {orderType: restock}, recipient: {country: DE}}\n" +
				"    - {tags: {orderType: restock}, recipient: {country: AT}}\n" +
				"expect:\n  - name: at-only\n    for: {role: store}\n" +
				"    profiles: [{tags: {orderType: restock}, recipient: {country: AT}}]\n" +
				"    reachableFrom: {facilities: [XD-01], atLeast: 1}\n"
			fixture := newWorld().hub("XD-01").stores("STO", "DE", 1).
				edge("lane", "XD-01", to(id("STO-01")), in(network.ContextTargetCountry, "DE"))

			// when
			issue := finding(checkWith(fixture, text), network.RuleExpect, "STO-01")

			// then
			Expect(issue.Profiles).To(Equal([]string{"orderType=restock recipient.country=AT"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 1))
		})
	})

	Describe("which profiles match", func() {
		both := declaring([]string{crossdock, ordinary}, "DE", "restock")
		matcher := func(categories []string, country string, tags ...string) network.ProfileMatcher {
			built := network.ProfileMatcher{Tags: map[string]network.OneOrMany{}, Categories: categories}
			if len(tags) > 0 {
				built.Tags["orderType"] = tags
			}
			if country != "" {
				built.Recipient = &network.Recipient{Country: country}
			}
			return built
		}

		DescribeTable("a matcher",
			func(profileMatcher network.ProfileMatcher, orderProfile network.Profile, want bool) {
				// when
				matches := profileMatcher.Matches(orderProfile)

				// then
				Expect(matches).To(Equal(want))
			},
			Entry("carrying the category", matcher([]string{crossdock}, "", "restock"), both, true),
			Entry("carrying every listed category", matcher([]string{crossdock, ordinary}, ""), both, true),
			Entry("failing when one listed category is missing", matcher([]string{crossdock, "OTHER"}, ""), both, false),
			Entry("a profile with more categories than listed", matcher([]string{ordinary}, ""), both, true),
			Entry("the category without the tag", matcher([]string{crossdock}, "", "online"), both, false),
			Entry("a category on a profile that declares none", matcher([]string{crossdock}, ""), declaring(nil, "", "restock"), false),
			Entry("the recipient's country", matcher(nil, "DE", "restock"), both, true),
			Entry("another country", matcher(nil, "AT", "restock"), both, false),
			Entry("a recipient on a profile that declares none", matcher(nil, "DE"), declaring([]string{crossdock}, ""), false),
			Entry("category and recipient together", matcher([]string{crossdock}, "DE", "restock"), both, true),
			Entry("category right, recipient wrong", matcher([]string{crossdock}, "AT", "restock"), both, false),
			Entry("the plain form, which ignores what the profile declares", tagged("orderType", "restock"), both, true),
		)
	})

	Describe("the file format", func() {
		It("reads the plain form as tags only, as before", func() {
			// when
			matcher := matcherOf("      - {orderType: [restock, transfer]}\n")

			// then
			Expect(shape(matcher)).To(Equal(network.ProfileMatcher{Tags: map[string]network.OneOrMany{"orderType": {"restock", "transfer"}}}))
		})

		It("reads the structured form", func() {
			// when
			matcher := matcherOf("      - tags: {orderType: [restock, transfer]}\n        categories: [CROSSDOCK]\n        recipient: {country: DE}\n")

			// then
			Expect(shape(matcher)).To(Equal(network.ProfileMatcher{
				Tags:       map[string]network.OneOrMany{"orderType": {"restock", "transfer"}},
				Categories: []string{crossdock},
				Recipient:  &network.Recipient{Country: "DE"},
			}))
		})

		// {categories: [A, B]} was a plain matcher on a tag named "categories"
		// before the structured form existed, and must stay one.
		DescribeTable("never reinterprets an entry the plain form could read",
			func(entry string, want network.ProfileMatcher) {
				// when
				matcher := matcherOf("      - " + entry + "\n")

				// then
				Expect(shape(matcher)).To(Equal(want))
			},
			Entry("a tag named categories with a list",
				"{categories: [A, B]}",
				network.ProfileMatcher{Tags: map[string]network.OneOrMany{"categories": {"A", "B"}}}),
			Entry("a tag named tags with a scalar",
				"{tags: x}",
				network.ProfileMatcher{Tags: map[string]network.OneOrMany{"tags": {"x"}}}),
			Entry("a tag named recipient with a list",
				"{recipient: [DE]}",
				network.ProfileMatcher{Tags: map[string]network.OneOrMany{"recipient": {"DE"}}}),
			Entry("a tag named categories beside a real tag",
				"{categories: [A], orderType: restock}",
				network.ProfileMatcher{Tags: map[string]network.OneOrMany{"categories": {"A"}, "orderType": {"restock"}}}),
		)

		It("reads anchors and aliases in a structured matcher", func() {
			// given
			text := oneDay("    profiles:\n" +
				"      - tags: &tags {orderType: restock}\n        categories: &cats [CROSSDOCK]\n        recipient: &to {country: DE}\n" +
				"      - tags: *tags\n        categories: *cats\n        recipient: *to\n")
			want := network.ProfileMatcher{
				Tags:       map[string]network.OneOrMany{"orderType": {"restock"}},
				Categories: []string{crossdock},
				Recipient:  &network.Recipient{Country: "DE"},
			}

			// when
			loaded, err := parse(text)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Expect[0].Profiles).To(HaveLen(2))
			Expect(shape(loaded.Expect[0].Profiles[0])).To(Equal(want))
			Expect(shape(loaded.Expect[0].Profiles[1])).To(Equal(want))
		})

		It("reads a whole matcher that is an alias", func() {
			// given
			text := oneDay("    profiles:\n      - &m {tags: {orderType: restock}, categories: [CROSSDOCK]}\n      - *m\n")

			// when
			loaded, err := parse(text)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Expect[0].Profiles[1]).To(Equal(loaded.Expect[0].Profiles[0]))
			Expect(loaded.Expect[0].Profiles[1].Categories).To(Equal([]string{crossdock}))
		})

		It("refuses an unknown recipient key, also behind an alias", func() {
			// when / then
			for _, recipient := range []string{"{contry: DE}", "*r"} {
				text := oneDay("    profiles:\n      - tags: {orderType: restock}\n        recipient: " + recipient + "\n")
				if recipient == "*r" {
					text = oneDay("    profiles:\n      - tags: {orderType: restock}\n        recipient: &r {contry: DE}\n      - tags: {orderType: online}\n        recipient: *r\n")
				}

				err := parseErr(text)

				Expect(err).To(HaveOccurred(), recipient)
				Expect(problems(err)).To(ConsistOf(HaveField("Message", ContainSubstring("field contry not found in type network.Recipient"))))
			}
		})

		DescribeTable("explains an entry that mixes the two forms",
			func(entry, message string) {
				// when
				err := parseErr(oneDay("    profiles:\n      - " + entry + "\n"))

				// then
				Expect(err).To(HaveOccurred())
				Expect(problems(err)).To(ConsistOf(HaveField("Message", ContainSubstring(message))))
				Expect(problems(err)[0].Line).To(Equal(9))
			},
			Entry("a tag beside tags", "{tags: {orderType: restock}, channel: web}", "channel does not belong beside tags, categories and recipient"),
			Entry("a categories that is not a list", "{tags: {orderType: restock}, categories: A}", "categories must be a list of category ids"),
			Entry("a tags beside a recipient that is not a mapping", "{tags: {orderType: restock}, recipient: DE}", "recipient must be a mapping with a country"),
		)

		DescribeTable("writes each form back as it was written, as YAML and as JSON",
			func(entry, wantYAML, wantJSON string) {
				// given
				profiles := []network.ProfileMatcher{matcherOf("      - " + entry + "\n")}

				// when / then
				asYAML, err := yaml.Marshal(profiles)
				Expect(err).NotTo(HaveOccurred())
				Expect(string(asYAML)).To(Equal(wantYAML))
				asJSON, err := json.Marshal(profiles)
				Expect(err).NotTo(HaveOccurred())
				Expect(asJSON).To(MatchJSON(wantJSON))

				// And each reads back as itself, so the meaning survives a round trip.
				var again []network.ProfileMatcher
				Expect(yaml.Unmarshal(asYAML, &again)).To(Succeed())
				Expect(again).To(Equal(profiles))
				again = nil
				Expect(json.Unmarshal(asJSON, &again)).To(Succeed())
				Expect(again).To(Equal(profiles))
			},
			Entry("the plain form", "{orderType: [restock, transfer]}",
				"- orderType:\n    - restock\n    - transfer\n", `[{"orderType":["restock","transfer"]}]`),
			Entry("a plain tag named categories", "{categories: [A, B]}",
				"- categories:\n    - A\n    - B\n", `[{"categories":["A","B"]}]`),
			Entry("the structured form", "{tags: {orderType: restock}, categories: [CROSSDOCK], recipient: {country: DE}}",
				"- tags:\n    orderType: restock\n  categories:\n    - CROSSDOCK\n  recipient:\n    country: DE\n",
				`[{"tags":{"orderType":"restock"},"categories":["CROSSDOCK"],"recipient":{"country":"DE"}}]`),
			Entry("categories alone, which keeps its empty tags",
				"{tags: {}, categories: [CROSSDOCK]}",
				"- tags: {}\n  categories:\n    - CROSSDOCK\n", `[{"tags":{},"categories":["CROSSDOCK"]}]`),
			Entry("a recipient alone", "{recipient: {country: DE}}",
				"- recipient:\n    country: DE\n", `[{"recipient":{"country":"DE"}}]`),
		)
	})

	Describe("validating", func() {
		DescribeTable("rejects what says nothing it could mean",
			func(entry, path, message string) {
				// when
				err := parseErr(oneDay("    profiles:\n      - " + entry + "\n"))

				// then
				Expect(err).To(HaveOccurred())
				Expect(problems(err)).To(ConsistOf(network.Problem{Line: 9, Path: path, Message: message}))
			},
			Entry("a structured entry that names nothing", "{tags: {}}", "expect[0].profiles[0]",
				"an empty entry matches every profile; drop profiles: instead"),
			Entry("an empty category list", "{tags: {orderType: restock}, categories: []}", "expect[0].profiles[0].categories",
				"is empty: list a category id the profile must carry, or leave categories out"),
			Entry("an empty category id", "{tags: {orderType: restock}, categories: [A, \"\"]}", "expect[0].profiles[0].categories[1]",
				"is empty: name a category id"),
			Entry("an empty recipient", "{tags: {orderType: restock}, recipient: {}}", "expect[0].profiles[0].recipient",
				"is empty: give the recipient's country, as recipient.country, or leave recipient out"),
			Entry("a country that is not a code", "{tags: {orderType: restock}, recipient: {country: de}}", "expect[0].profiles[0].recipient.country",
				"must be a two-letter upper-case country code such as DE, not \"de\""),
			Entry("an empty tag value inside tags", "{tags: {orderType: \"\"}}", "expect[0].profiles[0].tags.orderType",
				"a value must not be empty"),
		)

		It("accepts what the JSON Schema accepts, and refuses what it refuses", func() {
			// when / then
			for _, accepted := range []string{
				"      - {orderType: restock}\n",
				"      - {categories: [A, B]}\n",
				"      - {tags: {orderType: [restock, transfer]}, categories: [CROSSDOCK]}\n",
				"      - {tags: {}, categories: [CROSSDOCK]}\n",
				"      - {recipient: {country: DE}}\n",
				"      - {tags: {orderType: restock}, categories: [A], recipient: {country: DE}}\n",
			} {
				Expect(schemaValidates(oneDay("    profiles:\n"+accepted))).To(Succeed(), accepted)
			}
			for _, bad := range []string{
				"      - {tags: {}}\n",
				"      - {tags: {orderType: restock}, categories: []}\n",
				"      - {tags: {orderType: restock}, categories: [\"\"]}\n",
				"      - {tags: {orderType: restock}, recipient: {}}\n",
				"      - {tags: {orderType: restock}, recipient: {country: de}}\n",
				"      - {tags: {orderType: restock}, recipient: {contry: DE}}\n",
				"      - {tags: {orderType: restock}, channel: web}\n",
				"      - {tags: {orderType: \"\"}}\n",
			} {
				Expect(schemaValidates(oneDay("    profiles:\n"+bad))).NotTo(Succeed(), bad)
			}
		})
	})

	Describe("against a snapshot", func() {
		unmatched := func(profiles string) []network.Problem {
			GinkgoHelper()
			loaded, err := parse(crossDockExpectation("    profiles:\n" + profiles))
			Expect(err).NotTo(HaveOccurred())
			return loaded.Unmatched(network.New(&crossDockLane().s))
		}

		It("says nothing about an entry whose category a declared profile carries", func() {
			// when
			got := unmatched("      - {tags: {orderType: restock}, categories: [CROSSDOCK]}\n")

			// then
			Expect(got).To(BeEmpty())
		})

		It("names a category no declared profile carries", func() {
			// when
			got := unmatched("      - {tags: {orderType: restock}, categories: [CROSSDOK]}\n")

			// then
			Expect(got).To(ConsistOf(network.Problem{Line: 14, Path: "expect[0].profiles[0]",
				Message: "matches none of the snapshot's profiles (no profile has category CROSSDOK), so this expectation never runs"}))
		})

		It("keeps the entry that matches out of it when another entry is dead", func() {
			// when
			got := unmatched("      - {tags: {orderType: restock}, categories: [CROSSDOCK]}\n      - {tags: {orderType: restock}, categories: [GONE]}\n")

			// then
			Expect(got).To(ConsistOf(network.Problem{Line: 15, Path: "expect[0].profiles[1]",
				Message: "matches none of the snapshot's profiles (no profile has category GONE)"}))
		})

		It("names a recipient country no declared profile has", func() {
			// when
			got := unmatched("      - {tags: {orderType: restock}, recipient: {country: FR}}\n")

			// then
			Expect(got).To(ConsistOf(HaveField("Message",
				"matches none of the snapshot's profiles (no profile has recipient country FR), so this expectation never runs")))
		})

		It("keeps the plain message for a tag value no profile has", func() {
			// when
			got := unmatched("      - {orderType: transfer}\n")

			// then
			Expect(got).To(ConsistOf(HaveField("Message",
				"matches none of the snapshot's profiles, so this expectation never runs")))
		})

		It("says where categories come from when the profiles are not declared", func() {
			// given
			text := oneDay("    profiles:\n      - {tags: {orderType: restock}, categories: [CROSSDOCK]}\n")
			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred())

			// when
			got := loaded.Unmatched(network.New(&scopedWorld().s))

			// then
			Expect(got).To(ConsistOf(HaveField("Message", ContainSubstring(
				"(no profile has category CROSSDOCK; categories and the recipient come only from profiles.declared)"))))
		})
	})
})
