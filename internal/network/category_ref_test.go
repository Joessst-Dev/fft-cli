package network_test

import (
	"encoding/json"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// The tenant id of the specs' HAZMAT category; HAZMAT stands for its platform id.
const dangerousGoods = "dangerous-goods"

// withItemCategories gives the world's snapshot the item categories a crawl
// reads, as platform id and tenant id pairs.
func (w *world) withItemCategories(pairs ...string) *world {
	w.s.ItemCategoriesRead = true
	for i := 0; i+1 < len(pairs); i += 2 {
		w.s.ItemCategories = append(w.s.ItemCategories, network.ItemCategory{ID: pairs[i], TenantID: pairs[i+1]})
	}
	return w
}

// declaredFile is a config declaring each entry as a profile.
func declaredFile(entries ...string) string {
	text := "version: 1\nprofiles:\n  from: declared\n  declared:\n"
	for _, e := range entries {
		text += "    - " + e + "\n"
	}
	return text
}

var _ = Describe("a category named by its tenantCategoryId", func() {
	DescribeTable("is read in each form, everywhere a category is written",
		func(text string, categories func(*network.LoadedFile) []string, want []string) {
			lf, err := parse(text)

			Expect(err).NotTo(HaveOccurred())
			Expect(categories(lf)).To(Equal(want))
			Expect(schemaValidates(text)).To(Succeed())
		},
		Entry("a declared profile, short form",
			declaredFile("{categories: [tenant:dangerous-goods, BULKY]}"),
			func(lf *network.LoadedFile) []string { return lf.Profiles.Declared[0].Categories },
			[]string{"tenant:dangerous-goods", "BULKY"}),
		Entry("a declared profile, object form",
			declaredFile("{categories: [{tenantCategoryId: dangerous-goods}]}"),
			func(lf *network.LoadedFile) []string { return lf.Profiles.Declared[0].Categories },
			[]string{"tenant:dangerous-goods"}),
		Entry("an expectation's profile matcher",
			oneDay("    profiles:\n      - {tags: {}, categories: [{tenantCategoryId: dangerous-goods}]}\n"),
			func(lf *network.LoadedFile) []string { return lf.Expect[0].Profiles[0].Categories },
			[]string{"tenant:dangerous-goods"}),
		Entry("a connection suppression",
			"version: 1\nsuppress:\n  - {rule: connection-cost-outlier, connection: {categories: [{tenantCategoryId: dangerous-goods}]}, "+
				"reason: r, until: 2027-03-31}\n",
			func(lf *network.LoadedFile) []string { return lf.Suppress[0].Connection.Categories },
			[]string{"tenant:dangerous-goods"}),
	)

	DescribeTable("is refused when it names no tenantCategoryId, by validate and by the schema",
		func(category, want string) {
			text := declaredFile("{categories: [" + category + "]}")
			_, err := parse(text)

			Expect(problems(err)).To(ConsistOf(And(
				HaveField("Message", ContainSubstring(want)), HaveField("Line", BeNumerically(">", 0)))))
			Expect(schemaValidates(text)).NotTo(Succeed())
		},
		Entry("an empty short form", "'tenant:'", "names no tenantCategoryId"),
		Entry("an empty object", "{}", "names no tenantCategoryId"),
		Entry("a short form the API could not have issued", "'tenant:dangerous goods'", "is not a tenantCategoryId"),
		Entry("an object with another field", "{tenantCategoryId: dangerous-goods, name: Hazmat}", "name is not a field of it"),
	)

	// The object form is walked by hand, which bypasses yaml.v3's own duplicate-key
	// refusal: without this the later key wins, and in a suppression that silently
	// changes which connections are switched off.
	It("is refused when the object form repeats tenantCategoryId", func() {
		_, err := parse(declaredFile("{categories: [{tenantCategoryId: books-general, tenantCategoryId: crossdock}]}"))

		Expect(err).To(HaveOccurred())
		Expect(err.Error()).To(ContainSubstring("tenantCategoryId"))
		Expect(err.Error()).To(ContainSubstring("more than once"))
	})

	It("round-trips through JSON in either form", func() {
		lf, err := parse(declaredFile("{categories: [{tenantCategoryId: dangerous-goods}, HAZMAT]}"))
		Expect(err).NotTo(HaveOccurred())

		b, err := json.Marshal(lf.File)
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(ContainSubstring(`"categories":["tenant:dangerous-goods","HAZMAT"]`))
		var back network.File
		Expect(json.Unmarshal(b, &back)).To(Succeed())
		Expect(back.Profiles.Declared[0].Categories).To(Equal([]string{"tenant:dangerous-goods", "HAZMAT"}))

		var objects network.CategoryList
		Expect(json.Unmarshal([]byte(`[{"tenantCategoryId":"dangerous-goods"},"HAZMAT"]`), &objects)).To(Succeed())
		Expect(objects).To(Equal(network.CategoryList{"tenant:dangerous-goods", "HAZMAT"}))
		Expect(json.Unmarshal([]byte(`[{"tenantCategoryId":"x","name":"y"}]`), &objects)).NotTo(Succeed())
	})

	Describe("resolved against a snapshot", func() {
		var w *world
		BeforeEach(func() {
			w = crossDock(in(network.ContextCategory, hazmat)).withItemCategories(hazmat, dangerousGoods, bulky, "bulky-goods")
		})

		It("becomes the platform id everywhere it is written", func() {
			lf, err := parse(oneDay("    profiles:\n      - {tags: {}, categories: [tenant:dangerous-goods]}\n") +
				"profiles:\n  from: declared\n  declared:\n    - {categories: [tenant:dangerous-goods, BULKY]}\n" +
				"suppress:\n  - {rule: connection-cost-outlier, connection: {categories: [tenant:bulky-goods]}, reason: r, until: 2027-03-31}\n")
			Expect(err).NotTo(HaveOccurred())

			Expect(lf.ResolveCategories(network.New(&w.s))).To(BeEmpty())

			Expect(lf.Profiles.Declared[0].Categories).To(Equal([]string{hazmat, bulky}))
			Expect(lf.Expect[0].Profiles[0].Categories).To(Equal([]string{hazmat}))
			Expect(lf.Suppress[0].Connection.Categories).To(Equal(network.CategoryList{bulky}))
		})

		It("gives the same findings as the platform id", func() {
			check := func(text string) network.Report {
				GinkgoHelper()
				lf, err := parse(text)
				Expect(err).NotTo(HaveOccurred())
				n := network.New(&w.s)
				Expect(lf.ResolveCategories(n)).To(BeEmpty())
				return n.Check(lf.Settings(today))
			}

			byID := check(declaredFile("{name: Hazmat, categories: [HAZMAT]}", "{name: Bulky, categories: [BULKY]}"))
			byRef := check(declaredFile("{name: Hazmat, categories: [tenant:dangerous-goods]}",
				"{name: Bulky, categories: [{tenantCategoryId: bulky-goods}]}"))

			Expect(byID.Findings).NotTo(BeEmpty())
			Expect(byRef.Findings).To(Equal(byID.Findings))
			Expect(byRef.Profiles).To(Equal(byID.Profiles))
		})

		DescribeTable("reports, at its line, a reference that does not resolve to one category",
			func(pairs []string, want string) {
				w = crossDock(in(network.ContextCategory, hazmat)).withItemCategories(pairs...)
				lf, err := parse(declaredFile("{orderType: restock}", "{categories: [BULKY, tenant:dangerous-goods]}"))
				Expect(err).NotTo(HaveOccurred())

				got := lf.ResolveCategories(network.New(&w.s))

				Expect(got).To(ConsistOf(And(
					HaveField("Path", "profiles.declared[1].categories[1]"),
					HaveField("Line", 6),
					HaveField("Message", want))))
				Expect(lf.Profiles.Declared[1].Categories[1]).To(Equal("tenant:dangerous-goods"))
			},
			Entry("no category has it", []string{bulky, "bulky-goods"},
				"no item category in the snapshot has the tenantCategoryId dangerous-goods"),
			Entry("two categories have it", []string{hazmat, dangerousGoods, "HAZMAT-2", dangerousGoods},
				"2 item categories in the snapshot have the tenantCategoryId dangerous-goods: HAZMAT, HAZMAT-2; name one by its id"),
		)

		It("says once that a snapshot without item categories cannot resolve any", func() {
			w = crossDock(in(network.ContextCategory, hazmat))
			lf, err := parse(declaredFile("{categories: [tenant:dangerous-goods]}", "{categories: [tenant:bulky-goods]}"))
			Expect(err).NotTo(HaveOccurred())

			got := lf.ResolveCategories(network.New(&w.s))

			Expect(got).To(HaveLen(1))
			Expect(got[0].Path).To(Equal("profiles.declared[0].categories[0]"))
			Expect(got[0].Message).To(ContainSubstring("take a new one with fft network snapshot"))
			Expect(got[0].Message).To(ContainSubstring("CATEGORY_READ"))
		})

		It("finds two profiles that are one once resolved", func() {
			lf, err := parse(declaredFile("{name: Hazmat, categories: [HAZMAT]}", "{name: Dangerous, categories: [tenant:dangerous-goods]}"))
			Expect(err).NotTo(HaveOccurred())

			got := lf.ResolveCategories(network.New(&w.s))

			Expect(got).To(ConsistOf(And(
				HaveField("Path", "profiles.declared[1].name"),
				HaveField("Message", ContainSubstring("already declares this profile under another name")))))
		})

		It("leaves an unresolved reference to its own problem, not to Unmatched as well", func() {
			w = crossDock(in(network.ContextCategory, hazmat)).withItemCategories()
			lf, err := parse(oneDay("    profiles:\n      - {tags: {}, categories: [tenant:dangerous-goods]}\n") +
				"profiles:\n  from: declared\n  declared:\n    - {categories: [tenant:dangerous-goods]}\n")
			Expect(err).NotTo(HaveOccurred())
			n := network.New(&w.s)

			Expect(lf.ResolveCategories(n)).To(HaveLen(2))
			Expect(lf.Unmatched(n)).To(BeEmpty())
		})

		It("is known to be there without a snapshot", func() {
			plain, err := parse(declaredFile("{categories: [HAZMAT]}"))
			Expect(err).NotTo(HaveOccurred())
			ref, err := parse(declaredFile("{categories: [tenant:dangerous-goods]}"))
			Expect(err).NotTo(HaveOccurred())

			Expect(plain.UsesTenantCategories()).To(BeFalse())
			Expect(ref.UsesTenantCategories()).To(BeTrue())
		})
	})
})
