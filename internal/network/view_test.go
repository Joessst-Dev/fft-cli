package network_test

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"html"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// europe is two hubs, a supplier, eleven Berlin stores and ten Vienna stores.
// HUB-01 serves every store unless the order is bulky; HUB-02 every store but
// BER-11, always. So a bulky order leaves BER-11 without a hub, which the check
// reports, and nothing else lacks one.
func europe() *world {
	fixture := newWorld().hub("HUB-01").hub("HUB-02").supplier("SUP-01").
		stores("BER", "DE", 11).stores("VIE", "AT", 10).
		edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "bulky")).
		edge("h2", "HUB-02", except(network.TypeManaged, "BER-11")).
		edge("s1", "SUP-01", network.Target{Type: network.TypeManaged}).
		edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
	fixture.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
	}
	return fixture
}

func (w *world) view() network.View {
	return network.New(&w.s).View(network.DefaultConfig(), network.ViewOptions{FFTVersion: "1.2.3"})
}

func matrixOf(view network.View, kind network.Kind) network.CoverageMatrix {
	GinkgoHelper()
	for _, matrix := range view.Coverage {
		if matrix.Kind == kind {
			return matrix
		}
	}
	Fail("no " + string(kind) + " matrix")
	return network.CoverageMatrix{}
}

func render(view network.View) string {
	GinkgoHelper()
	page, err := network.RenderReport(view)
	Expect(err).NotTo(HaveOccurred())
	return string(page)
}

var viewData = regexp.MustCompile(`(?s)<script type="application/json" id="view">(.*?)</script>`)

var _ = Describe("a network's view", func() {
	It("lays the groups out as rows and the kinds of order as columns, in the check's order", func() {
		// when
		view := europe().view()

		// then
		Expect(view.Peers).To(Equal([]network.ViewPeer{{Key: "DE", Size: 11}, {Key: "AT", Size: 10}}))
		Expect(view.Profiles).To(HaveLen(2))
		Expect(view.Profiles[0].Name).To(Equal("(no tags)"))
		Expect(view.Profiles[0].Orders).To(Equal(3))
		Expect(view.Profiles[1].Name).To(Equal("orderType=bulky"))
		Expect(view.Profiles[1].Tags).To(Equal([]network.TagValue{{ID: "orderType", Value: "bulky"}}))
	})

	It("counts, per group and kind of order, the stores a kind of source reaches, naming the rest", func() {
		// when
		view := europe().view()

		// then
		hub := matrixOf(view, network.KindHub)

		Expect(hub.Cells[0][0]).To(Equal(network.Cell{Have: 11}))
		Expect(hub.Cells[0][1]).To(Equal(network.Cell{Have: 10, Missing: []string{"BER-11"}, Flagged: 1,
			FlaggedBy: map[string]int{network.RulePeerCoverage: 1}}))
		Expect(hub.Cells[1][1]).To(Equal(network.Cell{Have: 10}))
		Expect(view.Facilities).To(HaveKeyWithValue("BER-11", network.ViewFacility{
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE",
			Rules: []string{network.RulePeerCoverage}, ReachArg: "BER-11"}))
	})

	It("has a column for any source at all, which the supplier fills here", func() {
		// when
		view := europe().view()

		// then
		Expect(view.Coverage).To(HaveLen(5), "the kinds', then one per hub")
		Expect(view.Coverage[2].Kind).To(Equal(network.KindAny))
		Expect(view.Coverage[2].Cells[0][1]).To(Equal(network.Cell{Have: 11}))
	})

	It("agrees with the check: each group's worst cell is the coverage the check reports", func() {
		// given
		fixture := europe()
		report := network.New(&fixture.s).Check(network.DefaultConfig())

		// when
		view := fixture.view()

		// then
		Expect(report.Coverage).NotTo(BeEmpty())
		for _, coverage := range report.Coverage {
			matrix := matrixOf(view, coverage.Kind)
			groupIndex := viewSpecPeerIndex(view, coverage.Group)
			Expect(groupIndex).NotTo(Equal(-1), coverage.Group)
			worst := coverage.Size
			for _, cell := range matrix.Cells[groupIndex] {
				worst = min(worst, cell.Have)
			}
			Expect(worst).To(Equal(coverage.Have), "%s %s", coverage.Kind, coverage.Group)
		}
	})

	It("names at most MaxMissing stores in a cell and counts the rest", func() {
		// given
		fixture := newWorld().stores("PAR", "FR", network.MaxMissing+5)

		// when
		view := fixture.view()

		// then
		cell := matrixOf(view, network.KindAny).Cells[0][0]
		Expect(cell.Have).To(BeZero())
		Expect(cell.Missing).To(HaveLen(network.MaxMissing))
		Expect(cell.More).To(Equal(5))
		Expect(cell.Flagged).To(Equal(network.MaxMissing+5), "every store is a no-source finding")
	})

	It("counts the findings by rule, and the suppressed ones", func() {
		// when
		view := europe().view()

		// then
		Expect(view.Findings).To(Equal(map[string]int{network.RulePeerCoverage: 1}))
		Expect(view.Suppressed).To(BeZero())
	})

	Context("when a config file decided part of it", func() {
		It("names the file and its base, and counts the expectations and suppressions it ran with", func() {
			// given
			fixture := europe()
			config := network.DefaultConfig()
			config.FromFile = true
			config.Expect = []network.Expectation{{Name: "one"}, {Name: "two"}}
			config.Suppress = []network.Suppression{{Rule: network.RulePeerCoverage, Facility: "BER-11"}}

			// when
			view := network.New(&fixture.s).View(config, network.ViewOptions{ConfigFile: "test.yaml", ConfigBase: "../base.yaml"})

			// then
			Expect(view.Decided.FromFile).To(BeTrue())
			Expect(view.Decided.ConfigFile).To(Equal("test.yaml"))
			Expect(view.Decided.ConfigBase).To(Equal("../base.yaml"))
			Expect(view.Decided.Expectations).To(Equal(2))
			Expect(view.Decided.Suppressions).To(Equal(1))
		})
	})

	Context("when no config file did", func() {
		It("names none, whatever the caller passed", func() {
			// given
			fixture := europe()

			// when
			view := network.New(&fixture.s).View(network.DefaultConfig(), network.ViewOptions{ConfigFile: "test.yaml"})

			// then
			Expect(view.Decided.FromFile).To(BeFalse())
			Expect(view.Decided.ConfigFile).To(BeEmpty())
			Expect(view.Decided.ConfigBase).To(BeEmpty())
		})
	})
})

