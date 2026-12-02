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
	w := newWorld().hub("HUB-01").hub("HUB-02").supplier("SUP-01").
		stores("BER", "DE", 11).stores("VIE", "AT", 10).
		edge("h1", "HUB-01", network.Target{Type: network.TypeManaged}, not(network.ContextTag, "bulky")).
		edge("h2", "HUB-02", except(network.TypeManaged, "BER-11")).
		edge("s1", "SUP-01", network.Target{Type: network.TypeManaged}).
		edge("st", "BER-01", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-02")})
	w.s.OrderProfiles = []network.OrderProfile{
		{Tags: []network.TagValue{{ID: "orderType", Value: "standard"}}, Orders: 3},
		{Tags: []network.TagValue{{ID: "orderType", Value: "bulky"}}, Orders: 2},
	}
	return w
}

func (w *world) view() network.View {
	return network.New(&w.s).View(network.DefaultConfig(), network.ViewOptions{FFTVersion: "1.2.3"})
}

func matrixOf(v network.View, kind network.Kind) network.CoverageMatrix {
	GinkgoHelper()
	for _, m := range v.Coverage {
		if m.Kind == kind {
			return m
		}
	}
	Fail("no " + string(kind) + " matrix")
	return network.CoverageMatrix{}
}

func render(v network.View) string {
	GinkgoHelper()
	b, err := network.RenderReport(v)
	Expect(err).NotTo(HaveOccurred())
	return string(b)
}

var viewData = regexp.MustCompile(`(?s)<script type="application/json" id="view">(.*?)</script>`)

var _ = Describe("a network's view", func() {
	It("lays the groups out as rows and the kinds of order as columns, in the check's order", func() {
		v := europe().view()

		Expect(v.Peers).To(Equal([]network.ViewPeer{{Key: "DE", Size: 11}, {Key: "AT", Size: 10}}))
		Expect(v.Profiles).To(HaveLen(2))
		Expect(v.Profiles[0].Name).To(Equal("(no tags)"))
		Expect(v.Profiles[0].Orders).To(Equal(3))
		Expect(v.Profiles[1].Name).To(Equal("orderType=bulky"))
		Expect(v.Profiles[1].Tags).To(Equal([]network.TagValue{{ID: "orderType", Value: "bulky"}}))
	})

	It("counts, per group and kind of order, the stores a kind of source reaches, naming the rest", func() {
		v := europe().view()
		hub := matrixOf(v, network.KindHub)

		Expect(hub.Cells[0][0]).To(Equal(network.Cell{Have: 11}))
		Expect(hub.Cells[0][1]).To(Equal(network.Cell{Have: 10, Missing: []string{"BER-11"}, Flagged: 1,
			FlaggedBy: map[string]int{network.RulePeerCoverage: 1}}))
		Expect(hub.Cells[1][1]).To(Equal(network.Cell{Have: 10}))
		Expect(v.Facilities).To(HaveKeyWithValue("BER-11", network.ViewFacility{
			Type: network.TypeManaged, Status: network.StatusOnline, Country: "DE",
			Rules: []string{network.RulePeerCoverage}, ReachArg: "BER-11"}))
	})

	It("has a column for any source at all, which the supplier fills here", func() {
		v := europe().view()

		Expect(v.Coverage).To(HaveLen(5), "the kinds', then one per hub")
		Expect(v.Coverage[2].Kind).To(Equal(network.KindAny))
		Expect(v.Coverage[2].Cells[0][1]).To(Equal(network.Cell{Have: 11}))
	})

	It("agrees with the check: each group's worst cell is the coverage the check reports", func() {
		w := europe()
		r := network.New(&w.s).Check(network.DefaultConfig())
		v := w.view()

		Expect(r.Coverage).NotTo(BeEmpty())
		for _, c := range r.Coverage {
			m := matrixOf(v, c.Kind)
			gi := -1
			for i, p := range v.Peers {
				if p.Key == c.Group {
					gi = i
				}
			}
			Expect(gi).NotTo(Equal(-1), c.Group)
			worst := c.Size
			for _, cell := range m.Cells[gi] {
				worst = min(worst, cell.Have)
			}
			Expect(worst).To(Equal(c.Have), "%s %s", c.Kind, c.Group)
		}
	})

	It("names at most MaxMissing stores in a cell and counts the rest", func() {
		w := newWorld().stores("PAR", "FR", network.MaxMissing+5)
		v := w.view()
		cell := matrixOf(v, network.KindAny).Cells[0][0]

		Expect(cell.Have).To(BeZero())
		Expect(cell.Missing).To(HaveLen(network.MaxMissing))
		Expect(cell.More).To(Equal(5))
		Expect(cell.Flagged).To(Equal(network.MaxMissing+5), "every store is a no-source finding")
	})

	It("counts the findings by rule, and the suppressed ones", func() {
		v := europe().view()

		Expect(v.Findings).To(Equal(map[string]int{network.RulePeerCoverage: 1}))
		Expect(v.Suppressed).To(BeZero())
	})

	Context("when a config file decided part of it", func() {
		It("names the file and its base, and counts the expectations and suppressions it ran with", func() {
			w := europe()
			cfg := network.DefaultConfig()
			cfg.FromFile = true
			cfg.Expect = []network.Expectation{{Name: "one"}, {Name: "two"}}
			cfg.Suppress = []network.Suppression{{Rule: network.RulePeerCoverage, Facility: "BER-11"}}

			v := network.New(&w.s).View(cfg, network.ViewOptions{ConfigFile: "test.yaml", ConfigBase: "../base.yaml"})

			Expect(v.Decided.FromFile).To(BeTrue())
			Expect(v.Decided.ConfigFile).To(Equal("test.yaml"))
			Expect(v.Decided.ConfigBase).To(Equal("../base.yaml"))
			Expect(v.Decided.Expectations).To(Equal(2))
			Expect(v.Decided.Suppressions).To(Equal(1))
		})
	})

	Context("when no config file did", func() {
		It("names none, whatever the caller passed", func() {
			w := europe()

			v := network.New(&w.s).View(network.DefaultConfig(), network.ViewOptions{ConfigFile: "test.yaml"})

			Expect(v.Decided.FromFile).To(BeFalse())
			Expect(v.Decided.ConfigFile).To(BeEmpty())
			Expect(v.Decided.ConfigBase).To(BeEmpty())
		})
	})
})

