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

func verdictOf(reason Reason) verdict {
	result := ResultExcluded
	switch {
	case reason.Conditional:
		result = ResultConditional
	case reason.Applies:
		result = ResultApplies
	}
	return verdict{result, BundleReason(reason.Why)}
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
	index := &classIndex{
		n: n, profiles: profiles,
		wild: map[string][]*edgeBase{}, byRef: map[int][]*edgeBase{},
		byFacility: map[int][]*edgeClass{}, byGroup: map[string][]*edgeClass{},
	}
	size := len(n.snap.Facilities)
	classes := map[string]*edgeClass{}
	bases := map[string]*edgeBase{}
	contextIDs := map[string]int{}
	for edgeIndex := range n.snap.Edges {
		edge := &n.snap.Edges[edgeIndex]
		keys := keysOfEdge(edge)
		base, ok := bases[keys.base]
		if !ok {
			base = index.addBase(edge, index.contextID(contextIDs, keys.context, edge.Context))
			bases[keys.base] = base
		}
		class, ok := classes[keys.class]
		if !ok {
			class = index.addClass(edge, base)
			classes[keys.class] = class
		}

		source, ok := n.refs[edge.Source]
		if !ok {
			continue
		}
		kind, ok := roles.kind(source)
		if !ok {
			continue
		}
		for _, byKind := range []*[3]*classKind{&class.byKind, &base.byKind} {
			addToKind(byKind, kind, source, edge.Transit)
		}
	}

	for _, base := range bases {
		base.whole = []*edgeClass{{byKind: base.byKind}}
	}
	for _, base := range bases {
		finishKinds(base.byKind, size)
	}
	for _, class := range classes {
		finishKinds(class.byKind, size)
	}
	index.rank = n.labelRanks(size)
	index.fixed = make([][]verdict, len(profiles))
	for profileIndex, profile := range profiles {
		index.fixed[profileIndex] = n.fixedVerdicts(index.ctxs, profile)
	}
	return index
}

// edgeKeys are the keys an edge's context, base and class are known by: what
// connections that share one have in common.
type edgeKeys struct {
	context string
	base    string
	class   string
}

// keysOfEdge is the keys edge is known by.
func keysOfEdge(edge *Edge) edgeKeys {
	var entries strings.Builder
	for _, entry := range edge.Context {
		entries.WriteString(entry.Type + " " + entry.Operator + " " + strconv.Itoa(entry.Values) + "\x00")
	}
	baseKey := edge.Target.Type + "\x00" + edge.Target.FacilityRef + "\x00" + entries.String()
	var class strings.Builder
	class.WriteString(baseKey + "\x01")
	for _, ref := range edge.Target.ExcludedFacilities {
		class.WriteString(ref + "\x00")
	}
	class.WriteString("\x01")
	for _, group := range edge.Target.ExcludedGroups {
		class.WriteString(group + "\x00")
	}
	return edgeKeys{context: entries.String(), base: baseKey, class: class.String()}
}

// contextID is the index in ctxs of the context known by key, whose entries
// are entries, added on first sight; contextIDs holds the ones seen.
func (ix *classIndex) contextID(contextIDs map[string]int, key string, entries []ContextEntry) int {
	contextIndex, ok := contextIDs[key]
	if ok {
		return contextIndex
	}
	contextIndex = len(ix.ctxs)
	contextIDs[key] = contextIndex
	info := ctxInfo{entries: entries}
	for _, entry := range entries {
		info.readsFacility = info.readsFacility || entry.Type == ContextFacility || entry.Type == ContextFacilityGroup
	}
	ix.ctxs = append(ix.ctxs, info)
	return contextIndex
}

// addBase is a new base of edge's, with the context at contextIndex, indexed
// by what it targets.
func (ix *classIndex) addBase(edge *Edge, contextIndex int) *edgeBase {
	base := &edgeBase{ctx: contextIndex}
	switch ref := edge.Target.FacilityRef; {
	case edge.Target.Type == TypeCustomer:
	case ref == "":
		ix.wild[edge.Target.Type] = append(ix.wild[edge.Target.Type], base)
	default:
		if j, ok := ix.n.refs[ref]; ok {
			ix.byRef[j] = append(ix.byRef[j], base)
		}
	}
	return base
}