// Declared profiles carry no routed orders, so the page once read their zero
// as "the snapshot has no routed orders" (#401). Where the profiles came from is
// decided once, in Go, and check, coverage and the report all ask it.
var _ = Describe("where a view's kinds of order came from", func() {
	declared := func() network.Config {
		config := network.DefaultConfig()
		config.Declared = []network.Profile{network.NewProfile([]network.TagValue{{ID: "orderType", Value: "bulky"}})}
		return config
	}

	When("the config declares them, though the snapshot holds routed orders", func() {
		It("names the config, and counts no routed orders", func() {
			// given
			fixture := europe()

			// when
			view := network.New(&fixture.s).View(declared(), network.ViewOptions{})

			// then
			Expect(view.Decided.ProfilesFrom).To(Equal(network.ProfileOriginDeclared))
			Expect(view.Decided.RoutedOrders).To(BeZero())
		})
	})

	When("the snapshot holds routed orders", func() {
		It("names the routed orders, and counts them", func() {
			// when
			view := europe().view()

			// then
			Expect(view.Decided.ProfilesFrom).To(Equal(network.ProfileOriginOrders))
			Expect(view.Decided.RoutedOrders).To(Equal(5))
		})
	})

	When("the snapshot holds no routed orders", func() {
		It("names the connections' tags", func() {
			// given
			fixture := europe()
			fixture.s.OrderProfiles = nil

			// when
			view := fixture.view()

			// then
			Expect(view.Decided.ProfilesFrom).To(Equal(network.ProfileOriginConnections))
			Expect(view.Decided.RoutedOrders).To(BeZero())
		})
	})

	DescribeTable("agrees with the check's own profiles",
		func(makeConfig func() network.Config, orders []network.OrderProfile) {
			// given
			fixture := europe()
			fixture.s.OrderProfiles = orders
			graph := network.New(&fixture.s)
			origin, routed := network.ProfileOriginOf(makeConfig(), graph.Check(makeConfig()).Profiles)

			// when
			view := graph.View(makeConfig(), network.ViewOptions{})

			// then
			Expect(view.Decided.ProfilesFrom).To(Equal(origin))
			Expect(view.Decided.RoutedOrders).To(Equal(routed))
		},
		Entry("declared", declared, europe().s.OrderProfiles),
		Entry("routed orders", network.DefaultConfig, europe().s.OrderProfiles),
		Entry("connections", network.DefaultConfig, nil),
	)

	It("is worded on the page as the check words it on stderr", func() {
		// given
		// The script has no harness, so this holds its shape: each phrase the
		// check prints is the one the page prints.
		view := europe().view()
		declaredWording := network.ProfileOriginDeclared.Describe(0)
		connectionsWording := network.ProfileOriginConnections.Describe(0)
		Expect(network.ProfileOriginOrders.Describe(5)).To(Equal("from 5 routed orders"))

		// when
		page := render(view)

		// then
		script := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindStringSubmatch(page)[1]
		Expect(script).To(ContainSubstring(`"` + declaredWording + `"`))
		Expect(script).To(ContainSubstring(`"` + connectionsWording + `"`))
		Expect(script).To(ContainSubstring(`"from " + `))
		Expect(script).To(ContainSubstring(`" routed orders"`))
	})
})

var _ = Describe("the command a report offers to paste", func() {
	// The page shows 'fft network reach ...' for every store a cell misses, for a
	// user to paste into a shell. A tenant id and a tag value are text a stranger
	// may have chosen, so Go quotes them and the page only joins what it is given.
	const (
		hostileID  = "BER-11;$(id)"
		hostileTag = "same day"
	)

	// flagsOf is the columns of fixture's view when the config declares these kinds of
	// order, by the column's name. BER-11 stays the store a bulky order misses.
	flagsOf := func(fixture *world, values ...string) map[string]network.ViewProfile {
		config := network.DefaultConfig()
		config.Declared = []network.Profile{network.NewProfile([]network.TagValue{{ID: "orderType", Value: "bulky"}})}
		for _, value := range values {
			config.Declared = append(config.Declared, network.NewProfile([]network.TagValue{{ID: "orderType", Value: value}}))
		}
		byName := map[string]network.ViewProfile{}
		for _, viewProfile := range network.New(&fixture.s).View(config, network.ViewOptions{}).Profiles {
			byName[viewProfile.Name] = viewProfile
		}
		return byName
	}

	hostileWorld := func() *world {
		fixture := europe()
		for i := range fixture.s.Facilities {
			if fixture.s.Facilities[i].TenantFacilityID == "BER-11" {
				fixture.s.Facilities[i].TenantFacilityID = hostileID
			}
		}
		return fixture
	}

	It("carries a tenant id quoted, so a shell reads it as one argument", func() {
		// when
		view := hostileWorld().view()

		// then
		Expect(view.Facilities).To(HaveKeyWithValue(hostileID, HaveField("ReachArg", "'BER-11;$(id)'")))
		Expect(view.Facilities["HUB-01"].ReachArg).To(Equal("HUB-01"))
	})

	It("carries a tag value with a space quoted, as one --tag argument", func() {
		// when
		profiles := flagsOf(europe(), hostileTag)

		// then
		Expect(profiles["orderType=same day"].ReachFlags).To(Equal(" --tag 'orderType=same day'"))
		Expect(profiles["orderType=bulky"].ReachFlags).To(Equal(" --tag orderType=bulky"))
	})

	It("marks a value no quoting keeps intact in every shell", func() {
		// when
		profiles := flagsOf(europe(), "it's")

		// then
		Expect(profiles["orderType=it's"].Unportable).To(BeTrue())
		Expect(profiles["orderType=bulky"].Unportable).To(BeFalse())
	})

	It("is joined by the page from the quoted pieces, never from the raw text", func() {
		// when
		page := render(hostileWorld().view())

		// then
		Expect(page).NotTo(MatchRegexp(`"--tag " \+ t\.`))
		Expect(page).To(ContainSubstring("facility.reachArg + profile.reachFlags"))
	})
})

