package network_test

import (
	"encoding/json"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// expectations is one expectation of each kind a config can write, against
// europe: HUB-01 serves every store but for bulky orders, HUB-02 every store
// but BER-11, SUP-01 every store.
const expectations = `version: 1
expect:
  - name: one-hub
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1}
  - name: supplied
    for: {role: store}
    reachableFrom: {role: supplier, atLeast: 1}
  - name: hub-02-de
    for: {role: store, where: {address.country: DE}}
    reachableFrom: {facilities: [HUB-02], atLeast: 1}
  - name: no-supplier-at
    for: {role: store, where: {address.country: AT}}
    reachableFrom: {role: supplier, atMost: 0}
  - name: in-austria
    for: {role: store}
    has: {address.country: {equals: AT}}
  - name: one-hub-bulky
    for: {role: store}
    profiles: [{orderType: bulky}]
    reachableFrom: {role: hub, atLeast: 1}
  - name: fast-hubs
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 2}
  - name: cheap-hubs
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1, maxCost: 5}
suppress:
  - {rule: one-hub, facility: BER-11, reason: second hub at go-live, until: 2027-01-15}
  - {rule: in-austria, where: {address.country: DE}, reason: German stores are known, until: 2027-01-15}
`

func drawExpectations(configText string) (network.View, network.Report) {
	GinkgoHelper()
	loaded, err := parse(configText)
	Expect(err).NotTo(HaveOccurred())
	config := loaded.Settings(today)
	fixture := europe()
	return network.New(&fixture.s).View(config, network.ViewOptions{}), network.New(&fixture.s).Check(config)
}

func expectationNamed(view network.View, name string) network.ViewExpectation {
	GinkgoHelper()
	for _, expectation := range view.Expectations {
		if expectation.Name == name {
			return expectation
		}
	}
	Fail("no expectation " + name)
	return network.ViewExpectation{}
}

// subjectsOf is the distinct subjects of the expect findings of one
// expectation, as 'fft network check' reports them.
func subjectsOf(findings []network.Finding, name string) map[string]bool {
	out := map[string]bool{}
	for _, issue := range findings {
		if issue.Rule == network.RuleExpect && issue.Evidence["expectation"] == name {
			out[issue.Subject] = true
		}
	}
	return out
}

var _ = Describe("a view's expectations", func() {
	It("lists every expectation in force once, in the file's order", func() {
		// when
		view, _ := drawExpectations(expectations)

		// then
		Expect(viewExpectationsSpecNames(view)).To(Equal([]string{"one-hub", "supplied", "hub-02-de", "no-supplier-at", "in-austria",
			"one-hub-bulky", "fast-hubs", "cheap-hubs"}))
	})

	It("counts the fails and the suppressed as the check's expect findings do, and the holds from the same stores", func() {
		// when
		view, report := drawExpectations(expectations)

		// then
		for _, expectation := range view.Expectations {
			viewExpectationsSpecExpectCounts(expectation, report)
		}
	})

	DescribeTable("words each kind of expectation and counts what the check found of it",
		func(name, forWords string, requires []string, targets, holds, fails, suppressed int) {
			// when
			view, _ := drawExpectations(expectations)

			// then
			expectation := expectationNamed(view, name)

			Expect(expectation.For).To(Equal(forWords))
			Expect(expectation.Requires).To(Equal(requires))
			Expect([]int{expectation.Targets, expectation.Holds, expectation.Fails, expectation.Suppressed}).To(Equal([]int{targets, holds, fails, suppressed}))
		},
		Entry("a role's lower bound, its one failure suppressed", "one-hub", "role:store",
			[]string{"reachable from at least 1 hub"}, 21, 20, 0, 1),
		Entry("a role's lower bound that holds", "supplied", "role:store",
			[]string{"reachable from at least 1 supplier"}, 21, 21, 0, 0),
		Entry("a named set", "hub-02-de", "role:store, address.country=DE",
			[]string{"reachable from at least 1 of facilities HUB-02"}, 11, 10, 1, 0),
		Entry("an upper bound", "no-supplier-at", "role:store, address.country=AT",
			[]string{"reachable from at most 0 suppliers"}, 10, 0, 10, 0),
		Entry("a has, its German failures suppressed", "in-austria", "role:store",
			[]string{"address.country should equal AT"}, 21, 10, 0, 11),
		Entry("a transit ceiling", "fast-hubs", "role:store",
			[]string{"reachable from at least 1 hub within 2 days"}, 21, 0, 21, 0),
	)

	It("words both bounds, a cost ceiling, a custom role and several fields as the findings word them", func() {
		// given
		loaded, err := parse(`version: 1
roles:
  webshop: {where: {customAttributes.kind: webshop}}
expect:
  - name: bounded
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1, atMost: 2}
  - name: cheap
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1, maxCost: 4.5}
  - name: shop
    for: {role: store}
    reachableFrom: {role: webshop, atLeast: 2}
  - name: fields
    for: {role: store}
    reachableFrom: {facilities: [HUB-01, HUB-02], atLeast: 2}
    has: {customAttributes.kind: {exists: true}, address.country: {in: [DE, AT]}}
`)
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&europe().s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		Expect(expectationNamed(view, "bounded").Requires).To(Equal([]string{"reachable from at least 1 and at most 2 hubs"}))
		Expect(expectationNamed(view, "cheap").Requires).To(Equal([]string{"reachable from at least 1 hub at a cost of at most 4.5"}))
		Expect(expectationNamed(view, "shop").Requires).To(Equal([]string{`reachable from at least 2 facilities in role "webshop"`}))
		Expect(expectationNamed(view, "fields").Requires).To(Equal([]string{
			"reachable from at least 2 of facilities HUB-01, HUB-02",
			"address.country should be one of [DE, AT]",
			"customAttributes.kind should be set",
		}))
	})

	It("lists the failing stores with their findings by index, so the page shows the check's own detail", func() {
		// when
		view, _ := drawExpectations(expectations)

		// then
		expectation := expectationNamed(view, "hub-02-de")

		Expect(expectation.Stores).To(HaveLen(1))
		Expect(expectation.Stores[0].Store).To(Equal("BER-11"))
		Expect(expectation.Stores[0].Findings).To(HaveLen(1))
		issue := view.FindingList[expectation.Stores[0].Findings[0]]
		Expect(issue.Subject).To(Equal("BER-11"))
		Expect(issue.Detail).To(Equal("hub-02-de: HUB-02 does not reach it, and at least 1 of HUB-02 should"))
	})

	It("shows a suppressed failure as such, with the suppression that accepted it", func() {
		// when
		view, _ := drawExpectations(expectations)

		// then
		expectation := expectationNamed(view, "one-hub")

		Expect(expectation.Stores).To(Equal([]network.ViewExpectStore{{Store: "BER-11", Suppressed: []network.ViewSuppressedFinding{{
			Detail:   "one-hub: 0 hubs reach it, and at least 1 should",
			Profiles: []string{"orderType=bulky"},
			By:       0,
		}}}}))
		Expect(view.Suppressions[expectation.Stores[0].Suppressed[0].By].Reason).To(Equal("second hub at go-live"))
	})

	It("lists the unsuppressed failures before the suppressed ones, each by store", func() {
		// when
		view, _ := drawExpectations(`version: 1
expect:
  - name: two-hubs
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 2}
suppress:
  - {rule: two-hubs, facility: BER-01, reason: known, until: 2027-01-15}
`)

		// then
		expectation := expectationNamed(view, "two-hubs")

		Expect(expectation.Fails).To(Equal(20))
		Expect(expectation.Suppressed).To(Equal(1))
		Expect(expectation.Stores[0].Store).To(Equal("BER-02"))
		Expect(expectation.Stores[len(expectation.Stores)-1].Store).To(Equal("BER-01"))
		Expect(expectation.Stores[len(expectation.Stores)-1].Findings).To(BeEmpty())
	})

	It("lists the suppressed stores by label, whatever order the snapshot holds them in", func() {
		// given
		fixture := newWorld().hub("HUB-01").
			facility("STORE-B", network.TypeManaged, network.StatusOnline, "DE").
			facility("STORE-A", network.TypeManaged, network.StatusOnline, "DE")
		loaded, err := parse(`version: 1
expect:
  - name: reached
    for: {role: store}
    reachableFrom: {role: supplier, atLeast: 1}
suppress:
  - {rule: reached, where: {address.country: DE}, reason: no supplier yet, until: 2027-01-15}
`)
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&fixture.s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		expectation := expectationNamed(view, "reached")
		Expect(viewExpectationsSpecStores(expectation)).To(Equal([]string{"HUB-01", "STORE-A", "STORE-B"}))
		Expect(expectation.Suppressed).To(Equal(3))
	})

	It("links no matrix the view does not draw: a network without suppliers has no suppliers' matrix", func() {
		// given
		fixture := newWorld().hub("HUB-01").stores("BER", "DE", 3)
		loaded, err := parse(`version: 1
expect:
  - name: supplied
    for: {role: store}
    reachableFrom: {role: supplier, atLeast: 1}
`)
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&fixture.s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		Expect(expectationNamed(view, "supplied").Source).To(BeEmpty())
	})

	It("names at most MaxExpectationStores failing stores and counts the rest", func() {
		// given
		fixture := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxExpectationStores+5)
		loaded, err := parse(`version: 1
expect:
  - name: reached
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1}
`)
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&fixture.s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		expectation := expectationNamed(view, "reached")
		// No connection at all, so nothing is a hub and every facility a store.
		Expect(expectation.Fails).To(Equal(network.MaxExpectationStores + 6))
		Expect(expectation.Stores).To(HaveLen(network.MaxExpectationStores))
		Expect(expectation.More).To(Equal(6))
	})

	It("carries the kinds of order an expectation with profiles covers, by index in the view's", func() {
		// when
		view, _ := drawExpectations(expectations)

		// then
		scoped := expectationNamed(view, "one-hub-bulky")
		Expect(scoped.Scoped).To(BeTrue())
		Expect(scoped.Profiles).To(Equal([]int{1}))
		Expect(view.Profiles[1].Name).To(Equal("orderType=bulky"))

		Expect(expectationNamed(view, "one-hub").Scoped).To(BeFalse())
		Expect(expectationNamed(view, "one-hub").Profiles).To(BeEmpty())
	})

	It("shows an expectation whose profiles match no kind of order as not checked, not as holding", func() {
		// when
		view, _ := drawExpectations(`version: 1
expect:
  - name: express
    for: {role: store}
    profiles: [{orderType: express}]
    reachableFrom: {role: hub, atLeast: 1}
`)

		// then
		expectation := expectationNamed(view, "express")

		Expect(expectation.Scoped).To(BeTrue())
		Expect(expectation.Profiles).To(BeEmpty())
		Expect(expectation.Skipped).To(Equal("its profiles match none of the snapshot's kinds of order"))
		Expect(expectation.Holds).To(BeZero())
	})

	It("shows an expectation the check could not judge as skipped, with no store counted as holding", func() {
		// when
		view, report := drawExpectations(expectations)

		// then
		expectation := expectationNamed(view, "cheap-hubs")

		Expect(report.Skipped).To(ContainElement(HaveField("Rule", "cheap-hubs")))
		Expect(expectation.Skipped).To(ContainSubstring("maxCost needs costs"))
		Expect(expectation.Holds).To(BeZero())
		Expect(expectation.Targets).To(Equal(21))
	})

	It("shows every expectation as skipped when the config's rules leave expect out", func() {
		// when
		view, _ := drawExpectations("version: 1\nrules: [no-source]\n" + expectations[len("version: 1\n"):])

		// then
		for _, expectation := range view.Expectations {
			Expect(expectation.Skipped).To(Equal("the config's rules leave out expect"), expectation.Name)
			Expect(expectation.Holds).To(BeZero(), expectation.Name)
		}
	})

	It("judges no store when the check could not resolve the role an expectation names", func() {
		// given
		fixture := europe()
		config := network.DefaultConfig()
		config.Expect = []network.Expectation{{Name: "ghost", For: network.ExpectFor{Role: "store"},
			ReachableFrom: &network.ExpectFrom{Role: "ghost", AtLeast: 1}}}

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		expectation := expectationNamed(view, "ghost")
		// The finding names the expectation, not a store: it is the reason, and
		// no store of the network is "ghost".
		Expect(expectation.Skipped).To(ContainSubstring(`the role "ghost" is neither a built-in role nor defined under roles`))
		Expect(expectation.Fails).To(BeZero())
		Expect(expectation.Stores).To(BeEmpty())
		Expect(expectation.Holds).To(BeZero())
		Expect(expectation.Targets).To(Equal(21))
	})

	It("judges no store when the role an expectation is about is undefined", func() {
		// given
		fixture := europe()
		config := network.DefaultConfig()
		config.Expect = []network.Expectation{{Name: "ghost-for", For: network.ExpectFor{Role: "ghost"},
			ReachableFrom: &network.ExpectFrom{Role: "hub", AtLeast: 1}}}

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		expectation := expectationNamed(view, "ghost-for")
		Expect(expectation.Skipped).To(ContainSubstring(`the role "ghost" is neither a built-in role nor defined under roles`))
		Expect(expectation.Targets).To(BeZero())
		Expect(expectation.Fails).To(BeZero())
		Expect(expectation.Holds).To(BeZero())
		Expect(expectation.Stores).To(BeEmpty())
	})

	It("counts only the stores that fail a has when the role its reach names is undefined", func() {
		// given
		fixture := europe()
		config := network.DefaultConfig()
		config.Expect = []network.Expectation{{Name: "ghost-and-has", For: network.ExpectFor{Role: "store"},
			Has:           map[string]network.Predicate{"address.country": {In: []string{"XX"}}},
			ReachableFrom: &network.ExpectFrom{Role: "ghost", AtLeast: 1}}}

		// when
		view := network.New(&fixture.s).View(config, network.ViewOptions{})

		// then
		expectation := expectationNamed(view, "ghost-and-has")
		Expect(expectation.Skipped).NotTo(BeEmpty())
		Expect(expectation.Fails).To(Equal(expectation.Targets), "every store fails the has, and the expectation is no store")
		Expect(expectation.Stores).NotTo(ContainElement(HaveField("Store", "ghost-and-has")))
		Expect(expectation.Holds).To(BeZero())
	})

	It("links an expectation to the matrix of the sources it names, where the view draws one", func() {
		// when
		view, _ := drawExpectations(expectations)

		// then
		Expect(expectationNamed(view, "hub-02-de").Source).To(Equal("expect:hub-02-de"))
		Expect(expectationNamed(view, "one-hub").Source).To(Equal("kind:hub"))
		Expect(expectationNamed(view, "supplied").Source).To(Equal("kind:supplier"))
		Expect(expectationNamed(view, "in-austria").Source).To(BeEmpty(), "a has names no sources")
	})

	It("links an expectation to the matrix it shares with another naming the same set", func() {
		// when
		view, _ := drawExpectations(`version: 1
expect:
  - name: first
    for: {role: store}
    reachableFrom: {facilities: [HUB-02], atLeast: 1}
  - name: second
    for: {role: store, where: {address.country: AT}}
    reachableFrom: {facilities: [HUB-02], atLeast: 1}
`)

		// then
		Expect(expectationNamed(view, "second").Source).To(Equal("expect:first"))
	})

	It("links a custom role's expectation to the role's matrix, and a store role's to none", func() {
		// given
		fixture := europe().attrs("BER-01", `{"kind":"webshop"}`)
		loaded, err := parse(`version: 1
roles:
  webshop: {where: {customAttributes.kind: webshop}}
expect:
  - name: shop
    for: {role: store}
    reachableFrom: {role: webshop, atLeast: 1}
  - name: peers
    for: {role: store}
    reachableFrom: {role: store, atLeast: 1}
`)
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&fixture.s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		Expect(expectationNamed(view, "shop").Source).To(Equal("role:webshop"))
		Expect(expectationNamed(view, "peers").Source).To(BeEmpty())
	})

	It("lists the expectations a base file holds, before the ones the file appends", func() {
		// given
		dir := layered(map[string]string{"base.yaml": sharedBase,
			"tenant.yaml": "version: 1\nextends: base.yaml\nexpectAppend:\n  - name: local\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2}\n"})
		loaded, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))
		Expect(err).NotTo(HaveOccurred())
		fixture := europe()
		config := loaded.Settings(today)

		// when
		// The check reads the config after the view, so a View that rewrote what
		// an expectation finds would show up here.
		view := network.New(&fixture.s).View(config, network.ViewOptions{})
		report := network.New(&fixture.s).Check(config)

		// then
		Expect(view.Expectations).To(HaveLen(2))
		Expect(view.Expectations[0].Name).To(Equal("reached"))
		Expect(view.Expectations[1].Name).To(Equal("local"))
		for _, expectation := range view.Expectations {
			Expect(expectation.Fails).To(Equal(len(subjectsOf(report.Findings, expectation.Name))), expectation.Name)
		}
	})

	It("leaves the list out of the JSON when the config has no expectations", func() {
		// when
		encoded, err := json.Marshal(europe().view())

		// then
		Expect(err).NotTo(HaveOccurred())
		var top map[string]json.RawMessage
		Expect(json.Unmarshal(encoded, &top)).To(Succeed())

		Expect(top).NotTo(HaveKey("expectations"))
	})
})

