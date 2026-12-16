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
	hub := c.Hub
	return hub != nil && hub.OutDegree == "" && (len(hub.Facilities) > 0 || len(hub.Where) > 0 || hub.Type != "")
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
// neighbours that both reach somebody, provided it is at least config.HubRatio. The
// drop to the facilities that reach nobody counts only when no such jump does.
// Reach counts facilities, not connections, because a wildcard target is one
// connection that reaches thousands. How the reach comes matters too: a
// facility above the cut that has a single connection, much slower than the
// hubs', is a fallback catch-all and not a supply hub, and is set aside
// before the cut is taken again (see [Network.inferHubs]).
func (n *Network) InferRoles(config Config) Roles {
	roles := Roles{Stores: n.empty(), Suppliers: n.empty()}

	if config.pinnedHubs() {
		roles.Hubs = n.Select(config.Hub)
		roles.Hubs.And(n.online)
		// Validate refuses the overlap as written; this is the one it cannot see,
		// a pin and a notHubs entry spelled as different ids of one facility.
		n.withoutNotHubs(roles.Hubs, config.Hub)
	} else {
		candidates := n.Select(&Selector{Type: TypeManaged})
		if hub := config.Hub; hub != nil {
			candidates.And(n.Select(&Selector{Type: hub.Type, Where: hub.Where}))
		}
		candidates.And(n.online)
		// Out of the ranking, not out of the result: a reviewed non-hub left in it
		// would still set where the cut falls, and the real hubs would be judged
		// against a jump that only exists because of it.
		n.withoutNotHubs(candidates, config.Hub)
		inferred := n.inferHubs(candidates, config.HubRatio)
		roles.Hubs, roles.HubCut, roles.HubJump = inferred.hubs, inferred.cut, inferred.jump
		roles.HubsSetAside = inferred.setAside
	}

	stores := n.Select(cmp.Or(config.Store, &Selector{Type: TypeManaged}))
	suppliers := n.Select(cmp.Or(config.Supplier, &Selector{Type: TypeSupplier}))
	for i := range n.snap.Facilities {
		switch {
		case !n.online.Has(i) || roles.Hubs.Has(i):
		case stores.Has(i):
			roles.Stores.Set(i)
		case suppliers.Has(i):
			roles.Suppliers.Set(i)
		}
	}
	for name, sel := range config.Custom {
		if roles.Custom == nil {
			roles.Custom = map[string]Bitset{}
		}
		members := n.Select(sel)
		members.And(n.online)
		roles.Custom[name] = members
	}
	return roles
}

// hubTier is the facilities taken for hubs, the reach a facility needed to
// count as one (cut), and the factor between it and the next facility down
// (jump); cut and jump are zero when the network has no hub tier.
type hubTier struct {
	hubs Bitset
	cut  int
	jump float64
}

// relativeHubs picks, among candidates, the facilities whose reach stands
// ratio times above the next one's.
func (n *Network) relativeHubs(candidates Bitset, ratio float64) hubTier {
	tier := hubTier{hubs: n.empty()}
	ranks := n.reachRanks(candidates)
	best, at := largestJump(ranks, ratio)
	if at < 0 || best < ratio {
		return tier
	}
	for _, rank := range ranks[:at+1] {
		tier.hubs.Set(rank.index)
	}
	tier.cut, tier.jump = ranks[at].reach, best
	return tier
}

// rankedFacility is a candidate and how many online facilities it reaches.
type rankedFacility struct{ index, reach int }