var _ = Describe("a view's neighbourhoods", func() {
	It("explains the facilities the findings name and the stores the cells list", func() {
		// when
		view := europe().view()

		// then
		// BER-11 for its finding, and every store HUB-01 alone misses for a bulky
		// order, which its own matrix lists.
		Expect(view.Neighbourhoods).To(HaveLen(21))
		Expect(view.Neighbourhoods).To(HaveKey("BER-11"))
		Expect(view.Omitted).To(BeZero())
	})

	It("counts, for each kind of order, the connections into a facility by kind of source, result and reason", func() {
		// when
		neighbourhood := europe().view().Neighbourhoods["BER-11"]

		// then
		Expect(neighbourhood.Role).To(Equal(network.KindStore))
		bulky := neighbourhood.Bundles(1)
		Expect(bulky).To(HaveLen(3))
		Expect(bulky[0]).To(Equal(network.Bundle{Kind: network.KindSupplier, Result: network.ResultApplies,
			Reason: "every context entry passes", Count: 1, Sources: []string{"SUP-01"}, SourceCount: 1}))
		Expect([]string{bulky[1].Reason, bulky[2].Reason}).To(ConsistOf(
			"TAG_REFERENCE NOT: the order carries bulky", "the target's excludedFacilityRefs lists it"))
		Expect(bulky[1].Kind).To(Equal(network.KindHub))
		Expect(bulky[1].Result).To(Equal(network.ResultExcluded))
	})

	It("adds up to what reach lists, row for row, for every facility and kind of order", func() {
		// given
		fixture := europe()
		graph := network.New(&fixture.s)
		config := network.DefaultConfig()
		all := []int{}
		for i := range graph.Len() {
			all = append(all, i)
		}
		// The reference runs on a network of its own: View must be the first call
		// on its graph, so a cold cache stays cold for the concurrent path.
		reference := network.New(&fixture.s)
		report := reference.Check(config)
		reached := viewSpecReachCountsByFacility(reference, report)

		// when
		view := graph.View(config, network.ViewOptions{Facilities: all, MaxFacilities: graph.Len()})

		// then
		Expect(view.Neighbourhoods).To(HaveLen(graph.Len()))
		for i := range graph.Len() {
			label := graph.Facility(i).Label()
			for profileIndex, counted := range report.Profiles {
				got := viewSpecBundleCounts(view.Neighbourhoods[label].Bundles(profileIndex))
				Expect(got).To(Equal(reached[i][profileIndex]), "%s for %s", label, counted.Profile)
			}
		}
	})

	It("names the sources and the transit the way reach does, leaving a facility's own connections out", func() {
		// given
		// Every store sources a wildcard connection into every store, in two classes
		// that differ only in the excluded facility, so each store is a member of
		// both and the bundles must merge them without counting a source twice.
		fixture := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxBundleSources+5)
		for i := 1; i <= network.MaxBundleSources+5; i++ {
			source := fmt.Sprintf("BER-%02d", i)
			fixture.edge("a-"+source, source, network.Target{Type: network.TypeManaged})
			fixture.edge("b-"+source, source, except(network.TypeManaged, "BER-03"))
			fixture.edge("h-"+source, "HUB-01", network.Target{Type: network.TypeManaged})
		}
		for edgeIndex := range fixture.s.Edges {
			transitDays := float64(edgeIndex%7 + 2)
			fixture.s.Edges[edgeIndex].Transit = &network.Transit{Min: transitDays, Max: transitDays + 3}
		}
		// The first store alone is both the fastest and the slowest, so leaving it
		// out must move both ends of the transit range.
		fixture.s.Edges[0].Transit = &network.Transit{Min: 1, Max: 40}

		graph := network.New(&fixture.s)
		config := network.DefaultConfig()
		all := []int{}
		for i := range graph.Len() {
			all = append(all, i)
		}
		// The reference runs on a network of its own: View must be the first call
		// on its graph, so a cold cache stays cold for the concurrent path.
		reference := network.New(&fixture.s)
		report := reference.Check(config)
		reached := viewSpecReachedTallies(reference, report)

		// when
		view := graph.View(config, network.ViewOptions{Facilities: all, MaxFacilities: graph.Len()})

		// then
		for i := range graph.Len() {
			label := graph.Facility(i).Label()
			for profileIndex, counted := range report.Profiles {
				wanted := reached[i][profileIndex]
				bundles := view.Neighbourhoods[label].Bundles(profileIndex)
				Expect(bundles).To(HaveLen(len(wanted)), "%s for %s", label, counted.Profile)
				viewSpecExpectBundles(label, bundles, wanted)
			}
		}
	})

	It("carries a list of bundles once, however many kinds of order share it", func() {
		// given
		// An express order reaches BER-01 one more way, and nothing else changes
		// for it: Vienna's bundles for it are those of an order without tags.
		fixture := europe().edge("x1", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")},
			in(network.ContextTag, "express"))
		fixture.s.OrderProfiles = append(fixture.s.OrderProfiles,
			network.OrderProfile{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 1})
		graph := network.New(&fixture.s)
		vie, _ := graph.Locate("VIE-01")

		// when
		view := graph.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{vie}})

		// then
		neighbourhood := view.Neighbourhoods["VIE-01"]

		Expect(view.Profiles).To(HaveLen(3))
		Expect(neighbourhood.Sets).To(HaveLen(2))
		Expect(neighbourhood.Bundles(0)).To(Equal(neighbourhood.Bundles(2)))
		Expect(neighbourhood.Bundles(1)).NotTo(Equal(neighbourhood.Bundles(0)))
	})

	It("explains the facilities asked for first, and counts the ones the cap leaves out", func() {
		// given
		fixture := europe()
		graph := network.New(&fixture.s)
		vie, _ := graph.Locate("VIE-01")

		// when
		view := graph.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{vie}, MaxFacilities: 1})

		// then
		Expect(view.Neighbourhoods).To(HaveLen(1))
		Expect(view.Neighbourhoods).To(HaveKey("VIE-01"))
		Expect(view.Omitted).To(Equal(20), "BER-11 for its finding, and the other stores HUB-01's own matrix lists")
		Expect(view.Facilities).To(HaveKey("VIE-01"))
	})

	It("names at most MaxBundleSources sources in a bundle and counts them all", func() {
		// given
		fixture := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxBundleSources+5)
		for i := 1; i <= network.MaxBundleSources+5; i++ {
			fixture.edge(fmt.Sprintf("e%02d", i), fmt.Sprintf("BER-%02d", i), network.Target{Type: network.TypeManaged},
				in(network.ContextFacility, id("BER-01")))
		}
		graph := network.New(&fixture.s)
		target, _ := graph.Locate("BER-02")

		// when
		view := graph.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{target}})

		// then
		bundle := view.Neighbourhoods["BER-02"].Bundles(0)[0]
		Expect(bundle.Reason).To(Equal("FACILITY does not list it"))
		Expect(bundle.Count).To(Equal(network.MaxBundleSources + 4))
		Expect(bundle.SourceCount).To(Equal(network.MaxBundleSources + 4))
		Expect(bundle.Sources).To(HaveLen(network.MaxBundleSources))
	})
})

