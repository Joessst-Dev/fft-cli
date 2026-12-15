package network_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// exampleConfig uses every part of the format.
const exampleConfig = `version: 1
roles:
  hub:
    facilities:
      - HUB-01
      - HUB-02
  store:
    type: MANAGED_FACILITY
peers:
  by: address.country
  minSize: 10
  share: 0.9
profiles:
  from: decision-logs
expect:
  - name: hub-coverage
    for:
      role: store
      where:
        address.country: DE
    reachableFrom:
      role: hub
      atLeast: 2
      maxTransitDays: 2
suppress:
  - rule: hub-coverage
    facility: BER-11
    reason: opens 2027-01, hub connections are added at go-live
    until: 2027-01-15
`

var today = time.Date(2026, 11, 27, 12, 0, 0, 0, time.UTC)

func parse(text string) (*network.LoadedFile, error) {
	return network.ParseConfig([]byte(text), "fft-network.yaml")
}

func parseErr(text string) error {
	_, err := parse(text)
	return err
}

func problems(err error) []network.Problem {
	GinkgoHelper()
	var cfgErr *network.ConfigError
	Expect(errors.As(err, &cfgErr)).To(BeTrue(), "%v", err)
	return cfgErr.Problems
}

// schemaValidates checks a YAML document against the embedded JSON Schema.
func schemaValidates(text string) error {
	GinkgoHelper()
	compiler := jsonschema.NewCompiler()
	compiler.AssertFormat()
	doc, err := jsonschema.UnmarshalJSON(bytes.NewReader(network.ConfigSchema))
	Expect(err).NotTo(HaveOccurred())
	Expect(compiler.AddResource("fft-network.schema.json", doc)).To(Succeed())
	sch, err := compiler.Compile("fft-network.schema.json")
	Expect(err).NotTo(HaveOccurred())

	// An unquoted date is a YAML timestamp, which would reach the schema as a
	// date-time; the file means the calendar day it spells.
	var node yaml.Node
	Expect(yaml.Unmarshal([]byte(text), &node)).To(Succeed())
	var asStrings func(*yaml.Node)
	asStrings = func(current *yaml.Node) {
		if current.Tag == "!!timestamp" {
			current.Tag = "!!str"
		}
		for _, child := range current.Content {
			asStrings(child)
		}
	}
	asStrings(&node)
	var decoded any
	Expect(node.Decode(&decoded)).To(Succeed())
	raw, err := json.Marshal(decoded)
	Expect(err).NotTo(HaveOccurred())
	inst, err := jsonschema.UnmarshalJSON(bytes.NewReader(raw))
	Expect(err).NotTo(HaveOccurred())
	return sch.Validate(inst)
}