// addClass is a new class of edge's in base, indexed by what it excludes.
func (ix *classIndex) addClass(edge *Edge, base *edgeBase) *edgeClass {
	class := &edgeClass{rep: Edge{Target: edge.Target, Context: edge.Context}, base: base}
	base.classes = append(base.classes, class)
	if edge.Target.Type == TypeCustomer {
		return class
	}
	for _, ref := range edge.Target.ExcludedFacilities {
		if j, ok := ix.n.refs[ref]; ok {
			ix.byFacility[j] = append(ix.byFacility[j], class)
		}
	}
	for _, group := range edge.Target.ExcludedGroups {
		ix.byGroup[group] = append(ix.byGroup[group], class)
	}
	return class
}

// addToKind folds one connection from source, a facility of kind, into the
// aggregate byKind holds for that kind.
func addToKind(byKind *[3]*classKind, kind Kind, source int, transit *Transit) {
	aggregate := byKind[kindIndex[kind]]
	if aggregate == nil {
		aggregate = &classKind{perSource: map[int]int{}}
		byKind[kindIndex[kind]] = aggregate
	}
	aggregate.add(source, transit)
}

// finishKinds finishes each aggregate of byKind once every connection is in,
// size being the network's facility count.
func finishKinds(byKind [3]*classKind, size int) {
	for _, aggregate := range byKind {
		if aggregate != nil {
			aggregate.finish(size)
		}
	}
}

// finish sorts the members, turns perSource into counts, and holds the
// members as a set too when there are enough of them.
func (g *classKind) finish(size int) {
	slices.Sort(g.members)
	g.counts = make([]int, len(g.members))
	for j, member := range g.members {
		g.counts[j] = g.perSource[member]
	}
	g.perSource = nil
	if len(g.members) <= (size+63)/64 {
		return
	}
	g.sources = NewBitset(size)
	for _, member := range g.members {
		g.sources.Set(member)
	}
}

// labelRanks is classIndex.rank, for a network of size facilities.
func (n *Network) labelRanks(size int) []int {
	byLabel := make([]int, size)
	for i := range byLabel {
		byLabel[i] = i
	}
	slices.SortStableFunc(byLabel, func(left, right int) int { return strings.Compare(n.Facility(left).Label(), n.Facility(right).Label()) })
	rank := make([]int, size)
	for j, i := range byLabel {
		if j > 0 && n.Facility(i).Label() == n.Facility(byLabel[j-1]).Label() {
			rank[i] = rank[byLabel[j-1]]
		} else {
			rank[i] = j
		}
	}
	return rank
}

// fixedVerdicts is the verdict for profile of each of ctxs that does not read
// a facility list, and the zero verdict for the ones that do.
func (n *Network) fixedVerdicts(ctxs []ctxInfo, profile Profile) []verdict {
	fixed := make([]verdict, len(ctxs))
	for contextIndex, info := range ctxs {
		if !info.readsFacility {
			fixed[contextIndex] = verdictOf(n.explainContext(info.entries, 0, profile))
		}
	}
	return fixed
}

// kindIndex is a kind's place in [bundleKinds], and in an edge class's byKind.
var kindIndex = map[Kind]int{KindHub: 0, KindSupplier: 1, KindStore: 2}

// own is how many of the members are connections from source.
func (g *classKind) own(source int) int {
	if j, ok := slices.BinarySearch(g.members, source); ok {
		return g.counts[j]
	}
	return 0
}

// add folds one connection from source into the aggregate.
func (g *classKind) add(source int, transit *Transit) {
	g.count++
	if g.perSource[source] == 0 {
		g.members = append(g.members, source)
	}
	g.perSource[source]++
	if transit != nil {
		g.minTransit.add(transit.Min, source, lower)
		g.maxTransit.add(transit.Max, source, higher)
	}
}

// bundleAcc is the bundle being counted for one kind of source and verdict.
type bundleAcc struct {
	bundle  Bundle
	sources Bitset
	// shared says sources is a class's own set, to be copied before it is changed.
	shared bool
}

