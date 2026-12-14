package network

import (
	"cmp"
	"slices"
	"strings"
)

// ReachRow is one connection that could lead to a facility, and what it does
// for one order profile.
type ReachRow struct {
	Connection string   `json:"connection"`
	Source     string   `json:"source"`
	Kind       Kind     `json:"kind"`
	Result     string   `json:"result"`
	Entry      int      `json:"entry"`
	Reason     string   `json:"reason"`
	Transit    *Transit `json:"transit,omitempty"`
}

// The results a reach row can have.
const (
	ResultApplies     = "applies"
	ResultConditional = "conditional"
	ResultExcluded    = "excluded"
)

// ReachTo lists every connection from an online source whose target could be
// the facility at i — it names it, or it is a wildcard of its type — and
// whether it leads there for profile, with the reason. It is the question behind
// every no-source and peer-coverage finding: which connection should reach this
// store, and which context entry stops it?
func (n *Network) ReachTo(i int, profile Profile, roles Roles) []ReachRow {
	facility := n.Facility(i)
	var out []ReachRow
	for edgeIndex := range n.snap.Edges {
		edge := &n.snap.Edges[edgeIndex]
		source, ok := n.refs[edge.Source]
		if !ok || source == i || edge.Target.Type == TypeCustomer {
			continue
		}
		kind, ok := roles.kind(source)
		if !ok {
			continue
		}
		if !n.mayTarget(edge, i, facility.Type) {
			continue
		}

		why := n.Explain(edge, i, profile)
		result := ResultExcluded
		switch {
		case why.Conditional:
			result = ResultConditional
		case why.Applies:
			result = ResultApplies
		}
		out = append(out, ReachRow{Connection: edge.ID, Source: n.Facility(source).Label(), Kind: kind,
			Result: result, Entry: why.Entry, Reason: why.Why, Transit: edge.Transit})
	}

	rank := map[string]int{ResultApplies: 0, ResultConditional: 1, ResultExcluded: 2}
	kinds := map[Kind]int{KindHub: 0, KindSupplier: 1, KindStore: 2}
	slices.SortFunc(out, func(left, right ReachRow) int {
		return cmp.Or(cmp.Compare(rank[left.Result], rank[right.Result]), cmp.Compare(kinds[left.Kind], kinds[right.Kind]),
			strings.Compare(left.Source, right.Source), strings.Compare(left.Connection, right.Connection))
	})
	return out
}

// mayTarget reports whether edge's target could be the facility at i, of type
// facilityType: it names it, or it is a wildcard of its type.
func (n *Network) mayTarget(edge *Edge, i int, facilityType string) bool {
	if ref := edge.Target.FacilityRef; ref != "" {
		j, ok := n.refs[ref]
		return ok && j == i
	}
	return edge.Target.Type == facilityType
}

// Locate finds a facility by tenant id, platform id or URN.
func (n *Network) Locate(ref string) (int, bool) { return n.lookupAny(ref) }

// edgeClass is connections that differ only in their source: the same target,
// exclusions and context. A network repeats one wildcard connection on every
// store, so a few thousand classes stand for a hundred thousand connections,
// and explaining a facility class by class is what lets a report explain
// hundreds of them.
type edgeClass struct {
	// rep is the class's connection with no source, so explaining it never
	// meets the "own source" case; bundlesTo leaves each facility's own
	// connections out of the class's aggregate instead.
	rep Edge
	// byKind aggregates the class's members by the kind of their source. A
	// member's source is the only thing that differs between members, so
	// everything a facility's bundle needs from the class is folded in once
	// here, and a facility only has to leave out the connections it sources
	// itself, which ReachTo skips too.
	byKind [3]*classKind
	// base is the class's base, the classes that differ from it only in what
	// their targets exclude.
	base *edgeBase
}

// classKind is the members of one class whose source has one kind.
type classKind struct {
	count int
	// members are the sources, ascending. sources holds them as a set too when
	// there are enough of them for merging the set to be cheaper than walking
	// the list, and is nil otherwise: a class of one supplier's own connection
	// would otherwise hold a set of the whole network.
	members []int
	sources Bitset
	// counts[j] is how many members members[j] has, so a facility can subtract
	// its own. perSource holds them while the class is being built.
	counts    []int
	perSource map[int]int
	// minTransit and maxTransit are the shortest and longest fallback transit
	// time, each kept so that one source can be left out.
	minTransit, maxTransit extreme
}

// extreme is the best value of a set and the best among the sources other than
// the one holding it: what a minimum or a maximum becomes when that source is
// left out, which a plain minimum cannot say.
type extreme struct {
	src        int
	val, other float64
	n          int // 0: empty, 1: val only, 2: both
}

func (x *extreme) add(value float64, source int, better func(left, right float64) bool) {
	switch {
	case x.n == 0:
		*x = extreme{src: source, val: value, n: 1}
	case source == x.src:
		if better(value, x.val) {
			x.val = value
		}
	case better(value, x.val):
		x.other, x.val, x.src, x.n = x.val, value, source, 2
	case x.n == 1 || better(value, x.other):
		x.other, x.n = value, 2
	}
}

// without is the best value among the sources other than source.
func (x extreme) without(source int) (float64, bool) {
	switch {
	case x.n == 0:
		return 0, false
	case x.src != source:
		return x.val, true
	case x.n == 2:
		return x.other, true
	}
	return 0, false
}

func lower(left, right float64) bool  { return left < right }
func higher(left, right float64) bool { return left > right }

// MaxBundleSources is how many sources a bundle names.
const MaxBundleSources = 20

// Bundle is the connections from one kind of source that do the same thing for
// a facility, for the same reason: what [Network.ReachTo] lists row by row,
// counted. On a real network one context entry excludes thousands of
// connections, and the bundle is that sentence once.
type Bundle struct {
	Kind   Kind   `json:"kind"`
	Result string `json:"result"`
	// Reason is ReachTo's reason without the context entry's position, which
	// differs from connection to connection while the reason does not.
	Reason string `json:"reason"`
	Count  int    `json:"count"`
	// Sources names up to MaxBundleSources of the sources, SourceCount counts
	// them all. The connections themselves stay with [Network.ReachTo].
	Sources     []string `json:"sources"`
	SourceCount int      `json:"sourceCount"`
	// Transit is the shortest and longest fallback transit time among the
	// connections that have one.
	Transit *Transit `json:"transit,omitempty"`
}

// BundleReason is a reach reason as a bundle states it: without the "context[N] "
// that opens it. A report states one for every context of every facility it
// explains, which is why it is not a regular expression.
func BundleReason(why string) string {
	rest, ok := strings.CutPrefix(why, "context[")
	if !ok {
		return why
	}
	digits := 0
	for digits < len(rest) && rest[digits] >= '0' && rest[digits] <= '9' {
		digits++
	}
	if digits == 0 || !strings.HasPrefix(rest[digits:], "] ") {
		return why
	}
	return rest[digits+2:]
}
