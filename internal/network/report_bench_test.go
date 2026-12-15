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
func largeNetwork(dimensions largeShape) (*network.Snapshot, network.Config) {
	builder := &reportBenchSpecBuilder{dimensions: dimensions, rng: rand.New(rand.NewPCG(432, 432)), fixture: newWorld()}
	builder.facilities()
	// The first third of the kinds of order is barred from the restricted
	// stores' only remaining connections.
	builder.barred = make([]string, 0, dimensions.profiles/3)
	for number := 0; number < dimensions.profiles/3; number++ {
		builder.barred = append(builder.barred, builder.kind(number))
	}
	builder.connections()
	return &builder.fixture.s, builder.config()
}

const reportBenchSpecRestrictedGroup, reportBenchSpecNorthGroup = "G-restricted", "G-north"

// reportBenchSpecBuilder is what [largeNetwork] draws a shape's network with.
// Its random source is drawn from in one fixed order, so the order of the calls
// that use it is part of the network.
type reportBenchSpecBuilder struct {
	dimensions largeShape
	rng        *rand.Rand
	fixture    *world
	barred     []string
}

func (builder *reportBenchSpecBuilder) facilities() {
	dimensions, fixture := builder.dimensions, builder.fixture
	countries := []string{"DE", "AT", "CH"}
	for hub := 1; hub <= dimensions.hubs; hub++ {
		fixture.hub(fmt.Sprintf("HUB-%02d", hub))
	}
	for i := 1; i <= dimensions.suppliers; i++ {
		fixture.supplier(fmt.Sprintf("SUP-%05d", i))
	}
	var restricted []string
	for i := 1; i <= dimensions.stores; i++ {
		label := fmt.Sprintf("ST-%04d", i)
		fixture.facility(label, network.TypeManaged, network.StatusOnline, countries[i%len(countries)])
		if i%5 == 0 {
			restricted = append(restricted, id(label))
		}
	}
	var north []string
	for i := 1; i <= dimensions.stores; i += 4 {
		north = append(north, id(fmt.Sprintf("ST-%04d", i)))
	}
	fixture.s.Groups = []network.Group{{ID: reportBenchSpecRestrictedGroup, Members: restricted}, {ID: reportBenchSpecNorthGroup, Members: north}}
}

func (builder *reportBenchSpecBuilder) storeLabel(i int) string {
	return fmt.Sprintf("ST-%04d", 1+i%builder.dimensions.stores)
}

func (builder *reportBenchSpecBuilder) storeLabelID(i int) string { return id(builder.storeLabel(i)) }

func (builder *reportBenchSpecBuilder) kind(number int) string {
	return fmt.Sprintf("kind-%02d", number%builder.dimensions.profiles)
}

func (builder *reportBenchSpecBuilder) pattern(number int) []entry {
	barred := builder.barred
	switch number % 4 {
	case 0:
		return []entry{not(network.ContextTag, append([]string{builder.kind(number), builder.kind(number + 7)}, barred...)...)}
	case 1:
		return []entry{not(network.ContextTag, barred...), not(network.ContextCategory, "CAT-A")}
	case 2:
		return []entry{not(network.ContextTag, barred...), in(network.ContextTag, builder.kind(number), builder.kind(number+3), builder.kind(number+9), builder.kind(number+15))}
	}
	return []entry{not(network.ContextTag, barred...)}
}

func (builder *reportBenchSpecBuilder) connections() {
	dimensions, fixture := builder.dimensions, builder.fixture
	for hub := 1; hub <= dimensions.hubs; hub++ {
		target := network.Target{Type: network.TypeManaged, ExcludedGroups: []string{reportBenchSpecRestrictedGroup}}
		fixture.edge(fmt.Sprintf("h%d", hub), fmt.Sprintf("HUB-%02d", hub), target)
	}
	for i := 1; i <= dimensions.suppliers; i++ {
		builder.supplierConnections(i)
	}

	// Some stores supply a neighbour, and one store its whole country.
	for i := 1; i <= dimensions.stores/10; i++ {
		target := network.Target{Type: network.TypeManaged, FacilityRef: id(builder.storeLabel(i*7 + 3))}
		fixture.edge(fmt.Sprintf("n%d", i), builder.storeLabel(i), target, builder.pattern(i)...)
	}
	fixture.edge("n-all", builder.storeLabel(1), network.Target{Type: network.TypeManaged})
}

