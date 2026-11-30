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
		lf, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" + text)
		Expect(err).NotTo(HaveOccurred())
		return lf.Profiles.Declared
	}

	It("reads the name beside the structured form's other keys", func() {
		d := declared("    - name: Hazmat restock\n      tags: {orderType: restock}\n      categories: [HAZMAT]\n")

		Expect(d).To(HaveLen(1))
		Expect(d[0].Name).To(HaveValue(Equal("Hazmat restock")))
		Expect(d[0].Tags).To(Equal(map[string]string{"orderType": "restock"}))
		Expect(d[0].Categories).To(Equal([]string{"HAZMAT"}))
	})

	It("carries the name as the profile's alias, and leaves the profile string as it was", func() {
		p := declared("    - name: Restock\n      tags: {orderType: restock}\n")[0].Profile()

		Expect(p.Alias).To(Equal("Restock"))
		Expect(p.String()).To(Equal("orderType=restock"), "findings and suppressions name the profile by this")
		Expect(p.TagKey()).To(Equal("orderType=restock"))
	})

	It("names a profile without tags when it is given an empty tag map", func() {
		p := declared("    - {name: Anything, tags: {}}\n")[0].Profile()

		Expect(p.Alias).To(Equal("Anything"))
		Expect(p.String()).To(Equal("(no tags)"))
	})

	// The shape rule must not change what a plain-form file already means.
	DescribeTable("reads a plain map whose tag is named name",
		func(entry string, want map[string]string) {
			d := declared("    - " + entry + "\n")

			Expect(d[0].Name).To(BeNil())
			Expect(d[0].Tags).To(Equal(want))
			Expect(d[0].Profile().Alias).To(BeEmpty())
		},
		Entry("alone", "{name: express}", map[string]string{"name": "express"}),
		Entry("next to another tag", "{name: express, orderType: restock}",
			map[string]string{"name": "express", "orderType": "restock"}),
	)

	DescribeTable("round-trips through JSON in the form it was written",
		func(text string) {
			d := declared(text)

			b, err := json.Marshal(d)
			Expect(err).NotTo(HaveOccurred())
			var back []network.DeclaredProfile
			Expect(json.Unmarshal(b, &back)).To(Succeed())

			Expect(back).To(Equal(d))
		},
		Entry("named", "    - name: Restock DE\n      tags: {orderType: restock}\n      recipient: {country: DE}\n"),
		Entry("named, with only categories", "    - {name: Hazmat, categories: [HAZMAT]}\n"),
		Entry("named, without tags", "    - {name: Anything, tags: {}}\n"),
		Entry("a plain map with a tag named name", "    - {name: express}\n"),
	)

	It("writes the name into the structured form", func() {
		b, err := json.Marshal(declared("    - {name: Restock, tags: {orderType: restock}}\n"))
		Expect(err).NotTo(HaveOccurred())

		Expect(string(b)).To(Equal(`[{"name":"Restock","tags":{"orderType":"restock"}}]`))
	})

	DescribeTable("is refused when the name cannot label a column",
		func(entry, path, message string) {
			_, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" + entry)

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
		w := crossDock(in(network.ContextTag, "restock"))
		lf, err := parse("version: 1\nprofiles:\n  from: declared\n  declared:\n" +
			"    - {name: Restock, tags: {orderType: restock}}\n    - {orderType: sale}\n")
		Expect(err).NotTo(HaveOccurred())

		v := network.New(&w.s).View(lf.Settings(today), network.ViewOptions{})

		Expect(v.Profiles).To(HaveLen(2))
		Expect(v.Profiles[0].Alias).To(Equal("Restock"))
		Expect(v.Profiles[0].Name).To(Equal("orderType=restock"))
		Expect(v.Profiles[1].Alias).To(BeEmpty())
		Expect(v.Profiles[1].Name).To(Equal("orderType=sale"))
	})

	It("does not change which findings a check reports, nor how they name the profile", func() {
		w := crossDock(in(network.ContextTag, "restock"))

		named := checkDeclared(w, "    - {name: Sale, tags: {orderType: sale}}\n", network.RuleNoSource)
		plain := checkDeclared(w, "    - {orderType: sale}\n", network.RuleNoSource)

		Expect(named.Findings).To(Equal(plain.Findings))
		Expect(named.Findings).NotTo(BeEmpty())
		Expect(named.Findings[0].Profiles).To(Equal([]string{"orderType=sale"}))
	})

	Describe("its JSON Schema", func() {
		DescribeTable("accepts what the decoder accepts",
			func(entry string) {
				text := "version: 1\nprofiles:\n  from: declared\n  declared:\n" + entry
				_, parseErr := parse(text)
				Expect(parseErr).NotTo(HaveOccurred())
				Expect(schemaValidates(text)).To(Succeed())
			},
			Entry("a name beside tags", "    - {name: Restock, tags: {orderType: restock}}\n"),
			Entry("a name beside categories", "    - {name: Hazmat, categories: [HAZMAT]}\n"),
			Entry("named, without tags", "    - {name: Anything, tags: {}}\n"),
			Entry("a plain map with a tag named name", "    - {name: express}\n"),
		)

		DescribeTable("refuses what Validate refuses",
			func(entry string) {
				text := "version: 1\nprofiles:\n  from: declared\n  declared:\n" + entry
				_, parseErr := parse(text)
				Expect(parseErr).To(HaveOccurred())
				Expect(schemaValidates(text)).NotTo(Succeed())
			},
			Entry("an empty name", "    - {name: '', tags: {a: b}}\n"),
		)
	})
})