// viewExpectationsSpecNames is the names of a view's expectations, in its
// order.
func viewExpectationsSpecNames(view network.View) []string {
	var names []string
	for _, expectation := range view.Expectations {
		names = append(names, expectation.Name)
	}
	return names
}

// viewExpectationsSpecExpectCounts holds an expectation's counts to the
// check's expect findings, a store that fails counting once even where it is
// also suppressed.
func viewExpectationsSpecExpectCounts(expectation network.ViewExpectation, report network.Report) {
	GinkgoHelper()
	failing := subjectsOf(report.Findings, expectation.Name)
	suppressed := subjectsOf(report.Suppressed, expectation.Name)
	for name := range failing {
		delete(suppressed, name)
	}
	Expect(expectation.Fails).To(Equal(len(failing)), expectation.Name)
	Expect(expectation.Suppressed).To(Equal(len(suppressed)), expectation.Name)
	if expectation.Skipped == "" {
		Expect(expectation.Holds).To(Equal(expectation.Targets-expectation.Fails-expectation.Suppressed), expectation.Name)
	}
}

// viewExpectationsSpecStores is the labels of an expectation's stores, in its
// order.
func viewExpectationsSpecStores(expectation network.ViewExpectation) []string {
	var stores []string
	for _, store := range expectation.Stores {
		stores = append(stores, store.Store)
	}
	return stores
}