var _ = Describe("a rendered report", func() {
	It("is the same, byte for byte, for the same snapshot", func() {
		// given
		first := render(europe().view())

		// when
		again := render(europe().view())

		// then
		Expect(first).To(Equal(again))
	})

	It("loads nothing from anywhere", func() {
		// when
		// The SVG namespace is a name, not an address: nothing is fetched from it.
		page := strings.ReplaceAll(render(europe().view()), `"http://www.w3.org/2000/svg"`, "")

		// then
		Expect(page).NotTo(ContainSubstring("http://"))
		Expect(page).NotTo(ContainSubstring("https://"))
		Expect(page).To(ContainSubstring(`http-equiv="Content-Security-Policy"`))
		Expect(network.ReportCSP()).To(HavePrefix("default-src 'none';"))
	})

	It("looks a facility up as an own property of the neighbourhoods, never as a plain lookup", func() {
		// when
		// #facility=constructor would otherwise pass for an explained facility and
		// break the card. The script has no harness, so this holds its shape: the
		// one plain index into the neighbourhoods is the one behind that check.
		script := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindStringSubmatch(render(europe().view()))[1]

		// then
		Expect(script).To(ContainSubstring("hasOwnProperty"))
		Expect(strings.Count(script, "view.neighbourhoods[")).To(Equal(1))
		Expect(script).To(ContainSubstring("explained(label) ? view.neighbourhoods[label] : null"))
	})

	It("allows exactly the script and the styles it carries", func() {
		// given
		view := europe().view()
		hash := func(text string) string {
			sum := sha256.Sum256([]byte(text))
			return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		}

		// when
		page := render(view)

		// then
		csp := html.UnescapeString(regexp.MustCompile(`Content-Security-Policy" content="([^"]*)"`).FindStringSubmatch(page)[1])
		script := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindStringSubmatch(page)[1]
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(page)[1]
		Expect(csp).To(Equal(network.ReportCSP()))
		Expect(csp).To(ContainSubstring("script-src " + hash(script) + ";"))
		Expect(csp).To(ContainSubstring("style-src " + hash(style) + ";"))
	})

	It("defines its colours for the whole page, so no default white shows around the report", func() {
		// given
		// A colour defined on an inner element is undefined on html and body, which
		// then fall back to the browser's white: a white frame past the report's
		// column, glaring in dark mode. The style has no browser here, so this holds
		// its shape: every colour the page uses is set on :root.
		view := europe().view()

		// when
		page := render(view)

		// then
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(page)[1]
		defined := map[string]bool{}
		for _, block := range regexp.MustCompile(`(?s):root\s*\{([^}]*)\}`).FindAllStringSubmatch(style, -1) {
			for _, match := range regexp.MustCompile(`(--[\w-]+)\s*:`).FindAllStringSubmatch(block[1], -1) {
				defined[match[1]] = true
			}
		}
		used := regexp.MustCompile(`var\((--[\w-]+)\)`).FindAllStringSubmatch(style, -1)
		Expect(used).NotTo(BeEmpty())
		for _, property := range used {
			Expect(defined).To(HaveKey(property[1]), "%s is used but not set on :root", property[1])
		}
		Expect(style).To(MatchRegexp(`html, body \{[^}]*background: var\(--page\)`))
	})

	It("keeps every heatmap cell a 44 px tap target on a phone", func() {
		// A finger needs about 44 px. There is no browser here, so this holds the
		// rule's shape; the PR that set it measured each cell in Chromium at 390 px.

		// when
		page := render(europe().view())

		// then
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(page)[1]
		phone := regexp.MustCompile(`(?s)@media \(max-width: 640px\) \{(.*)\}`).FindStringSubmatch(style)
		Expect(phone).NotTo(BeNil())
		button := regexp.MustCompile(`table\.heat td button \{([^}]*)\}`).FindStringSubmatch(phone[1])
		Expect(button).NotTo(BeNil())

		pixels := func(prop string) int {
			GinkgoHelper()
			match := regexp.MustCompile(`(?:^|[;\s])` + prop + `:\s*(\d+)px`).FindStringSubmatch(button[1])
			Expect(match).NotTo(BeNil(), "no %s in %q", prop, button[1])
			value, err := strconv.Atoi(match[1])
			Expect(err).NotTo(HaveOccurred())
			return value
		}
		Expect(pixels("min-width")).To(BeNumerically(">=", 44))
		Expect(pixels("min-height")).To(BeNumerically(">=", 44))
		Expect(button[1]).NotTo(MatchRegexp(`(?:^|[;\s])height:\s*\d+px`), "a fixed height clips a cell whose flag wraps")
	})

	It("keeps a number with its unit on one line", func() {
		// given
		view := europe().view()

		// when
		page := render(view)

		// then
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(page)[1]
		Expect(style).To(MatchRegexp(`\.nowrap \{ white-space: nowrap; \}`))
		Expect(page).To(ContainSubstring(`el("td", { class: "nowrap", text: transit })`))
		for _, part := range []string{`\.orders \{[^}]*`, `\.size \{[^}]*`, `button \.of \{[^}]*`, `button \.share \{[^}]*`, `\.flag \{[^}]*`} {
			Expect(style).To(MatchRegexp(part+`white-space: nowrap`), part)
		}
	})

	It("carries the view as data, which a facility's name cannot break out of", func() {
		// given
		const hostile = `</script><img src=x onerror=alert(1)><!--`
		fixture := europe()
		for i := range fixture.s.Facilities {
			if fixture.s.Facilities[i].TenantFacilityID == "BER-11" {
				fixture.s.Facilities[i].Name = hostile
			}
		}

		// when
		page := render(fixture.view())

		// then
		Expect(strings.Count(page, "</script>")).To(Equal(2), "only the page's own script elements close")
		Expect(page).NotTo(ContainSubstring("<img"))
		// Not a View: the page names a neighbourhood's sets by index.
		var decoded struct {
			Facilities map[string]network.ViewFacility `json:"facilities"`
		}
		Expect(json.Unmarshal([]byte(viewData.FindStringSubmatch(page)[1]), &decoded)).To(Succeed())
		Expect(decoded.Facilities["BER-11"].Name).To(Equal(hostile))
	})
})