var _ = Describe("the config file", func() {
	It("reads a file that uses every part of the format", func() {
		// when
		loaded, err := parse(exampleConfig)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Roles.Hub.Facilities).To(Equal([]string{"HUB-01", "HUB-02"}))
		Expect(loaded.Expect[0].ReachableFrom.AtLeast).To(Equal(2))
		Expect(*loaded.Expect[0].ReachableFrom.MaxTransitDays).To(Equal(2.0))
		Expect(loaded.Suppress[0].Until.Format(time.DateOnly)).To(Equal("2027-01-15"))
	})

	It("refuses a field it does not know, naming its line", func() {
		// when
		_, err := parse("version: 1\nsuppres: []\n")

		// then
		Expect(problems(err)).To(ConsistOf(network.Problem{Line: 2, Message: "field suppres not found in type network.File"}))
		Expect(exitcode.FromError(err)).To(Equal(exitcode.Config))
	})

	It("refuses YAML it cannot read, naming its line", func() {
		// when
		_, err := parse("version: 1\nroles: [\n")

		// then
		Expect(problems(err)[0].Line).To(BeNumerically(">", 0))
	})

	DescribeTable("names the line and the path of every value it cannot use",
		func(text string, line int, path, message string) {
			// when
			_, err := parse(text)

			// then
			Expect(problems(err)).To(ContainElement(network.Problem{Line: line, Path: path, Message: message}))
		},
		Entry("another format version", "version: 2\n", 1, "version",
			"must be 1, the format this fft reads; got 2"),
		Entry("no version at all, named at the top of the file", "rules: [no-source]\n", 1, "version",
			"must be 1, the format this fft reads; got 0"),
		Entry("an unknown rule", "version: 1\nrules:\n  - no-source\n  - no-sources\n", 4, "rules[1]",
			`unknown rule "no-sources": want one of `+strings.Join(network.RuleIDs(), ", ")),
		Entry("hubs both pinned and chosen by reach",
			"version: 1\nroles:\n  hub:\n    outDegree: relative\n    facilities: [HUB-01]\n", 3, "roles.hub",
			"pin the facilities or choose them by reach, not both"),
		Entry("stores chosen by reach",
			"version: 1\nroles:\n  store:\n    outDegree: relative\n", 4, "roles.store.outDegree",
			"only the hub role is chosen by reach"),
		Entry("a facility both pinned and a notHub",
			"version: 1\nroles:\n  hub:\n    facilities: [HUB-01, SHIP-07]\n    notHubs: [SHIP-07]\n", 5, "roles.hub.notHubs[0]",
			"SHIP-07 is also pinned in roles.hub.facilities[1]: a facility is a hub or it is not"),
		Entry("notHubs on the store role",
			"version: 1\nroles:\n  store:\n    notHubs: [SHIP-07]\n", 4, "roles.store.notHubs",
			"only the hub role has facilities that are not hubs"),
		Entry("a minJump on the store role",
			"version: 1\nroles:\n  store:\n    minJump: 2\n", 4, "roles.store.minJump",
			"only the hub role is chosen by reach"),
		Entry("a minJump below 1 beside pinned hubs",
			"version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n    minJump: 0.5\n", 5, "roles.hub.minJump",
			"must be at least 1"),
		Entry("an unknown where field",
			"version: 1\nroles:\n  store:\n    where:\n      address.city: Berlin\n", 5, "roles.store.where.address.city",
			"unknown field: want address.country, address.postalCode, group or customAttributes.<key>"),
		Entry("a share above 1", "version: 1\npeers:\n  share: 1.5\n", 3, "peers.share",
			"must be a fraction above 0 and at most 1, such as 0.9"),
		// An explicit 0 used to be read as "not set" and replaced by the default.
		Entry("a share of 0", "version: 1\npeers:\n  share: 0\n", 3, "peers.share",
			"must be a fraction above 0 and at most 1, such as 0.9"),
		Entry("a minSize of 0", "version: 1\npeers:\n  minSize: 0\n", 3, "peers.minSize",
			"must be at least 1"),
		Entry("declared profiles with none declared", "version: 1\nprofiles:\n  from: declared\n", 2, "profiles.declared",
			"from: declared needs at least one profile"),
		Entry("an expectation named like a rule",
			"version: 1\nexpect:\n  - name: no-source\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 1}\n",
			3, "expect[0].name", `"no-source" is a rule id; name the expectation something else`),
		Entry("an expectation wanting no source",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 0}\n",
			5, "expect[0].reachableFrom.atLeast", "must be at least 1"),
		Entry("a negative maxCost",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 1, maxCost: -1}\n",
			5, "expect[0].reachableFrom.maxCost", "must not be negative"),
		Entry("an expectation with neither bound",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub}\n",
			5, "expect[0].reachableFrom.atLeast", "must be at least 1"),
		Entry("an atMost below atLeast, which no network can meet",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2, atMost: 1}\n",
			5, "expect[0].reachableFrom.atMost", "must be at least atLeast (2), or the expectation can never hold"),
		Entry("a negative atMost",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub, atMost: -1}\n",
			5, "expect[0].reachableFrom.atMost", "must not be negative"),
		Entry("a negative atLeast beside an atMost",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: -1, atMost: 2}\n",
			5, "expect[0].reachableFrom.atLeast", "must not be negative"),
		Entry("a role together with facilities",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub, facilities: [HUB-01], atLeast: 1}\n",
			5, "expect[0].reachableFrom", "name a role, or select facilities with facilities, where or type, not both"),
		Entry("a role together with where",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {role: hub, where: {address.country: DE}, atLeast: 1}\n",
			5, "expect[0].reachableFrom", "name a role, or select facilities with facilities, where or type, not both"),
		Entry("a reachableFrom with neither a role nor a selector",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {atLeast: 1}\n",
			5, "expect[0].reachableFrom", "name the sources: a role (one of hub, store, supplier), or facilities, where or type"),
		Entry("an empty facilities list on its own",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {facilities: [], atLeast: 1}\n",
			5, "expect[0].reachableFrom.facilities", "is empty: list a facility, or leave it out and select with where or type"),
		Entry("an empty where on its own",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {where: {}, atLeast: 1}\n",
			5, "expect[0].reachableFrom.where", "is empty: name a field to match, or leave it out and select with facilities or type"),
		Entry("an atLeast that a bare facilities list cannot supply",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {facilities: [HUB-01], atLeast: 2}\n",
			5, "expect[0].reachableFrom.atLeast", "is 2, but facilities names only 1: no store could ever have that many"),
		Entry("a type that is not a facility type",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {type: HUB, atLeast: 1}\n",
			5, "expect[0].reachableFrom.type", `must be MANAGED_FACILITY or SUPPLIER, not "HUB"`),
		Entry("an unknown where field in a selector",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom:\n      where: {address.city: Berlin}\n      atLeast: 1\n",
			6, "expect[0].reachableFrom.where.address.city",
			"unknown field: want address.country, address.postalCode, group or customAttributes.<key>"),
		Entry("an atLeast above the facilities a selector lists",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {facilities: [HUB-01, HUB-02], atLeast: 3}\n",
			5, "expect[0].reachableFrom.atLeast", "is 3, but facilities names only 2: no store could ever have that many"),
		Entry("a selector with neither bound",
			"version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom: {facilities: [HUB-01]}\n",
			5, "expect[0].reachableFrom.atLeast", "must be at least 1"),
		Entry("a suppression for a rule that does not exist",
			"version: 1\nsuppress:\n  - rule: hub-coverage\n    facility: BER-01\n    reason: r\n    until: 2027-01-01\n",
			3, "suppress[0].rule", `"hub-coverage" is neither a rule id nor the name of an expectation`),
		Entry("a suppression without a reason",
			"version: 1\nsuppress:\n  - rule: no-source\n    facility: BER-01\n    until: 2027-01-01\n",
			3, "suppress[0].reason", "say why the finding is accepted, so the next person can judge whether it still is"),
	)

	DescribeTable("accepts an upper bound",
		func(bounds string, atLeast int, atMost int) {
			// when
			loaded, err := parse("version: 1\nexpect:\n  - name: x\n    for: {role: hub}\n    reachableFrom: {role: supplier, " + bounds + "}\n")

			// then
			Expect(err).NotTo(HaveOccurred())
			from := loaded.Expect[0].ReachableFrom
			Expect(from.AtLeast).To(Equal(atLeast))
			Expect(from.AtMost).NotTo(BeNil(), "atMost: 0 is a bound, not an absent one")
			Expect(*from.AtMost).To(Equal(atMost))
		},
		Entry("alone, as 0 for an exclusion", "atMost: 0", 0, 0),
		Entry("alone, above 0", "atMost: 3", 0, 3),
		Entry("with an atLeast below it", "atLeast: 1, atMost: 3", 1, 3),
		Entry("with an atLeast equal to it", "atLeast: 2, atMost: 2", 2, 2),
	)

	It("leaves atMost unset when the file does not write it, so atLeast alone stays a lower bound", func() {
		// when
		loaded, err := parse(exampleConfig)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Expect[0].ReachableFrom.AtMost).To(BeNil())
	})

	It("refuses a date it cannot read", func() {
		// when
		_, err := parse("version: 1\nsuppress:\n  - rule: no-source\n    facility: BER-01\n    reason: r\n    until: next week\n")

		// then
		Expect(problems(err)[0]).To(Equal(network.Problem{Line: 6,
			Message: `"next week" is not a date: write it as YYYY-MM-DD`}))
	})

	It("reports a suppression whose date has passed, and keeps it out of the settings", func() {
		// given
		loaded, err := parse(strings.Replace(exampleConfig, "2027-01-15", "2026-11-26", 1))
		Expect(err).NotTo(HaveOccurred())

		// when
		expired := loaded.Expired(today)
		settings := loaded.Settings(today)

		// then
		Expect(expired).To(ConsistOf(network.Problem{Line: 29, Path: "suppress[0].until",
			Message: "expired on 2026-11-26: renew it with a reason that still holds, or remove it"}))
		Expect(settings.Suppress).To(BeEmpty())
	})

	It("keeps a suppression in force through the day it names", func() {
		// given
		loaded, err := parse(strings.Replace(exampleConfig, "2027-01-15", "2026-11-27", 1))
		Expect(err).NotTo(HaveOccurred())

		// when
		expired := loaded.Expired(today)
		settings := loaded.Settings(today)

		// then
		Expect(expired).To(BeEmpty())
		Expect(settings.Suppress).To(HaveLen(1))
	})

	It("keeps a suppression in force through its last day for a caller west of UTC", func() {
		// given
		// until is a calendar day, parsed as UTC midnight. At 17:00 PST on the day
		// it names, the instant is already past 2027-01-16T00:00Z, yet the caller's
		// calendar still says the 15th.
		pst := time.FixedZone("PST", -8*3600)
		evening := time.Date(2027, 1, 15, 17, 0, 0, 0, pst)
		loaded, err := parse(exampleConfig)
		Expect(err).NotTo(HaveOccurred())

		// when
		expired := loaded.Expired(evening)
		settings := loaded.Settings(evening)

		// then
		Expect(expired).To(BeEmpty())
		Expect(settings.Suppress).To(HaveLen(1))
	})

	It("ends a suppression with its last day for a caller east of UTC", func() {
		// given
		// 01:00 on the 16th in Berlin is still 2027-01-15T23:00Z, but the day is over.
		cet := time.FixedZone("CET", 3600)
		morning := time.Date(2027, 1, 16, 1, 0, 0, 0, cet)
		loaded, err := parse(exampleConfig)
		Expect(err).NotTo(HaveOccurred())

		// when
		expired := loaded.Expired(morning)
		settings := loaded.Settings(morning)

		// then
		Expect(expired).To(HaveLen(1))
		Expect(settings.Suppress).To(BeEmpty())
	})

	It("reports the problems in the same order every time, by line", func() {
		// given
		text := "version: 1\nroles:\n  supplier:\n    type: NOPE\n  store:\n    type: NOPE\n  hub:\n    type: NOPE\n"
		var first string

		// when / then
		for range 20 {
			_, err := parse(text)
			Expect(err).To(HaveOccurred())
			if first == "" {
				first = err.Error()
			}
			Expect(err.Error()).To(Equal(first))
		}
		Expect(first).To(Equal("fft-network.yaml: line 4: roles.supplier.type: must be MANAGED_FACILITY or SUPPLIER, not \"NOPE\"; " +
			"line 6: roles.store.type: must be MANAGED_FACILITY or SUPPLIER, not \"NOPE\"; " +
			"line 8: roles.hub.type: must be MANAGED_FACILITY or SUPPLIER, not \"NOPE\""))
	})

	It("reports what names nothing in the snapshot", func() {
		// given
		loaded, err := parse(strings.Replace(exampleConfig, "HUB-02", "HUB-09", 1))
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&germany().s))

		// then
		Expect(got).To(ConsistOf(network.Problem{Line: 6, Path: "roles.hub.facilities[1]",
			Message: "HUB-09 is not a facility in the snapshot"}))
	})

	It("reports a reachableFrom facility that matches no facility, with its line", func() {
		// given
		loaded, err := parse("version: 1\nexpect:\n  - name: x\n    for: {role: store}\n    reachableFrom:\n" +
			"      facilities: [HUB-01, HUB-09]\n      atLeast: 1\n")
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&germany().s))

		// then
		Expect(got).To(ConsistOf(network.Problem{Line: 6, Path: "expect[0].reachableFrom.facilities[1]",
			Message: "HUB-09 is not a facility in the snapshot"}))
	})

	It("reports a reachableFrom selector that picks no facility", func() {
		// given
		loaded, err := parse("version: 1\nexpect:\n  - name: x\n    for: {role: store}\n" +
			"    reachableFrom: {where: {address.country: FR}, atLeast: 1}\n")
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&germany().s))

		// then
		Expect(got).To(ConsistOf(network.Problem{Line: 5, Path: "expect[0].reachableFrom",
			Message: "selects no facility in the snapshot"}))
	})

	It("reports a reachableFrom group that is not in the snapshot", func() {
		// given
		loaded, err := parse("version: 1\nexpect:\n  - name: x\n    for: {role: store}\n" +
			"    reachableFrom: {type: MANAGED_FACILITY, where: {group: nope}, atLeast: 1}\n")
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&germany().s))

		// then
		Expect(got).To(ContainElement(network.Problem{Line: 5, Path: "expect[0].reachableFrom.where.group",
			Message: "nope is not a facility group in the snapshot"}))
	})

	It("accepts a reachableFrom that names facilities the snapshot has", func() {
		// given
		loaded, err := parse("version: 1\nexpect:\n  - name: x\n    for: {role: store}\n" +
			"    reachableFrom: {facilities: [HUB-01, id-HUB-02], atLeast: 2}\n")
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&germany().s))

		// then
		Expect(got).To(BeEmpty())
	})

	It("reads a file from disk, and says when there is none", func() {
		// given
		path := filepath.Join(GinkgoT().TempDir(), network.DefaultConfigFile)

		// when / then
		_, err := network.ReadConfig(path)
		Expect(network.IsNotExist(err)).To(BeTrue())

		Expect(os.WriteFile(path, []byte(exampleConfig), 0o600)).To(Succeed())
		loaded, err := network.ReadConfig(path)
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Path).To(Equal(path))
	})

	Describe("its JSON Schema", func() {
		It("accepts the example", func() {
			// when
			err := schemaValidates(exampleConfig)

			// then
			Expect(err).To(Succeed())
		})

		It("accepts a maxCost, and the connection rules by id", func() {
			// given
			text := "version: 1\nrules: [connection-never-delivers, connection-no-cutoff, connection-cost-outlier]\n" +
				"expect:\n  - {name: x, for: {role: store}, reachableFrom: {role: hub, atLeast: 1, maxCost: 4.5}}\n"
			decodeErr := parseErr(text)

			// when
			schemaErr := schemaValidates(text)

			// then
			Expect(decodeErr).NotTo(HaveOccurred())
			Expect(schemaErr).To(Succeed())
		})

		DescribeTable("refuses what the decoder refuses",
			func(text string) {
				// given
				_, decodeErr := parse(text)

				// when
				schemaErr := schemaValidates(text)

				// then
				Expect(decodeErr).To(HaveOccurred())
				Expect(schemaErr).NotTo(Succeed())
			},
			Entry("an unknown field", "version: 1\nsuppres: []\n"),
			Entry("another version", "version: 2\n"),
			Entry("an unknown rule", "version: 1\nrules: [no-sources]\n"),
			Entry("hubs both pinned and by reach", "version: 1\nroles:\n  hub: {outDegree: relative, facilities: [A]}\n"),
			Entry("a suppression without a reason",
				"version: 1\nsuppress:\n  - {rule: no-source, facility: A, until: 2027-01-01}\n"),
			Entry("a suppression with no date", "version: 1\nsuppress:\n  - {rule: no-source, facility: A, reason: r, until: soon}\n"),
			Entry("a share above 1", "version: 1\npeers: {share: 1.5}\n"),
			Entry("a negative maxCost",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {role: hub, atLeast: 1, maxCost: -1}}\n"),
			Entry("a minJump on a store", "version: 1\nroles:\n  store: {minJump: 2}\n"),
			Entry("a minJump below 1", "version: 1\nroles:\n  hub: {facilities: [A], minJump: 0.5}\n"),
			Entry("notHubs on a store", "version: 1\nroles:\n  store: {notHubs: [A]}\n"),
			Entry("an empty notHubs entry", "version: 1\nroles:\n  hub: {facilities: [A], notHubs: [\"\"]}\n"),
			Entry("a negative atMost",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {role: hub, atMost: -1}}\n"),
			Entry("an expectation with neither bound",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {role: hub}}\n"),
			Entry("an atLeast of 0 without an atMost",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {role: hub, atLeast: 0}}\n"),
			Entry("a role together with facilities",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {role: hub, facilities: [HUB-01], atLeast: 1}}\n"),
			Entry("a role together with where",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {role: hub, where: {group: g}, atLeast: 1}}\n"),
			Entry("a reachableFrom with neither a role nor a selector",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {atLeast: 1}}\n"),
			Entry("an empty facilities list",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {facilities: [], atLeast: 1}}\n"),
			Entry("an empty where",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {where: {}, atLeast: 1}}\n"),
			Entry("a type that is not a facility type",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {type: HUB, atLeast: 1}}\n"),
		)

		DescribeTable("accepts what the decoder accepts",
			func(text string) {
				// given
				_, decodeErr := parse(text)

				// when
				schemaErr := schemaValidates(text)

				// then
				Expect(decodeErr).NotTo(HaveOccurred())
				Expect(schemaErr).To(Succeed())
			},
			Entry("atMost alone, as 0",
				"version: 1\nexpect:\n  - {name: x, for: {role: hub}, reachableFrom: {role: supplier, atMost: 0}}\n"),
			Entry("atMost beside atLeast",
				"version: 1\nexpect:\n  - {name: x, for: {role: hub}, reachableFrom: {role: supplier, atLeast: 1, atMost: 3}}\n"),
			// The decoder cannot tell an explicit 0 from an absent atLeast, so beside an
			// atMost it reads it as "no lower bound"; the schema must not refuse it.
			Entry("atMost alone beside a selector",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {facilities: [HUB-01], atMost: 0}}\n"),
			Entry("atLeast and atMost beside a selector",
				"version: 1\nexpect:\n  - {name: x, for: {role: store}, reachableFrom: {type: SUPPLIER, atLeast: 1, atMost: 3}}\n"),
			Entry("an explicit atLeast of 0 beside atMost",
				"version: 1\nexpect:\n  - {name: x, for: {role: hub}, reachableFrom: {role: supplier, atLeast: 0, atMost: 3}}\n"),
		)
	})
})

