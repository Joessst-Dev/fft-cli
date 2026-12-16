package network

import (
	"encoding/json"
	"fmt"
	"slices"
	"sort"
	"strings"
)

// The rules about what a connection says beyond where it leads.
const (
	// RuleConnectionNeverDelivers reports a connection whose recurring
	// non-delivery weekdays for some country cover all seven days.
	RuleConnectionNeverDelivers = "connection-never-delivers"
	// RuleConnectionNoCutoff reports a connection with no cut-off time on any
	// day, where nearly all of its peers have one.
	RuleConnectionNoCutoff = "connection-no-cutoff"
	// RuleConnectionCostOutlier reports a fallback cost of zero, or one far
	// outside its peers'.
	RuleConnectionCostOutlier = "connection-cost-outlier"
)

// connectionRuleIDs are the rules that need the connection details a version 1
// snapshot does not have.
var connectionRuleIDs = []string{RuleConnectionNeverDelivers, RuleConnectionNoCutoff, RuleConnectionCostOutlier}

// The thresholds of the peer rules. They are constants, not config, until a
// network shows they need to move: a tunable that nobody has needed to tune is a
// way to be wrong quietly.
const (
	// cutoffPeerShare is the share of a connection's peers that must have a
	// cut-off before one without is a finding. A cut-off is a carrier habit, not
	// a law: a group split 60/40 has two ways of working, and the 40% are not
	// mistakes. At 80% the odd one out is far likelier forgotten than chosen.
	cutoffPeerShare = 0.8

	// minPeers is how many other connections a group needs before it says
	// anything about one of them. With fewer, one connection's own value is
	// most of the median, and a "typical" cost or cut-off is a guess.
	minPeers = 5

	// costOutlierFactor is how many times above, or below, the peer median a
	// cost has to be. The median shrugs off the very outliers being looked for,
	// where a mean would be dragged toward them and a standard deviation widened
	// by them. 5× is wide enough that a surcharged express lane or a cheap
	// regional carrier is not a finding, and a misplaced decimal point (×10,
	// ×100) always is.
	costOutlierFactor = 5.0
)

// Skipped is a rule, or an expectation, a check did not run, and why. A rule
// that cannot run says so: staying silent would read as "nothing found".
type Skipped struct {
	// Rule is a rule id, or the name of an expectation.
	Rule   string `json:"rule"`
	Reason string `json:"reason"`
	// Partial says the rule did run, but not over everything: its findings are
	// true, and the part Reason names it never saw.
	Partial bool `json:"partial,omitempty"`
}

const snapshotPredatesDetails = "the snapshot predates cut-off times, costs and non-delivery days; take a new one with fft network snapshot"

// skipOldSnapshot is the entries for the connection rules that would have run,
// on a snapshot that never read what they need.
func skipOldSnapshot(run func(string) bool) []Skipped {
	var out []Skipped
	for _, id := range connectionRuleIDs {
		if run(id) {
			out = append(out, Skipped{Rule: id, Reason: snapshotPredatesDetails})
		}
	}
	return out
}

// connectionRules runs the connection-detail rules run selects. On a snapshot
// without the details it runs none of them and says so.
func (n *Network) connectionRules(report Report, run func(string) bool) ([]Finding, []Skipped) {
	if !n.snap.HasConnectionDetails() {
		return nil, skipOldSnapshot(run)
	}
	var out []Finding
	if run(RuleConnectionNeverDelivers) {
		out = append(out, n.neverDelivers()...)
	}
	// These two judge a connection against its peers, the connections of one
	// source kind, so a kind with an unread member has no complete peer group:
	// its connections are left out, and each rule says so.
	unread := n.unreadKinds(report)
	var skipped []Skipped
	if run(RuleConnectionNoCutoff) {
		out = append(out, n.noCutoff(report, unread)...)
		skipped = append(skipped, n.peerSkips(RuleConnectionNoCutoff, unread)...)
	}
	if run(RuleConnectionCostOutlier) {
		out = append(out, n.costOutliers(report, unread)...)
		skipped = append(skipped, n.peerSkips(RuleConnectionCostOutlier, unread)...)
	}
	return out, skipped
}