func (builder *reportBenchSpecBuilder) supplierConnections(i int) {
	fixture := builder.fixture
	supplier := fmt.Sprintf("SUP-%05d", i)
	// The bound is drawn again on every pass, as the network has always been drawn.
	for connection := 0; connection <= builder.rng.IntN(3); connection++ {
		target := builder.supplierTarget()
		contextEntries := builder.supplierContext()
		fixture.edge(fmt.Sprintf("s%d-%d", i, connection), supplier, target, contextEntries...)
		if i%3 == 0 {
			fixture.s.Edges[len(fixture.s.Edges)-1].Transit = &network.Transit{Min: float64(1 + i%4), Max: float64(2 + i%6)}
		}
	}
}

func (builder *reportBenchSpecBuilder) supplierTarget() network.Target {
	target := network.Target{Type: network.TypeManaged}
	if builder.rng.IntN(20) == 0 {
		target.ExcludedFacilities = append(target.ExcludedFacilities, id(builder.storeLabel(builder.rng.IntN(1<<20))))
	}
	if builder.rng.IntN(30) == 0 {
		target.ExcludedGroups = []string{reportBenchSpecNorthGroup}
	}
	return target
}

func (builder *reportBenchSpecBuilder) supplierContext() []entry {
	contextEntries := builder.pattern(builder.rng.IntN(builder.dimensions.patterns))
	// A few connections read the facility lists and the recipient, which
	// the facility, and not the order, decides.
	switch builder.rng.IntN(25) {
	case 0:
		contextEntries = append(contextEntries, not(network.ContextFacilityGroup, reportBenchSpecNorthGroup))
	case 1:
		contextEntries = append(contextEntries, in(network.ContextFacility, builder.storeLabelID(1), builder.storeLabelID(2), builder.storeLabelID(3), builder.storeLabelID(builder.dimensions.stores)))
	case 2:
		contextEntries = append(contextEntries, not(network.ContextTargetCountry, "FR"))
	}
	return contextEntries
}

func (builder *reportBenchSpecBuilder) config() network.Config {
	dimensions := builder.dimensions
	config := network.DefaultConfig()
	config.Hub = &network.Selector{Facilities: []string{"HUB-01", "HUB-02", "HUB-03", "HUB-04", "HUB-05"}[:dimensions.hubs]}
	for number := 0; number < dimensions.profiles; number++ {
		tags := []network.TagValue{{ID: "orderType", Value: builder.kind(number)}}
		cats := []string{"CAT-A"}
		if number%3 == 0 {
			cats = []string{"CAT-A", "CAT-B"}
		}
		config.Declared = append(config.Declared, network.NewProfile(tags).With(cats, nil))
	}
	config.Expect = []network.Expectation{
		{Name: "stores-have-a-hub", For: network.ExpectFor{Role: "store"},
			ReachableFrom: &network.ExpectFrom{Role: "hub", AtLeast: 1}},
		{Name: "stores-have-two-hubs", For: network.ExpectFor{Role: "store", Where: map[string]string{"address.country": "AT"}},
			ReachableFrom: &network.ExpectFrom{Facilities: []string{"HUB-01", "HUB-02"}, AtLeast: 2}},
	}
	return config
}

func BenchmarkView(b *testing.B) {
	captured, config := largeNetwork(reportedShape)
	graph := network.New(captured)
	b.ResetTimer()
	for b.Loop() {
		graph.View(config, network.ViewOptions{FFTVersion: "0.0.0"})
	}
}

func BenchmarkCheck(b *testing.B) {
	captured, config := largeNetwork(reportedShape)
	graph := network.New(captured)
	b.ResetTimer()
	for b.Loop() {
		graph.Check(config)
	}
}
