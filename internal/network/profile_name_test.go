package network_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

var _ = Describe("a declared profile with a name", func() {
	declared := func(text string) []network.DeclaredProfile {
		GinkgoHelper()
		loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" + text)
		Expect(err).NotTo(HaveOccurred())
		return loaded.Profiles.Declared
	}

	It("reads the name beside the structured form's other keys", func() {
		// when
		profiles := declared("    - name: Hazmat restock\n      tags: {orderType: restock}\n      categories: [HAZMAT]\n")

		// then
		Expect(profiles).To(HaveLen(1))
		Expect(profiles[0].Name).To(HaveValue(Equal("Hazmat restock")))
		Expect(profiles[0].Tags).To(Equal(map[string]string{"orderType": "restock"}))
		Expect(profiles[0].Categories).To(Equal([]string{"HAZMAT"}))
	})

	It("carries the name as the profile's alias, and leaves the profile string as it was", func() {
		// when
		orderProfile := declared("    - name: Restock\n      tags: {orderType: restock}\n")[0].Profile()

		// then
		Expect(orderProfile.Alias).To(Equal("Restock"))
		Expect(orderProfile.String()).To(Equal("orderType=restock"), "findings and suppressions name the profile by this")
		Expect(orderProfile.TagKey()).To(Equal("orderType=restock"))
	})

	It("names a profile without tags when it is given an empty tag map", func() {
		// when
		orderProfile := declared("    - {name: Anything, tags: {}}\n")[0].Profile()

		// then
		Expect(orderProfile.Alias).To(Equal("Anything"))
		Expect(orderProfile.String()).To(Equal("(no tags)"))
	})

	// The shape rule must not change what a plain-form file already means.
	DescribeTable("reads a plain map whose tag is named name",
		func(entry string, want map[string]string) {
			// when
			profiles := declared("    - " + entry + "\n")

			// then
			Expect(profiles[0].Name).To(BeNil())
			Expect(profiles[0].Tags).To(Equal(want))
			Expect(profiles[0].Profile().Alias).To(BeEmpty())
		},
		Entry("alone", "{name: express}", map[string]string{"name": "express"}),
		Entry("next to another tag", "{name: express, orderType: restock}",
			map[string]string{"name": "express", "orderType": "restock"}),
	)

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
		Entry("named", "    - name: Restock DE\n      tags: {orderType: restock}\n      recipient: {country: DE}\n"),
		Entry("named, with only categories", "    - {name: Hazmat, categories: [HAZMAT]}\n"),
		Entry("named, without tags", "    - {name: Anything, tags: {}}\n"),
		Entry("a plain map with a tag named name", "    - {name: express}\n"),
	)

	It("writes the name into the structured form", func() {
		// when
		encoded, err := json.Marshal(declared("    - {name: Restock, tags: {orderType: restock}}\n"))

		// then
		Expect(err).NotTo(HaveOccurred())

		Expect(string(encoded)).To(Equal(`[{"name":"Restock","tags":{"orderType":"restock"}}]`))
	})

	DescribeTable("is refused when the name cannot label a column",
		func(entry, path, message string) {
			// when
			_, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" + entry)

			// then
			Expect(problems(err)).To(ConsistOf(And(
				HaveField("Path", path), HaveField("Message", ContainSubstring(message)),
				HaveField("Line", BeNumerically(">", 0)))))
		},
		Entry("an empty name", "    - {name: '', tags: {a: b}}\n",
			"profiles.declared[0].name", "is empty"),
		Entry("a blank name", "    - {name: '  ', tags: {a: b}}\n",
			"profiles.declared[0].name", "is empty"),
		Entry("a name another profile has", "    - {name: Restock, tags: {a: b}}\n    - {name: Restock, tags: {a: c}}\n",
			"profiles.declared[1].name", `"Restock" already names profiles.declared[0]`),
		Entry("a name another profile has, but for trailing space", "    - {name: Restock, tags: {a: b}}\n    - {name: 'Restock ', tags: {a: c}}\n",
			"profiles.declared[1].name", `"Restock" already names profiles.declared[0]`),
		Entry("one profile under two names", "    - {name: A, tags: {a: b}}\n    - {name: B, tags: {a: b}}\n",
			"profiles.declared[1].name", "already declares this profile under another name"),
	)

	It("shows the name in the report's column and keeps the profile string beside it", func() {
		// given
		fixture := crossDock(in(network.ContextTag, "restock"))
		loaded, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" +
			"    - {name: Restock, tags: {orderType: restock}}\n    - {orderType: sale}\n")
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&fixture.s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		Expect(view.Profiles).To(HaveLen(2))
		Expect(view.Profiles[0].Alias).To(Equal("Restock"))
		Expect(view.Profiles[0].Name).To(Equal("orderType=restock"))
		Expect(view.Profiles[1].Alias).To(BeEmpty())
		Expect(view.Profiles[1].Name).To(Equal("orderType=sale"))
	})

	It("does not change which findings a check reports, nor how they name the profile", func() {
		// given
		fixture := crossDock(in(network.ContextTag, "restock"))

		named := checkDeclared(fixture, "    - {name: Sale, tags: {orderType: sale}}\n", network.RuleNoSource)

		// when
		plain := checkDeclared(fixture, "    - {orderType: sale}\n", network.RuleNoSource)

		// then
		Expect(named.Findings).To(Equal(plain.Findings))
		Expect(named.Findings).NotTo(BeEmpty())
		Expect(named.Findings[0].Profiles).To(Equal([]string{"orderType=sale"}))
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
			Entry("a name beside tags", "    - {name: Restock, tags: {orderType: restock}}\n"),
			Entry("a name beside categories", "    - {name: Hazmat, categories: [HAZMAT]}\n"),
			Entry("named, without tags", "    - {name: Anything, tags: {}}\n"),
			Entry("a plain map with a tag named name", "    - {name: express}\n"),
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
			Entry("an empty name", "    - {name: '', tags: {a: b}}\n"),
		)
	})
})