// connectionMatcher is a suppression's [ConnectionMatch] with its ends resolved
// to facilities, once per check: the case it exists for is thousands of
// findings, each tested against it.
type connectionMatcher struct {
	// from and to are nil when the match leaves that end out.
	from, to   Bitset
	categories map[string]bool
}

// connectionMatchers resolves the connection suppressions of config, by their
// index in config.Suppress. A role is the set the check decided; one it did not
// define is the empty set, which matches nothing.
func (n *Network) connectionMatchers(config Config, report Report) map[int]connectionMatcher {
	resolve := func(end *ConnectionEnd) Bitset {
		if end == nil {
			return nil
		}
		if sel := end.selector(); sel != nil {
			return n.Select(sel)
		}
		if set, ok := report.roleSet(end.Role); ok {
			return set
		}
		return n.empty()
	}
	out := map[int]connectionMatcher{}
	for i, suppression := range config.Suppress {
		match := suppression.Connection
		if match == nil {
			continue
		}
		matcher := connectionMatcher{from: resolve(match.From), to: resolve(match.To)}
		matcher.categories = categorySet(match.Categories)
		out[i] = matcher
	}
	return out
}

// categorySet is categories as a set, nil when the match names none: a nil set
// leaves the field out of the match, an empty one matches nothing.
func categorySet(categories []string) map[string]bool {
	if categories == nil {
		return nil
	}
	set := map[string]bool{}
	for _, category := range categories {
		set[category] = true
	}
	return set
}

// matches reports whether edge is a connection the matcher describes, every
// field it gives holding.
//
// to holds only when edge leads to something in it and every online facility edge can
// lead to is in it. A connection is often a wildcard narrowed by its context, so
// "leads to XD-01" has to mean "leads to nothing but XD-01"; a wildcard that may
// also reach a store is not a crossdock leg. A closed facility the end leaves
// out is not one the connection can lead to, and no role holds one (the roles
// are online-only), so it is left out of what must be covered. One the end
// names still counts, so a connection that reaches only closed facilities
// matches an end that names one of them, and no other end.
// [Network.StaticTargets] ignores the entries that depend on the order, so it
// can only name more facilities than the connection reaches, never fewer: a
// suppression that is unsure suppresses nothing.
func (m connectionMatcher) matches(network *Network, edge *Edge) bool {
	if m.from != nil {
		source, ok := network.refs[edge.Source]
		if !ok || !m.from.Has(source) {
			return false
		}
	}
	if m.to != nil {
		targets := network.StaticTargets(edge)
		if targets == nil {
			return false
		}
		named := targets.Clone()
		named.And(m.to)
		// The connection has to lead to something the end names. This also
		// refuses one that reaches only closed facilities the end leaves out,
		// which any end would otherwise cover vacuously.
		if named.Empty() {
			return false
		}
		targets.AndNot(m.to)
		// A closed facility the end leaves out is not one the connection can
		// lead to, so it is not left uncovered; one the end names was covered
		// above.
		targets.And(network.online)
		if !targets.Empty() {
			return false
		}
	}
	if m.categories != nil && !network.limitedTo(edge, m.categories) {
		return false
	}
	return true
}

// limitedTo reports whether a CATEGORY entry of edge, without NOT, names one of
// categories. A NOT entry names a category too, but to keep it out: it says
// the opposite of what a suppression of category leg means.
func (n *Network) limitedTo(edge *Edge, categories map[string]bool) bool {
	for _, entry := range edge.Context {
		if entry.Type != ContextCategory || entry.Operator != "" {
			continue
		}
		if slices.ContainsFunc(n.Values(entry), func(value string) bool { return categories[value] }) {
			return true
		}
	}
	return false
}