// merge folds the connections of aggregate into the bundle, leaving out the
// ones the facility at i sources itself, which ReachTo skips too.
func (a *bundleAcc) merge(aggregate *classKind, i, size int) {
	a.bundle.Count += aggregate.count - aggregate.own(i)
	switch {
	case aggregate.sources != nil && a.sources == nil:
		a.sources, a.shared = aggregate.sources, true
	case aggregate.sources != nil:
		a.own(size)
		a.sources.Or(aggregate.sources)
	default:
		a.own(size)
		for _, member := range aggregate.members {
			a.sources.Set(member)
		}
	}
	if shortest, ok := aggregate.minTransit.without(i); ok {
		longest, _ := aggregate.maxTransit.without(i)
		if a.bundle.Transit == nil {
			a.bundle.Transit = &Transit{Min: shortest, Max: longest}
		} else {
			a.bundle.Transit.Min = min(a.bundle.Transit.Min, shortest)
			a.bundle.Transit.Max = max(a.bundle.Transit.Max, longest)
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
	network := ix.n
	bundles := &facilityBundles{ix: ix, i: i, ids: map[verdict]int{}, done: map[string]bundleResult{}}
	bundles.bases = slices.Concat(ix.wild[network.Facility(i).Type], ix.byRef[i])

	exclude := func(classes []*edgeClass) {
		if bundles.excluded == nil {
			bundles.excluded, bundles.touched = map[*edgeClass]bool{}, map[*edgeBase]bool{}
		}
		for _, class := range classes {
			bundles.excluded[class] = true
			bundles.touched[class.base] = true
		}
	}
	exclude(ix.byFacility[i])
	for group, classes := range ix.byGroup {
		if network.groups[group].Has(i) {
			exclude(classes)
		}
	}
	return bundles
}

// classesOf is the classes a facility walks for base: the base as one, with the
// aggregate of them all, unless one of them excludes the facility.
func classesOf(base *edgeBase, touched bool) []*edgeClass {
	if touched {
		return base.classes
	}
	return base.whole
}

// bundlesTo is ReachTo for the facility and the profile at profileIndex,
// counted into bundles, in ReachTo's order: what applies first, hubs before
// suppliers before stores, then the largest bundle.
//
// It merges each matching class's aggregate instead of walking its members, and
// the aggregate of a whole base where no class of it excludes the facility, so
// the work is the network's distinct contexts, not its connections: a report
// explains hundreds of facilities for several kinds of order.
func (fb *facilityBundles) bundlesTo(profileIndex int) []Bundle {
	bundles, _ := fb.bundleSources(profileIndex)
	return bundles
}

// bundleSources is bundlesTo, with each bundle's sources in full: sources[j] is
// every source of bundles[j], which Bundle.Sources names only the first of. The
// sets and the slices are shared with other kinds of order that have the same
// bundles, which a caller must not change.
func (fb *facilityBundles) bundleSources(profileIndex int) (bundles []Bundle, sources []Bitset) {
	network := fb.ix.n

	// What each base does for this kind of order, which is all that tells it
	// from another's.
	verdicts := make([]verdict, len(fb.bases))
	var key []byte
	var readsFacility map[int]verdict
	for j, base := range fb.bases {
		verdicts[j], readsFacility = fb.baseVerdict(base, profileIndex, readsFacility)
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

	byKey := map[bundleKey]*bundleAcc{}
	// Room for the usual few bundles, on the stack: acc reaches mergeKinds as a
	// func value and cannot be inlined there, so an append that starts from nil
	// would put the first backing array on the heap on every call.
	out := make([]*bundleAcc, 0, 4)
	// acc is the bundle for a kind of source and a verdict, started on first use.
	acc := func(kind int, outcome verdict) *bundleAcc {
		accKey := bundleKey{bundleKinds[kind], outcome}
		accumulator, ok := byKey[accKey]
		if !ok {
			accumulator = &bundleAcc{bundle: Bundle{Kind: accKey.kind, Result: outcome.result, Reason: outcome.reason}}
			byKey[accKey] = accumulator
			out = append(out, accumulator)
		}
		return accumulator
	}
	size := len(network.snap.Facilities)
	for j, base := range fb.bases {
		fb.mergeBase(acc, base, verdicts[j], profileIndex, size)
	}

	slices.SortFunc(out, func(left, right *bundleAcc) int {
		return cmp.Or(cmp.Compare(bundleResultRank[left.bundle.Result], bundleResultRank[right.bundle.Result]),
			cmp.Compare(bundleKindRank[left.bundle.Kind], bundleKindRank[right.bundle.Kind]),
			cmp.Compare(right.bundle.Count, left.bundle.Count), strings.Compare(left.bundle.Reason, right.bundle.Reason))
	})
	bundles = make([]Bundle, len(out))
	sources = make([]Bitset, len(out))
	for j, accumulator := range out {
		bundles[j], sources[j] = network.finishBundle(accumulator, fb.i)
	}
	fb.done[string(key)] = bundleResult{bundles, sources}
	return bundles, sources
}

// baseVerdict is what base does for the facility and the profile at
// profileIndex. A context that reads a facility list is explained for the
// facility once: memo holds the verdicts of those met so far, and is returned,
// made on first use.
func (fb *facilityBundles) baseVerdict(base *edgeBase, profileIndex int, memo map[int]verdict) (verdict, map[int]verdict) {
	info := fb.ix.ctxs[base.ctx]
	if !info.readsFacility {
		return fb.ix.fixed[profileIndex][base.ctx], memo
	}
	if found, ok := memo[base.ctx]; ok {
		return found, memo
	}
	if memo == nil {
		memo = map[int]verdict{}
	}
	found := verdictOf(fb.ix.n.explainContext(info.entries, fb.i, fb.ix.profiles[profileIndex]))
	memo[base.ctx] = found
	return found, memo
}

// mergeBase merges base's classes into the bundles acc starts, baseOutcome
// being what base does for the profile at profileIndex.
func (fb *facilityBundles) mergeBase(acc func(int, verdict) *bundleAcc, base *edgeBase, baseOutcome verdict, profileIndex, size int) {
	// A class's connections do the base's verdict, unless it excludes the
	// facility: so the bundle of each kind is looked up once per base.
	var baseBundles [3]*bundleAcc
	for _, class := range classesOf(base, fb.touched[base]) {
		outcome := baseOutcome
		if fb.excluded[class] {
			outcome = verdictOf(fb.ix.n.Explain(&class.rep, fb.i, fb.ix.profiles[profileIndex]))
		}
		mergeKinds(acc, &baseBundles, class.byKind, outcome, baseOutcome, fb.i, size)
	}
}

// bundleKey is what tells one bundle from another.
type bundleKey struct {
	kind Kind
	verdict
}

// mergeKinds merges a class's aggregates, by kind, into the bundles of
// outcome, leaving out the connections the facility at i sources itself.
// baseBundles holds the bundles of baseOutcome already looked up for the
// base, and acc starts the others.
func mergeKinds(acc func(int, verdict) *bundleAcc, baseBundles *[3]*bundleAcc, byKind [3]*classKind, outcome, baseOutcome verdict, i, size int) {
	for kind, aggregate := range byKind {
		if aggregate == nil || aggregate.count-aggregate.own(i) == 0 {
			continue
		}
		forKind(acc, baseBundles, kind, outcome, baseOutcome).merge(aggregate, i, size)
	}
}

// forKind is the bundle of outcome for kind, kept in baseBundles when outcome
// is the base's own.
func forKind(acc func(int, verdict) *bundleAcc, baseBundles *[3]*bundleAcc, kind int, outcome, baseOutcome verdict) *bundleAcc {
	switch accumulator := baseBundles[kind]; {
	case outcome != baseOutcome:
		return acc(kind, outcome)
	case accumulator == nil:
		accumulator = acc(kind, outcome)
		baseBundles[kind] = accumulator
		return accumulator
	default:
		return accumulator
	}
}

// finishBundle is the bundle accumulator counted, and its full set of
// sources, which no longer holds the facility at i.
func (n *Network) finishBundle(accumulator *bundleAcc, i int) (Bundle, Bitset) {
	// The facility sources none of its own connections into itself.
	if accumulator.sources.Has(i) {
		if accumulator.shared {
			accumulator.sources = accumulator.sources.Clone()
		}
		accumulator.sources[i/64] &^= 1 << (uint(i) % 64)
	}
	bundle := accumulator.bundle
	bundle.SourceCount = accumulator.sources.Count()
	bundle.Sources = make([]string, 0, min(bundle.SourceCount, MaxBundleSources))
	for _, source := range accumulator.sources.First(MaxBundleSources) {
		bundle.Sources = append(bundle.Sources, n.Facility(source).Label())
	}
	slices.Sort(bundle.Sources)
	return bundle, accumulator.sources
}
