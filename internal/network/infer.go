package network

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Config is what a check assumes about the network's shape, and what the team
// has declared about it. Every field has a default that worked on real
// networks; a config file ([LoadedFile.Settings]) is how a team pins them.
type Config struct {
	// HubRatio is how far a hub must stand out: the facilities above the largest
	// jump in reach between consecutive facilities that both reach somebody are
	// hubs, if that jump is at least this factor. (The drop to facilities that
	// reach nobody counts only when no such jump does, as for a lone hub over
	// stores that supply nothing.) A fixed count would not survive the move from a
	// pre-production network of a few dozen stores to a production one of
	// thousands. A facility whose reach all comes through one connection much
	// slower than the hubs' is then set aside and the ranking taken again without
	// it (see [Roles.HubsSetAside]).
	HubRatio float64
	// PeerBy is the facility field stores are grouped by.
	PeerBy string
	// PeerMinSize is the smallest peer group a store is compared with. Below it,
	// "most of its peers" is one or two facilities, and an outlier is noise.
	PeerMinSize int
	// PeerShare is how many of its peers must have a kind of source before a
	// store without one is reported.
	PeerShare float64
	// Rules selects the rules to run; empty runs all of them.
	Rules []string

	// FromFile says the settings came from a config file, which is what makes
	// config-drift worth checking: without one there is nothing pinned to drift
	// from.
	FromFile bool
	// Hub, Store and Supplier pick the roles; nil is the default for each.
	Hub, Store, Supplier *Selector
	// Custom are the user-defined roles, by name. They are only ever named by an
	// expectation: the heuristics see the three built-in roles.
	Custom map[string]*Selector
	// Declared replaces the inferred order profiles, when set.
	Declared []Profile
	Expect   []Expectation
	// Suppress are the suppressions still in force.
	Suppress []Suppression
	// OfflineClosedSince is the facility field holding the day an offline
	// facility closed; empty means offline-ref does not tell closed from
	// temporarily offline. Now is the day it is judged against.
	OfflineClosedSince string
	Now                time.Time
}

// DefaultConfig is what a check assumes when nobody has said otherwise.
func DefaultConfig() Config {
	return Config{HubRatio: 5, PeerBy: "address.country", PeerMinSize: 10, PeerShare: 0.9}
}

// pinnedHubs reports whether the hub selector names the hubs rather than
// asking for them to be found by reach.
func (c Config) pinnedHubs() bool {
	h := c.Hub
	return h != nil && h.OutDegree == "" && (len(h.Facilities) > 0 || len(h.Where) > 0 || h.Type != "")
}

// Kind is the role a facility plays as a source.
type Kind string

// The roles.
const (
	KindHub      Kind = "hub"
	KindStore    Kind = "store"
	KindSupplier Kind = "supplier"
)

// Roles is what a check decided each facility is.
type Roles struct {
	Hubs, Stores, Suppliers Bitset
	// HubCut is the reach a facility needed to count as a hub, and HubJump the
	// factor between it and the next facility down; both zero when the network
	// has no hub tier.
	HubCut  int
	HubJump float64
	// HubsSetAside are the facilities that reached as far as the hubs and were
	// not taken for hubs, because all of that reach came through one slow
	// connection. Only an inferred hub tier sets any aside: a pinned one is the
	// team's word.
	HubsSetAside []HubSetAside
	// Custom are the online members of each user-defined role. A facility may be
	// in several of them and in a built-in role too. kind ignores them on
	// purpose: a custom role must not change what the heuristics report.
	Custom map[string]Bitset
}

// CustomNames are the user-defined roles in name order.
func (r Roles) CustomNames() []string { return sortedStrings(r.Custom) }

// kind is the role of the facility at index i as a source, and whether it can
// be one at all: an offline facility sources nothing.
func (r Roles) kind(i int) (Kind, bool) {
	switch {
	case r.Hubs.Has(i):
		return KindHub, true
	case r.Stores.Has(i):
		return KindStore, true
	case r.Suppliers.Has(i):
		return KindSupplier, true
	}
	return "", false
}

