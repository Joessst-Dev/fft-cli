package network

import (
	"cmp"
	"encoding/binary"
	"slices"
	"strconv"
	"strings"
)

// bundleKinds is the order a facility's bundles list the kinds of source in.
var bundleKinds = [...]Kind{KindHub, KindSupplier, KindStore}

// edgeBase is the edge classes that differ only in what their targets exclude:
// the same target and context. Whether a connection leads to a facility for an
// order profile is settled by the base alone unless the connection's target
// excludes that facility, which few classes do of any one facility. So a base
// holds the aggregate of all its classes, and a facility only walks the classes
// of the bases one of them excludes it from.
type edgeBase struct {
	// ctx indexes classIndex.ctxs.
	ctx int
	// byKind aggregates every connection of every class of the base.
	byKind  [3]*classKind
	classes []*edgeClass
	// whole is the base as one class, with the aggregate of them all.
	whole []*edgeClass
}

// ctxInfo is one distinct context, shared by every base that has it.
type ctxInfo struct {
	entries []ContextEntry
	// readsFacility says an entry holds a list of facilities, which is what makes
	// the verdict depend on the facility and not only on the order's profile.
	readsFacility bool
}

// verdict is what a connection does for one facility and one profile, as a
// bundle states it.
type verdict struct{ result, reason string }

func verdictOf(r Reason) verdict {
	result := ResultExcluded
	switch {
	case r.Conditional:
		result = ResultConditional
	case r.Applies:
		result = ResultApplies
	}
	return verdict{result, BundleReason(r.Why)}
}

// classIndex is a network's connections as edge classes, arranged to answer
// "what leads to this facility, for this kind of order" in the work of the
// contexts and exclusions that matter to it, not of every class in the network.
//
// It is built once for a view and only read afterwards, so a view can ask it
// about many facilities at once.
type classIndex struct {
	n        *Network
	profiles []Profile
	ctxs     []ctxInfo
	// wild are the bases that target every facility of a type, by type, and
	// byRef the ones that name one facility, by its index.
	wild  map[string][]*edgeBase
	byRef map[int][]*edgeBase
	// byFacility and byGroup are the classes that exclude a facility, by the
	// facility's index, and the ones that exclude a group, by its id.
	byFacility map[int][]*edgeClass
	byGroup    map[string][]*edgeClass
	// fixed[k][c] is the verdict of context c for profile k, for the contexts
	// that do not read a facility list; it is worked out once for the whole view.
	fixed [][]verdict
	// rank[i] is where the facility at i comes in the facilities' labels, ties
	// sharing a rank: what a view compares instead of the labels themselves.
	rank []int
}