// Declared profiles carry no routed orders, so the page once read their zero
// as "the snapshot has no routed orders" (#401). Where the profiles came from is
// decided once, in Go, and check, coverage and the report all ask it.
var _ = Describe("where a view's kinds of order came from", func() {
	declared := func() network.Config {
		cfg := network.DefaultConfig()
		cfg.Declared = []network.Profile{network.NewProfile([]network.TagValue{{ID: "orderType", Value: "bulky"}})}
		return cfg
	}

	When("the config declares them, though the snapshot holds routed orders", func() {
		It("names the config, and counts no routed orders", func() {
			w := europe()
			v := network.New(&w.s).View(declared(), network.ViewOptions{})

			Expect(v.Decided.ProfilesFrom).To(Equal(network.ProfileOriginDeclared))
			Expect(v.Decided.RoutedOrders).To(BeZero())
		})
	})

	When("the snapshot holds routed orders", func() {
		It("names the routed orders, and counts them", func() {
			v := europe().view()

			Expect(v.Decided.ProfilesFrom).To(Equal(network.ProfileOriginOrders))
			Expect(v.Decided.RoutedOrders).To(Equal(5))
		})
	})

	When("the snapshot holds no routed orders", func() {
		It("names the connections' tags", func() {
			w := europe()
			w.s.OrderProfiles = nil
			v := w.view()

			Expect(v.Decided.ProfilesFrom).To(Equal(network.ProfileOriginConnections))
			Expect(v.Decided.RoutedOrders).To(BeZero())
		})
	})

	DescribeTable("agrees with the check's own profiles",
		func(cfg func() network.Config, orders []network.OrderProfile) {
			w := europe()
			w.s.OrderProfiles = orders
			n := network.New(&w.s)
			src, routed := network.ProfileOriginOf(cfg(), n.Check(cfg()).Profiles)
			v := n.View(cfg(), network.ViewOptions{})

			Expect(v.Decided.ProfilesFrom).To(Equal(src))
			Expect(v.Decided.RoutedOrders).To(Equal(routed))
		},
		Entry("declared", declared, europe().s.OrderProfiles),
		Entry("routed orders", network.DefaultConfig, europe().s.OrderProfiles),
		Entry("connections", network.DefaultConfig, nil),
	)

	It("is worded on the page as the check words it on stderr", func() {
		// The script has no harness, so this holds its shape: each phrase the
		// check prints is the one the page prints.
		script := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindStringSubmatch(render(europe().view()))[1]

		Expect(script).To(ContainSubstring(`"` + network.ProfileOriginDeclared.Describe(0) + `"`))
		Expect(script).To(ContainSubstring(`"` + network.ProfileOriginConnections.Describe(0) + `"`))
		Expect(network.ProfileOriginOrders.Describe(5)).To(Equal("from 5 routed orders"))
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

	// flagsOf is the columns of w's view when the config declares these kinds of
	// order, by the column's name. BER-11 stays the store a bulky order misses.
	flagsOf := func(w *world, values ...string) map[string]network.ViewProfile {
		cfg := network.DefaultConfig()
		cfg.Declared = []network.Profile{network.NewProfile([]network.TagValue{{ID: "orderType", Value: "bulky"}})}
		for _, v := range values {
			cfg.Declared = append(cfg.Declared, network.NewProfile([]network.TagValue{{ID: "orderType", Value: v}}))
		}
		byName := map[string]network.ViewProfile{}
		for _, p := range network.New(&w.s).View(cfg, network.ViewOptions{}).Profiles {
			byName[p.Name] = p
		}
		return byName
	}

	hostileWorld := func() *world {
		w := europe()
		for i := range w.s.Facilities {
			if w.s.Facilities[i].TenantFacilityID == "BER-11" {
				w.s.Facilities[i].TenantFacilityID = hostileID
			}
		}
		return w
	}

	It("carries a tenant id quoted, so a shell reads it as one argument", func() {
		v := hostileWorld().view()

		Expect(v.Facilities).To(HaveKeyWithValue(hostileID, HaveField("ReachArg", "'BER-11;$(id)'")))
		Expect(v.Facilities["HUB-01"].ReachArg).To(Equal("HUB-01"))
	})

	It("carries a tag value with a space quoted, as one --tag argument", func() {
		profiles := flagsOf(europe(), hostileTag)

		Expect(profiles["orderType=same day"].ReachFlags).To(Equal(" --tag 'orderType=same day'"))
		Expect(profiles["orderType=bulky"].ReachFlags).To(Equal(" --tag orderType=bulky"))
	})

	It("marks a value no quoting keeps intact in every shell", func() {
		profiles := flagsOf(europe(), "it's")

		Expect(profiles["orderType=it's"].Unportable).To(BeTrue())
		Expect(profiles["orderType=bulky"].Unportable).To(BeFalse())
	})

	It("is joined by the page from the quoted pieces, never from the raw text", func() {
		page := render(hostileWorld().view())

		Expect(page).NotTo(MatchRegexp(`"--tag " \+ t\.`))
		Expect(page).To(ContainSubstring("facility.reachArg + profile.reachFlags"))
	})
})

var _ = Describe("a view's neighbourhoods", func() {
	It("explains the facilities the findings name and the stores the cells list", func() {
		v := europe().view()

		// BER-11 for its finding, and every store HUB-01 alone misses for a bulky
		// order, which its own matrix lists.
		Expect(v.Neighbourhoods).To(HaveLen(21))
		Expect(v.Neighbourhoods).To(HaveKey("BER-11"))
		Expect(v.Omitted).To(BeZero())
	})

	It("counts, for each kind of order, the connections into a facility by kind of source, result and reason", func() {
		nb := europe().view().Neighbourhoods["BER-11"]

		Expect(nb.Role).To(Equal(network.KindStore))
		bulky := nb.Bundles(1)
		Expect(bulky).To(HaveLen(3))
		Expect(bulky[0]).To(Equal(network.Bundle{Kind: network.KindSupplier, Result: network.ResultApplies,
			Reason: "every context entry passes", Count: 1, Sources: []string{"SUP-01"}, SourceCount: 1}))
		Expect([]string{bulky[1].Reason, bulky[2].Reason}).To(ConsistOf(
			"TAG_REFERENCE NOT: the order carries bulky", "the target's excludedFacilityRefs lists it"))
		Expect(bulky[1].Kind).To(Equal(network.KindHub))
		Expect(bulky[1].Result).To(Equal(network.ResultExcluded))
	})

	It("adds up to what reach lists, row for row, for every facility and kind of order", func() {
		w := europe()
		n := network.New(&w.s)
		cfg := network.DefaultConfig()
		r := n.Check(cfg)
		all := []int{}
		for i := range n.Len() {
			all = append(all, i)
		}
		v := n.View(cfg, network.ViewOptions{Facilities: all, MaxFacilities: n.Len()})

		Expect(v.Neighbourhoods).To(HaveLen(n.Len()))
		type key struct {
			kind           network.Kind
			result, reason string
		}
		for i := range n.Len() {
			label := n.Facility(i).Label()
			for k, pc := range r.Profiles {
				want := map[key]int{}
				for _, row := range n.ReachTo(i, pc.Profile, r.Roles) {
					want[key{row.Kind, row.Result, network.BundleReason(row.Reason)}]++
				}
				got := map[key]int{}
				for _, b := range v.Neighbourhoods[label].Bundles(k) {
					got[key{b.Kind, b.Result, b.Reason}] += b.Count
				}
				Expect(got).To(Equal(want), "%s for %s", label, pc.Profile)
			}
		}
	})

	It("names the sources and the transit the way reach does, leaving a facility's own connections out", func() {
		// Every store sources a wildcard connection into every store, in two classes
		// that differ only in the excluded facility, so each store is a member of
		// both and the bundles must merge them without counting a source twice.
		w := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxBundleSources+5)
		for i := 1; i <= network.MaxBundleSources+5; i++ {
			src := fmt.Sprintf("BER-%02d", i)
			w.edge("a-"+src, src, network.Target{Type: network.TypeManaged})
			w.edge("b-"+src, src, except(network.TypeManaged, "BER-03"))
			w.edge("h-"+src, "HUB-01", network.Target{Type: network.TypeManaged})
		}
		for k := range w.s.Edges {
			d := float64(k%7 + 2)
			w.s.Edges[k].Transit = &network.Transit{Min: d, Max: d + 3}
		}
		// The first store alone is both the fastest and the slowest, so leaving it
		// out must move both ends of the transit range.
		w.s.Edges[0].Transit = &network.Transit{Min: 1, Max: 40}

		n := network.New(&w.s)
		cfg := network.DefaultConfig()
		r := n.Check(cfg)
		all := []int{}
		for i := range n.Len() {
			all = append(all, i)
		}
		v := n.View(cfg, network.ViewOptions{Facilities: all, MaxFacilities: n.Len()})

		type key struct {
			kind           network.Kind
			result, reason string
		}
		type want struct {
			count   int
			sources map[string]bool
			transit *network.Transit
		}
		for i := range n.Len() {
			label := n.Facility(i).Label()
			for k, pc := range r.Profiles {
				wanted := map[key]*want{}
				for _, row := range n.ReachTo(i, pc.Profile, r.Roles) {
					bk := key{row.Kind, row.Result, network.BundleReason(row.Reason)}
					if wanted[bk] == nil {
						wanted[bk] = &want{sources: map[string]bool{}}
					}
					wanted[bk].count++
					wanted[bk].sources[row.Source] = true
					if t := row.Transit; t != nil {
						if wanted[bk].transit == nil {
							wanted[bk].transit = &network.Transit{Min: t.Min, Max: t.Max}
						}
						wanted[bk].transit.Min = min(wanted[bk].transit.Min, t.Min)
						wanted[bk].transit.Max = max(wanted[bk].transit.Max, t.Max)
					}
				}
				bundles := v.Neighbourhoods[label].Bundles(k)
				Expect(bundles).To(HaveLen(len(wanted)), "%s for %s", label, pc.Profile)
				for _, b := range bundles {
					w := wanted[key{b.Kind, b.Result, b.Reason}]
					Expect(w).NotTo(BeNil(), "%s %+v", label, b)
					Expect(b.Count).To(Equal(w.count), "%s %s", label, b.Reason)
					Expect(b.SourceCount).To(Equal(len(w.sources)), "%s %s", label, b.Reason)
					Expect(b.Sources).To(HaveLen(min(len(w.sources), network.MaxBundleSources)))
					Expect(slices.IsSorted(b.Sources)).To(BeTrue(), "%s %s", label, b.Reason)
					for _, s := range b.Sources {
						Expect(w.sources).To(HaveKey(s), "%s %s", label, b.Reason)
					}
					Expect(b.Transit).To(Equal(w.transit), "%s %s", label, b.Reason)
				}
			}
		}
	})

	It("carries a list of bundles once, however many kinds of order share it", func() {
		// An express order reaches BER-01 one more way, and nothing else changes
		// for it: Vienna's bundles for it are those of an order without tags.
		w := europe().edge("x1", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("BER-01")},
			in(network.ContextTag, "express"))
		w.s.OrderProfiles = append(w.s.OrderProfiles,
			network.OrderProfile{Tags: []network.TagValue{{ID: "orderType", Value: "express"}}, Orders: 1})
		n := network.New(&w.s)
		vie, _ := n.Locate("VIE-01")

		v := n.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{vie}})
		nb := v.Neighbourhoods["VIE-01"]

		Expect(v.Profiles).To(HaveLen(3))
		Expect(nb.Sets).To(HaveLen(2))
		Expect(nb.Bundles(0)).To(Equal(nb.Bundles(2)))
		Expect(nb.Bundles(1)).NotTo(Equal(nb.Bundles(0)))
	})

	It("explains the facilities asked for first, and counts the ones the cap leaves out", func() {
		w := europe()
		n := network.New(&w.s)
		vie, _ := n.Locate("VIE-01")
		v := n.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{vie}, MaxFacilities: 1})

		Expect(v.Neighbourhoods).To(HaveLen(1))
		Expect(v.Neighbourhoods).To(HaveKey("VIE-01"))
		Expect(v.Omitted).To(Equal(20), "BER-11 for its finding, and the other stores HUB-01's own matrix lists")
		Expect(v.Facilities).To(HaveKey("VIE-01"))
	})

	It("names at most MaxBundleSources sources in a bundle and counts them all", func() {
		w := newWorld().hub("HUB-01").stores("BER", "DE", network.MaxBundleSources+5)
		for i := 1; i <= network.MaxBundleSources+5; i++ {
			w.edge(fmt.Sprintf("e%02d", i), fmt.Sprintf("BER-%02d", i), network.Target{Type: network.TypeManaged},
				in(network.ContextFacility, id("BER-01")))
		}
		n := network.New(&w.s)
		target, _ := n.Locate("BER-02")
		v := n.View(network.DefaultConfig(), network.ViewOptions{Facilities: []int{target}})

		b := v.Neighbourhoods["BER-02"].Bundles(0)[0]
		Expect(b.Reason).To(Equal("FACILITY does not list it"))
		Expect(b.Count).To(Equal(network.MaxBundleSources + 4))
		Expect(b.SourceCount).To(Equal(network.MaxBundleSources + 4))
		Expect(b.Sources).To(HaveLen(network.MaxBundleSources))
	})
})