var _ = Describe("notHubs and minJump in a config file", func() {
	It("reads pinned hubs together with notHubs and a minJump", func() {
		// given
		text := "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02]\n    notHubs: [SHIP-07]\n    minJump: 20\n"

		// when
		loaded, err := parse(text)
		schemaErr := schemaValidates(text)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Roles.Hub.NotHubs).To(Equal([]string{"SHIP-07"}))
		Expect(loaded.Settings(today).HubRatio).To(Equal(20.0), "pinned hubs no longer hide the minJump from the heuristic")
		Expect(schemaErr).To(Succeed())
	})

	It("reads notHubs beside outDegree: relative", func() {
		// when
		_, err := parse("version: 1\nroles:\n  hub:\n    outDegree: relative\n    notHubs: [SHIP-07]\n")

		// then
		Expect(err).NotTo(HaveOccurred())
	})

	Describe("against a snapshot", func() {
		unmatched := func(text string) []network.Problem {
			GinkgoHelper()
			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred())
			return loaded.Unmatched(network.New(&germany().s))
		}

		It("reports a notHubs entry that is not a facility in the snapshot", func() {
			// when
			got := unmatched("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n    notHubs: [SHIP-99]\n")

			// then
			Expect(got).To(ConsistOf(network.Problem{Line: 5, Path: "roles.hub.notHubs[0]",
				Message: "SHIP-99 is not a facility in the snapshot"}))
		})

		It("reports a facility pinned and listed as a notHub under two spellings of its id", func() {
			// when
			// Validate compares the strings; only the snapshot knows these are one facility.
			got := unmatched("version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02]\n    notHubs: [" + id("HUB-02") + "]\n")

			// then
			Expect(got).To(ConsistOf(network.Problem{Line: 5, Path: "roles.hub.notHubs[0]",
				Message: "id-HUB-02 is the facility pinned as HUB-02 in roles.hub.facilities[1]: a facility is a hub or it is not"}))
		})

		It("accepts a notHubs entry that names a facility the snapshot has", func() {
			// when
			reported := unmatched("version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n    notHubs: [BER-01]\n")

			// then
			Expect(reported).To(BeEmpty())
		})
	})
})