// edgeClasses groups the connections into edge classes (and those into bases)
// and indexes them for profiles, which are the kinds of order a bundle is asked
// about by index.
func (n *Network) edgeClasses(roles Roles, profiles []Profile) *classIndex {
	ix := &classIndex{
		n: n, profiles: profiles,
		wild: map[string][]*edgeBase{}, byRef: map[int][]*edgeBase{},
		byFacility: map[int][]*edgeClass{}, byGroup: map[string][]*edgeClass{},
	}
	size := len(n.snap.Facilities)
	classes := map[string]*edgeClass{}
	bases := map[string]*edgeBase{}
	ctxIDs := map[string]int{}
	for k := range n.snap.Edges {
		e := &n.snap.Edges[k]
		var ctxKey strings.Builder
		for _, c := range e.Context {
			ctxKey.WriteString(c.Type + " " + c.Operator + " " + strconv.Itoa(c.Values) + "\x00")
		}
		baseKey := e.Target.Type + "\x00" + e.Target.FacilityRef + "\x00" + ctxKey.String()
		var classKey strings.Builder
		classKey.WriteString(baseKey + "\x01")
		for _, ref := range e.Target.ExcludedFacilities {
			classKey.WriteString(ref + "\x00")
		}
		classKey.WriteString("\x01")
		for _, g := range e.Target.ExcludedGroups {
			classKey.WriteString(g + "\x00")
		}

		b, ok := bases[baseKey]
		if !ok {
			ctx, ok := ctxIDs[ctxKey.String()]
			if !ok {
				ctx = len(ix.ctxs)
				ctxIDs[ctxKey.String()] = ctx
				info := ctxInfo{entries: e.Context}
				for _, c := range e.Context {
					info.readsFacility = info.readsFacility || c.Type == ContextFacility || c.Type == ContextFacilityGroup
				}
				ix.ctxs = append(ix.ctxs, info)
			}
			b = &edgeBase{ctx: ctx}
			bases[baseKey] = b
			switch ref := e.Target.FacilityRef; {
			case e.Target.Type == TypeCustomer:
			case ref == "":
				ix.wild[e.Target.Type] = append(ix.wild[e.Target.Type], b)
			default:
				if j, ok := n.refs[ref]; ok {
					ix.byRef[j] = append(ix.byRef[j], b)
				}
			}
		}
		c, ok := classes[classKey.String()]
		if !ok {
			c = &edgeClass{rep: Edge{Target: e.Target, Context: e.Context}, base: b}
			classes[classKey.String()] = c
			b.classes = append(b.classes, c)
			if e.Target.Type != TypeCustomer {
				for _, ref := range e.Target.ExcludedFacilities {
					if j, ok := n.refs[ref]; ok {
						ix.byFacility[j] = append(ix.byFacility[j], c)
					}
				}
				for _, g := range e.Target.ExcludedGroups {
					ix.byGroup[g] = append(ix.byGroup[g], c)
				}
			}
		}

		src, ok := n.refs[e.Source]
		if !ok {
			continue
		}
		kind, ok := roles.kind(src)
		if !ok {
			continue
		}
		for _, byKind := range []*[3]*classKind{&c.byKind, &b.byKind} {
			g := byKind[kindIndex[kind]]
			if g == nil {
				g = &classKind{perSource: map[int]int{}}
				byKind[kindIndex[kind]] = g
			}
			g.add(src, e.Transit)
		}
	}

	for _, b := range bases {
		b.whole = []*edgeClass{{byKind: b.byKind}}
	}
	finish := func(byKind [3]*classKind) {
		for _, g := range byKind {
			if g == nil {
				continue
			}
			slices.Sort(g.members)
			g.counts = make([]int, len(g.members))
			for j, src := range g.members {
				g.counts[j] = g.perSource[src]
			}
			g.perSource = nil
			if len(g.members) > (size+63)/64 {
				g.sources = NewBitset(size)
				for _, src := range g.members {
					g.sources.Set(src)
				}
			}
		}
	}
	for _, b := range bases {
		finish(b.byKind)
	}
	for _, c := range classes {
		finish(c.byKind)
	}
	byLabel := make([]int, size)
	for i := range byLabel {
		byLabel[i] = i
	}
	slices.SortStableFunc(byLabel, func(a, b int) int { return strings.Compare(n.Facility(a).Label(), n.Facility(b).Label()) })
	ix.rank = make([]int, size)
	for j, i := range byLabel {
		if j > 0 && n.Facility(i).Label() == n.Facility(byLabel[j-1]).Label() {
			ix.rank[i] = ix.rank[byLabel[j-1]]
		} else {
			ix.rank[i] = j
		}
	}
	ix.fixed = make([][]verdict, len(profiles))
	for k, p := range profiles {
		ix.fixed[k] = make([]verdict, len(ix.ctxs))
		for c, info := range ix.ctxs {
			if !info.readsFacility {
				ix.fixed[k][c] = verdictOf(n.explainContext(info.entries, 0, p))
			}
		}
	}
	return ix
}

// kindIndex is a kind's place in [bundleKinds], and in an edge class's byKind.
var kindIndex = map[Kind]int{KindHub: 0, KindSupplier: 1, KindStore: 2}

// own is how many of the members are connections from src.
func (g *classKind) own(src int) int {
	if j, ok := slices.BinarySearch(g.members, src); ok {
		return g.counts[j]
	}
	return 0
}

// add folds one connection from src into the aggregate.
func (g *classKind) add(src int, t *Transit) {
	g.count++
	if g.perSource[src] == 0 {
		g.members = append(g.members, src)
	}
	g.perSource[src]++
	if t != nil {
		g.minTransit.add(t.Min, src, lower)
		g.maxTransit.add(t.Max, src, higher)
	}
}

