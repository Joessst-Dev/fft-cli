package network_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// largeShape is the size of a synthetic network a report is drawn from. The
// defaults of [largeNetwork] are those of the network issue #432 was reported
// on: tens of thousands of suppliers, hundreds of stores in three peer groups,
// about thirty kinds of order.
type largeShape struct {
	suppliers, hubs, stores, profiles int
	// patterns is how many distinct exclusion patterns the suppliers' connections
	// fall into; the rest of the variety is each supplier's own excluded store.
	patterns int
}

var reportedShape = largeShape{suppliers: 20000, hubs: 5, stores: 400, profiles: 30, patterns: 40}

// largeNetwork builds the snapshot and config of a shape. It is deterministic:
// the same shape is the same bytes, which the byte-identity spec relies on.
//
// A fifth of the stores are restricted: every connection that serves them for
// every kind of order is gone, so for the first third of the kinds of order
// nothing reaches them and the report has to say why, for each of the many
// sources. Suppliers hold one to three connections each, drawn from a few dozen
// exclusion patterns, so that their sources fall into many different bundles.
func largeNetwork(sh largeShape) (*network.Snapshot, network.Config) {
	rng := rand.New(rand.NewPCG(432, 432))
	w := newWorld()
	countries := []string{"DE", "AT", "CH"}
	for h := 1; h <= sh.hubs; h++ {
		w.hub(fmt.Sprintf("HUB-%02d", h))
	}
	for i := 1; i <= sh.suppliers; i++ {
		w.supplier(fmt.Sprintf("SUP-%05d", i))
	}
	var restricted []string
	for i := 1; i <= sh.stores; i++ {
		label := fmt.Sprintf("ST-%04d", i)
		w.facility(label, network.TypeManaged, network.StatusOnline, countries[i%len(countries)])
		if i%5 == 0 {
			restricted = append(restricted, id(label))
		}
	}
	const restrictedGroup, northGroup = "G-restricted", "G-north"
	var north []string
	for i := 1; i <= sh.stores; i += 4 {
		north = append(north, id(fmt.Sprintf("ST-%04d", i)))
	}
	w.s.Groups = []network.Group{{ID: restrictedGroup, Members: restricted}, {ID: northGroup, Members: north}}
	storeLabel := func(i int) string { return fmt.Sprintf("ST-%04d", 1+i%sh.stores) }
	storeLabelID := func(i int) string { return id(storeLabel(i)) }

	kind := func(k int) string { return fmt.Sprintf("kind-%02d", k%sh.profiles) }
	// The first third of the kinds of order is barred from the restricted
	// stores' only remaining connections.
	barred := make([]string, 0, sh.profiles/3)
	for k := 0; k < sh.profiles/3; k++ {
		barred = append(barred, kind(k))
	}
	pattern := func(p int) []entry {
		switch p % 4 {
		case 0:
			return []entry{not(network.ContextTag, append([]string{kind(p), kind(p + 7)}, barred...)...)}
		case 1:
			return []entry{not(network.ContextTag, barred...), not(network.ContextCategory, "CAT-A")}
		case 2:
			return []entry{not(network.ContextTag, barred...), in(network.ContextTag, kind(p), kind(p+3), kind(p+9), kind(p+15))}
		}
		return []entry{not(network.ContextTag, barred...)}
	}

	for h := 1; h <= sh.hubs; h++ {
		t := network.Target{Type: network.TypeManaged, ExcludedGroups: []string{restrictedGroup}}
		w.edge(fmt.Sprintf("h%d", h), fmt.Sprintf("HUB-%02d", h), t)
	}
	for i := 1; i <= sh.suppliers; i++ {
		src := fmt.Sprintf("SUP-%05d", i)
		for c := 0; c <= rng.IntN(3); c++ {
			t := network.Target{Type: network.TypeManaged}
			if rng.IntN(20) == 0 {
				t.ExcludedFacilities = append(t.ExcludedFacilities, id(storeLabel(rng.IntN(1<<20))))
			}
			if rng.IntN(30) == 0 {
				t.ExcludedGroups = []string{northGroup}
			}
			ctx := pattern(rng.IntN(sh.patterns))
			// A few connections read the facility lists and the recipient, which
			// the facility, and not the order, decides.
			switch rng.IntN(25) {
			case 0:
				ctx = append(ctx, not(network.ContextFacilityGroup, northGroup))
			case 1:
				ctx = append(ctx, in(network.ContextFacility, storeLabelID(1), storeLabelID(2), storeLabelID(3), storeLabelID(sh.stores)))
			case 2:
				ctx = append(ctx, not(network.ContextTargetCountry, "FR"))
			}
			w.edge(fmt.Sprintf("s%d-%d", i, c), src, t, ctx...)
			if i%3 == 0 {
				w.s.Edges[len(w.s.Edges)-1].Transit = &network.Transit{Min: float64(1 + i%4), Max: float64(2 + i%6)}
			}
		}
	}

	// Some stores supply a neighbour, and one store its whole country.
	for i := 1; i <= sh.stores/10; i++ {
		t := network.Target{Type: network.TypeManaged, FacilityRef: id(storeLabel(i*7 + 3))}
		w.edge(fmt.Sprintf("n%d", i), storeLabel(i), t, pattern(i)...)
	}
	w.edge("n-all", storeLabel(1), network.Target{Type: network.TypeManaged})

	cfg := network.DefaultConfig()
	cfg.Hub = &network.Selector{Facilities: []string{"HUB-01", "HUB-02", "HUB-03", "HUB-04", "HUB-05"}[:sh.hubs]}
	for k := 0; k < sh.profiles; k++ {
		tags := []network.TagValue{{ID: "orderType", Value: kind(k)}}
		cats := []string{"CAT-A"}
		if k%3 == 0 {
			cats = []string{"CAT-A", "CAT-B"}
		}
		cfg.Declared = append(cfg.Declared, network.NewProfile(tags).With(cats, nil))
	}
	cfg.Expect = []network.Expectation{
		{Name: "stores-have-a-hub", For: network.ExpectFor{Role: "store"},
			ReachableFrom: &network.ExpectFrom{Role: "hub", AtLeast: 1}},
		{Name: "stores-have-two-hubs", For: network.ExpectFor{Role: "store", Where: map[string]string{"address.country": "AT"}},
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"HUB-01", "HUB-02"}, AtLeast: 2}},
	}
	return &w.s, cfg
}

func BenchmarkView(b *testing.B) {
	s, cfg := largeNetwork(reportedShape)
	n := network.New(s)
	b.ResetTimer()
	for b.Loop() {
		n.View(cfg, network.ViewOptions{FFTVersion: "0.0.0"})
	}
}

func BenchmarkCheck(b *testing.B) {
	s, cfg := largeNetwork(reportedShape)
	n := network.New(s)
	b.ResetTimer()
	for b.Loop() {
		n.Check(cfg)
	}
}