// InferRoles decides which online facilities are hubs, stores and suppliers.
//
// Unless the config pins them, a hub is a managed facility whose connections
// reach far more facilities than anybody else's. "Far more" is relative: the
// facilities are sorted by reach, and the cut goes at the largest jump between
// neighbours that both reach somebody, provided it is at least cfg.HubRatio. The
// drop to the facilities that reach nobody counts only when no such jump does.
// Reach counts facilities, not connections, because a wildcard target is one
// connection that reaches thousands. How the reach comes matters too: a
// facility above the cut that has a single connection, much slower than the
// hubs', is a fallback catch-all and not a supply hub, and is set aside
// before the cut is taken again (see [Network.inferHubs]).
func (n *Network) InferRoles(cfg Config) Roles {
	r := Roles{Stores: n.empty(), Suppliers: n.empty()}

	if cfg.pinnedHubs() {
		r.Hubs = n.Select(cfg.Hub)
		r.Hubs.And(n.online)
		// Validate refuses the overlap as written; this is the one it cannot see,
		// a pin and a notHubs entry spelled as different ids of one facility.
		n.withoutNotHubs(r.Hubs, cfg.Hub)
	} else {
		candidates := n.Select(&Selector{Type: TypeManaged})
		if h := cfg.Hub; h != nil {
			candidates.And(n.Select(&Selector{Type: h.Type, Where: h.Where}))
		}
		candidates.And(n.online)
		// Out of the ranking, not out of the result: a reviewed non-hub left in it
		// would still set where the cut falls, and the real hubs would be judged
		// against a jump that only exists because of it.
		n.withoutNotHubs(candidates, cfg.Hub)
		r.Hubs, r.HubCut, r.HubJump, r.HubsSetAside = n.inferHubs(candidates, cfg.HubRatio)
	}

	stores := n.Select(cmp.Or(cfg.Store, &Selector{Type: TypeManaged}))
	suppliers := n.Select(cmp.Or(cfg.Supplier, &Selector{Type: TypeSupplier}))
	for i := range n.snap.Facilities {
		switch {
		case !n.online.Has(i) || r.Hubs.Has(i):
		case stores.Has(i):
			r.Stores.Set(i)
		case suppliers.Has(i):
			r.Suppliers.Set(i)
		}
	}
	for name, sel := range cfg.Custom {
		if r.Custom == nil {
			r.Custom = map[string]Bitset{}
		}
		members := n.Select(sel)
		members.And(n.online)
		r.Custom[name] = members
	}
	return r
}

// relativeHubs picks, among candidates, the facilities whose reach stands
// ratio times above the next one's.
func (n *Network) relativeHubs(candidates Bitset, ratio float64) (Bitset, int, float64) {
	hubs := n.empty()

	// One source at a time, through one buffer: a set per source would cost
	// hundreds of megabytes on a network of tens of thousands of stores.
	order := make([]int, 0, len(n.snap.Edges))
	for i, e := range n.snap.Edges {
		if src, ok := n.refs[e.Source]; ok && e.Target.Type == TypeManaged && candidates.Has(src) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int {
		return strings.Compare(n.snap.Edges[a].Source, n.snap.Edges[b].Source)
	})

	type ranked struct{ index, reach int }
	var ranks []ranked
	buf := n.empty()
	for k, i := range order {
		e := &n.snap.Edges[i]
		buf.Or(n.StaticTargets(e))
		if k+1 == len(order) || n.snap.Edges[order[k+1]].Source != e.Source {
			// Only online facilities count: an edge to a closed store reaches nobody.
			buf.And(n.online)
			ranks = append(ranks, ranked{n.refs[e.Source], buf.Count()})
			clear(buf)
		}
	}
	// The candidates that reach nobody rank too, at the bottom: a network where
	// one facility supplies every store and the stores supply nothing has a hub,
	// and there would be no neighbour to measure it against without them.
	seen := map[int]bool{}
	for _, rk := range ranks {
		seen[rk.index] = true
	}
	candidates.Each(func(i int) {
		if !seen[i] {
			ranks = append(ranks, ranked{i, 0})
		}
	})
	slices.SortFunc(ranks, func(a, b ranked) int {
		return cmp.Or(cmp.Compare(b.reach, a.reach), cmp.Compare(a.index, b.index))
	})

	// The cut goes at the largest jump between neighbours that reach somebody. The
	// drop to the facilities that reach nobody is a candidate only when no other
	// jump stands out: measured against a denominator of 1 it equals the last
	// tier's own reach, which would beat a real hub tier above a small
	// ship-from-store tier whenever that reach exceeds the hubs' jump over it.
	best, at := 0.0, -1
	last := -1
	for k := 0; k < len(ranks) && ranks[k].reach > 0; k++ {
		last = k
		if k+1 < len(ranks) && ranks[k+1].reach > 0 {
			if jump := float64(ranks[k].reach) / float64(ranks[k+1].reach); jump > best {
				best, at = jump, k
			}
		}
	}
	if best < ratio && last >= 0 && last+1 < len(ranks) {
		best, at = float64(ranks[last].reach), last
	}
	if at < 0 || best < ratio {
		return hubs, 0, 0
	}
	for _, rk := range ranks[:at+1] {
		hubs.Set(rk.index)
	}
	return hubs, ranks[at].reach, best
}