// bundleAcc is the bundle being counted for one kind of source and verdict.
type bundleAcc struct {
	bundle  Bundle
	sources Bitset
	// shared says sources is a class's own set, to be copied before it is changed.
	shared bool
}

// merge folds the connections of g into the bundle, leaving out the ones the
// facility at i sources itself, which ReachTo skips too.
func (a *bundleAcc) merge(g *classKind, i, size int) {
	a.bundle.Count += g.count - g.own(i)
	switch {
	case g.sources != nil && a.sources == nil:
		a.sources, a.shared = g.sources, true
	case g.sources != nil:
		a.own(size)
		a.sources.Or(g.sources)
	default:
		a.own(size)
		for _, src := range g.members {
			a.sources.Set(src)
		}
	}
	if lo, ok := g.minTransit.without(i); ok {
		hi, _ := g.maxTransit.without(i)
		if a.bundle.Transit == nil {
			a.bundle.Transit = &Transit{Min: lo, Max: hi}
		} else {
			a.bundle.Transit.Min = min(a.bundle.Transit.Min, lo)
			a.bundle.Transit.Max = max(a.bundle.Transit.Max, hi)
		}
	}
}

// own makes sources the bundle's to change.
func (a *bundleAcc) own(size int) {
	switch {
	case a.sources == nil:
		a.sources = NewBitset(size)
	case a.shared:
		a.sources, a.shared = a.sources.Clone(), false
	}
}

var (
	bundleResultRank = map[string]int{ResultApplies: 0, ResultConditional: 1, ResultExcluded: 2}
	bundleKindRank   = map[Kind]int{KindHub: 0, KindSupplier: 1, KindStore: 2}
)

// facilityBundles is the bundles of one facility, for each kind of order. What
// leads to a facility depends on the kind of order only through the verdicts of
// the contexts it meets, and most kinds of order meet the same ones, so the
// bundles are worked out once for each distinct run of verdicts.
//
// It is the work of one goroutine: it holds no lock.
type facilityBundles struct {
	ix *classIndex
	i  int
	// bases are the bases that can lead to the facility: the ones that target
	// its type and the ones that name it.
	bases []*edgeBase
	// excluded are the classes whose targets exclude the facility, and touched
	// the bases they are in; nil when there are none.
	excluded map[*edgeClass]bool
	touched  map[*edgeBase]bool
	// ids numbers the verdicts met so far, to spell a run of them as a key.
	ids  map[verdict]int
	done map[string]bundleResult
}

// bundleResult is bundles and the full source sets of each.
type bundleResult struct {
	bundles []Bundle
	sources []Bitset
}

// forFacility is the bundles of the facility at i.
func (ix *classIndex) forFacility(i int) *facilityBundles {
	n := ix.n
	fb := &facilityBundles{ix: ix, i: i, ids: map[verdict]int{}, done: map[string]bundleResult{}}
	fb.bases = slices.Concat(ix.wild[n.Facility(i).Type], ix.byRef[i])

	exclude := func(cs []*edgeClass) {
		if fb.excluded == nil {
			fb.excluded, fb.touched = map[*edgeClass]bool{}, map[*edgeBase]bool{}
		}
		for _, c := range cs {
			fb.excluded[c] = true
			fb.touched[c.base] = true
		}
	}
	exclude(ix.byFacility[i])
	for g, cs := range ix.byGroup {
		if n.groups[g].Has(i) {
			exclude(cs)
		}
	}
	return fb
}

// classesOf is the classes a facility walks for b: the base as one, with the
// aggregate of them all, unless one of them excludes the facility.
func classesOf(b *edgeBase, touched bool) []*edgeClass {
	if touched {
		return b.classes
	}
	return b.whole
}

// bundlesTo is ReachTo for the facility and the k-th profile, counted into
// bundles, in ReachTo's order: what applies first, hubs before suppliers before
// stores, then the largest bundle.
//
// It merges each matching class's aggregate instead of walking its members, and
// the aggregate of a whole base where no class of it excludes the facility, so
// the work is the network's distinct contexts, not its connections: a report
// explains hundreds of facilities for several kinds of order.
func (fb *facilityBundles) bundlesTo(k int) []Bundle {
	bundles, _ := fb.bundleSources(k)
	return bundles
}