var _ = Describe("checking with a config file", func() {
	settings := func(text string) network.Config {
		GinkgoHelper()
		loaded, err := parse(text)
		Expect(err).NotTo(HaveOccurred())
		return loaded.Settings(today)
	}

	check := func(fixture *world, text string) network.Report {
		return network.New(&fixture.s).Check(settings(text))
	}

	// reviewed is two hubs that reach 12 stores each through named connections, a
	// reviewed SHIP-07 that reaches 3, and stores that reach at most 1. With
	// SHIP-07 in the reach ranking no jump clears the default ratio of 5 (12/3,
	// 3/1); without it the hubs stand 12/1 above the stores.
	reviewed := func() *world {
		fixture := newWorld().hub("HUB-01").hub("HUB-02").hub("SHIP-07").stores("BER", "DE", 12)
		for i := 1; i <= 12; i++ {
			to := network.Target{Type: network.TypeManaged, FacilityRef: id(fmt.Sprintf("BER-%02d", i))}
			fixture.edge(fmt.Sprintf("h1-%d", i), "HUB-01", to).edge(fmt.Sprintf("h2-%d", i), "HUB-02", to)
			if i <= 3 {
				fixture.edge(fmt.Sprintf("sh-%d", i), "SHIP-07", to)
			}
		}
		return fixture.edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
	}

	It("takes the pinned hubs as the hubs", func() {
		// when
		report := check(germany(), "version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n")

		// then
		Expect(report.Roles.Hubs.Count()).To(Equal(1))
		Expect(report.Roles.Stores.Count()).To(Equal(12), "HUB-02 is a store now")
	})

	Describe("notHubs with outDegree: relative", func() {
		shipping := func() *world {
			return germany().hub("SHIP-07").edge("wide", "SHIP-07", network.Target{Type: network.TypeManaged})
		}
		hubs := func(report network.Report, fixture *world) []string {
			return labels(network.New(&fixture.s), report.Roles.Hubs)
		}
		relative := "version: 1\nroles:\n  hub:\n    outDegree: relative\n"
		twoHubs := "expect:\n  - name: two-hubs\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2}\n"

		It("counts the wide facility as a hub without notHubs", func() {
			// given
			fixture := shipping()

			// when
			report := check(fixture, relative+twoHubs)

			// then
			Expect(hubs(report, fixture)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"))
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
		})

		It("leaves a notHub out of the hubs, so it counts toward no atLeast", func() {
			// given
			fixture := shipping()

			// when
			report := check(fixture, relative+"    notHubs: [SHIP-07]\n"+twoHubs)

			// then
			Expect(hubs(report, fixture)).To(ConsistOf("HUB-01", "HUB-02"))
			Expect(labels(network.New(&fixture.s), report.Roles.Stores)).To(ContainElement("SHIP-07"), "reviewed as no hub, it is a store")
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-11"}),
				"BER-11 is reached by HUB-01 and, through SHIP-07's wide connection, by no second hub")
		})

		It("ranks the hubs without a notHub that reaches between them and the stores", func() {
			// given
			// Left in the ranking SHIP-07 leaves no jump of 5, so no hub tier; filtering
			// the result afterwards would leave Roles.Hubs empty.
			fixture := reviewed()

			// when
			report := check(fixture, relative+"    notHubs: [SHIP-07]\n")

			// then
			Expect(hubs(report, fixture)).To(ConsistOf("HUB-01", "HUB-02"))
		})
	})

	Describe("config-drift", func() {
		It("reports a pinned hub the heuristics would not call one, and a hub it does not pin", func() {
			// given
			fixture := germany().stores("STO", "DE", 1).
				edge("x", "STO-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")})

			// when
			report := check(fixture, "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, STO-01]\n")

			// then
			Expect(subjects(report, network.RuleConfigDrift)).To(ConsistOf("STO-01", "HUB-02"))
			Expect(finding(report, network.RuleConfigDrift, "STO-01").Detail).To(Equal(
				"pinned as a hub, but its connections reach 1 facility, which the heuristics would not call a hub"))
			Expect(finding(report, network.RuleConfigDrift, "HUB-02").Detail).To(Equal(
				"its connections reach 12 facilities, as a hub's do, but roles.hub does not pin it"))
		})

		Describe("a facility that reaches many through one wide connection", func() {
			// SHIP-07 supplies every store through a single wildcard connection with a
			// long transit time: by reach it is a hub, by supply it is not.
			shipping := func() *world {
				fixture := germany().hub("SHIP-07").edge("wide", "SHIP-07", network.Target{Type: network.TypeManaged})
				fixture.s.Edges[len(fixture.s.Edges)-1].Transit = &network.Transit{Min: 9, Max: 12}
				return fixture
			}
			pinned := "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02]\n"

			It("is reported as a hub the list does not pin, without notHubs", func() {
				// when
				report := check(shipping(), pinned)

				// then
				Expect(subjects(report, network.RuleConfigDrift)).To(Equal([]string{"SHIP-07"}))
				Expect(finding(report, network.RuleConfigDrift, "SHIP-07").Detail).To(ContainSubstring("but roles.hub does not pin it"))
			})

			It("is not reported when its one connection is far slower than the hubs'", func() {
				// given
				// The hubs' connections take 1-2 days; SHIP-07's 9-12 sets it aside
				// before the ranking, without anybody listing it under notHubs. HUB-02
				// has a second connection, to the store its first leaves out, which is
				// what makes it a yardstick: a hub's redundant second one would not.
				fixture := shipping().withTransit(1, 2, "HUB-01", "HUB-02").
					edge("h2b", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-11")}).
					withTransit(1, 2, "HUB-02")

				// when
				report := check(fixture, pinned)

				// then
				Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
			})

			It("says why, when it is pinned and the heuristics set it aside", func() {
				// given
				fixture := shipping().withTransit(1, 2, "HUB-01", "HUB-02").
					edge("h2b", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-11")}).
					withTransit(1, 2, "HUB-02")

				// when
				report := check(fixture, "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02, SHIP-07]\n")

				// then
				Expect(labels(network.New(&fixture.s), report.Roles.Hubs)).To(ConsistOf("HUB-01", "HUB-02", "SHIP-07"), "the pin is the team's word")
				Expect(report.Roles.HubsSetAside).To(BeEmpty(), "a pinned hub tier sets nothing aside")
				Expect(subjects(report, network.RuleConfigDrift)).To(Equal([]string{"SHIP-07"}))
				Expect(finding(report, network.RuleConfigDrift, "SHIP-07").Detail).To(Equal(
					"pinned as a hub, but it reaches 13 facilities through one connection to any MANAGED_FACILITY, " +
						"9-12 days, over 2× the hubs' median of 2 days, which the heuristics set aside as a fallback, not a hub"))
			})

			It("is not reported once it is a notHub", func() {
				// when
				report := check(shipping(), pinned+"    notHubs: [SHIP-07]\n")

				// then
				Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
			})

			It("is not reported when notHubs spells its id another way", func() {
				// when
				report := check(shipping(), pinned+"    notHubs: ["+id("SHIP-07")+"]\n")

				// then
				Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
			})

			It("still reports another facility the heuristic calls a hub", func() {
				// given
				fixture := shipping().hub("SHIP-08").edge("wide2", "SHIP-08", network.Target{Type: network.TypeManaged})

				// when
				report := check(fixture, pinned+"    notHubs: [SHIP-07]\n")

				// then
				Expect(subjects(report, network.RuleConfigDrift)).To(Equal([]string{"SHIP-08"}))
			})

			It("does not let a notHub that ranks between the hubs and the stores hide the real hubs", func() {
				// when
				// The jumps with SHIP-07 in the ranking are 12/3 and 3/1, both under the
				// default ratio of 5, so there would be no hub tier and drift would report
				// both pins. Out of the ranking the jump is 12/1. Filtering the result
				// instead would leave the pins reported, so this fails if withoutNotHubs
				// moves behind relativeHubs.
				report := check(reviewed(), pinned+"    notHubs: [SHIP-07]\n")

				// then
				Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
			})

			It("reports both pins when that middle facility is not a notHub, so the spec above proves the ranking", func() {
				// when
				report := check(reviewed(), pinned)

				// then
				Expect(subjects(report, network.RuleConfigDrift)).To(ConsistOf("HUB-01", "HUB-02"))
			})
		})

		Describe("minJump", func() {
			// The default ratio of 5 calls HUB-02 a hub (its reach is 10 times the
			// first store's); a minJump of 20 does not.
			It("is the ratio drift holds the pinned hubs to", func() {
				// given
				pinned := "version: 1\nroles:\n  hub:\n    facilities: [HUB-01]\n"

				byDefault := check(germany(), pinned)

				// when
				strict := check(germany(), pinned+"    minJump: 20\n")

				// then
				Expect(subjects(byDefault, network.RuleConfigDrift)).To(Equal([]string{"HUB-02"}))
				Expect(subjects(strict, network.RuleConfigDrift)).To(Equal([]string{"HUB-01"}),
					"at 20× nothing is a hub: HUB-02 is no longer reported as an unpinned one, and the pin is the drift")
			})
		})

		It("reports a pinned hub that has gone offline, or is gone", func() {
			// given
			fixture := germany()
			fixture.s.Facilities[1].Status = "OFFLINE"

			// when
			report := check(fixture, "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02, HUB-09]\n")

			// then
			Expect(finding(report, network.RuleConfigDrift, "HUB-02").Detail).To(Equal("pinned as a hub, and offline"))
			Expect(finding(report, network.RuleConfigDrift, "HUB-09").Detail).To(ContainSubstring("not a facility in the snapshot"))
		})

		It("reports a routed profile the declared ones miss", func() {
			// given
			fixture := germany().edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			fixture.s.OrderProfiles = []network.OrderProfile{{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 3}}

			// when
			report := check(fixture, "version: 1\nprofiles:\n  from: declared\n  declared:\n    - {orderType: standard}\n")

			// then
			Expect(finding(report, network.RuleConfigDrift, "orderType=express").Detail).To(Equal(
				"3 orders routed recently carried this profile, which profiles.declared does not list"))
		})

		It("lets a drift finding about a profile be suppressed, and validate accept the suppression", func() {
			// given
			fixture := germany().edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			fixture.s.OrderProfiles = []network.OrderProfile{{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 3}}
			text := "version: 1\nprofiles:\n  from: declared\n  declared:\n    - {orderType: standard}\n" +
				"suppress:\n  - {rule: config-drift, facility: orderType=express, reason: express is being retired, until: 2027-01-15}\n"

			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred())

			// when
			report := network.New(&fixture.s).Check(loaded.Settings(today))
			missing := loaded.Unmatched(network.New(&fixture.s))

			// then
			Expect(subjects(report, network.RuleConfigDrift)).NotTo(ContainElement("orderType=express"))
			Expect(report.Suppressed).To(HaveLen(1))
			Expect(missing).To(BeEmpty(),
				"a profile is a subject a config-drift suppression may name")
		})

		It("still reports a config-drift suppression whose subject is no profile, facility or reference", func() {
			// given
			fixture := germany()
			loaded, err := parse("version: 1\nsuppress:\n  - {rule: config-drift, facility: orderType=nothing, reason: r, until: 2027-01-15}\n")
			Expect(err).NotTo(HaveOccurred())

			// when
			reported := loaded.Unmatched(network.New(&fixture.s))

			// then
			Expect(reported).To(HaveLen(1))
		})

		It("reports a config-drift suppression of a declared profile that was never routed, which drift cannot report", func() {
			// given
			fixture := germany().edge("x", "HUB-01", network.Target{Type: network.TypeManaged}, in(network.ContextTag, "express"))
			loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n    - {orderType: express}\n" +
				"suppress:\n  - {rule: config-drift, facility: orderType=express, reason: r, until: 2027-01-15}\n")
			Expect(err).NotTo(HaveOccurred())

			// when
			reported := loaded.Unmatched(network.New(&fixture.s))

			// then
			Expect(reported).To(HaveLen(1))
		})

		It("is not checked without a config file, which pins nothing to drift from", func() {
			// when
			report := germany().stores("STO", "DE", 1).check()

			// then
			Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
		})
	})

	Describe("expect", func() {
		It("reports a store fewer sources reach than the expectation asks", func() {
			// when
			report := check(germany(), "version: 1\nexpect:\n"+
				"  - name: two-hubs\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-11"}))
			issue := finding(report, network.RuleExpect, "BER-11")
			Expect(issue.Detail).To(Equal("two-hubs: 1 hub reaches it, and at least 2 should"))
			Expect(issue.Evidence).To(HaveKeyWithValue("expectation", "two-hubs"))
		})

		It("counts only connections that arrive in time when maxTransitDays is set", func() {
			// given
			fixture := germany()
			fixture.s.Edges[0].Transit = &network.Transit{Min: 1, Max: 1}
			fixture.s.Edges[1].Transit = &network.Transit{Min: 2, Max: 3}

			// when
			report := check(fixture, "version: 1\nexpect:\n"+
				"  - name: fast\n    for: {role: store, where: {address.country: DE}}\n"+
				"    reachableFrom: {role: hub, atLeast: 2, maxTransitDays: 2}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(HaveLen(11))
			Expect(finding(report, network.RuleExpect, "BER-01").Detail).To(Equal(
				"fast: 1 hub reaches it within 2 days, and at least 2 should"))
		})

		Describe("maxCost", func() {
			const cheap = "version: 1\nexpect:\n" +
				"  - name: cheap\n    for: {role: store, where: {address.country: DE}}\n" +
				"    reachableFrom: {role: hub, atLeast: 2, maxCost: 4.5}\n"

			It("counts only connections with a flat cost at or below it", func() {
				// given
				fixture := germany()
				fixture.s.Edges[0].Costs = []network.Cost{{Amount: 4.5, Currency: "EUR"}}
				fixture.s.Edges[1].Costs = []network.Cost{{Amount: 4.51, Currency: "EUR"}}

				// when
				report := check(fixture, cheap)

				// then
				Expect(subjects(report, network.RuleExpect)).To(HaveLen(11))
				Expect(finding(report, network.RuleExpect, "BER-01").Detail).To(Equal(
					"cheap: 1 hub reaches it at a cost of at most 4.5, and at least 2 should"))
				Expect(report.Skipped).To(BeEmpty())
			})

			It("is met by two connections at or below it", func() {
				// given
				fixture := germany()
				fixture.s.Edges[0].Costs = []network.Cost{{Amount: 4.5, Currency: "EUR"}}
				fixture.s.Edges[1].Costs = []network.Cost{{Amount: 0, Currency: "EUR"}}

				// when
				report := check(fixture, cheap)

				// then
				Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-11"}))
			})

			// The upper bound names the connections that break it, and must judge them
			// as the count does: a connection above maxCost is not one of them.
			It("names, for atMost, only the connections within it", func() {
				// given
				fixture := germany()
				fixture.s.Edges[0].Costs = []network.Cost{{Amount: 4.5, Currency: "EUR"}}
				fixture.s.Edges[1].Costs = []network.Cost{{Amount: 9, Currency: "EUR"}}

				// when
				report := check(fixture, "version: 1\nexpect:\n"+
					"  - name: no-cheap-hub\n    for: {role: store, where: {address.country: DE}}\n"+
					"    reachableFrom: {role: hub, atMost: 0, maxCost: 4.5}\n")

				// then
				issue := finding(report, network.RuleExpect, "BER-01")
				Expect(issue.Evidence).To(HaveKeyWithValue("sources", ConsistOf("HUB-01")))
				Expect(issue.Evidence).To(HaveKeyWithValue("connections", ConsistOf("h1")))
				Expect(issue.Detail).To(ContainSubstring("at a cost of at most 4.5"),
					"without it the finding reads as if no hub may reach the facility at all")
			})

			// An exclusion that cannot be judged must say so rather than pass: an
			// atMost-only expectation has nothing to under-count, which is exactly why
			// letting it through the skip would exit 0 on a dropped NOT.
			DescribeTable("an atMost expectation that cannot be judged is skipped, not passed",
				func(prepare func(fixture *world), reason string) {
					// given
					fixture := germany()
					prepare(fixture)

					// when
					report := check(fixture, "version: 1\nexpect:\n"+
						"  - name: no-cheap-hub\n    for: {role: store, where: {address.country: DE}}\n"+
						"    reachableFrom: {role: hub, atMost: 0, maxCost: 4.5}\n")

					// then
					Expect(report.Findings).To(BeEmpty())
					// A v1 snapshot also skips the connection rules, so match on the rule.
					Expect(report.Skipped).To(ContainElement(And(HaveField("Rule", "no-cheap-hub"),
						HaveField("Reason", ContainSubstring(reason)))))
				},
				Entry("on a snapshot with no flat cost", func(*world) {},
					"no connection in the snapshot has a flat fallback cost"),
				Entry("on a snapshot that predates costs", func(fixture *world) {
					// The hub connection is kept and priced, so were the expectation judged
					// it would break the bound: only the skip keeps it silent.
					fixture.s.Edges[0].Costs = []network.Cost{{Amount: 1, Currency: "EUR"}}
					fixture.s.SchemaVersion = 1
				}, "take a new one with fft network snapshot"),
			)

			// A named set counts its members through the same walk as a role does, and
			// must leave out the same connections: a member reaching only above the
			// ceiling is one that does not reach.
			It("counts a named set's members only through connections within it", func() {
				// given
				fixture := germany()
				fixture.s.Edges[0].Costs = []network.Cost{{Amount: 4.5, Currency: "EUR"}}
				fixture.s.Edges[1].Costs = []network.Cost{{Amount: 9, Currency: "EUR"}}

				// when
				report := check(fixture, "version: 1\nexpect:\n"+
					"  - name: both-cheap\n    for: {role: store, where: {address.country: DE}}\n"+
					"    reachableFrom: {facilities: [HUB-01, HUB-02], atLeast: 2, maxCost: 4.5}\n")

				// then
				issue := finding(report, network.RuleExpect, "BER-01")
				Expect(issue.Detail).To(ContainSubstring("HUB-02 does not reach it at a cost of at most 4.5"))
				Expect(issue.Evidence).To(HaveKeyWithValue("missing", ConsistOf("HUB-02")))
			})

			It("does not count a connection without a cost, or one charged per unit", func() {
				// given
				fixture := germany()
				fixture.s.Edges[0].Costs = []network.Cost{{Amount: 1, Currency: "EUR", Unit: "KILOGRAM"}}
				// Some flat cost must exist, or the expectation is skipped instead.
				fixture.s.Edges[1].Costs = []network.Cost{{Amount: 9, Currency: "EUR"}}

				// when
				report := check(fixture, cheap)

				// then
				Expect(finding(report, network.RuleExpect, "BER-01").Detail).To(ContainSubstring("cheap: 0 hubs reach it"))
			})

			It("is not judged where the costs are in several currencies, and says so", func() {
				// given
				fixture := germany()
				fixture.s.Edges[0].Costs = []network.Cost{{Amount: 1, Currency: "EUR"}}
				fixture.s.Edges[1].Costs = []network.Cost{{Amount: 1, Currency: "GBP"}}

				// when
				report := check(fixture, cheap)

				// then
				Expect(report.Findings).To(BeEmpty())
				Expect(report.Skipped).To(ConsistOf(network.Skipped{Rule: "cheap",
					Reason: "maxCost has no currency, and the snapshot's connections are priced in EUR, GBP"}),
					"the snapshot is current, so the connection rules ran")
			})

			It("is not judged where no connection has a flat cost, and says so", func() {
				// given
				fixture := germany()

				// when
				report := check(fixture, cheap)

				// then
				Expect(report.Findings).To(BeEmpty(), "counting no cost would report every store as unreached")
				Expect(report.Skipped).To(ConsistOf(network.Skipped{Rule: "cheap",
					Reason: "maxCost needs costs, and no connection in the snapshot has a flat fallback cost"}))
			})

			It("is not judged where the only costs are charged per unit", func() {
				// given
				fixture := germany()
				fixture.s.Edges[0].Costs = []network.Cost{{Amount: 1, Currency: "EUR", Unit: "KILOGRAM"}}

				// when
				report := check(fixture, cheap)

				// then
				Expect(report.Skipped).To(ConsistOf(HaveField("Rule", "cheap")))
			})

			It("is not judged on a snapshot that predates costs, and says so", func() {
				// given
				fixture := germany()
				fixture.s.SchemaVersion = 1

				// when
				report := check(fixture, cheap)

				// then
				Expect(report.Findings).To(BeEmpty(), "counting no cost would report every store as unreached")
				Expect(report.Skipped).To(ContainElement(HaveField("Rule", "cheap")))
				Expect(report.Skipped).To(ContainElement(And(HaveField("Rule", "cheap"),
					HaveField("Reason", ContainSubstring("take a new one with fft network snapshot")))))
			})
		})
	})

	Describe("expect with an upper bound", func() {
		const warehouses = "warehouse-group"
		const pin = "roles:\n  hub:\n    facilities: [WH-01]\n"
		const exclusion = "expect:\n  - name: default-lane-skips-warehouses\n" +
			"    for: {role: hub, where: {group: " + warehouses + "}}\n" +
			"    reachableFrom: {role: supplier, atMost: 0}\n"

		// lanes is a warehouse, in a group of its own, and one default lane per
		// supplier: wildcard to every managed facility, less the warehouse group.
		lanes := func(suppliers ...string) *world {
			fixture := newWorld().hub("WH-01").stores("BER", "DE", 2)
			fixture.s.Groups = []network.Group{{ID: warehouses, Members: []string{id("WH-01")}}}
			for _, sup := range suppliers {
				fixture.supplier(sup).edge("lane-"+sup, sup, wildcard(network.TypeManaged),
					not(network.ContextFacilityGroup, warehouses))
			}
			return fixture
		}
		dropNot := func(fixture *world, edgeID string) {
			for i := range fixture.s.Edges {
				if fixture.s.Edges[i].ID == edgeID {
					fixture.s.Edges[i].Context = nil
				}
			}
		}
		run := func(fixture *world, bounds string) network.Report {
			return check(fixture, "version: 1\n"+pin+strings.Replace(exclusion, "atMost: 0", bounds, 1))
		}

		It("finds nothing while the NOT exclusion keeps the suppliers out of the warehouse", func() {
			// when
			report := check(lanes("SUP-01", "SUP-02"), "version: 1\n"+pin+exclusion)

			// then
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
		})

		It("finds the warehouse once one lane loses its NOT, with that connection as evidence", func() {
			// given
			fixture := lanes("SUP-01", "SUP-02")
			dropNot(fixture, "lane-SUP-02")

			// when
			report := check(fixture, "version: 1\n"+pin+exclusion)

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"WH-01"}))
			issue := finding(report, network.RuleExpect, "WH-01")
			Expect(issue.Detail).To(Equal("default-lane-skips-warehouses: SUP-02 reaches it, and at most 0 suppliers should"))
			Expect(issue.Evidence).To(HaveKeyWithValue("expectation", "default-lane-skips-warehouses"))
			Expect(issue.Evidence).To(HaveKeyWithValue("have", 1))
			Expect(issue.Evidence).To(HaveKeyWithValue("max", 0))
			Expect(issue.Evidence).To(HaveKeyWithValue("sources", []string{"SUP-02"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("connections", []string{"lane-SUP-02"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("profiles", 1))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 1))
			Expect(issue.Next).To(ContainSubstring("fft network reach --to WH-01"))
		})

		DescribeTable("offers a command to paste only when the label has a portable spelling",
			func(label string, wantNext string, notWant string) {
				// given
				fixture := lanes("SUP-01")
				dropNot(fixture, "lane-SUP-01")
				fixture.s.Facilities[0].TenantFacilityID = label
				// Single-quoted YAML, where a quote is written twice.
				pinned := fmt.Sprintf("roles:\n  hub:\n    facilities: ['%s']\n", strings.ReplaceAll(label, "'", "''"))

				// when
				issue := finding(check(fixture, "version: 1\n"+pinned+exclusion), network.RuleExpect, label)

				// then
				Expect(issue.Next).To(HavePrefix(wantNext))
				Expect(issue.Next).NotTo(ContainSubstring(notWant))
			},
			// The quotes shellquote adds must not nest inside the ones around the
			// command, which is why the command sits in backticks.
			Entry("a label that needs quoting but has a portable spelling", "WH 01",
				"Run `fft network reach --to 'WH 01'` to see", "''"),
			// Quoted for display only: pasting it would address a different facility.
			Entry("a label with no portable spelling", "WH'01",
				"Run `fft network reach --to <facility id>` for WH'01 to see", "--to 'WH"),
		)

		It("counts the sources when several reach it, in one finding", func() {
			// given
			fixture := lanes("SUP-01", "SUP-02")
			dropNot(fixture, "lane-SUP-01")
			dropNot(fixture, "lane-SUP-02")

			// when
			report := check(fixture, "version: 1\n"+pin+exclusion)

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"WH-01"}))
			issue := finding(report, network.RuleExpect, "WH-01")
			Expect(issue.Detail).To(Equal("default-lane-skips-warehouses: 2 suppliers reach it, and at most 0 suppliers should"))
			Expect(issue.Evidence).To(HaveKeyWithValue("sources", []string{"SUP-01", "SUP-02"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("connections", []string{"lane-SUP-01", "lane-SUP-02"}))
		})

		It("tolerates as many sources as atMost allows", func() {
			// given
			fixture := lanes("SUP-01", "SUP-02")
			dropNot(fixture, "lane-SUP-01")

			// when / then
			Expect(subjects(run(fixture, "atMost: 1"), network.RuleExpect)).To(BeEmpty())

			dropNot(fixture, "lane-SUP-02")
			report := run(fixture, "atMost: 1")
			Expect(finding(report, network.RuleExpect, "WH-01").Detail).To(Equal(
				"default-lane-skips-warehouses: 2 suppliers reach it, and at most 1 supplier should"))
		})

		It("names the capped list of connections, at most as many as any finding lists", func() {
			// given
			fixture := lanes()
			for i := range 12 {
				sup := fmt.Sprintf("SUP-%02d", i)
				fixture.supplier(sup).edge("open-"+sup, sup, wildcard(network.TypeManaged))
			}

			// when
			issue := finding(check(fixture, "version: 1\n"+pin+exclusion), network.RuleExpect, "WH-01")

			// then
			Expect(issue.Evidence["have"]).To(Equal(12))
			Expect(issue.Evidence["sources"]).To(HaveLen(10))
			Expect(issue.Evidence["connections"]).To(HaveLen(10))
		})

		It("counts only connections that arrive in time when maxTransitDays is set", func() {
			// given
			fixture := lanes("SUP-01")
			dropNot(fixture, "lane-SUP-01")
			fixture.s.Edges[0].Transit = &network.Transit{Min: 5, Max: 6}
			text := strings.Replace(exclusion, "atMost: 0", "atMost: 0, maxTransitDays: 2", 1)

			// when / then
			Expect(subjects(check(fixture, "version: 1\n"+pin+text), network.RuleExpect)).To(BeEmpty(),
				"a six-day lane is not the two-day reach the expectation is about")
			fixture.s.Edges[0].Transit = &network.Transit{Min: 1, Max: 1}
			Expect(finding(check(fixture, "version: 1\n"+pin+text), network.RuleExpect, "WH-01").Detail).To(Equal(
				"default-lane-skips-warehouses: SUP-01 reaches it within 2 days, and at most 0 suppliers should"))
		})

		It("reports only the order profiles the leak applies to", func() {
			// given
			fixture := lanes("SUP-01")
			fixture.s.Edges[0].Context = append(fixture.s.Edges[0].Context[:0:0], network.ContextEntry{
				Type: network.ContextTag, Values: 1})
			fixture.s.ValueSets = [][]string{{warehouses}, {"express"}}
			fixture.s.OrderProfiles = []network.OrderProfile{
				{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 2},
				{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 2},
			}

			// when
			issue := finding(check(fixture, "version: 1\n"+pin+exclusion), network.RuleExpect, "WH-01")

			// then
			Expect(issue.Profiles).To(Equal([]string{"orderType=express"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("profiles", 1))
			Expect(issue.Evidence).To(HaveKeyWithValue("of", 2))
		})

		It("does not report a reach that holds only for some orders, as the lower bound does not count it", func() {
			// given
			fixture := lanes("SUP-01")
			fixture.s.Edges[0].Context = []network.ContextEntry{{Type: network.ContextCategory, Values: 0}}
			fixture.s.ValueSets = [][]string{{"fragile"}}

			// when
			report := check(fixture, "version: 1\n"+pin+exclusion)

			// then
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
		})

		It("checks both bounds of an expectation that has them, each with its own finding", func() {
			// given
			fixture := germany()

			// when
			report := check(fixture, "version: 1\nexpect:\n  - name: one-hub\n    for: {role: store}\n"+
				"    reachableFrom: {role: hub, atLeast: 1, atMost: 1}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(HaveLen(10), "BER-01..10 have two hubs; BER-11 has one")
			Expect(finding(report, network.RuleExpect, "BER-01").Detail).To(Equal(
				"one-hub: 2 hubs reach it, and at most 1 hub should"))
			Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("BER-11"), "one hub is within both bounds")
		})

		It("leaves the lower bound's finding as it was when an atMost sits beside it", func() {
			// when
			report := check(germany(), "version: 1\nexpect:\n  - name: two-hubs\n    for: {role: store}\n"+
				"    reachableFrom: {role: hub, atLeast: 2, atMost: 2}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-11"}))
			issue := finding(report, network.RuleExpect, "BER-11")
			Expect(issue.Detail).To(Equal("two-hubs: 1 hub reaches it, and at least 2 should"))
			Expect(issue.Evidence).To(Equal(map[string]any{"expectation": "two-hubs", "have": 1, "want": 2, "profiles": 1, "of": 1}))
		})
	})

	Describe("expect with a reachableFrom selector", func() {
		// Three stores and two pinned hubs. HUB-02 reaches every store; HUB-01 all
		// but BER-03, which it reaches only for express orders, so for the standard
		// ones BER-03 has a hub and not the hub the expectation names.
		newFixture := func() *world {
			return newWorld().hub("HUB-01").hub("HUB-02").stores("BER", "DE", 3).
				edge("h1", "HUB-01", except(network.TypeManaged, "BER-03")).
				edge("h1x", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-03")},
					in(network.ContextTag, "express")).
				edge("h2", "HUB-02", network.Target{Type: network.TypeManaged})
		}
		expect := func(from string) string {
			return "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02]\n" +
				"profiles:\n  from: declared\n  declared:\n    - {orderType: express}\n    - {orderType: standard}\n" +
				"expect:\n  - name: both-hubs\n    for: {role: store}\n    reachableFrom: " + from + "\n"
		}

		It("names the member that misses the store, and the profile, when atLeast wants the whole set", func() {
			// when
			report := check(newFixture(), expect("{facilities: [HUB-01, HUB-02], atLeast: 2}"))

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-03"}))
			issue := finding(report, network.RuleExpect, "BER-03")
			Expect(issue.Detail).To(Equal("both-hubs: HUB-01 does not reach it, and at least 2 of HUB-01, HUB-02 should"))
			Expect(issue.Profiles).To(Equal([]string{"orderType=standard"}), "HUB-01 does reach BER-03 for express orders")
			Expect(issue.Evidence).To(Equal(map[string]any{"expectation": "both-hubs", "have": 1, "want": 2,
				"profiles": 1, "of": 2, "missing": []string{"HUB-01"}}))
		})

		It("reports nothing when atLeast is met by any member of the set", func() {
			// when
			report := check(newFixture(), expect("{facilities: [HUB-01, HUB-02], atLeast: 1}"))

			// then
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
		})

		It("counts only the members of the set, not another facility of the role", func() {
			// when
			// HUB-02 reaches BER-03, but the expectation asks for HUB-01 alone.
			report := check(newFixture(), expect("{facilities: [HUB-01], atLeast: 1}"))

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-03"}))
			Expect(finding(report, network.RuleExpect, "BER-03").Detail).To(Equal(
				"both-hubs: HUB-01 does not reach it, and at least 1 of HUB-01 should"))
		})

		It("selects the set by where and type like a role selector does", func() {
			// given
			// SUP-01 is in Austria and a supplier: neither where nor type picks it.
			fixture := newFixture().facility("SUP-01", network.TypeSupplier, network.StatusOnline, "AT").
				edge("s1", "SUP-01", network.Target{Type: network.TypeManaged})

			// when
			report := check(fixture, expect("{type: MANAGED_FACILITY, where: {address.country: DE}, atLeast: 2}"))

			// then
			// The stores are in the set too, and reach nobody; two of the five reach
			// BER-01 and BER-02, and only one reaches BER-03. BER-03 is a target and
			// a member, and is not counted as a source of itself.
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-03"}))
			issue := finding(report, network.RuleExpect, "BER-03")
			Expect(issue.Detail).To(Equal(
				"both-hubs: HUB-01, BER-01, BER-02 do not reach it, " +
					"and at least 2 of HUB-01, HUB-02, BER-01, BER-02 should"))
			Expect(issue.Evidence["missing"]).To(Equal([]string{"HUB-01", "BER-01", "BER-02"}))
		})

		It("explains a set that is too small when a named member is offline, and names it", func() {
			// given
			fixture := newFixture()
			fixture.s.Facilities[1].Status = "OFFLINE" // HUB-02, which reaches every store

			// when
			report := check(fixture, expect("{facilities: [HUB-01, HUB-02], atLeast: 2}"))

			// then
			issue := finding(report, network.RuleExpect, "BER-01")
			Expect(issue.Detail).To(Equal("both-hubs: only 1 of the set is online (HUB-02 is offline), and at least 2 should reach it"))
			Expect(issue.Evidence).To(HaveKeyWithValue("offline", []string{"HUB-02"}))
			Expect(issue.Evidence).To(HaveKeyWithValue("have", 1))
		})

		It("explains a set that is too small when nothing is offline", func() {
			// when
			// Five facilities match, and BER-01, a target among them, is not its own source.
			report := check(newFixture(), expect("{type: MANAGED_FACILITY, where: {address.country: DE}, atLeast: 6}"))

			// then
			issue := finding(report, network.RuleExpect, "BER-01")
			Expect(issue.Detail).To(Equal("both-hubs: only 4 of the set besides BER-01 are online, and at least 6 should reach it"))
			Expect(issue.Evidence).NotTo(HaveKey("offline"))
		})

		It("does not count a member that is offline, which supplies nothing", func() {
			// given
			fixture := newFixture()
			fixture.s.Facilities[1].Status = "OFFLINE" // HUB-02

			// when
			report := check(fixture, expect("{facilities: [HUB-01, HUB-02], atLeast: 1}"))

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-03"}))
			Expect(finding(report, network.RuleExpect, "BER-03").Detail).To(Equal(
				"both-hubs: HUB-01 does not reach it, and at least 1 of HUB-01 should"))
		})

		It("says so when no member of the set is online to reach anything, and names who is offline", func() {
			// given
			fixture := newFixture()
			fixture.s.Facilities[0].Status = "OFFLINE"
			fixture.s.Facilities[1].Status = "OFFLINE"

			// when
			report := check(fixture, expect("{facilities: [HUB-01, HUB-02], atLeast: 1}"))

			// then
			issue := finding(report, network.RuleExpect, "BER-01")
			Expect(issue.Detail).To(Equal(
				"both-hubs: no facility of the set is online (HUB-01, HUB-02 are offline), and at least 1 should reach it"))
			Expect(issue.Evidence).To(HaveKeyWithValue("offline", []string{"HUB-01", "HUB-02"}))
		})

		It("does not call an online target offline when it is the only member of the set", func() {
			// when
			// BER-01 is online: it is left out as a source of itself, nothing is offline.
			report := check(newFixture(), expect("{facilities: [BER-01], atLeast: 1}"))

			// then
			issue := finding(report, network.RuleExpect, "BER-01")
			Expect(issue.Detail).To(Equal(
				"both-hubs: no facility of the set besides BER-01 is online, and at least 1 should reach it"))
			Expect(issue.Evidence).NotTo(HaveKey("offline"))
		})

		It("counts only connections that arrive in time with maxTransitDays", func() {
			// given
			fixture := newFixture()
			fixture.s.Edges[0].Transit = &network.Transit{Min: 1, Max: 1} // HUB-01 → all but BER-03
			fixture.s.Edges[2].Transit = &network.Transit{Min: 3, Max: 4} // HUB-02 → all

			// when
			report := check(fixture, expect("{facilities: [HUB-01, HUB-02], atLeast: 1, maxTransitDays: 2}"))

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-03"}))
			Expect(finding(report, network.RuleExpect, "BER-03").Detail).To(Equal(
				"both-hubs: HUB-01, HUB-02 do not reach it within 2 days, and at least 1 of HUB-01, HUB-02 should"))
		})

		Describe("scoped to some profiles with profiles:", func() {
			scoped := func(profiles, from string) string {
				return "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02]\n" +
					"profiles:\n  from: declared\n  declared:\n    - {orderType: express}\n    - {orderType: standard}\n" +
					"expect:\n  - name: both-hubs\n    for: {role: store}\n    profiles: " + profiles +
					"\n    reachableFrom: " + from + "\n"
			}

			It("judges only the profiles it names, and counts only those in of", func() {
				// when
				// standard is the second profile of the check, and the only one the
				// expectation evaluates: the reach must be read at its own index.
				report := check(newFixture(), scoped("[{orderType: standard}]", "{facilities: [HUB-01, HUB-02], atLeast: 2}"))

				// then
				issue := finding(report, network.RuleExpect, "BER-03")
				Expect(issue.Profiles).To(Equal([]string{"orderType=standard"}))
				Expect(issue.Evidence).To(HaveKeyWithValue("of", 1))
				Expect(issue.Evidence).To(HaveKeyWithValue("missing", []string{"HUB-01"}))
			})

			It("reports nothing for a store that fails only the profiles it leaves out", func() {
				// when
				report := check(newFixture(), scoped("[{orderType: express}]", "{facilities: [HUB-01, HUB-02], atLeast: 2}"))

				// then
				Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
			})
		})

		Describe("with an upper bound", func() {
			// HUB-01 must not reach the stores. It reaches BER-01 and BER-02 for every
			// profile, and BER-03 for express orders only.
			bounded := func(profiles string) string {
				text := "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02]\n" +
					"profiles:\n  from: declared\n  declared:\n    - {orderType: express}\n    - {orderType: standard}\n" +
					"expect:\n  - name: hub-01-stays-out\n    for: {role: store}\n"
				if profiles != "" {
					text += "    profiles: " + profiles + "\n"
				}
				return text + "    reachableFrom: {facilities: [HUB-01], atMost: 0}\n"
			}

			It("reports a store a member of the set reaches, with the connection that carries it", func() {
				// when
				report := check(newFixture(), bounded(""))

				// then
				Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-01", "BER-02", "BER-03"}))
				issue := finding(report, network.RuleExpect, "BER-01")
				Expect(issue.Detail).To(Equal("hub-01-stays-out: HUB-01 reaches it, and at most 0 facilities should"))
				Expect(issue.Evidence).To(HaveKeyWithValue("sources", []string{"HUB-01"}))
				Expect(issue.Evidence).To(HaveKeyWithValue("connections", []string{"h1"}))
				Expect(finding(report, network.RuleExpect, "BER-03").Profiles).To(Equal([]string{"orderType=express"}))
			})

			It("does not count a facility outside the set, though it reaches the store too", func() {
				// when
				// HUB-02 reaches every store as well: it is not named, so it is not counted.
				report := check(newFixture(), bounded(""))

				// then
				Expect(finding(report, network.RuleExpect, "BER-02").Evidence).To(HaveKeyWithValue("have", 1))
			})

			It("reads the counts of the profiles it is scoped to, not another profile's", func() {
				// when
				// BER-03 is reached by HUB-01 only for express, the profile this leaves out.
				report := check(newFixture(), bounded("[{orderType: standard}]"))

				// then
				Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-01", "BER-02"}))
				Expect(finding(report, network.RuleExpect, "BER-01").Evidence).To(HaveKeyWithValue("of", 1))
			})

			It("holds a member that is offline to nothing, since it supplies nothing", func() {
				// given
				fixture := newFixture()
				fixture.s.Facilities[0].Status = "OFFLINE" // HUB-01

				// when
				report := check(fixture, bounded(""))

				// then
				Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
			})

			It("works beside an atLeast on the same set", func() {
				// when
				report := check(newFixture(), "version: 1\nroles:\n  hub:\n    facilities: [HUB-01, HUB-02]\n"+
					"expect:\n  - name: one-of-two\n    for: {role: store}\n"+
					"    reachableFrom: {facilities: [HUB-01, HUB-02], atLeast: 1, atMost: 1}\n")

				// then
				Expect(subjects(report, network.RuleExpect)).To(ConsistOf("BER-01", "BER-02", "BER-03"),
					"both hubs reach them, BER-03 for express orders, one more than the bound allows")
				Expect(finding(report, network.RuleExpect, "BER-01").Detail).To(Equal(
					"one-of-two: 2 facilities reach it, and at most 1 facility should"))
			})
		})

		It("keeps the finding of the role form as it was", func() {
			// when
			report := check(germany(), "version: 1\nexpect:\n"+
				"  - name: two-hubs\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2}\n")

			// then
			issue := finding(report, network.RuleExpect, "BER-11")
			Expect(issue.Detail).To(Equal("two-hubs: 1 hub reaches it, and at least 2 should"))
			Expect(issue.Evidence).To(Equal(map[string]any{"expectation": "two-hubs", "have": 1, "want": 2,
				"profiles": 1, "of": 1}))
		})
	})

	Describe("suppress", func() {
		const twoHubs = "version: 1\nexpect:\n" +
			"  - name: two-hubs\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2}\n"

		It("accepts a finding by expectation name and subject, and says it did", func() {
			// when
			report := check(germany(), twoHubs+"suppress:\n"+
				"  - {rule: two-hubs, facility: BER-11, reason: second hub at go-live, until: 2027-01-15}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(BeEmpty())
			Expect(report.Suppressed).To(HaveLen(1))
		})

		It("accepts a finding by rule id, with the subject given as a platform id", func() {
			// given
			fixture := germany().facility("OLD-01", network.TypeManaged, "OFFLINE", "DE").
				edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")})

			// when
			report := check(fixture, "version: 1\nsuppress:\n"+
				"  - {rule: offline-ref, facility: id-OLD-01, reason: reopens in spring, until: 2027-03-01}\n")

			// then
			Expect(subjects(report, network.RuleOfflineRef)).To(BeEmpty())
			Expect(report.Suppressed).To(HaveLen(1))
		})

		It("suppresses nothing once it has expired", func() {
			// when
			report := check(germany(), twoHubs+"suppress:\n"+
				"  - {rule: two-hubs, facility: BER-11, reason: second hub at go-live, until: 2026-11-01}\n")

			// then
			Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-11"}))
			Expect(report.Suppressed).To(BeEmpty())
		})
	})
})

