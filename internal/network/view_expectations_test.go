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

func drawExpectations(config string) (network.View, network.Report) {
	GinkgoHelper()
	lf, err := parse(config)
	Expect(err).NotTo(HaveOccurred())
	cfg := lf.Settings(today)
	w := europe()
	return network.New(&w.s).View(cfg, network.ViewOptions{}), network.New(&w.s).Check(cfg)
}

func expectationNamed(v network.View, name string) network.ViewExpectation {
	GinkgoHelper()
	for _, e := range v.Expectations {
		if e.Name == name {
			return e
		}
	}
	Fail("no expectation " + name)
	return network.ViewExpectation{}
}

// subjectsOf is the distinct subjects of the expect findings of one
// expectation, as 'fft network check' reports them.
func subjectsOf(findings []network.Finding, name string) map[string]bool {
	out := map[string]bool{}
	for _, f := range findings {
		if f.Rule == network.RuleExpect && f.Evidence["expectation"] == name {
			out[f.Subject] = true
		}
	}
	return out
}

var _ = Describe("a view's expectations", func() {
	It("lists every expectation in force once, in the file's order", func() {
		v, _ := drawExpectations(expectations)

		var names []string
		for _, e := range v.Expectations {
			names = append(names, e.Name)
		}
		Expect(names).To(Equal([]string{"one-hub", "supplied", "hub-02-de", "no-supplier-at", "in-austria",
			"one-hub-bulky", "fast-hubs", "cheap-hubs"}))
	})

	It("counts the fails and the suppressed as the check's expect findings do, and the holds from the same stores", func() {
		v, r := drawExpectations(expectations)

		for _, e := range v.Expectations {
			failing := subjectsOf(r.Findings, e.Name)
			suppressed := subjectsOf(r.Suppressed, e.Name)
			for s := range failing {
				delete(suppressed, s)
			}
			Expect(e.Fails).To(Equal(len(failing)), e.Name)
			Expect(e.Suppressed).To(Equal(len(suppressed)), e.Name)
			if e.Skipped == "" {
				Expect(e.Holds).To(Equal(e.Targets-e.Fails-e.Suppressed), e.Name)
			}
		}
	})

	DescribeTable("words each kind of expectation and counts what the check found of it",
		func(name, forWords string, requires []string, targets, holds, fails, suppressed int) {
			v, _ := drawExpectations(expectations)
			e := expectationNamed(v, name)

			Expect(e.For).To(Equal(forWords))
			Expect(e.Requires).To(Equal(requires))
			Expect([]int{e.Targets, e.Holds, e.Fails, e.Suppressed}).To(Equal([]int{targets, holds, fails, suppressed}))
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
		lf, err := parse(`version: 1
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
		v := network.New(&europe().s).View(lf.Settings(today), network.ViewOptions{})

		Expect(expectationNamed(v, "bounded").Requires).To(Equal([]string{"reachable from at least 1 and at most 2 hubs"}))
		Expect(expectationNamed(v, "cheap").Requires).To(Equal([]string{"reachable from at least 1 hub at a cost of at most 4.5"}))
		Expect(expectationNamed(v, "shop").Requires).To(Equal([]string{`reachable from at least 2 facilities in role "webshop"`}))
		Expect(expectationNamed(v, "fields").Requires).To(Equal([]string{
			"reachable from at least 2 of facilities HUB-01, HUB-02",
			"address.country should be one of [DE, AT]",
			"customAttributes.kind should be set",
		}))
	})

	It("lists the failing stores with their findings by index, so the page shows the check's own detail", func() {
		v, _ := drawExpectations(expectations)
		e := expectationNamed(v, "hub-02-de")

		Expect(e.Stores).To(HaveLen(1))
		Expect(e.Stores[0].Store).To(Equal("BER-11"))
		Expect(e.Stores[0].Findings).To(HaveLen(1))
		f := v.FindingList[e.Stores[0].Findings[0]]
		Expect(f.Subject).To(Equal("BER-11"))
		Expect(f.Detail).To(Equal("hub-02-de: HUB-02 does not reach it, and at least 1 of HUB-02 should"))
	})

	It("shows a suppressed failure as such, with the suppression that accepted it", func() {
		v, _ := drawExpectations(expectations)
		e := expectationNamed(v, "one-hub")

		Expect(e.Stores).To(Equal([]network.ViewExpectStore{{Store: "BER-11", Suppressed: []network.ViewSuppressedFinding{{
			Detail:   "one-hub: 0 hubs reach it, and at least 1 should",
			Profiles: []string{"orderType=bulky"},
			By:       0,
		}}}}))
		Expect(v.Suppressions[e.Stores[0].Suppressed[0].By].Reason).To(Equal("second hub at go-live"))
	})

	It("lists the unsuppressed failures before the suppressed ones, each by store", func() {
		v, _ := drawExpectations(`version: 1
expect:
  - name: two-hubs
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 2}
suppress:
  - {rule: two-hubs, facility: BER-01, reason: known, until: 2027-01-15}
`)
		e := expectationNamed(v, "two-hubs")

		Expect(e.Fails).To(Equal(20))
		Expect(e.Suppressed).To(Equal(1))
		Expect(e.Stores[0].Store).To(Equal("BER-02"))
		Expect(e.Stores[len(e.Stores)-1].Store).To(Equal("BER-01"))
		Expect(e.Stores[len(e.Stores)-1].Findings).To(BeEmpty())
	})

	It("lists the suppressed stores by label, whatever order the snapshot holds them in", func() {
		w := newWorld().hub("HUB-01").
			facility("STORE-B", network.TypeManaged, network.StatusOnline, "DE").
			facility("STORE-A", network.TypeManaged, network.StatusOnline, "DE")
		lf, err := parse(`version: 1
expect:
  - name: reached
    for: {role: store}
    reachableFrom: {role: supplier, atLeast: 1}
suppress:
  - {rule: reached, where: {address.country: DE}, reason: no supplier yet, until: 2027-01-15}
`)
		Expect(err).NotTo(HaveOccurred())
		v := network.New(&w.s).View(lf.Settings(today), network.ViewOptions{})
		e := expectationNamed(v, "reached")

		var stores []string
		for _, st := range e.Stores {
			stores = append(stores, st.Store)
		}
		Expect(stores).To(Equal([]string{"HUB-01", "STORE-A", "STORE-B"}))
		Expect(e.Suppressed).To(Equal(3))
	})

	It("links no matrix the view does not draw: a network without suppliers has no suppliers' matrix", func() {
		w := newWorld().hub("HUB-01").stores("BER", "DE", 3)
		lf, err := parse(`version: 1
expect:
  - name: supplied
    for: {role: store}
    reachableFrom: {role: supplier, atLeast: 1}
`)
		Expect(err).NotTo(HaveOccurred())
		v := network.New(&w.s).View(lf.Settings(today), network.ViewOptions{})

		Expect(expectationNamed(v, "supplied").Source).To(BeEmpty())
	})

	It("names at most MaxExpectationStores failing stores and counts the rest", func() {
		w := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxExpectationStores+5)
		lf, err := parse(`version: 1
expect:
  - name: reached
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 1}
`)
		Expect(err).NotTo(HaveOccurred())
		v := network.New(&w.s).View(lf.Settings(today), network.ViewOptions{})
		e := expectationNamed(v, "reached")

		// No connection at all, so nothing is a hub and every facility a store.
		Expect(e.Fails).To(Equal(network.MaxExpectationStores + 6))
		Expect(e.Stores).To(HaveLen(network.MaxExpectationStores))
		Expect(e.More).To(Equal(6))
	})

	It("carries the kinds of order an expectation with profiles covers, by index in the view's", func() {
		v, _ := drawExpectations(expectations)

		scoped := expectationNamed(v, "one-hub-bulky")
		Expect(scoped.Scoped).To(BeTrue())
		Expect(scoped.Profiles).To(Equal([]int{1}))
		Expect(v.Profiles[1].Name).To(Equal("orderType=bulky"))

		Expect(expectationNamed(v, "one-hub").Scoped).To(BeFalse())
		Expect(expectationNamed(v, "one-hub").Profiles).To(BeEmpty())
	})

	It("shows an expectation whose profiles match no kind of order as not checked, not as holding", func() {
		v, _ := drawExpectations(`version: 1
expect:
  - name: express
    for: {role: store}
    profiles: [{orderType: express}]
    reachableFrom: {role: hub, atLeast: 1}
`)
		e := expectationNamed(v, "express")

		Expect(e.Scoped).To(BeTrue())
		Expect(e.Profiles).To(BeEmpty())
		Expect(e.Skipped).To(Equal("its profiles match none of the snapshot's kinds of order"))
		Expect(e.Holds).To(BeZero())
	})

	It("shows an expectation the check could not judge as skipped, with no store counted as holding", func() {
		v, r := drawExpectations(expectations)
		e := expectationNamed(v, "cheap-hubs")

		Expect(r.Skipped).To(ContainElement(HaveField("Rule", "cheap-hubs")))
		Expect(e.Skipped).To(ContainSubstring("maxCost needs costs"))
		Expect(e.Holds).To(BeZero())
		Expect(e.Targets).To(Equal(21))
	})

	It("shows every expectation as skipped when the config's rules leave expect out", func() {
		v, _ := drawExpectations("version: 1\nrules: [no-source]\n" + expectations[len("version: 1\n"):])

		for _, e := range v.Expectations {
			Expect(e.Skipped).To(Equal("the config's rules leave out expect"), e.Name)
			Expect(e.Holds).To(BeZero(), e.Name)
		}
	})

	It("judges no store when the check could not resolve the role an expectation names", func() {
		w := europe()
		cfg := network.DefaultConfig()
		cfg.Expect = []network.Expectation{{Name: "ghost", For: network.ExpectFor{Role: "store"},
			ReachableFrom: &network.ExpectFrom{Role: "ghost", AtLeast: 1}}}
		v := network.New(&w.s).View(cfg, network.ViewOptions{})
		e := expectationNamed(v, "ghost")

		// The finding names the expectation, not a store: it is the reason, and
		// no store of the network is "ghost".
		Expect(e.Skipped).To(ContainSubstring(`the role "ghost" is neither a built-in role nor defined under roles`))
		Expect(e.Fails).To(BeZero())
		Expect(e.Stores).To(BeEmpty())
		Expect(e.Holds).To(BeZero())
		Expect(e.Targets).To(Equal(21))
	})

	It("judges no store when the role an expectation is about is undefined", func() {
		w := europe()
		cfg := network.DefaultConfig()
		cfg.Expect = []network.Expectation{{Name: "ghost-for", For: network.ExpectFor{Role: "ghost"},
			ReachableFrom: &network.ExpectFrom{Role: "hub", AtLeast: 1}}}
		v := network.New(&w.s).View(cfg, network.ViewOptions{})
		e := expectationNamed(v, "ghost-for")

		Expect(e.Skipped).To(ContainSubstring(`the role "ghost" is neither a built-in role nor defined under roles`))
		Expect(e.Targets).To(BeZero())
		Expect(e.Fails).To(BeZero())
		Expect(e.Holds).To(BeZero())
		Expect(e.Stores).To(BeEmpty())
	})

	It("counts only the stores that fail a has when the role its reach names is undefined", func() {
		w := europe()
		cfg := network.DefaultConfig()
		cfg.Expect = []network.Expectation{{Name: "ghost-and-has", For: network.ExpectFor{Role: "store"},
			Has:           map[string]network.Predicate{"address.country": {In: []string{"XX"}}},
			ReachableFrom: &network.ExpectFrom{Role: "ghost", AtLeast: 1}}}
		v := network.New(&w.s).View(cfg, network.ViewOptions{})
		e := expectationNamed(v, "ghost-and-has")

		Expect(e.Skipped).NotTo(BeEmpty())
		Expect(e.Fails).To(Equal(e.Targets), "every store fails the has, and the expectation is no store")
		Expect(e.Stores).NotTo(ContainElement(HaveField("Store", "ghost-and-has")))
		Expect(e.Holds).To(BeZero())
	})

	It("links an expectation to the matrix of the sources it names, where the view draws one", func() {
		v, _ := drawExpectations(expectations)

		Expect(expectationNamed(v, "hub-02-de").Source).To(Equal("expect:hub-02-de"))
		Expect(expectationNamed(v, "one-hub").Source).To(Equal("kind:hub"))
		Expect(expectationNamed(v, "supplied").Source).To(Equal("kind:supplier"))
		Expect(expectationNamed(v, "in-austria").Source).To(BeEmpty(), "a has names no sources")
	})

	It("links an expectation to the matrix it shares with another naming the same set", func() {
		v, _ := drawExpectations(`version: 1
expect:
  - name: first
    for: {role: store}
    reachableFrom: {facilities: [HUB-02], atLeast: 1}
  - name: second
    for: {role: store, where: {address.country: AT}}
    reachableFrom: {facilities: [HUB-02], atLeast: 1}
`)
		Expect(expectationNamed(v, "second").Source).To(Equal("expect:first"))
	})

	It("links a custom role's expectation to the role's matrix, and a store role's to none", func() {
		w := europe().attrs("BER-01", `{"kind":"webshop"}`)
		lf, err := parse(`version: 1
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
		v := network.New(&w.s).View(lf.Settings(today), network.ViewOptions{})

		Expect(expectationNamed(v, "shop").Source).To(Equal("role:webshop"))
		Expect(expectationNamed(v, "peers").Source).To(BeEmpty())
	})

	It("lists the expectations a base file holds, before the ones the file appends", func() {
		dir := layered(map[string]string{"base.yaml": sharedBase,
			"tenant.yaml": "version: 1\nextends: base.yaml\nexpectAppend:\n  - name: local\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 2}\n"})
		lf, err := network.ReadConfig(filepath.Join(dir, "tenant.yaml"))
		Expect(err).NotTo(HaveOccurred())
		w := europe()
		cfg := lf.Settings(today)
		v := network.New(&w.s).View(cfg, network.ViewOptions{})
		r := network.New(&w.s).Check(cfg)

		Expect(v.Expectations).To(HaveLen(2))
		Expect(v.Expectations[0].Name).To(Equal("reached"))
		Expect(v.Expectations[1].Name).To(Equal("local"))
		for _, e := range v.Expectations {
			Expect(e.Fails).To(Equal(len(subjectsOf(r.Findings, e.Name))), e.Name)
		}
	})

	It("leaves the list out of the JSON when the config has no expectations", func() {
		b, err := json.Marshal(europe().view())
		Expect(err).NotTo(HaveOccurred())
		var top map[string]json.RawMessage
		Expect(json.Unmarshal(b, &top)).To(Succeed())

		Expect(top).NotTo(HaveKey("expectations"))
	})
})