// targetLabel is what a connection-* finding names as the connection's target:
// the facility it names (as written, when it names nothing in the snapshot),
// the one facility a wildcard is narrowed to, or "*" when it leads to more
// than one, or to customers.
func (n *Network) targetLabel(edge *Edge) string {
	if ref := edge.Target.FacilityRef; ref != "" {
		if i, ok := n.lookupAny(ref); ok {
			return n.Facility(i).Label()
		}
		return ref
	}
	if targets := n.StaticTargets(edge); targets != nil && targets.Count() == 1 {
		label := ""
		targets.Each(func(i int) { label = n.Facility(i).Label() })
		return label
	}
	return anyTarget
}

// anyTarget is the target of a connection that leads to more than one facility.
const anyTarget = "*"

// toTarget is the detail's phrase for where a connection leads.
func toTarget(target string, edge *Edge) string {
	switch {
	case target != anyTarget:
		return "to " + target
	case edge.Target.Type == TypeCustomer:
		return "to customers"
	default:
		return "to any " + edge.Target.Type
	}
}

// schedule is the schedule at *i, nil when the connection has none.
func (n *Network) schedule(i *int) json.RawMessage {
	if i == nil {
		return nil
	}
	return n.snap.Schedules[*i]
}

// allWeekdays are the seven values of the API's recurring non-delivery weekday.
var allWeekdays = []string{"MONDAY", "TUESDAY", "WEDNESDAY", "THURSDAY", "FRIDAY", "SATURDAY", "SUNDAY"}

// neverDelivers reports connections that cannot deliver to a country.
//
// A connection's nonDeliveryDays is a list per country, so "never delivers"
// is a statement about a country: its recurring weekdays cover all seven. Single
// dates and RECURRING dates (a holiday that comes back each year) leave the
// other days open and are not counted, and neither are the per-province
// entries, which are dates only.
func (n *Network) neverDelivers() []Finding {
	// Each distinct table is decoded once, however many connections share it.
	closed := map[int][]string{}
	var out []Finding
	for i := range n.snap.Edges {
		edge := &n.snap.Edges[i]
		if edge.NonDelivery == nil {
			continue
		}
		countries, seen := closed[*edge.NonDelivery]
		if !seen {
			countries = closedCountries(n.schedule(edge.NonDelivery))
			closed[*edge.NonDelivery] = countries
		}
		if len(countries) == 0 {
			continue
		}
		sourceIndex, ok := n.refs[edge.Source]
		if !ok {
			continue
		}
		source, target := n.Facility(sourceIndex).Label(), n.targetLabel(edge)
		out = append(out, Finding{
			Rule:       RuleConnectionNeverDelivers,
			Subject:    source,
			Facilities: []string{source},
			Detail: fmt.Sprintf("connection %s of %s %s never delivers to %s: all seven weekdays are non-delivery days",
				edge.ID, source, toTarget(target, edge), strings.Join(countries, ", ")),
			Evidence: map[string]any{"connection": edge.ID, "target": target, "targetType": edge.Target.Type,
				"countries": countries},
			Next: "Read the connection's nonDeliveryDays for that country: a recurring weekday list that " +
				"names every day is usually a lane switched off by hand and never switched back on. " +
				"Delete the entry, or the connection if it is meant to be dead.",
			edge: edge,
		})
	}
	return out
}