// slowFactor is how many times the hubs' median transit a facility's one
// connection must exceed before the facility is set aside. Over the median
// alone would set aside half of the real hubs that each have one connection,
// to a group, say, just by being the slower half.
const slowFactor = 2

// HubSetAside is a facility that reached as far as a hub, and was not taken for
// one: all of its reach came through one connection, more than twice as slow as
// the hubs' median. A fallback catch-all to a whole facility group looks like
// this, wide by reach and nobody's supply hub.
type HubSetAside struct {
	Index int
	// Reach is how many online facilities the one connection reaches.
	Reach int
	// Connection is the id of that connection.
	Connection string
	// Reason says it in one line: "one connection to group G, 9-12 days, ...".
	Reason string
}

// inferHubs is relativeHubs with the slow catch-alls taken out. A facility
// set aside leaves the ranking, not only the result, for the reason a notHub
// does: left in, it would still set where the cut falls. The ranking is then
// taken again, until a pass sets nobody aside; each pass removes a candidate,
// so it ends.
func (n *Network) inferHubs(candidates Bitset, ratio float64) (Bitset, int, float64, []HubSetAside) {
	candidates = candidates.Clone()
	var aside []HubSetAside
	for {
		hubs, cut, jump := n.relativeHubs(candidates, ratio)
		slow := n.slowCatchAlls(hubs, candidates)
		if len(slow) == 0 {
			return hubs, cut, jump, aside
		}
		for _, a := range slow {
			candidates.AndNot(single(n.Len(), a.Index))
		}
		aside = append(aside, slow...)
	}
}

// connShape is what the connections of one facility reach among the online
// facilities: each connection's own reach, and the whole they add up to.
type connShape struct {
	conns  []connReach
	widest int
	total  int
}

type connReach struct {
	edge  *Edge
	reach int
}

// single reports whether the facility's reach all comes through one
// connection: the widest one covers everything the facility reaches. Counting
// connections instead would let a second one that adds nothing, to a facility
// the first already reaches, make a fallback look like a hub with several.
func (s *connShape) single() bool {
	return len(s.conns) > 0 && s.widest == s.total
}

// fastestWidest is the connection to judge when several each reach the
// facility's whole reach: the fastest of them, since a facility is only a
// fallback when every connection that reaches everything is known to be slow.
// Taking the first would make the verdict, and the connection the reason
// quotes, depend on the order the API listed the edges in. ok is false when one
// of them has no transit, which is never judged slow.
func (s *connShape) fastestWidest() (best connReach, ok bool) {
	for _, c := range s.conns {
		if c.reach != s.widest {
			continue
		}
		if c.edge.Transit == nil {
			return connReach{}, false
		}
		if !ok || c.edge.Transit.Max < best.edge.Transit.Max ||
			(c.edge.Transit.Max == best.edge.Transit.Max && c.edge.ID < best.edge.ID) {
			best, ok = c, true
		}
	}
	return best, ok
}

// connectionShapes reads the connections of the candidates. A connection that
// reaches nobody online adds no reach, so it is left out.
func (n *Network) connectionShapes(candidates Bitset) map[int]*connShape {
	bySource := map[int][]*Edge{}
	for k := range n.snap.Edges {
		e := &n.snap.Edges[k]
		if i, ok := n.refs[e.Source]; ok && candidates.Has(i) && e.Target.Type == TypeManaged {
			bySource[i] = append(bySource[i], e)
		}
	}
	out := make(map[int]*connShape, len(bySource))
	buf := n.empty()
	for i, edges := range bySource {
		clear(buf)
		s := &connShape{}
		for _, e := range edges {
			reached := n.StaticTargets(e)
			reached.And(n.online)
			buf.Or(reached)
			if c := reached.Count(); c > 0 {
				s.conns = append(s.conns, connReach{e, c})
				s.widest = max(s.widest, c)
			}
		}
		s.total = buf.Count()
		out[i] = s
	}
	return out
}