var _ = Describe("a view's header", func() {
	It("carries the time the snapshot was taken and the fft that took it, beside the fft drawing it", func() {
		// given
		fixture := europe()
		fixture.s.CreatedAt = time.Date(2026, 1, 15, 8, 14, 0, 0, time.UTC)
		fixture.s.FFTVersion = "0.15.0"

		// when
		view := fixture.view()

		// then
		Expect(view.SnapshotAt).To(Equal(fixture.s.CreatedAt))
		Expect(view.SnapshotFFTVersion).To(Equal("0.15.0"))
		Expect(view.FFTVersion).To(Equal("1.2.3"))
	})

	When("the snapshot read every facility's connections", func() {
		It("says nothing is left out", func() {
			// when
			view := europe().view()

			// then
			Expect(view.Scope).To(BeEmpty())
			Expect(view.Unread).To(BeEmpty())
			Expect(view.LeftOut).To(BeEmpty())
		})
	})

	When("the snapshot has --scope managed", func() {
		It("names whose connections it did not read, and the coverage columns that leaves out", func() {
			// given
			fixture := europe()
			fixture.s.Scope = network.ScopeManaged

			// when
			view := fixture.view()

			// then
			Expect(view.Scope).To(Equal(network.ScopeManaged))
			Expect(view.Unread).To(Equal("1 supplier"))
			Expect(view.LeftOut).To(Equal([]network.Kind{network.KindSupplier, network.KindAny}))
			// What is left out and what is drawn are one list, split.
			for _, matrix := range view.Coverage {
				Expect(view.LeftOut).NotTo(ContainElement(matrix.Kind))
			}
		})

		It("leaves out no column a network without suppliers never had", func() {
			// given
			fixture := newWorld().hub("HUB-01").stores("BER", "DE", 3).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged})
			fixture.s.Scope = network.ScopeManaged

			// when
			view := fixture.view()

			// then
			Expect(view.Unread).To(BeEmpty())
			Expect(view.LeftOut).To(BeEmpty())
			Expect(view.Coverage).NotTo(BeEmpty())
		})
	})

	It("holds no wall-clock time: the page works out the snapshot's age when it is opened", func() {
		// given
		fixture := europe()
		fixture.s.CreatedAt = time.Date(2026, 1, 15, 8, 14, 0, 0, time.UTC)

		// when
		raw, err := json.Marshal(fixture.view())

		// then
		Expect(err).NotTo(HaveOccurred())
		// Any time in the view but the snapshot's own would make two reports of
		// one snapshot differ, and a diff of them noise.
		stamps := regexp.MustCompile(`\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[^"]*`).FindAllString(string(raw), -1)
		Expect(stamps).To(ConsistOf("2026-01-15T08:14:00Z"))
	})
})