// reachRanks is the candidates by reach, highest first.
func (n *Network) reachRanks(candidates Bitset) []rankedFacility {
	// One source at a time, through one buffer: a set per source would cost
	// hundreds of megabytes on a network of tens of thousands of stores.
	order := make([]int, 0, len(n.snap.Edges))
	for i, edge := range n.snap.Edges {
		if source, ok := n.refs[edge.Source]; ok && edge.Target.Type == TypeManaged && candidates.Has(source) {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(left, right int) int {
		return strings.Compare(n.snap.Edges[left].Source, n.snap.Edges[right].Source)
	})

	var ranks []rankedFacility
	reached := n.empty()
	for position, i := range order {
		edge := &n.snap.Edges[i]
		reached.Or(n.StaticTargets(edge))
		if position+1 == len(order) || n.snap.Edges[order[position+1]].Source != edge.Source {
			// Only online facilities count: an edge to a closed store reaches nobody.
			reached.And(n.online)
			ranks = append(ranks, rankedFacility{n.refs[edge.Source], reached.Count()})
			clear(reached)
		}
	}
	// The candidates that reach nobody rank too, at the bottom: a network where
	// one facility supplies every store and the stores supply nothing has a hub,
	// and there would be no neighbour to measure it against without them.
	seen := map[int]bool{}
	for _, rank := range ranks {
		seen[rank.index] = true
	}
	candidates.Each(func(i int) {
		if !seen[i] {
			ranks = append(ranks, rankedFacility{i, 0})
		}
	})
	slices.SortFunc(ranks, func(left, right rankedFacility) int {
		return cmp.Or(cmp.Compare(right.reach, left.reach), cmp.Compare(left.index, right.index))
	})
	return ranks
}

// largestJump is the jump the cut among ranks goes at, and the position of
// the last facility above it; at is -1 when there is none.
//
// The cut goes at the largest jump between neighbours that reach somebody. The
// drop to the facilities that reach nobody is a candidate only when no other
// jump stands out: measured against a denominator of 1 it equals the last
// tier's own reach, which would beat a real hub tier above a small
// ship-from-store tier whenever that reach exceeds the hubs' jump over it.
func largestJump(ranks []rankedFacility, ratio float64) (best float64, at int) {
	best, at = 0.0, -1
	last := -1
	for position := 0; position < len(ranks) && ranks[position].reach > 0; position++ {
		last = position
		if position+1 >= len(ranks) || ranks[position+1].reach <= 0 {
			continue
		}
		if jump := float64(ranks[position].reach) / float64(ranks[position+1].reach); jump > best {
			best, at = jump, position
		}
	}
	if best < ratio && last >= 0 && last+1 < len(ranks) {
		best, at = float64(ranks[last].reach), last
	}
	return best, at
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

// inferredHubs is the hub tier inferHubs settles on, and the slow catch-alls
// it set aside on the way.
type inferredHubs struct {
	hubTier
	setAside []HubSetAside
}

// inferHubs is relativeHubs with the slow catch-alls taken out. A facility
// set aside leaves the ranking, not only the result, for the reason a notHub
// does: left in, it would still set where the cut falls. The ranking is then
// taken again, until a pass sets nobody aside; each pass removes a candidate,
// so it ends.
func (n *Network) inferHubs(candidates Bitset, ratio float64) inferredHubs {
	candidates = candidates.Clone()
	var aside []HubSetAside
	for {
		tier := n.relativeHubs(candidates, ratio)
		slow := n.slowCatchAlls(tier.hubs, candidates)
		if len(slow) == 0 {
			return inferredHubs{hubTier: tier, setAside: aside}
		}
		for _, setAside := range slow {
			candidates.AndNot(single(n.Len(), setAside.Index))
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
	for _, connection := range s.conns {
		if connection.reach != s.widest {
			continue
		}
		if connection.edge.Transit == nil {
			return connReach{}, false
		}
		if !ok || connection.edge.Transit.Max < best.edge.Transit.Max ||
			(connection.edge.Transit.Max == best.edge.Transit.Max && connection.edge.ID < best.edge.ID) {
			best, ok = connection, true
		}
	}
	return best, ok
}

// connectionShapes reads the connections of the candidates. A connection that
// reaches nobody online adds no reach, so it is left out.
func (n *Network) connectionShapes(candidates Bitset) map[int]*connShape {
	bySource := map[int][]*Edge{}
	for edgeIndex := range n.snap.Edges {
		edge := &n.snap.Edges[edgeIndex]
		if i, ok := n.refs[edge.Source]; ok && candidates.Has(i) && edge.Target.Type == TypeManaged {
			bySource[i] = append(bySource[i], edge)
		}
	}
	out := make(map[int]*connShape, len(bySource))
	whole := n.empty()
	for i, edges := range bySource {
		clear(whole)
		out[i] = n.shapeOf(edges, whole)
	}
	return out
}

// shapeOf is the shape of one facility's connections, edges, adding up their
// reach in whole, which it expects empty.
func (n *Network) shapeOf(edges []*Edge, whole Bitset) *connShape {
	shape := &connShape{}
	for _, edge := range edges {
		reached := n.StaticTargets(edge)
		reached.And(n.online)
		whole.Or(reached)
		if count := reached.Count(); count > 0 {
			shape.conns = append(shape.conns, connReach{edge, count})
			shape.widest = max(shape.widest, count)
		}
	}
	shape.total = whole.Count()
	return shape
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
		shape := shapes[i]
		if shape == nil || shape.single() {
			return
		}
		for _, connection := range shape.conns {
			if connection.edge.Transit != nil {
				proven = append(proven, connection.edge.Transit.Max)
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
		shape := shapes[i]
		if shape == nil || !shape.single() {
			return
		}
		wide, ok := shape.fastestWidest()
		if !ok || wide.edge.Transit.Max <= slowFactor*ref {
			return
		}
		edge := wide.edge
		out = append(out, HubSetAside{
			Index:      i,
			Reach:      wide.reach,
			Connection: edge.ID,
			Reason: fmt.Sprintf("one connection %s, %s, over %d× the hubs' median of %g days",
				n.connectionTarget(edge), transitDays(edge.Transit), slowFactor, ref),
		})
	})
	return out
}

// connectionTarget is where a connection leads, for a sentence: to the group a
// wildcard is narrowed to, when it is narrowed to one, as a fallback
// connection usually is.
func (n *Network) connectionTarget(edge *Edge) string {
	if edge.Target.FacilityRef == "" {
		if group, ok := n.narrowedGroup(edge.Context); ok {
			return "to group " + group
		}
	}
	return toTarget(n.targetLabel(edge), edge)
}

// narrowedGroup names the one group the first of entries that narrows a
// wildcard to a single group names.
func (n *Network) narrowedGroup(entries []ContextEntry) (string, bool) {
	for _, entry := range entries {
		if entry.Type != ContextFacilityGroup || entry.Operator != "" {
			continue
		}
		if values := n.Values(entry); len(values) == 1 {
			return n.groupLabel(values[0]), true
		}
	}
	return "", false
}

// groupLabel names a facility group by its name, its tenant id, or the id it
// was written as, whichever is there first.
func (n *Network) groupLabel(ref string) string {
	for _, group := range n.snap.Groups {
		if group.ID == ref || group.TenantID == ref {
			return cmp.Or(group.Name, group.TenantID, group.ID)
		}
	}
	return ref
}

// reachOf counts the online facilities the connections of the facility at i
// reach, for config-drift to say why a pinned hub no longer looks like one.
func (n *Network) reachOf(i int) int {
	reached := n.empty()
	for edgeIndex := range n.snap.Edges {
		edge := &n.snap.Edges[edgeIndex]
		if j, ok := n.refs[edge.Source]; ok && j == i && edge.Target.Type == TypeManaged {
			reached.Or(n.StaticTargets(edge))
		}
	}
	reached.And(n.online)
	return reached.Count()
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

// InferPeers groups the stores by config.PeerBy, largest group first.
func (n *Network) InferPeers(config Config, roles Roles) []PeerGroup {
	by := cmp.Or(config.PeerBy, DefaultConfig().PeerBy)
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
	slices.SortFunc(groups, func(left, right PeerGroup) int {
		return cmp.Or(cmp.Compare(right.Size, left.Size), strings.Compare(left.Key, right.Key))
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
func (n *Network) InferProfiles(config Config) []ProfileCount {
	if len(config.Declared) > 0 {
		out := make([]ProfileCount, len(config.Declared))
		for i, profile := range config.Declared {
			out[i] = ProfileCount{Profile: profile}
		}
		return out
	}

	used := map[string]bool{}
	var positive []string
	for _, edge := range n.snap.Edges {
		for _, entry := range edge.Context {
			positive = n.addTagValues(entry, used, positive)
		}
	}

	counts := map[string]*ProfileCount{}
	var order []string
	for _, orderProfile := range n.snap.OrderProfiles {
		profile := NewProfile(usedTags(orderProfile.Tags, used))
		key := profile.String()
		if existing, ok := counts[key]; ok {
			existing.Orders += orderProfile.Orders
			continue
		}
		counts[key] = &ProfileCount{Profile: profile, Orders: orderProfile.Orders}
		order = append(order, key)
	}

	if len(order) == 0 {
		slices.Sort(positive)
		for _, value := range slices.Compact(positive) {
			profile := NewProfile([]TagValue{{ID: n.tagOf(value), Value: value}})
			counts[profile.String()] = &ProfileCount{Profile: profile}
			order = append(order, profile.String())
		}
	}
	if len(order) == 0 {
		profile := NewProfile(nil)
		counts[profile.String()] = &ProfileCount{Profile: profile}
		order = append(order, profile.String())
	}

	out := make([]ProfileCount, 0, len(order))
	for _, key := range order {
		out = append(out, *counts[key])
	}
	slices.SortStableFunc(out, func(left, right ProfileCount) int { return cmp.Compare(right.Orders, left.Orders) })
	return out
}

// addTagValues marks in used each tag value entry reads, and appends to
// positive the ones a positive entry asks for.
func (n *Network) addTagValues(entry ContextEntry, used map[string]bool, positive []string) []string {
	if entry.Type != ContextTag {
		return positive
	}
	for _, value := range n.Values(entry) {
		// Independent of used: a NOT entry met first must not hide a
		// positive entry for the same value, or the profiles would follow
		// the crawl order. The sort and Compact in InferProfiles deduplicate.
		used[value] = true
		if entry.Operator == "" {
			positive = append(positive, value)
		}
	}
	return positive
}

// usedTags is the tags whose value some connection reads.
func usedTags(tags []TagValue, used map[string]bool) []TagValue {
	var kept []TagValue
	for _, tag := range tags {
		if used[tag.Value] {
			kept = append(kept, tag)
		}
	}
	return kept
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

// ProfileOriginOf says where the profiles [Network.InferProfiles] gave for config
// came from, and how many routed orders they carry between them. It is the one
// place that decides it, so that check, coverage and the report, which each say
// it, cannot disagree: a declared profile's zero orders is not "the snapshot has
// no routed orders".
func ProfileOriginOf(config Config, profiles []ProfileCount) (ProfileOrigin, int) {
	orders := 0
	for _, profileCount := range profiles {
		orders += profileCount.Orders
	}
	switch {
	case len(config.Declared) > 0:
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