// slowCatchAlls are the facilities among hubs whose reach all comes through one
// connection with a transit over slowFactor times the median of the hubs' own.
//
// The yardstick is the connections of the hubs that reach through more than
// one: those are hubs by how they reach, whatever their transit, so a network
// with more catch-alls than hubs cannot drag the median up to the catch-alls'.
// Without such a hub there is no yardstick, and nothing is set aside: two hubs
// of one connection each, one at 1 day and one at 3, are both hubs, and
// measuring each against the other would set the slower aside. A connection
// without a transit keeps the facility a hub too: only a connection known to
// be slow is set aside.
//
// The yardstick stays inside hubs on purpose. Ranking the several-connection
// facilities among themselves, to measure fallbacks that out-reach the real
// hubs, takes ship-from-store stores with a few lanes for the hub tier, and
// then sets the real hubs aside. Leaving a catch-all among the hubs costs a
// false positive to review; setting the hubs aside inverts the network.
func (n *Network) slowCatchAlls(hubs, candidates Bitset) []HubSetAside {
	if hubs.Empty() {
		return nil
	}
	shapes := n.connectionShapes(candidates)

	var proven []float64
	hubs.Each(func(i int) {
		s := shapes[i]
		if s == nil || s.single() {
			return
		}
		for _, c := range s.conns {
			if c.edge.Transit != nil {
				proven = append(proven, c.edge.Transit.Max)
			}
		}
	})
	if len(proven) == 0 {
		return nil
	}
	slices.Sort(proven)
	ref := median(proven)

	var out []HubSetAside
	hubs.Each(func(i int) {
		s := shapes[i]
		if s == nil || !s.single() {
			return
		}
		wide, ok := s.fastestWidest()
		if !ok || wide.edge.Transit.Max <= slowFactor*ref {
			return
		}
		e := wide.edge
		out = append(out, HubSetAside{
			Index:      i,
			Reach:      wide.reach,
			Connection: e.ID,
			Reason: fmt.Sprintf("one connection %s, %s, over %d× the hubs' median of %g days",
				n.connectionTarget(e), transitDays(e.Transit), slowFactor, ref),
		})
	})
	return out
}

// connectionTarget is where a connection leads, for a sentence: to the group a
// wildcard is narrowed to, when it is narrowed to one, as a fallback
// connection usually is.
func (n *Network) connectionTarget(e *Edge) string {
	if e.Target.FacilityRef == "" {
		for _, c := range e.Context {
			if c.Type != ContextFacilityGroup || c.Operator != "" {
				continue
			}
			if values := n.Values(c); len(values) == 1 {
				return "to group " + n.groupLabel(values[0])
			}
		}
	}
	return toTarget(n.targetLabel(e), e)
}

// groupLabel names a facility group by its name, its tenant id, or the id it
// was written as, whichever is there first.
func (n *Network) groupLabel(ref string) string {
	for _, g := range n.snap.Groups {
		if g.ID == ref || g.TenantID == ref {
			return cmp.Or(g.Name, g.TenantID, g.ID)
		}
	}
	return ref
}

// reachOf counts the online facilities the connections of the facility at i
// reach, for config-drift to say why a pinned hub no longer looks like one.
func (n *Network) reachOf(i int) int {
	buf := n.empty()
	for k := range n.snap.Edges {
		e := &n.snap.Edges[k]
		if j, ok := n.refs[e.Source]; ok && j == i && e.Target.Type == TypeManaged {
			buf.Or(n.StaticTargets(e))
		}
	}
	buf.And(n.online)
	return buf.Count()
}

// PeerGroup is stores compared with one another: those with one value of the
// peer field, by default the country.
type PeerGroup struct {
	Key     string `json:"key"`
	Size    int    `json:"size"`
	members Bitset
}

// noValue keys the stores that have no value for the peer field.
const noValue = "(none)"

// InferPeers groups the stores by cfg.PeerBy, largest group first.
func (n *Network) InferPeers(cfg Config, roles Roles) []PeerGroup {
	by := cmp.Or(cfg.PeerBy, DefaultConfig().PeerBy)
	byKey := map[string]Bitset{}
	roles.Stores.Each(func(i int) {
		key := cmp.Or(n.field(i, by), noValue)
		set, ok := byKey[key]
		if !ok {
			set = n.empty()
			byKey[key] = set
		}
		set.Set(i)
	})
	groups := make([]PeerGroup, 0, len(byKey))
	for key, set := range byKey {
		groups = append(groups, PeerGroup{Key: key, Size: set.Count(), members: set})
	}
	slices.SortFunc(groups, func(a, b PeerGroup) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), strings.Compare(a.Key, b.Key))
	})
	return groups
}

// ProfileCount is an order profile and how many sampled orders carried it.
type ProfileCount struct {
	Profile Profile
	Orders  int
}