var _ = Describe("a rendered report", func() {
	It("is the same, byte for byte, for the same snapshot", func() {
		Expect(render(europe().view())).To(Equal(render(europe().view())))
	})

	It("loads nothing from anywhere", func() {
		// The SVG namespace is a name, not an address: nothing is fetched from it.
		page := strings.ReplaceAll(render(europe().view()), `"http://www.w3.org/2000/svg"`, "")

		Expect(page).NotTo(ContainSubstring("http://"))
		Expect(page).NotTo(ContainSubstring("https://"))
		Expect(page).To(ContainSubstring(`http-equiv="Content-Security-Policy"`))
		Expect(network.ReportCSP()).To(HavePrefix("default-src 'none';"))
	})

	It("looks a facility up as an own property of the neighbourhoods, never as a plain lookup", func() {
		// #facility=constructor would otherwise pass for an explained facility and
		// break the card. The script has no harness, so this holds its shape: the
		// one plain index into the neighbourhoods is the one behind that check.
		script := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindStringSubmatch(render(europe().view()))[1]

		Expect(script).To(ContainSubstring("hasOwnProperty"))
		Expect(strings.Count(script, "view.neighbourhoods[")).To(Equal(1))
		Expect(script).To(ContainSubstring("explained(label) ? view.neighbourhoods[label] : null"))
	})

	It("allows exactly the script and the styles it carries", func() {
		page := render(europe().view())
		hash := func(s string) string {
			sum := sha256.Sum256([]byte(s))
			return "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"
		}
		csp := html.UnescapeString(regexp.MustCompile(`Content-Security-Policy" content="([^"]*)"`).FindStringSubmatch(page)[1])
		script := regexp.MustCompile(`(?s)<script>(.*?)</script>`).FindStringSubmatch(page)[1]
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(page)[1]

		Expect(csp).To(Equal(network.ReportCSP()))
		Expect(csp).To(ContainSubstring("script-src " + hash(script) + ";"))
		Expect(csp).To(ContainSubstring("style-src " + hash(style) + ";"))
	})

	It("defines its colours for the whole page, so no default white shows around the report", func() {
		// A colour defined on an inner element is undefined on html and body, which
		// then fall back to the browser's white: a white frame past the report's
		// column, glaring in dark mode. The style has no browser here, so this holds
		// its shape: every colour the page uses is set on :root.
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(render(europe().view()))[1]
		defined := map[string]bool{}
		for _, block := range regexp.MustCompile(`(?s):root\s*\{([^}]*)\}`).FindAllStringSubmatch(style, -1) {
			for _, m := range regexp.MustCompile(`(--[\w-]+)\s*:`).FindAllStringSubmatch(block[1], -1) {
				defined[m[1]] = true
			}
		}
		used := regexp.MustCompile(`var\((--[\w-]+)\)`).FindAllStringSubmatch(style, -1)

		Expect(used).NotTo(BeEmpty())
		for _, m := range used {
			Expect(defined).To(HaveKey(m[1]), "%s is used but not set on :root", m[1])
		}
		Expect(style).To(MatchRegexp(`html, body \{[^}]*background: var\(--page\)`))
	})

	It("keeps every heatmap cell a 44 px tap target on a phone", func() {
		// A finger needs about 44 px. There is no browser here, so this holds the
		// rule's shape; the PR that set it measured each cell in Chromium at 390 px.
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(render(europe().view()))[1]
		phone := regexp.MustCompile(`(?s)@media \(max-width: 640px\) \{(.*)\}`).FindStringSubmatch(style)
		Expect(phone).NotTo(BeNil())
		button := regexp.MustCompile(`table\.heat td button \{([^}]*)\}`).FindStringSubmatch(phone[1])
		Expect(button).NotTo(BeNil())

		px := func(prop string) int {
			GinkgoHelper()
			m := regexp.MustCompile(`(?:^|[;\s])` + prop + `:\s*(\d+)px`).FindStringSubmatch(button[1])
			Expect(m).NotTo(BeNil(), "no %s in %q", prop, button[1])
			n, err := strconv.Atoi(m[1])
			Expect(err).NotTo(HaveOccurred())
			return n
		}
		Expect(px("min-width")).To(BeNumerically(">=", 44))
		Expect(px("min-height")).To(BeNumerically(">=", 44))
		Expect(button[1]).NotTo(MatchRegexp(`(?:^|[;\s])height:\s*\d+px`), "a fixed height clips a cell whose flag wraps")
	})

	It("keeps a number with its unit on one line", func() {
		page := render(europe().view())
		style := regexp.MustCompile(`(?s)<style>(.*?)</style>`).FindStringSubmatch(page)[1]

		Expect(style).To(MatchRegexp(`\.nowrap \{ white-space: nowrap; \}`))
		Expect(page).To(ContainSubstring(`el("td", { class: "nowrap", text: transit })`))
		for _, part := range []string{`\.orders \{[^}]*`, `\.size \{[^}]*`, `button \.of \{[^}]*`, `button \.share \{[^}]*`, `\.flag \{[^}]*`} {
			Expect(style).To(MatchRegexp(part+`white-space: nowrap`), part)
		}
	})

	It("carries the view as data, which a facility's name cannot break out of", func() {
		const hostile = `</script><img src=x onerror=alert(1)><!--`
		w := europe()
		for i := range w.s.Facilities {
			if w.s.Facilities[i].TenantFacilityID == "BER-11" {
				w.s.Facilities[i].Name = hostile
			}
		}
		page := render(w.view())

		Expect(strings.Count(page, "</script>")).To(Equal(2), "only the page's own script elements close")
		Expect(page).NotTo(ContainSubstring("<img"))
		// Not a View: the page names a neighbourhood's sets by index.
		var v struct {
			Facilities map[string]network.ViewFacility `json:"facilities"`
		}
		Expect(json.Unmarshal([]byte(viewData.FindStringSubmatch(page)[1]), &v)).To(Succeed())
		Expect(v.Facilities["BER-11"].Name).To(Equal(hostile))
	})
})