var _ = Describe("a view's categories", func() {
	// HAZMAT and an unknown category stand for platform ids; only HAZMAT is an
	// item category the snapshot read, by the tenant id dangerous-goods.
	const unknownCategory = "0190d6e8-7f1a-4c55-9a2b-3c4d5e6f7a99"

	viewOf := func(fixture *world) map[string]network.ViewProfile {
		GinkgoHelper()
		config := network.DefaultConfig()
		config.Declared = []network.Profile{
			network.NewProfile([]network.TagValue{{ID: "orderType", Value: "standard"}}).With([]string{"HAZMAT"}, nil),
			network.NewProfile(nil).With([]string{unknownCategory}, nil),
		}
		byName := map[string]network.ViewProfile{}
		for _, viewProfile := range network.New(&fixture.s).View(config, network.ViewOptions{}).Profiles {
			byName[viewProfile.Name] = viewProfile
		}
		return byName
	}
	newFixture := func() *world {
		fixture := europe().withItemCategories("HAZMAT", dangerousGoods)
		fixture.s.ItemCategories[0].Names = map[string]string{"de_DE": "Gefahrgut", "en_US": "Dangerous goods"}
		return fixture
	}

	It("spells a category the snapshot knows by its tenant id, with its name", func() {
		// when
		viewProfile := viewOf(newFixture())["orderType=standard category=HAZMAT"]

		// then
		Expect(viewProfile.Written).To(Equal("orderType=standard category=tenant:dangerous-goods"))
		Expect(viewProfile.CategoryRefs).To(Equal([]network.ViewCategory{{ID: "HAZMAT", Ref: "tenant:dangerous-goods", Name: "Dangerous goods"}}))
	})

	It("keeps the platform id of a category the snapshot does not know", func() {
		// when
		viewProfile := viewOf(newFixture())["category="+unknownCategory]

		// then
		Expect(viewProfile.Written).To(Equal("category=" + unknownCategory))
		Expect(viewProfile.CategoryRefs).To(Equal([]network.ViewCategory{{ID: unknownCategory, Ref: unknownCategory}}))
	})

	It("keeps the platform id when two categories share the tenant id, which no config could resolve", func() {
		// given
		fixture := newFixture().withItemCategories("HAZMAT-2", dangerousGoods)

		// when
		viewProfile := viewOf(fixture)["orderType=standard category=HAZMAT"]

		// then
		Expect(viewProfile.Written).To(Equal("orderType=standard category=HAZMAT"))
	})

	It("keeps naming the profile by its platform ids, which findings and suppressions are keyed on", func() {
		// when
		byName := viewOf(newFixture())

		// then
		Expect(byName).To(HaveKey("orderType=standard category=HAZMAT"))
	})

	It("offers reach the platform id, since reach --category takes no tenant: reference", func() {
		// when
		viewProfile := viewOf(newFixture())["orderType=standard category=HAZMAT"]

		// then
		Expect(viewProfile.ReachFlags).To(Equal(" --tag orderType=standard --category HAZMAT"))
	})

	It("is what the page calls a column the config gives no name, never the platform id", func() {
		// when
		page := render(newFixture().view())

		// then
		Expect(page).To(ContainSubstring("return p.alias || p.written || p.name;"))
	})

	It("is what the page shows in an exclusion reason and in the Suppressions table, never the platform id", func() {
		// when
		page := render(newFixture().view())

		// then
		Expect(page).To(ContainSubstring(`el("td", null, spellIds(b.reason))`))
		Expect(page).To(ContainSubstring(`spellCategories(s.matches, (s.categories || [])`))
		Expect(page).To(ContainSubstring("function reachCommandLine"), "the command to copy is built from the platform id, which --category matches on")
	})

	It("spells a category in the graph's reason line by its reference alone, the name staying in the bundle table", func() {
		// when
		page := render(newFixture().view())

		// then
		Expect(page).To(ContainSubstring("spellCategories(text, plainNeedles)"), "the SVG line is cut to data-max, so it takes the needles without the name")
		Expect(page).To(ContainSubstring("category: { id: n.category.id, ref: n.category.ref }"), "a name in the needles would reach the SVG as a string part")
	})

	It("spells a profile without categories as its name", func() {
		// when
		view := newFixture().view()

		// then
		for _, viewProfile := range view.Profiles {
			Expect(viewProfile.Written).To(Equal(viewProfile.Name))
			Expect(viewProfile.CategoryRefs).To(BeNil())
		}
	})

	Describe("the table the page spells platform ids in a sentence with", func() {
		It("lists a category by its platform id, spelled as a config writes it, with its name", func() {
			// when
			view := newFixture().view()

			// then
			Expect(view.Categories).To(Equal(map[string]network.ViewCategory{
				"HAZMAT": {ID: "HAZMAT", Ref: "tenant:dangerous-goods", Name: "Dangerous goods"},
			}))
		})

		It("leaves out a category that is neither named nor referable, which reads as its id anyway", func() {
			// given
			fixture := newFixture().withItemCategories("HAZMAT-2", dangerousGoods)
			fixture.s.ItemCategories[0].Names = nil

			// when
			view := fixture.view()

			// then
			Expect(view.Categories).To(BeEmpty())
		})

		It("is absent from the view when the snapshot has no item categories", func() {
			// when
			view := europe().view()

			// then
			Expect(view.Categories).To(BeNil())
		})
	})

	Describe("a suppression that names categories", func() {
		suppressed := func(snap *network.Snapshot, categories string) network.ViewSuppression {
			GinkgoHelper()
			loaded, err := parse("version: 1\nsuppress:\n  - rule: connection-cost-outlier\n    connection: {to: {facilities: [XD-01]}, categories: " +
				categories + "}\n    reason: free legs\n    until: 2027-03-31\n")
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.ResolveCategories(network.New(snap))).To(BeEmpty())
			view := network.New(snap).View(loaded.Settings(today), network.ViewOptions{})
			Expect(view.Suppressions).To(HaveLen(1))
			return view.Suppressions[0]
		}

		It("matches by the reference the config writes, and keeps the platform id for the tooltip", func() {
			// when
			suppression := suppressed(&newFixture().s, "[tenant:dangerous-goods]")

			// then
			Expect(suppression.Matches).To(Equal("connections to facilities XD-01 in categories tenant:dangerous-goods"))
			Expect(suppression.Categories).To(Equal([]network.ViewCategory{{ID: "HAZMAT", Ref: "tenant:dangerous-goods", Name: "Dangerous goods"}}))
		})

		It("keeps the platform id of a category the snapshot does not know", func() {
			// when
			suppression := suppressed(&newFixture().s, "["+unknownCategory+"]")

			// then
			Expect(suppression.Matches).To(Equal("connections to facilities XD-01 in categories " + unknownCategory))
			Expect(suppression.Categories).To(Equal([]network.ViewCategory{{ID: unknownCategory, Ref: unknownCategory}}))
		})

		It("keeps the platform id when two categories share the tenant id", func() {
			// when
			suppression := suppressed(&newFixture().withItemCategories("HAZMAT-2", dangerousGoods).s, "[HAZMAT]")

			// then
			Expect(suppression.Matches).To(HaveSuffix("in categories HAZMAT"))
		})
	})

	DescribeTable("names a category in English when it can, else by the first locale",
		func(names map[string]string, want string) {
			// given
			fixture := newFixture()
			fixture.s.ItemCategories[0].Names = names

			// when
			viewProfile := viewOf(fixture)["orderType=standard category=HAZMAT"]

			// then
			Expect(viewProfile.CategoryRefs[0].Name).To(Equal(want))
		},
		Entry("en_US first", map[string]string{"de_DE": "Gefahrgut", "en_GB": "Hazardous goods", "en_US": "Dangerous goods"}, "Dangerous goods"),
		Entry("then any English", map[string]string{"de_DE": "Gefahrgut", "en_GB": "Hazardous goods"}, "Hazardous goods"),
		Entry("then the first locale", map[string]string{"fr_FR": "Matières dangereuses", "de_DE": "Gefahrgut"}, "Gefahrgut"),
		Entry("none without names", map[string]string(nil), ""),
	)
})