// bundleSources is bundlesTo, with each bundle's sources in full: sources[j] is
// every source of bundles[j], which Bundle.Sources names only the first of. The
// sets and the slices are shared with other kinds of order that have the same
// bundles, which a caller must not change.
func (fb *facilityBundles) bundleSources(k int) (bundles []Bundle, sources []Bitset) {
	ix, i := fb.ix, fb.i
	n := ix.n

	// What each base does for this kind of order, which is all that tells it
	// from another's.
	verdicts := make([]verdict, len(fb.bases))
	var key []byte
	var readsFacility map[int]verdict
	for j, b := range fb.bases {
		info := ix.ctxs[b.ctx]
		switch {
		case !info.readsFacility:
			verdicts[j] = ix.fixed[k][b.ctx]
		default:
			v, ok := readsFacility[b.ctx]
			if !ok {
				if readsFacility == nil {
					readsFacility = map[int]verdict{}
				}
				v = verdictOf(n.explainContext(info.entries, i, ix.profiles[k]))
				readsFacility[b.ctx] = v
			}
			verdicts[j] = v
		}
		id, ok := fb.ids[verdicts[j]]
		if !ok {
			id = len(fb.ids)
			fb.ids[verdicts[j]] = id
		}
		key = binary.AppendUvarint(key, uint64(id))
	}
	if got, ok := fb.done[string(key)]; ok {
		return got.bundles, got.sources
	}

	type bundleKey struct {
		kind Kind
		verdict
	}
	byKey := map[bundleKey]*bundleAcc{}
	var out []*bundleAcc
	// acc is the bundle for a kind of source and a verdict, started on first use.
	acc := func(kind int, v verdict) *bundleAcc {
		bk := bundleKey{bundleKinds[kind], v}
		a, ok := byKey[bk]
		if !ok {
			a = &bundleAcc{bundle: Bundle{Kind: bk.kind, Result: v.result, Reason: v.reason}}
			byKey[bk] = a
			out = append(out, a)
		}
		return a
	}
	size := len(n.snap.Facilities)
	for j, b := range fb.bases {
		// A class's connections do the base's verdict, unless it excludes the
		// facility: so the bundle of each kind is looked up once per base.
		var base [3]*bundleAcc
		for _, c := range classesOf(b, fb.touched[b]) {
			v := verdicts[j]
			if fb.excluded[c] {
				v = verdictOf(n.Explain(&c.rep, i, ix.profiles[k]))
			}
			for kind, g := range c.byKind {
				if g == nil || g.count-g.own(i) == 0 {
					continue
				}
				a := base[kind]
				if v != verdicts[j] || a == nil {
					a = acc(kind, v)
					if v == verdicts[j] {
						base[kind] = a
					}
				}
				a.merge(g, i, size)
			}
		}
	}

	slices.SortFunc(out, func(a, b *bundleAcc) int {
		return cmp.Or(cmp.Compare(bundleResultRank[a.bundle.Result], bundleResultRank[b.bundle.Result]),
			cmp.Compare(bundleKindRank[a.bundle.Kind], bundleKindRank[b.bundle.Kind]),
			cmp.Compare(b.bundle.Count, a.bundle.Count), strings.Compare(a.bundle.Reason, b.bundle.Reason))
	})
	bundles = make([]Bundle, len(out))
	sources = make([]Bitset, len(out))
	for j, a := range out {
		// The facility sources none of its own connections into itself.
		if a.sources.Has(i) {
			if a.shared {
				a.sources = a.sources.Clone()
			}
			a.sources[i/64] &^= 1 << (uint(i) % 64)
		}
		b := a.bundle
		b.SourceCount = a.sources.Count()
		b.Sources = make([]string, 0, min(b.SourceCount, MaxBundleSources))
		for _, src := range a.sources.First(MaxBundleSources) {
			b.Sources = append(b.Sources, n.Facility(src).Label())
		}
		slices.Sort(b.Sources)
		bundles[j] = b
		sources[j] = a.sources
	}
	fb.done[string(key)] = bundleResult{bundles, sources}
	return bundles, sources
}