var _ = Describe("inferring a config file", func() {
	It("writes a file the decoder and the schema both accept, and that names nothing missing", func() {
		// given
		fixture := germany()
		graph := network.New(&fixture.s)

		// when
		text := string(graph.InferFile(today))

		// then
		loaded, err := parse(text)
		Expect(err).NotTo(HaveOccurred(), text)
		Expect(schemaValidates(text)).To(Succeed())
		Expect(loaded.Unmatched(graph)).To(BeEmpty())
	})

	It("writes no expectation for stores that have no country, which no where could select", func() {
		// given
		fixture := germany().stores("NOC", "", 11)
		graph := network.New(&fixture.s)

		// when
		text := string(graph.InferFile(today))

		// then
		loaded, err := parse(text)
		Expect(err).NotTo(HaveOccurred(), text)
		Expect(text).NotTo(ContainSubstring("hub-coverage-none"))
		Expect(text).NotTo(ContainSubstring(`address.country: "(none)"`))
		// validate runs Unmatched; before the fix it exited 3 on infer's own output.
		Expect(loaded.Unmatched(graph)).To(BeEmpty())
	})

	DescribeTable("keeps tenant data inside its comment, whatever line break it carries",
		func(lineBreak string) {
			// given
			payload := "demo" + lineBreak + "expect: [{name: x, for: {role: store}, reachableFrom: {role: hub, atLeast: 1}}]" + lineBreak + "#"
			fixture := newWorld().stores("BER", "DE", 3).
				edge("a", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
			fixture.s.Source.Project = payload
			graph := network.New(&fixture.s)

			// when
			text := string(graph.InferFile(today))

			// then
			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred(), text)
			Expect(loaded.Expect).To(BeEmpty(), "nobody wrote an expectation; the tenant's project name did")
			Expect(loaded.Suppress).To(BeEmpty())
		},
		Entry("LF", "\n"),
		Entry("CR", "\r"),
		Entry("CRLF", "\r\n"),
		Entry("NEL", "\u0085"),
		Entry("LS", "\u2028"),
		Entry("PS", "\u2029"),
	)

	DescribeTable("keeps tenant data inside its value, whatever line break it carries",
		func(lineBreak string) {
			// given
			// yaml.Marshal writes a string with a break as a "|-" block indented from
			// column 0, which ends empty under a deeper prefix and frees the rest.
			hubID := "HUB-01" + lineBreak + "maxTransitDays: 1"
			country := "# x" + lineBreak + "maxTransitDays: 1"
			fixture := germany()
			for i := range fixture.s.Facilities {
				switch facility := &fixture.s.Facilities[i]; {
				case facility.TenantFacilityID == "HUB-01":
					facility.TenantFacilityID = hubID
				case strings.HasPrefix(facility.TenantFacilityID, "BER-"):
					facility.Country = country
				}
			}
			graph := network.New(&fixture.s)

			// when
			text := string(graph.InferFile(today))

			// then
			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred(), text)
			Expect(schemaValidates(text)).To(Succeed())
			Expect(loaded.Roles.Hub.Facilities).To(ContainElement(hubID))
			Expect(loaded.Expect).To(HaveLen(1))
			Expect(loaded.Expect[0].For.Where).To(Equal(map[string]string{"address.country": country}))
			Expect(loaded.Expect[0].ReachableFrom.MaxTransitDays).To(BeZero(), "nobody wrote a delivery promise; the tenant's country did")
			Expect(loaded.Suppress).To(BeEmpty())
			Expect(loaded.Unmatched(graph)).To(BeEmpty())
		},
		Entry("LF", "\n"),
		Entry("CR", "\r"),
		Entry("CRLF", "\r\n"),
		Entry("NEL", "\u0085"),
		Entry("LS", "\u2028"),
		Entry("PS", "\u2029"),
	)

	DescribeTable("writes a file its own validate accepts, whatever control character tenant data carries",
		func(control string) {
			// given
			fixture := newWorld().stores("BER", "DE", 3).
				edge("a", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
			fixture.s.Source.Project = "demo" + control + "shop"
			graph := network.New(&fixture.s)

			// when
			text := string(graph.InferFile(today))

			// then
			// yaml.v3 rejects the whole document over one C0/C1 control or DEL, even in a comment.
			_, err := parse(text)
			Expect(err).NotTo(HaveOccurred(), "%q", text)
			Expect(text).NotTo(ContainSubstring(control))
			Expect(text).To(ContainSubstring("demo"))
		},
		Entry("ESC", "\x1b"),
		Entry("NUL", "\x00"),
		Entry("DEL", "\x7f"),
		Entry("C0 DLE", "\x10"),
		Entry("C1 CSI", "\u009b"),
		Entry("BOM", "\ufeff"),
		Entry("invalid UTF-8", "\xff"),
	)

	It("pins the hubs it found, with the reason as a comment", func() {
		// when
		text := string(network.New(&germany().s).InferFile(today))

		// then
		Expect(text).To(ContainSubstring("# 2 facilities' connections each reach 11 or more online facilities"))
		Expect(text).To(ContainSubstring("    facilities:\n      - HUB-01\n      - HUB-02\n"))
	})

	It("points at notHubs beside the hubs it pins, and still writes a file that validates", func() {
		// given
		fixture := germany()
		graph := network.New(&fixture.s)

		// when
		text := string(graph.InferFile(today))

		// then
		Expect(text).To(ContainSubstring("    facilities:\n      - HUB-01\n      - HUB-02\n"))
		Expect(text).To(ContainSubstring("# A facility that reaches many others through one wide connection, and\n"))
		Expect(text).To(ContainSubstring("# notHubs: [SHIP-07]\n"))
		loaded, err := parse(text)
		Expect(err).NotTo(HaveOccurred(), text)
		Expect(loaded.Roles.Hub.NotHubs).To(BeEmpty(), "the comment suggests a notHubs; it does not write one")
		Expect(schemaValidates(text)).To(Succeed())
		Expect(loaded.Unmatched(graph)).To(BeEmpty())
	})

	Describe("with facilities it set aside as hubs", func() {
		It("lists them under notHubs, each below its reason, in a file that validates", func() {
			// given
			fixture := catchAlls()
			graph := network.New(&fixture.s)

			// when
			text := string(graph.InferFile(today))

			// then
			Expect(text).To(ContainSubstring("    facilities:\n      - HUB-01\n      - HUB-02\n"))
			Expect(text).To(ContainSubstring("    notHubs:\n" +
				"      # one connection to group North, 9-12 days, over 2× the hubs' median of 2 days\n" +
				"      - SHIP-07\n"))
			Expect(text).NotTo(ContainSubstring("# notHubs: [SHIP-07]"), "the example gives way to the real list")
			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred(), text)
			Expect(loaded.Roles.Hub.NotHubs).To(Equal([]string{"SHIP-07", "SHIP-08", "SHIP-09"}))
			Expect(schemaValidates(text)).To(Succeed())
			Expect(loaded.Unmatched(graph)).To(BeEmpty())
		})

		It("writes a file a check then agrees with, without config-drift", func() {
			// given
			fixture := catchAlls()
			graph := network.New(&fixture.s)
			loaded, err := parse(string(graph.InferFile(today)))
			Expect(err).NotTo(HaveOccurred())

			// when
			report := graph.Check(loaded.Settings(today))

			// then
			Expect(labels(graph, report.Roles.Hubs)).To(Equal([]string{"HUB-01", "HUB-02"}))
			Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
		})

		It("keeps a group name inside its comment, whatever line break it carries", func() {
			// given
			fixture := catchAlls()
			fixture.s.Groups[0].Name = "North\nexpect: [{name: x, for: {role: store}, reachableFrom: {role: hub, atLeast: 1}}]\u2028#\x01"
			graph := network.New(&fixture.s)

			// when
			text := string(graph.InferFile(today))

			// then
			loaded, err := parse(text)
			Expect(err).NotTo(HaveOccurred(), text)
			Expect(loaded.Expect).NotTo(ContainElement(HaveField("Name", "x")), "the group's name wrote no expectation")
			Expect(loaded.Roles.Hub.NotHubs).To(HaveLen(3))
			Expect(schemaValidates(text)).To(Succeed())
		})
	})

	It("writes one expectation per country a hub already covers, so a check with it finds the same gaps", func() {
		// given
		fixture := germany()
		fixture.s.Edges[0].Target = except(network.TypeManaged, "BER-11")
		graph := network.New(&fixture.s)

		loaded, err := parse(string(graph.InferFile(today)))
		Expect(err).NotTo(HaveOccurred())

		// when
		report := graph.Check(loaded.Settings(today))

		// then
		Expect(loaded.Expect).To(HaveLen(1))
		Expect(loaded.Expect[0].Name).To(Equal("hub-coverage-de"))
		Expect(subjects(report, network.RuleExpect)).To(Equal([]string{"BER-11"}))
		Expect(subjects(report, network.RulePeerCoverage)).To(Equal([]string{"BER-11"}))
		Expect(subjects(report, network.RuleConfigDrift)).To(BeEmpty())
	})

	It("chooses hubs by reach when the network has no hub tier", func() {
		// given
		fixture := newWorld().stores("BER", "DE", 3).
			edge("a", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})

		// when
		text := string(network.New(&fixture.s).InferFile(today))

		// then
		Expect(text).To(ContainSubstring("  hub:\n    outDegree: relative\n"))
		_, err := parse(text)
		Expect(err).NotTo(HaveOccurred())
	})
})