// troubled is europe with findings under three rules: BER-11's peer-coverage
// gap, OLD-01 closed with two connections still leading to it, and a dozen
// copies of one supplier connection, a group the check keeps whole.
func troubled() *world {
	fixture := europe().withAttrs("OLD-01", "OFFLINE", `{}`).
		edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
		edge("o2", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")})
	fixture.s.Facilities[len(fixture.s.Facilities)-1].Name = "Old Town"
	for i := range 12 {
		fixture.edge(fmt.Sprintf("d%02d", i), "SUP-01", network.Target{Type: network.TypeManaged, FacilityRef: id("VIE-03")})
	}
	return fixture
}

var _ = Describe("a view's list of findings", func() {
	It("holds every finding of the check once, in the check's order, as many per rule as it counts", func() {
		// given
		fixture := troubled()
		report := network.New(&fixture.s).Check(network.DefaultConfig())

		// when
		view := fixture.view()

		// then
		Expect(view.Findings).To(HaveLen(3), "the fixture must exercise several rules")
		Expect(view.FindingList).To(HaveLen(len(report.Findings)))
		perRule := map[string]int{}
		for i, issue := range view.FindingList {
			Expect(issue.Rule).To(Equal(report.Findings[i].Rule))
			Expect(issue.Subject).To(Equal(report.Findings[i].Subject))
			Expect(issue.Profiles).To(Equal(report.Findings[i].Profiles))
			Expect(issue.Detail).To(Equal(report.Findings[i].Detail))
			Expect(issue.Next).To(Equal(report.Findings[i].Next))
			perRule[issue.Rule]++
		}
		Expect(perRule).To(Equal(view.Findings))
	})

	It("describes each finding's facility, so the page can name it beside its id", func() {
		// when
		view := troubled().view()

		// then
		Expect(view.Facilities).To(HaveKeyWithValue("OLD-01", HaveField("Name", "Old Town")))
		Expect(view.Facilities["OLD-01"].Rules).To(Equal([]string{network.RuleOfflineRef}))
		for _, issue := range view.FindingList {
			Expect(view.Facilities).To(HaveKey(issue.Subject), issue.Rule)
		}
	})

	It("names every finding's facility even when the neighbourhood cap leaves it unexplained", func() {
		// given
		fixture := troubled()

		// when
		view := network.New(&fixture.s).View(network.DefaultConfig(), network.ViewOptions{MaxFacilities: 1})

		// then
		Expect(view.Neighbourhoods).NotTo(HaveKey("OLD-01"))
		Expect(view.Facilities).To(HaveKeyWithValue("OLD-01", HaveField("Name", "Old Town")))
	})

	It("cuts an evidence list the check keeps whole, says how much it cut, and leaves the check's finding alone", func() {
		// given
		fixture := troubled()
		report := network.New(&fixture.s).Check(network.DefaultConfig())

		// when
		view := fixture.view()

		// then
		i := slices.IndexFunc(view.FindingList, func(issue network.ViewFinding) bool { return issue.Rule == network.RuleDuplicateEdge })
		Expect(i).NotTo(Equal(-1))
		Expect(view.FindingList[i].Evidence["connections"]).To(HaveLen(10))
		Expect(view.FindingList[i].Cut).To(Equal(map[string]int{"connections": 2}))
		Expect(report.Findings[i].Evidence["connections"]).To(HaveLen(12))
	})

	It("prints each entry with the check's own field names, beside the count by rule", func() {
		// when
		encoded, err := json.Marshal(troubled().view())

		// then
		Expect(err).NotTo(HaveOccurred())
		var out struct {
			FindingList []map[string]any `json:"findingList"`
		}
		Expect(json.Unmarshal(encoded, &out)).To(Succeed())

		Expect(out.FindingList).NotTo(BeEmpty())
		Expect(out.FindingList[0]).To(HaveKey("rule"))
		Expect(out.FindingList[0]).To(HaveKey("subject"))
		Expect(out.FindingList[0]).To(HaveKey("detail"))
		Expect(out.FindingList[0]).To(HaveKey("next"))
	})
})

var _ = Describe("a view's suppressions", func() {
	// europe's bulky orders leave every store with one hub at most, and its
	// standard ones leave BER-11 with one: an expectation of two hubs fails for
	// all 21 stores. The suppressions below take those findings in file order.
	const configText = `version: 1
expect:
  - name: two-hubs
    for: {role: store}
    reachableFrom: {role: hub, atLeast: 2}
suppress:
  - {rule: two-hubs, where: {address.country: AT}, reason: Vienna opens its second hub in spring, until: 2027-03-31}
  - {rule: two-hubs, facility: VIE-01, reason: flagship store, until: 2027-01-15}
  - {rule: two-hubs, facility: BER-11, reason: second hub at go-live, until: 2026-12-10}
  - {rule: dangling-ref, facility: BER-05, reason: an old reference, until: 2027-01-15}
  - {rule: two-hubs, facility: BER-02, reason: was being moved, until: 2026-11-01}
`
	draw := func() (network.View, network.Report) {
		GinkgoHelper()
		loaded, err := parse(configText)
		Expect(err).NotTo(HaveOccurred())
		fixture := europe()
		config := loaded.Settings(today)
		view := network.New(&fixture.s).View(config, network.ViewOptions{ExpiredSuppressions: loaded.ExpiredSuppressions(today)})
		return view, network.New(&fixture.s).Check(config)
	}

	It("lists each suppression in force with what it matches, its reason, its last day and its findings", func() {
		// when
		view, _ := draw()

		// then
		Expect(view.Suppressions).To(Equal([]network.ViewSuppression{
			{Rule: "two-hubs", Matches: "where address.country=AT", Reason: "Vienna opens its second hub in spring", Until: "2027-03-31", Count: 10},
			{Rule: "two-hubs", Matches: "facility VIE-01", Reason: "flagship store", Until: "2027-01-15", Count: 0},
			{Rule: "two-hubs", Matches: "facility BER-11", Reason: "second hub at go-live", Until: "2026-12-10", Count: 1},
			{Rule: "dangling-ref", Matches: "facility BER-05", Reason: "an old reference", Until: "2027-01-15", Count: 0},
		}))
	})

	It("counts each finding for the first suppression that accepts it, so the counts add up to the suppressed", func() {
		// when
		view, report := draw()

		// then
		total := 0
		for _, suppression := range view.Suppressions {
			total += suppression.Count
		}
		Expect(total).To(Equal(view.Suppressed))
		Expect(view.Suppressed).To(Equal(len(report.Suppressed)))
		Expect(view.Suppressions[1].Count).To(BeZero(), "VIE-01's finding went to the where suppression above it")
	})

	It("lists the expired ones apart, suppressing nothing", func() {
		// when
		view, _ := draw()

		// then
		Expect(view.ExpiredSuppressions).To(Equal([]network.ViewSuppression{
			{Rule: "two-hubs", Matches: "facility BER-02", Reason: "was being moved", Until: "2026-11-01"},
		}))
	})

	It("carries the last day, not whether it is near: the view holds no clock", func() {
		// given
		view, _ := draw()

		// when
		encoded, err := json.Marshal(view.Suppressions[2])

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(encoded)).To(MatchJSON(`{"rule": "two-hubs", "matches": "facility BER-11",
			"reason": "second hub at go-live", "until": "2026-12-10", "count": 1}`))
	})

	It("spells a connection suppression from its own fields", func() {
		// given
		loaded, err := parse(`version: 1
suppress:
  - rule: connection-no-cutoff
    connection:
      from: {role: supplier}
      to: {type: MANAGED_FACILITY, facilities: [XD-01, XD-02], where: {customAttributes.kind: crossdock}}
      categories: [bulky]
    reason: every leg into a crossdock is free
    until: 2027-01-15
`)
		Expect(err).NotTo(HaveOccurred())

		// when
		view := network.New(&europe().s).View(loaded.Settings(today), network.ViewOptions{})

		// then
		Expect(view.Suppressions).To(HaveLen(1))
		Expect(view.Suppressions[0].Matches).To(Equal("connections from role supplier to type MANAGED_FACILITY " +
			"facilities XD-01, XD-02 where customAttributes.kind=crossdock in categories bulky"))
	})

	It("leaves both lists out of the JSON when the config has no suppressions", func() {
		// when
		encoded, err := json.Marshal(europe().view())

		// then
		Expect(err).NotTo(HaveOccurred())
		var top map[string]json.RawMessage
		Expect(json.Unmarshal(encoded, &top)).To(Succeed())

		Expect(top).NotTo(HaveKey("suppressions"))
		Expect(top).NotTo(HaveKey("expiredSuppressions"))
	})
})