// closedCountries lists the countries whose recurring non-delivery weekdays are
// all seven, sorted. A table it cannot read closes nothing: the snapshot was
// validated as JSON, not as the API's schema, and a rule must not invent a
// finding from a shape it does not know.
func closedCountries(raw json.RawMessage) []string {
	var table []struct {
		Country   string   `json:"country"`
		Recurring []string `json:"recurringNonDeliveryWeekdays"`
	}
	if json.Unmarshal(raw, &table) != nil {
		return nil
	}
	var out []string
	for _, entry := range table {
		if len(entry.Recurring) < len(allWeekdays) {
			continue
		}
		if slices.ContainsFunc(allWeekdays, func(day string) bool { return !slices.Contains(entry.Recurring, day) }) {
			continue
		}
		country := entry.Country
		if country == "" {
			country = "(no country)"
		}
		out = append(out, country)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// hasCutoff reports whether a cutoffTimes table names a cut-off on any day: a
// weekday, or a date's overwrite. A weekday listed with no configurations
// means the opposite, and does not count. A table it cannot read counts as one
// that has a cut-off, for the same reason as above.
func hasCutoff(raw json.RawMessage) bool {
	var schedule struct {
		Weekdays []struct {
			Configs []json.RawMessage `json:"cutoffConfigurations"`
		} `json:"weekdays"`
		Overwrites []struct {
			Configs []json.RawMessage `json:"cutoffConfigurations"`
		} `json:"overwrites"`
	}
	if raw == nil {
		return false
	}
	if json.Unmarshal(raw, &schedule) != nil {
		return true
	}
	for _, weekday := range schedule.Weekdays {
		if len(weekday.Configs) > 0 {
			return true
		}
	}
	for _, overwrite := range schedule.Overwrites {
		if len(overwrite.Configs) > 0 {
			return true
		}
	}
	return false
}

// peerConnection is a connection with the source it leaves from, for the rules
// that compare connections of one source kind.
type peerConnection struct {
	edge   *Edge
	source string
	kind   Kind
}

// peerConnections is every connection leaving a source that has a role, in
// snapshot order, except those of a kind in unread. A connection of an offline
// or unknown facility routes nothing, and counting it among the peers would only
// dilute them; a kind with an unread member is a peer group that is missing
// some of its connections, and its median or share would be a guess.
func (n *Network) peerConnections(report Report, unread map[Kind]Bitset) []peerConnection {
	var out []peerConnection
	for i := range n.snap.Edges {
		edge := &n.snap.Edges[i]
		source, ok := n.refs[edge.Source]
		if !ok {
			continue
		}
		kind, ok := report.Roles.kind(source)
		if !ok {
			continue
		}
		if _, partial := unread[kind]; partial {
			continue
		}
		out = append(out, peerConnection{edge: edge, source: n.Facility(source).Label(), kind: kind})
	}
	return out
}

// noCutoff reports connections with no cut-off where their peers have one:
// the other connections from the same kind of source to the same type of target.
func (n *Network) noCutoff(report Report, unread map[Kind]Bitset) []Finding {
	conns := n.peerConnections(report, unread)

	type group struct{ size, with int }
	groups := map[string]*group{}
	has := map[int]bool{}
	cutoff := func(edge *Edge) bool {
		if edge.Cutoffs == nil {
			return false
		}
		known, ok := has[*edge.Cutoffs]
		if !ok {
			known = hasCutoff(n.schedule(edge.Cutoffs))
			has[*edge.Cutoffs] = known
		}
		return known
	}
	key := func(connection peerConnection) string {
		return string(connection.kind) + "\x00" + connection.edge.Target.Type
	}
	for _, connection := range conns {
		tally, ok := groups[key(connection)]
		if !ok {
			tally = &group{}
			groups[key(connection)] = tally
		}
		tally.size++
		if cutoff(connection.edge) {
			tally.with++
		}
	}

	var out []Finding
	for _, connection := range conns {
		if cutoff(connection.edge) {
			continue
		}
		tally := groups[key(connection)]
		// The connection itself has none, so every connection with one is a peer.
		peers := tally.size - 1
		if peers < minPeers || float64(tally.with)/float64(peers) < cutoffPeerShare {
			continue
		}
		peerShare := share(tally.with, peers)
		target := n.targetLabel(connection.edge)
		out = append(out, Finding{
			Rule:       RuleConnectionNoCutoff,
			Subject:    connection.source,
			Facilities: []string{connection.source},
			Detail: fmt.Sprintf("connection %s of %s %s has no cut-off time on any day, though %s of the other %s connections to a %s do",
				connection.edge.ID, connection.source, toTarget(target, connection.edge), peerShare, connection.kind, connection.edge.Target.Type),
			Evidence: map[string]any{"connection": connection.edge.ID, "target": target, "peerKind": string(connection.kind),
				"targetType": connection.edge.Target.Type, "peers": peers, "peersWithCutoff": tally.with, "peerShare": peerShare},
			Next: "Compare it with a peer: a connection without a cut-off lets an order be promised for the same day " +
				"however late it comes in. Add the cut-off, or, if it should have none, suppress it with a connection " +
				"entry that names the connections it is right for, by target, source or category.",
			edge: connection.edge,
		})
	}
	return out
}

// costSample is one fallback cost of one connection, with the group it is
// compared in.
type costSample struct {
	conn   peerConnection
	cost   Cost
	series string
}

// costGroup is the fallback costs of one group of peer connections.
type costGroup struct {
	amounts []float64            // every cost in the group, sorted
	perConn map[string][]float64 // the same, by the connection that carries it
}

// costOutliers reports a fallback cost of zero, or one far from the median of
// its peers'.
//
// Peers are the connections from the same kind of source to the same target (a
// wildcard target is its own target), compared in one currency and one unit: a
// price in euros says nothing about a price in pounds, and a price per kilogram
// nothing about a flat one. A zero is a finding only where the peers are not
// zero too — a tenant that prices nothing has no outliers — and a group too
// small to have a median says nothing.
func (n *Network) costOutliers(report Report, unread map[Kind]Bitset) []Finding {
	var samples []costSample
	bySeries := map[string]*costGroup{}
	for _, connection := range n.peerConnections(report, unread) {
		for _, cost := range connection.edge.Costs {
			series := strings.Join([]string{string(connection.kind), connection.edge.Target.Type, connection.edge.Target.FacilityRef,
				cost.Currency, cost.Unit}, "\x00")
			samples = append(samples, costSample{conn: connection, cost: cost, series: series})
			group := seriesGroup(bySeries, series)
			group.amounts = append(group.amounts, cost.Amount)
			group.perConn[connection.edge.ID] = append(group.perConn[connection.edge.ID], cost.Amount)
		}
	}
	for _, group := range bySeries {
		slices.Sort(group.amounts)
	}

	var out []Finding
	for _, sample := range samples {
		// A connection is not its own peer: with several costs in one group it
		// would otherwise pad the peer count and move the median it is judged by.
		group := bySeries[sample.series]
		own := group.perConn[sample.conn.edge.ID]
		peers := len(group.perConn) - 1
		if peers < minPeers {
			continue
		}
		med := medianWithout(group.amounts, own)
		if med <= 0 {
			continue
		}
		var why string
		switch amount := sample.cost.Amount; {
		case amount == 0:
			why = "is zero"
		case amount > med*costOutlierFactor:
			why = fmt.Sprintf("is %.1f× the peer median", amount/med)
		case amount < med/costOutlierFactor:
			why = fmt.Sprintf("is %.1f× below the peer median", med/amount)
		default:
			continue
		}
		unit := ""
		if sample.cost.Unit != "" {
			unit = " per " + sample.cost.Unit
		}
		target := n.targetLabel(sample.conn.edge)
		evidence := map[string]any{"connection": sample.conn.edge.ID, "target": target, "cost": sample.cost.Amount,
			"currency": sample.cost.Currency, "peerMedian": med, "peers": peers, "peerKind": string(sample.conn.kind),
			"targetType": sample.conn.edge.Target.Type}
		if sample.cost.Unit != "" {
			evidence["unit"] = sample.cost.Unit
		}
		out = append(out, Finding{
			Rule:       RuleConnectionCostOutlier,
			Subject:    sample.conn.source,
			Facilities: []string{sample.conn.source},
			Detail: fmt.Sprintf("connection %s of %s %s has a fallback cost of %g %s%s, which %s (median %g over %s)",
				sample.conn.edge.ID, sample.conn.source, toTarget(target, sample.conn.edge), sample.cost.Amount, sample.cost.Currency, unit,
				why, med, plural(peers, "peer")),
			Evidence: evidence,
			Next: "A cost far below its peers wins every rating that weighs cost, and one far above never wins. " +
				"Check the value and its decimal places in the connection's fallbackCosts; if it is meant, " +
				"suppress it with a connection entry that names the connections priced this way, by target, " +
				"source or category.",
			edge: sample.conn.edge,
		})
	}
	return out
}

// seriesGroup is the group of one series, made on its first cost.
func seriesGroup(bySeries map[string]*costGroup, series string) *costGroup {
	group := bySeries[series]
	if group == nil {
		group = &costGroup{perConn: map[string][]float64{}}
		bySeries[series] = group
	}
	return group
}

// median is the middle of a sorted list, the mean of the two middle ones when
// it has an even number.
func median(sorted []float64) float64 {
	count := len(sorted)
	if count == 0 {
		return 0
	}
	if count%2 == 1 {
		return sorted[count/2]
	}
	return (sorted[count/2-1] + sorted[count/2]) / 2
}

// medianWithout is the median of sorted with the values in own taken out, one
// occurrence each.
func medianWithout(sorted, own []float64) float64 {
	if len(own) == 1 {
		// The common case, taken without a copy: dropping one occurrence of a
		// value from a sorted list leaves the same list whichever it was.
		i := sort.SearchFloat64s(sorted, own[0])
		count := len(sorted) - 1
		at := func(rank int) float64 {
			if rank >= i {
				rank++
			}
			return sorted[rank]
		}
		switch {
		case count == 0:
			return 0
		case count%2 == 1:
			return at(count / 2)
		default:
			return (at(count/2-1) + at(count/2)) / 2
		}
	}
	rest := slices.Clone(sorted)
	for _, value := range own {
		i := sort.SearchFloat64s(rest, value)
		rest = slices.Delete(rest, i, i+1)
	}
	return median(rest)
}

// flatCosts is the amounts of a connection's costs that are charged per
// transfer, the only ones a plain number such as maxCost can be set against.
func flatCosts(edge *Edge) []Cost {
	var out []Cost
	for _, cost := range edge.Costs {
		if cost.Unit == "" {
			out = append(out, cost)
		}
	}
	return out
}

// costCurrencies lists the currencies the snapshot's flat costs are in, sorted.
func (n *Network) costCurrencies() []string {
	seen := map[string]bool{}
	for i := range n.snap.Edges {
		for _, cost := range flatCosts(&n.snap.Edges[i]) {
			seen[cost.Currency] = true
		}
	}
	out := sortedStrings(seen)
	return out
}

// withinCost reports whether the connection has a flat cost of at most ceiling.
func withinCost(edge *Edge, ceiling float64) bool {
	return slices.ContainsFunc(flatCosts(edge), func(cost Cost) bool { return cost.Amount <= ceiling })
}

// cannotJudgeCost says why an expectation with a maxCost cannot be judged, ""
// when it can. Counting no connection at all would misjudge both bounds: an
// atLeast would report every facility it is about as unreached, a finding about
// the snapshot rather than the network, and an atMost would pass silently, the
// worse failure for an exclusion invariant.
func (n *Network) cannotJudgeCost(exp Expectation) string {
	if exp.reach().MaxCost == nil {
		return ""
	}
	if !n.snap.HasConnectionDetails() {
		return "maxCost needs costs, and " + snapshotPredatesDetails
	}
	currencies := n.costCurrencies()
	if len(currencies) == 0 {
		return "maxCost needs costs, and no connection in the snapshot has a flat fallback cost"
	}
	// maxCost is a bare number, so it can only be read in one currency.
	if len(currencies) > 1 {
		return fmt.Sprintf("maxCost has no currency, and the snapshot's connections are priced in %s", strings.Join(currencies, ", "))
	}
	return ""
}