var _ = Describe("a view's header", func() {
	It("carries the time the snapshot was taken and the fft that took it, beside the fft drawing it", func() {
		w := europe()
		w.s.CreatedAt = time.Date(2026, 1, 15, 8, 14, 0, 0, time.UTC)
		w.s.FFTVersion = "0.15.0"

		v := w.view()

		Expect(v.SnapshotAt).To(Equal(w.s.CreatedAt))
		Expect(v.SnapshotFFTVersion).To(Equal("0.15.0"))
		Expect(v.FFTVersion).To(Equal("1.2.3"))
	})

	When("the snapshot read every facility's connections", func() {
		It("says nothing is left out", func() {
			v := europe().view()

			Expect(v.Scope).To(BeEmpty())
			Expect(v.Unread).To(BeEmpty())
			Expect(v.LeftOut).To(BeEmpty())
		})
	})

	When("the snapshot has --scope managed", func() {
		It("names whose connections it did not read, and the coverage columns that leaves out", func() {
			w := europe()
			w.s.Scope = network.ScopeManaged

			v := w.view()

			Expect(v.Scope).To(Equal(network.ScopeManaged))
			Expect(v.Unread).To(Equal("1 supplier"))
			Expect(v.LeftOut).To(Equal([]network.Kind{network.KindSupplier, network.KindAny}))
			// What is left out and what is drawn are one list, split.
			for _, m := range v.Coverage {
				Expect(v.LeftOut).NotTo(ContainElement(m.Kind))
			}
		})

		It("leaves out no column a network without suppliers never had", func() {
			w := newWorld().hub("HUB-01").stores("BER", "DE", 3).
				edge("h1", "HUB-01", network.Target{Type: network.TypeManaged})
			w.s.Scope = network.ScopeManaged

			v := w.view()

			Expect(v.Unread).To(BeEmpty())
			Expect(v.LeftOut).To(BeEmpty())
			Expect(v.Coverage).NotTo(BeEmpty())
		})
	})

	It("holds no wall-clock time: the page works out the snapshot's age when it is opened", func() {
		w := europe()
		w.s.CreatedAt = time.Date(2026, 1, 15, 8, 14, 0, 0, time.UTC)
		raw, err := json.Marshal(w.view())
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

	viewOf := func(w *world) map[string]network.ViewProfile {
		GinkgoHelper()
		cfg := network.DefaultConfig()
		cfg.Declared = []network.Profile{
			network.NewProfile([]network.TagValue{{ID: "orderType", Value: "standard"}}).With([]string{"HAZMAT"}, nil),
			network.NewProfile(nil).With([]string{unknownCategory}, nil),
		}
		byName := map[string]network.ViewProfile{}
		for _, p := range network.New(&w.s).View(cfg, network.ViewOptions{}).Profiles {
			byName[p.Name] = p
		}
		return byName
	}
	world := func() *world {
		w := europe().withItemCategories("HAZMAT", dangerousGoods)
		w.s.ItemCategories[0].Names = map[string]string{"de_DE": "Gefahrgut", "en_US": "Dangerous goods"}
		return w
	}

	It("spells a category the snapshot knows by its tenant id, with its name", func() {
		p := viewOf(world())["orderType=standard category=HAZMAT"]

		Expect(p.Written).To(Equal("orderType=standard category=tenant:dangerous-goods"))
		Expect(p.CategoryRefs).To(Equal([]network.ViewCategory{{ID: "HAZMAT", Ref: "tenant:dangerous-goods", Name: "Dangerous goods"}}))
	})

	It("keeps the platform id of a category the snapshot does not know", func() {
		p := viewOf(world())["category="+unknownCategory]

		Expect(p.Written).To(Equal("category=" + unknownCategory))
		Expect(p.CategoryRefs).To(Equal([]network.ViewCategory{{ID: unknownCategory, Ref: unknownCategory}}))
	})

	It("keeps the platform id when two categories share the tenant id, which no config could resolve", func() {
		w := world().withItemCategories("HAZMAT-2", dangerousGoods)

		Expect(viewOf(w)["orderType=standard category=HAZMAT"].Written).To(Equal("orderType=standard category=HAZMAT"))
	})

	It("keeps naming the profile by its platform ids, which findings and suppressions are keyed on", func() {
		Expect(viewOf(world())).To(HaveKey("orderType=standard category=HAZMAT"))
	})

	It("offers reach the platform id, since reach --category takes no tenant: reference", func() {
		Expect(viewOf(world())["orderType=standard category=HAZMAT"].ReachFlags).To(Equal(" --tag orderType=standard --category HAZMAT"))
	})

	It("is what the page calls a column the config gives no name, never the platform id", func() {
		Expect(render(world().view())).To(ContainSubstring("return p.alias || p.written || p.name;"))
	})

	It("is what the page shows in an exclusion reason and in the Suppressions table, never the platform id", func() {
		page := render(world().view())

		Expect(page).To(ContainSubstring(`el("td", null, spellIds(b.reason))`))
		Expect(page).To(ContainSubstring(`spellCategories(s.matches, (s.categories || [])`))
		Expect(page).To(ContainSubstring("function reachCommandLine"), "the command to copy is built from the platform id, which --category matches on")
	})

	It("spells a category in the graph's reason line by its reference alone, the name staying in the bundle table", func() {
		page := render(world().view())

		Expect(page).To(ContainSubstring("spellCategories(text, plainNeedles)"), "the SVG line is cut to data-max, so it takes the needles without the name")
		Expect(page).To(ContainSubstring("category: { id: n.category.id, ref: n.category.ref }"), "a name in the needles would reach the SVG as a string part")
	})

	It("spells a profile without categories as its name", func() {
		for _, p := range world().view().Profiles {
			Expect(p.Written).To(Equal(p.Name))
			Expect(p.CategoryRefs).To(BeNil())
		}
	})

	Describe("the table the page spells platform ids in a sentence with", func() {
		It("lists a category by its platform id, spelled as a config writes it, with its name", func() {
			Expect(world().view().Categories).To(Equal(map[string]network.ViewCategory{
				"HAZMAT": {ID: "HAZMAT", Ref: "tenant:dangerous-goods", Name: "Dangerous goods"},
			}))
		})

		It("leaves out a category that is neither named nor referable, which reads as its id anyway", func() {
			w := world().withItemCategories("HAZMAT-2", dangerousGoods)
			w.s.ItemCategories[0].Names = nil

			Expect(w.view().Categories).To(BeEmpty())
		})

		It("is absent from the view when the snapshot has no item categories", func() {
			Expect(europe().view().Categories).To(BeNil())
		})
	})

	Describe("a suppression that names categories", func() {
		suppressed := func(snap *network.Snapshot, categories string) network.ViewSuppression {
			GinkgoHelper()
			lf, err := parse("version: 1\nsuppress:\n  - rule: connection-cost-outlier\n    connection: {to: {facilities: [XD-01]}, categories: " +
				categories + "}\n    reason: free legs\n    until: 2027-03-31\n")
			Expect(err).NotTo(HaveOccurred())
			Expect(lf.ResolveCategories(network.New(snap))).To(BeEmpty())
			v := network.New(snap).View(lf.Settings(today), network.ViewOptions{})
			Expect(v.Suppressions).To(HaveLen(1))
			return v.Suppressions[0]
		}

		It("matches by the reference the config writes, and keeps the platform id for the tooltip", func() {
			s := suppressed(&world().s, "[tenant:dangerous-goods]")

			Expect(s.Matches).To(Equal("connections to facilities XD-01 in categories tenant:dangerous-goods"))
			Expect(s.Categories).To(Equal([]network.ViewCategory{{ID: "HAZMAT", Ref: "tenant:dangerous-goods", Name: "Dangerous goods"}}))
		})

		It("keeps the platform id of a category the snapshot does not know", func() {
			s := suppressed(&world().s, "["+unknownCategory+"]")

			Expect(s.Matches).To(Equal("connections to facilities XD-01 in categories " + unknownCategory))
			Expect(s.Categories).To(Equal([]network.ViewCategory{{ID: unknownCategory, Ref: unknownCategory}}))
		})

		It("keeps the platform id when two categories share the tenant id", func() {
			s := suppressed(&world().withItemCategories("HAZMAT-2", dangerousGoods).s, "[HAZMAT]")

			Expect(s.Matches).To(HaveSuffix("in categories HAZMAT"))
		})
	})

	DescribeTable("names a category in English when it can, else by the first locale",
		func(names map[string]string, want string) {
			w := world()
			w.s.ItemCategories[0].Names = names

			Expect(viewOf(w)["orderType=standard category=HAZMAT"].CategoryRefs[0].Name).To(Equal(want))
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
	w := europe().withAttrs("OLD-01", "OFFLINE", `{}`).
		edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
		edge("o2", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")})
	w.s.Facilities[len(w.s.Facilities)-1].Name = "Old Town"
	for i := range 12 {
		w.edge(fmt.Sprintf("d%02d", i), "SUP-01", network.Target{Type: network.TypeManaged, FacilityRef: id("VIE-03")})
	}
	return w
}

var _ = Describe("a view's list of findings", func() {
	It("holds every finding of the check once, in the check's order, as many per rule as it counts", func() {
		w := troubled()
		r := network.New(&w.s).Check(network.DefaultConfig())
		v := w.view()

		Expect(v.Findings).To(HaveLen(3), "the fixture must exercise several rules")
		Expect(v.FindingList).To(HaveLen(len(r.Findings)))
		perRule := map[string]int{}
		for i, f := range v.FindingList {
			Expect(f.Rule).To(Equal(r.Findings[i].Rule))
			Expect(f.Subject).To(Equal(r.Findings[i].Subject))
			Expect(f.Profiles).To(Equal(r.Findings[i].Profiles))
			Expect(f.Detail).To(Equal(r.Findings[i].Detail))
			Expect(f.Next).To(Equal(r.Findings[i].Next))
			perRule[f.Rule]++
		}
		Expect(perRule).To(Equal(v.Findings))
	})

	It("describes each finding's facility, so the page can name it beside its id", func() {
		v := troubled().view()

		Expect(v.Facilities).To(HaveKeyWithValue("OLD-01", HaveField("Name", "Old Town")))
		Expect(v.Facilities["OLD-01"].Rules).To(Equal([]string{network.RuleOfflineRef}))
		for _, f := range v.FindingList {
			Expect(v.Facilities).To(HaveKey(f.Subject), f.Rule)
		}
	})

	It("names every finding's facility even when the neighbourhood cap leaves it unexplained", func() {
		w := troubled()
		v := network.New(&w.s).View(network.DefaultConfig(), network.ViewOptions{MaxFacilities: 1})

		Expect(v.Neighbourhoods).NotTo(HaveKey("OLD-01"))
		Expect(v.Facilities).To(HaveKeyWithValue("OLD-01", HaveField("Name", "Old Town")))
	})

	It("cuts an evidence list the check keeps whole, says how much it cut, and leaves the check's finding alone", func() {
		w := troubled()
		r := network.New(&w.s).Check(network.DefaultConfig())
		v := w.view()

		i := slices.IndexFunc(v.FindingList, func(f network.ViewFinding) bool { return f.Rule == network.RuleDuplicateEdge })
		Expect(i).NotTo(Equal(-1))
		Expect(v.FindingList[i].Evidence["connections"]).To(HaveLen(10))
		Expect(v.FindingList[i].Cut).To(Equal(map[string]int{"connections": 2}))
		Expect(r.Findings[i].Evidence["connections"]).To(HaveLen(12))
	})

	It("prints each entry with the check's own field names, beside the count by rule", func() {
		b, err := json.Marshal(troubled().view())
		Expect(err).NotTo(HaveOccurred())
		var out struct {
			FindingList []map[string]any `json:"findingList"`
		}
		Expect(json.Unmarshal(b, &out)).To(Succeed())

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
	const config = `version: 1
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
		lf, err := parse(config)
		Expect(err).NotTo(HaveOccurred())
		w := europe()
		cfg := lf.Settings(today)
		v := network.New(&w.s).View(cfg, network.ViewOptions{ExpiredSuppressions: lf.ExpiredSuppressions(today)})
		return v, network.New(&w.s).Check(cfg)
	}

	It("lists each suppression in force with what it matches, its reason, its last day and its findings", func() {
		v, _ := draw()

		Expect(v.Suppressions).To(Equal([]network.ViewSuppression{
			{Rule: "two-hubs", Matches: "where address.country=AT", Reason: "Vienna opens its second hub in spring", Until: "2027-03-31", Count: 10},
			{Rule: "two-hubs", Matches: "facility VIE-01", Reason: "flagship store", Until: "2027-01-15", Count: 0},
			{Rule: "two-hubs", Matches: "facility BER-11", Reason: "second hub at go-live", Until: "2026-12-10", Count: 1},
			{Rule: "dangling-ref", Matches: "facility BER-05", Reason: "an old reference", Until: "2027-01-15", Count: 0},
		}))
	})

	It("counts each finding for the first suppression that accepts it, so the counts add up to the suppressed", func() {
		v, r := draw()

		total := 0
		for _, s := range v.Suppressions {
			total += s.Count
		}
		Expect(total).To(Equal(v.Suppressed))
		Expect(v.Suppressed).To(Equal(len(r.Suppressed)))
		Expect(v.Suppressions[1].Count).To(BeZero(), "VIE-01's finding went to the where suppression above it")
	})

	It("lists the expired ones apart, suppressing nothing", func() {
		v, _ := draw()

		Expect(v.ExpiredSuppressions).To(Equal([]network.ViewSuppression{
			{Rule: "two-hubs", Matches: "facility BER-02", Reason: "was being moved", Until: "2026-11-01"},
		}))
	})

	It("carries the last day, not whether it is near: the view holds no clock", func() {
		v, _ := draw()

		b, err := json.Marshal(v.Suppressions[2])
		Expect(err).NotTo(HaveOccurred())
		Expect(string(b)).To(MatchJSON(`{"rule": "two-hubs", "matches": "facility BER-11",
			"reason": "second hub at go-live", "until": "2026-12-10", "count": 1}`))
	})

	It("spells a connection suppression from its own fields", func() {
		lf, err := parse(`version: 1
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
		v := network.New(&europe().s).View(lf.Settings(today), network.ViewOptions{})

		Expect(v.Suppressions).To(HaveLen(1))
		Expect(v.Suppressions[0].Matches).To(Equal("connections from role supplier to type MANAGED_FACILITY " +
			"facilities XD-01, XD-02 where customAttributes.kind=crossdock in categories bulky"))
	})

	It("leaves both lists out of the JSON when the config has no suppressions", func() {
		b, err := json.Marshal(europe().view())
		Expect(err).NotTo(HaveOccurred())
		var top map[string]json.RawMessage
		Expect(json.Unmarshal(b, &top)).To(Succeed())

		Expect(top).NotTo(HaveKey("suppressions"))
		Expect(top).NotTo(HaveKey("expiredSuppressions"))
	})
})