// viewSpecPeerIndex is the index of the peer group with a key, or -1.
func viewSpecPeerIndex(view network.View, key string) int {
	groupIndex := -1
	for i, peer := range view.Peers {
		if peer.Key == key {
			groupIndex = i
		}
	}
	return groupIndex
}

// viewSpecReachCounts is how many of reach's rows fall under each key the view
// bundles them by.
func viewSpecReachCounts(rows []network.ReachRow) map[viewPerfSpecKey]int {
	counts := map[viewPerfSpecKey]int{}
	for _, row := range rows {
		counts[viewPerfSpecKey{row.Kind, row.Result, network.BundleReason(row.Reason)}]++
	}
	return counts
}

// viewSpecReachCountsByFacility is viewSpecReachCounts for every facility, by its
// index, and every kind of order the check counted, by the profile's index:
// reach's answer, taken before the view is drawn.
func viewSpecReachCountsByFacility(graph *network.Network, report network.Report) [][]map[viewPerfSpecKey]int {
	reached := make([][]map[viewPerfSpecKey]int, graph.Len())
	for i := range graph.Len() {
		for _, counted := range report.Profiles {
			reached[i] = append(reached[i], viewSpecReachCounts(graph.ReachTo(i, counted.Profile, report.Roles)))
		}
	}
	return reached
}

// viewSpecReachedTallies is viewPerfSpecReached for every facility, by its
// index, and every kind of order the check counted, by the profile's index.
func viewSpecReachedTallies(graph *network.Network, report network.Report) [][]map[viewPerfSpecKey]*viewPerfSpecTally {
	reached := make([][]map[viewPerfSpecKey]*viewPerfSpecTally, graph.Len())
	for i := range graph.Len() {
		for _, counted := range report.Profiles {
			reached[i] = append(reached[i], viewPerfSpecReached(graph, report, i, counted.Profile))
		}
	}
	return reached
}

// viewSpecBundleCounts is how many connections the bundles count under each key.
func viewSpecBundleCounts(bundles []network.Bundle) map[viewPerfSpecKey]int {
	counts := map[viewPerfSpecKey]int{}
	for _, bundle := range bundles {
		counts[viewPerfSpecKey{bundle.Kind, bundle.Result, bundle.Reason}] += bundle.Count
	}
	return counts
}

// viewSpecExpectBundles holds each of a facility's bundles to what reach lists
// under its key: the count, the sources, sorted and capped, and the transit.
func viewSpecExpectBundles(label string, bundles []network.Bundle, wanted map[viewPerfSpecKey]*viewPerfSpecTally) {
	GinkgoHelper()
	for _, bundle := range bundles {
		expected := wanted[viewPerfSpecKey{bundle.Kind, bundle.Result, bundle.Reason}]
		Expect(expected).NotTo(BeNil(), "%s %+v", label, bundle)
		Expect(bundle.Count).To(Equal(expected.count), "%s %s", label, bundle.Reason)
		Expect(bundle.SourceCount).To(Equal(len(expected.sources)), "%s %s", label, bundle.Reason)
		Expect(bundle.Sources).To(HaveLen(min(len(expected.sources), network.MaxBundleSources)))
		Expect(slices.IsSorted(bundle.Sources)).To(BeTrue(), "%s %s", label, bundle.Reason)
		for _, source := range bundle.Sources {
			Expect(expected.sources).To(HaveKey(source), "%s %s", label, bundle.Reason)
		}
		Expect(bundle.Transit).To(Equal(expected.transit), "%s %s", label, bundle.Reason)
	}
}