// InferProfiles is the kinds of order a check compares, most common first.
//
// They come from the orders the snapshot's decision logs routed, reduced to the
// tag values some connection's context mentions: a tag no connection reads
// cannot change where an order may go, and keeping it would split one kind of
// order into many. A snapshot without routed orders falls back to one profile
// per tag value a positive context entry asks for.
func (n *Network) InferProfiles(cfg Config) []ProfileCount {
	if len(cfg.Declared) > 0 {
		out := make([]ProfileCount, len(cfg.Declared))
		for i, p := range cfg.Declared {
			out[i] = ProfileCount{Profile: p}
		}
		return out
	}

	used := map[string]bool{}
	var positive []string
	for _, e := range n.snap.Edges {
		for _, c := range e.Context {
			if c.Type != ContextTag {
				continue
			}
			for _, v := range n.Values(c) {
				// Independent of used: a NOT entry met first must not hide a
				// positive entry for the same value, or the profiles would follow
				// the crawl order. The sort and Compact below deduplicate.
				used[v] = true
				if c.Operator == "" {
					positive = append(positive, v)
				}
			}
		}
	}

	counts := map[string]*ProfileCount{}
	var order []string
	for _, op := range n.snap.OrderProfiles {
		var tags []TagValue
		for _, t := range op.Tags {
			if used[t.Value] {
				tags = append(tags, t)
			}
		}
		p := NewProfile(tags)
		key := p.String()
		if c, ok := counts[key]; ok {
			c.Orders += op.Orders
			continue
		}
		counts[key] = &ProfileCount{Profile: p, Orders: op.Orders}
		order = append(order, key)
	}

	if len(order) == 0 {
		slices.Sort(positive)
		for _, v := range slices.Compact(positive) {
			p := NewProfile([]TagValue{{ID: n.tagOf(v), Value: v}})
			counts[p.String()] = &ProfileCount{Profile: p}
			order = append(order, p.String())
		}
	}
	if len(order) == 0 {
		p := NewProfile(nil)
		counts[p.String()] = &ProfileCount{Profile: p}
		order = append(order, p.String())
	}

	out := make([]ProfileCount, 0, len(order))
	for _, key := range order {
		out = append(out, *counts[key])
	}
	slices.SortStableFunc(out, func(a, b ProfileCount) int { return cmp.Compare(b.Orders, a.Orders) })
	return out
}

// ProfileOrigin is where a check's kinds of order came from, which decides how
// far a reader can trust them: declared ones are the team's word, inferred ones
// only as good as the orders or the connections they were read from.
type ProfileOrigin string

const (
	// ProfileOriginDeclared is profiles.declared in the config. Such a profile
	// counts no routed orders, though the snapshot may hold many.
	ProfileOriginDeclared ProfileOrigin = "declared"
	// ProfileOriginOrders is the tag combinations of the snapshot's routed orders.
	ProfileOriginOrders ProfileOrigin = "orders"
	// ProfileOriginConnections is the fallback for a snapshot without routed
	// orders: one profile per tag value a connection asks for.
	ProfileOriginConnections ProfileOrigin = "connections"
)

// ProfileOriginOf says where the profiles [Network.InferProfiles] gave for cfg
// came from, and how many routed orders they carry between them. It is the one
// place that decides it, so that check, coverage and the report, which each say
// it, cannot disagree: a declared profile's zero orders is not "the snapshot has
// no routed orders".
func ProfileOriginOf(cfg Config, profiles []ProfileCount) (ProfileOrigin, int) {
	orders := 0
	for _, p := range profiles {
		orders += p.Orders
	}
	switch {
	case len(cfg.Declared) > 0:
		return ProfileOriginDeclared, orders
	case orders > 0:
		return ProfileOriginOrders, orders
	default:
		return ProfileOriginConnections, orders
	}
}

// Describe is how check and coverage say where the profiles came from on
// stderr, after their count; the report's page words it the same way.
func (s ProfileOrigin) Describe(orders int) string {
	switch s {
	case ProfileOriginDeclared:
		return "as the config declares them"
	case ProfileOriginOrders:
		return fmt.Sprintf("from %d routed orders", orders)
	default:
		return "one per tag value a connection asks for (the snapshot has no routed orders)"
	}
}

// tagOf names the tag a value is allowed for, or "tag" when no tag allows it —
// which the dangling-ref rule reports separately.
func (n *Network) tagOf(value string) string {
	for _, t := range n.snap.Tags {
		if slices.Contains(t.AllowedValues, value) {
			return t.ID
		}
	}
	return "tag"
}

// share renders have of size as a percentage.
func share(have, size int) string {
	if size == 0 {
		return "0%"
	}
	return fmt.Sprintf("%d%%", have*100/size)
}
