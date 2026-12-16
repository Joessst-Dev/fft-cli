package network

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Joessst-Dev/fft-cli/internal/shellquote"
)

// The rule ids. They are part of the output contract: a CI job suppresses a
// finding by its rule id, and an agent branches on it.
const (
	RuleNoSource      = "no-source"
	RulePeerCoverage  = "peer-coverage"
	RuleDanglingRef   = "dangling-ref"
	RuleOfflineRef    = "offline-ref"
	RuleDuplicateEdge = "duplicate-edge"
	// RuleExpect reports a declared expectation a facility does not meet.
	RuleExpect = "expect"
	// RuleConfigDrift reports a config file the network has moved away from.
	RuleConfigDrift = "config-drift"
)

// RuleIDs are the rules a check runs, in the order it reports them.
func RuleIDs() []string {
	return []string{RuleNoSource, RulePeerCoverage, RuleFacilityUngrouped, RuleExpect, RuleDanglingRef, RuleOfflineRef,
		RuleDuplicateEdge, RuleStrategyInUse, RuleStrategyCategory, RuleStrategyInactive, RuleStrategyExpired,
		RuleStrategyFallback, RuleStrategyNoRating, RuleToolkitHardcodeID,
		RuleConnectionNeverDelivers, RuleConnectionNoCutoff, RuleConnectionCostOutlier, RuleConfigDrift}
}

// Finding is one problem a check found.
type Finding struct {
	Rule string `json:"rule"`
	// Subject is what the finding is about: a facility's tenant id, a reference
	// that resolves to nothing, or a connection's source.
	Subject string `json:"subject"`
	// Facilities are the facilities involved, by tenant id where they have one.
	Facilities []string `json:"facilities,omitempty"`
	// Profiles are the order profiles the finding holds for, when it depends on
	// the order at all.
	Profiles []string `json:"profiles,omitempty"`
	Detail   string   `json:"detail"`
	// Evidence is what the finding was concluded from: counts, shares, the ids
	// of the connections involved.
	Evidence map[string]any `json:"evidence,omitempty"`
	// Next is what a person, or an agent, should look at first.
	Next string `json:"next"`
	// State is the kind of case a finding is, for a rule that tells them apart: an
	// offline-ref finding is "closed", "temporary" or "unknown" once offline.closedSince
	// names a field, and has none without it. Other rules leave it empty. It is also
	// in Evidence["state"], where the other facts are.
	State string `json:"state,omitempty"`

	// edge is the connection a connection-* finding is about, for a connection
	// suppression to match. It is not output: Evidence names it by id.
	edge *Edge
}

// The states of an offline-ref finding.
const (
	// StateClosed: the facility's closing date is today or has passed.
	StateClosed = "closed"
	// StateTemporary: the closing date lies ahead.
	StateTemporary = "temporary"
	// StateUnknown: closedSince is configured and the facility carries no date.
	StateUnknown = "unknown"
)

// Coverage is how many of a peer group's stores some source of one kind
// reaches, for the profile where the fewest are.
type Coverage struct {
	Kind    Kind   `json:"kind"`
	Group   string `json:"group"`
	Have    int    `json:"have"`
	Size    int    `json:"size"`
	Profile string `json:"profile"`
}

// Report is a check's result: what it decided about the network, and what it
// found.
type Report struct {
	Roles    Roles
	Peers    []PeerGroup
	Profiles []ProfileCount
	// Coverage is reported because the outlier rule cannot see a gap most of a
	// peer group shares: 20% coverage is no outlier, and is a finding for a
	// person to judge.
	Coverage []Coverage
	Findings []Finding
	// Suppressed are the findings a suppression in force accepted. They are
	// counted on stderr, so a suppression can never hide that it is hiding.
	Suppressed []Finding
	// SuppressedBy is, for each of Suppressed, the index in the config's
	// Suppress of the suppression that accepted it. Where two suppressions
	// match one finding the first in the file takes it, so each finding is
	// counted once and the counts per suppression add up to len(Suppressed).
	SuppressedBy []int
	// Skipped are the rules, and the expectations, the check could not run, or
	// ran on part of the network only, because the snapshot predates what they
	// read or its scope left it out. They are named on stderr: a rule that did not
	// run found nothing, and the two must not look alike.
	Skipped []Skipped
}

// Check runs the rules config selects over the network.
func (n *Network) Check(config Config) Report {
	report := Report{Roles: n.InferRoles(config)}
	report.Peers = n.InferPeers(config, report.Roles)
	report.Profiles = n.InferProfiles(config)

	run := func(rule string) bool { return len(config.Rules) == 0 || slices.Contains(config.Rules, rule) }

	if run(RuleNoSource) || run(RulePeerCoverage) {
		n.checkCoverage(config, &report, run)
	}
	if run(RuleFacilityUngrouped) {
		report.Findings = append(report.Findings, n.ungrouped(config, report)...)
	}
	if run(RuleDanglingRef) {
		report.Findings = append(report.Findings, n.danglingRefs()...)
	}
	if run(RuleOfflineRef) {
		report.Findings = append(report.Findings, n.offlineRefs(config)...)
	}
	if run(RuleDuplicateEdge) {
		report.Findings = append(report.Findings, n.duplicateEdges()...)
	}
	if run(RuleExpect) {
		findings, skipped := n.expectations(config, report)
		report.Findings = append(report.Findings, findings...)
		report.Skipped = append(report.Skipped, skipped...)
	}
	if slices.ContainsFunc(RuleIDs(), func(id string) bool { return strings.HasPrefix(id, "strategy-") && run(id) }) ||
		run(RuleToolkitHardcodeID) {
		report.Findings = append(report.Findings, n.strategyRules(run)...)
	}
	if slices.ContainsFunc(connectionRuleIDs, run) {
		findings, skipped := n.connectionRules(report, run)
		report.Findings = append(report.Findings, findings...)
		report.Skipped = append(report.Skipped, skipped...)
	}
	if run(RuleConfigDrift) && config.FromFile {
		findings, skipped := n.drift(config, report)
		report.Findings = append(report.Findings, findings...)
		report.Skipped = append(report.Skipped, skipped...)
	}
	report.Skipped = append(report.Skipped, n.partialSkips(run)...)

	conns := n.connectionMatchers(config, report)
	kept := report.Findings[:0]
	for _, finding := range report.Findings {
		if by, ok := n.suppressedBy(config, conns, finding); ok {
			report.Suppressed = append(report.Suppressed, finding)
			report.SuppressedBy = append(report.SuppressedBy, by)
		} else {
			kept = append(kept, finding)
		}
	}
	report.Findings = kept

	// By rule, then by subject: the same snapshot gives the same report, line for
	// line, so two runs can be diffed.
	order := RuleIDs()
	slices.SortStableFunc(report.Findings, func(left, right Finding) int {
		return cmp.Or(cmp.Compare(slices.Index(order, left.Rule), slices.Index(order, right.Rule)),
			strings.Compare(left.Subject, right.Subject))
	})
	return report
}

// checkCoverage runs the two reachability rules into report, and fills its
// coverage.
func (n *Network) checkCoverage(config Config, report *Report, run func(rule string) bool) {
	kinds, skipped := n.scopeKinds(*report, []Kind{KindHub, KindSupplier}, run)
	report.Skipped = append(report.Skipped, skipped...)
	found := n.coverage(config, *report, kinds)
	report.Coverage = found.coverage
	if run(RuleNoSource) {
		// A store is unreached only if no source reaches it, which nobody can
		// say while some sources' connections are unread: the one that reaches
		// it may be among them.
		if unread := n.unreadOf(report.Roles.Hubs, report.Roles.Stores, report.Roles.Suppliers); !unread.Empty() {
			report.Skipped = append(report.Skipped, Skipped{Rule: RuleNoSource, Reason: n.scopeReason(unread)})
		} else {
			report.Findings = append(report.Findings, found.noSource...)
		}
	}
	if run(RulePeerCoverage) {
		report.Findings = append(report.Findings, found.peer...)
	}
}

// coverGroup is every connection from one kind of source that applies to the
// same orders: the targets they reach together, and the order-dependent entries
// they share. A network of a hundred thousand connections has a few hundred of
// these, which is what makes checking every profile affordable.
type coverGroup struct {
	kind Kind
	rep  Edge
	mask Bitset
}

func (n *Network) coverGroups(roles Roles) []*coverGroup {
	byKey := map[string]*coverGroup{}
	var groups []*coverGroup
	for i := range n.snap.Edges {
		edge := &n.snap.Edges[i]
		source, ok := n.refs[edge.Source]
		if !ok || edge.Target.Type == TypeCustomer {
			continue
		}
		kind, ok := roles.kind(source)
		if !ok {
			continue
		}

		var key strings.Builder
		key.WriteString(string(kind))
		dependent := orderDependent(edge.Context, &key)

		group, ok := byKey[key.String()]
		if !ok {
			group = &coverGroup{kind: kind, rep: Edge{Context: dependent}, mask: n.empty()}
			byKey[key.String()] = group
			groups = append(groups, group)
		}
		group.mask.Or(n.StaticTargets(edge))
	}
	return groups
}

// orderDependent is the entries of a context whose verdict depends on the
// order, each also written to key, so that connections with the same ones
// share a key.
func orderDependent(context []ContextEntry, key *strings.Builder) []ContextEntry {
	var dependent []ContextEntry
	for _, entry := range context {
		if knownOperator(entry.Operator) && (entry.Type == ContextFacility || entry.Type == ContextFacilityGroup) {
			continue
		}
		dependent = append(dependent, entry)
		fmt.Fprintf(key, "|%s %s %d", entry.Type, entry.Operator, entry.Values)
	}
	return dependent
}

// profileReach is what each kind of source reaches for one order profile.
type profileReach struct {
	// reach is what a kind's connections lead to whatever the order's items and
	// recipient.
	reach map[Kind]Bitset
	// conditional is what some connection leads to only for some items or
	// recipients, from any kind; conditionalBy splits it by kind, because a hub
	// that reaches a store only for some items has not left it out, and a
	// peer-coverage finding must not say it did.
	conditional   Bitset
	conditionalBy map[Kind]Bitset
}

// any is what some source reaches, of whatever kind.
func (pr profileReach) any() Bitset {
	out := pr.reach[KindHub].Clone()
	out.Or(pr.reach[KindStore])
	out.Or(pr.reach[KindSupplier])
	return out
}

// reachFor resolves every cover group for one profile. The rules and the
// report's coverage matrix both read it, so a picture of the network cannot
// disagree with the check.
func (n *Network) reachFor(groups []*coverGroup, profile Profile) profileReach {
	result := profileReach{
		reach:         map[Kind]Bitset{KindHub: n.empty(), KindStore: n.empty(), KindSupplier: n.empty()},
		conditional:   n.empty(),
		conditionalBy: map[Kind]Bitset{KindHub: n.empty(), KindStore: n.empty(), KindSupplier: n.empty()},
	}
	for _, group := range groups {
		switch outcome, _ := n.Applies(&group.rep, profile); outcome {
		case Applies:
			result.reach[group.kind].Or(group.mask)
		case Conditional:
			result.conditional.Or(group.mask)
			result.conditionalBy[group.kind].Or(group.mask)
		}
	}
	return result
}

// gap is one store's coverage problem, collected across profiles.
type gap struct {
	profiles    []string
	conditional bool
	group       string
	share       string
}

// coverageFindings is what [Network.coverage] finds: the findings of each of
// the two reachability rules, and the worst coverage of each kind and peer
// group.
type coverageFindings struct {
	noSource []Finding
	peer     []Finding
	coverage []Coverage
}

// coverage runs the two reachability rules: no-source (no online source
// reaches a store at all) and peer-coverage (a store lacks a kind of source
// nearly all of its peers have).
//
// kinds are the source kinds peer-coverage judges: those whose connections the
// snapshot holds in full.
func (n *Network) coverage(config Config, report Report, kinds []Kind) coverageFindings {
	groups := n.coverGroups(report.Roles)
	tally := coverageTally{
		none:    map[int]*gap{},
		lacking: map[Kind]map[int]*gap{KindHub: {}, KindSupplier: {}},
		worst:   map[string]*Coverage{},
	}
	for _, profileCount := range report.Profiles {
		n.profileCoverage(config, report, kinds, groups, profileCount.Profile, &tally)
	}

	all := len(report.Profiles)
	var found coverageFindings
	found.noSource = n.noSourceFindings(tally.none, all)
	for _, kind := range kinds {
		found.peer = append(found.peer, n.peerFindings(kind, tally.lacking[kind], all)...)
	}

	for _, worstCoverage := range tally.worst {
		found.coverage = append(found.coverage, *worstCoverage)
	}
	slices.SortFunc(found.coverage, func(left, right Coverage) int {
		return cmp.Or(strings.Compare(string(left.Kind), string(right.Kind)), cmp.Compare(right.Size, left.Size),
			strings.Compare(left.Group, right.Group))
	})
	return found
}

// coverageTally is what [Network.coverage] collects across profiles: the
// stores no source reaches, the ones a kind of source leaves out, and the
// worst coverage of each kind and peer group.
type coverageTally struct {
	none    map[int]*gap
	lacking map[Kind]map[int]*gap
	worst   map[string]*Coverage
}

// profileCoverage adds what one profile's reach leaves out to tally.
func (n *Network) profileCoverage(config Config, report Report, kinds []Kind, groups []*coverGroup, profile Profile, tally *coverageTally) {
	resolved := n.reachFor(groups, profile)
	reach, conditional, conditionalBy := resolved.reach, resolved.conditional, resolved.conditionalBy

	reached := resolved.any()
	report.Roles.Stores.Each(func(i int) {
		if reached.Has(i) {
			return
		}
		found, ok := tally.none[i]
		if !ok {
			found = &gap{}
			tally.none[i] = found
		}
		found.profiles = append(found.profiles, profile.String())
		found.conditional = found.conditional || conditional.Has(i)
	})

	for _, kind := range kinds {
		sources := report.Roles.Hubs
		if kind == KindSupplier {
			sources = report.Roles.Suppliers
		}
		if sources.Empty() {
			continue
		}
		for _, peerGroup := range report.Peers {
			n.peerGroupCoverage(config, kind, peerGroup, reach[kind], conditionalBy[kind], profile, tally)
		}
	}
}

// peerGroupCoverage adds what a kind of source, reaching reach for profile,
// leaves out of one peer group to tally.
func (n *Network) peerGroupCoverage(config Config, kind Kind, peerGroup PeerGroup, reach, conditional Bitset, profile Profile, tally *coverageTally) {
	covered := peerGroup.members.Clone()
	covered.And(reach)
	have := covered.Count()

	key := string(kind) + "\x00" + peerGroup.Key
	if worstSoFar, ok := tally.worst[key]; !ok || have < worstSoFar.Have {
		tally.worst[key] = &Coverage{Kind: kind, Group: peerGroup.Key, Have: have, Size: peerGroup.Size, Profile: profile.String()}
	}

	if peerGroup.Size < config.PeerMinSize || float64(have)/float64(peerGroup.Size) < config.PeerShare || have == peerGroup.Size {
		return
	}
	missing := peerGroup.members.Clone()
	missing.AndNot(reach)
	lacking := tally.lacking[kind]
	missing.Each(func(i int) {
		found, ok := lacking[i]
		if !ok {
			found = &gap{group: peerGroup.Key, share: share(have, peerGroup.Size)}
			lacking[i] = found
		}
		found.profiles = append(found.profiles, profile.String())
		found.conditional = found.conditional || conditional.Has(i)
	})
}

// noSourceFindings is a no-source finding for each store no source reaches,
// in index order; all is the number of profiles checked.
func (n *Network) noSourceFindings(none map[int]*gap, all int) []Finding {
	var out []Finding
	for _, i := range sortedKeys(none) {
		storeGap := none[i]
		facility := n.Facility(i)
		detail := "no online source reaches it"
		if storeGap.conditional {
			detail += ", except connections that depend on an item's category or the recipient"
		}
		out = append(out, Finding{
			Rule:       RuleNoSource,
			Subject:    facility.Label(),
			Facilities: []string{facility.Label()},
			Profiles:   storeGap.profiles,
			Detail:     fmt.Sprintf("%s, for %d of %d order profiles", detail, len(storeGap.profiles), all),
			Evidence:   map[string]any{"profiles": len(storeGap.profiles), "of": all, "conditional": storeGap.conditional},
			Next: "Read the connections that should reach it — the hubs' and suppliers' — and find the " +
				"context entry or exclusion that leaves it out. Fixing it is the network owner's decision.",
		})
	}
	return out
}

// peerFindings is a peer-coverage finding for each store a kind of source
// leaves out, in index order; all is the number of profiles checked.
func (n *Network) peerFindings(kind Kind, lacking map[int]*gap, all int) []Finding {
	var out []Finding
	for _, i := range sortedKeys(lacking) {
		storeGap := lacking[i]
		facility := n.Facility(i)
		detail := fmt.Sprintf("no %s reaches it, though one reaches %s of its peers in %s",
			kind, storeGap.share, storeGap.group)
		if storeGap.conditional {
			detail += ", except connections that depend on an item's category or the recipient"
		}
		out = append(out, Finding{
			Rule:       RulePeerCoverage,
			Subject:    facility.Label(),
			Facilities: []string{facility.Label()},
			Profiles:   storeGap.profiles,
			Detail:     detail,
			Evidence: map[string]any{"kind": string(kind), "peerGroup": storeGap.group, "peerShare": storeGap.share,
				"profiles": len(storeGap.profiles), "of": all, "conditional": storeGap.conditional},
			Next: fmt.Sprintf("Compare it with a peer in %s that a %s does reach: the difference is in "+
				"the %s's connections — a context entry, an exclusion, or a group it is missing from.",
				storeGap.group, kind, kind),
		})
	}
	return out
}

// danglingRefs reports every reference a connection makes to something the
// snapshot does not have: a facility, a group, or a tag value no tag allows.
func (n *Network) danglingRefs() []Finding {
	type use struct {
		what        string
		connections []string
		sources     map[string]bool
	}
	uses := map[string]*use{}
	note := func(what, ref string, edge *Edge) {
		key := what + "\x00" + ref
		refUse, ok := uses[key]
		if !ok {
			refUse = &use{what: what, sources: map[string]bool{}}
			uses[key] = refUse
		}
		refUse.connections = append(refUse.connections, edge.ID)
		refUse.sources[n.label(edge.Source)] = true
	}

	allowed := map[string]bool{}
	for _, tag := range n.snap.Tags {
		for _, value := range tag.AllowedValues {
			allowed[value] = true
		}
	}

	for i := range n.snap.Edges {
		n.noteDangling(&n.snap.Edges[i], allowed, note)
	}

	var out []Finding
	for _, key := range sortedStrings(uses) {
		refUse := uses[key]
		ref := key[strings.IndexByte(key, 0)+1:]
		out = append(out, Finding{
			Rule:       RuleDanglingRef,
			Subject:    ref,
			Facilities: sortedStrings(refUse.sources),
			Detail: fmt.Sprintf("the %s %s names nothing in the network, in %s",
				refUse.what, ref, plural(len(refUse.connections), "connection")),
			Evidence: map[string]any{"kind": refUse.what, "connections": capped(refUse.connections)},
			Next: "It was deleted or mistyped. A positive entry naming only it matches nothing; " +
				"an exclusion or NOT naming it does nothing. Correct it or remove it.",
		})
	}
	return out
}

// noteDangling notes each reference of edge to something the snapshot does
// not have; allowed are the values the tags allow.
func (n *Network) noteDangling(edge *Edge, allowed map[string]bool, note func(what, ref string, edge *Edge)) {
	if ref := edge.Target.FacilityRef; ref != "" && !n.has(ref) {
		note("target facility", ref, edge)
	}
	for _, ref := range edge.Target.ExcludedFacilities {
		if !n.has(ref) {
			note("excluded facility", ref, edge)
		}
	}
	for _, group := range edge.Target.ExcludedGroups {
		if !n.HasGroup(group) {
			note("excluded facility group", group, edge)
		}
	}
	for _, entry := range edge.Context {
		n.noteDanglingValues(edge, entry, allowed, note)
	}
}

// noteDanglingValues is [Network.noteDangling] for the values of one context
// entry of edge.
func (n *Network) noteDanglingValues(edge *Edge, entry ContextEntry, allowed map[string]bool, note func(what, ref string, edge *Edge)) {
	for _, value := range n.Values(entry) {
		switch {
		case entry.Type == ContextFacility && !n.has(value):
			note("FACILITY context value", value, edge)
		case entry.Type == ContextFacilityGroup && !n.HasGroup(value):
			note("FACILITY_GROUP context value", value, edge)
		case entry.Type == ContextTag && len(allowed) > 0 && !allowed[value]:
			note("TAG_REFERENCE context value", value, edge)
		}
	}
}

// offlineRefs reports every offline facility a connection still leads to, once
// per facility: an explicit target, or a positive FACILITY context value. With
// config.OfflineClosedSince it also says whether the facility is closed, closes
// later, or has no date to tell by.
func (n *Network) offlineRefs(config Config) []Finding {
	refs := map[int][]string{}
	// One set for every connection, cleared between them: a set that
	// namedFacilities returned would escape, and allocate once per connection.
	named := map[int]bool{}
	for i := range n.snap.Edges {
		clear(named)
		n.namedFacilities(&n.snap.Edges[i], named)
		n.noteOffline(refs, named, &n.snap.Edges[i])
	}

	var out []Finding
	for _, j := range sortedKeys(refs) {
		facility := n.Facility(j)
		finding := Finding{
			Rule:       RuleOfflineRef,
			Subject:    facility.Label(),
			Facilities: []string{facility.Label()},
			Detail: fmt.Sprintf("it is %s, and %s still lead to it",
				strings.ToLower(facility.Status), plural(len(refs[j]), "connection")),
			Evidence: map[string]any{"status": facility.Status, "connections": capped(refs[j])},
			Next: "If it is gone for good, its connections and the context entries naming it are dead " +
				"weight; if it is coming back, nothing needs doing.",
		}
		if config.OfflineClosedSince != "" {
			n.classifyOffline(&finding, config, n.field(j, config.OfflineClosedSince), len(refs[j]))
		}
		out = append(out, finding)
	}
	return out
}

// noteOffline adds edge to refs under each offline facility of named, the
// facilities it names.
func (n *Network) noteOffline(refs map[int][]string, named map[int]bool, edge *Edge) {
	for j := range named {
		if !n.Facility(j).Online() {
			refs[j] = append(refs[j], edge.ID)
		}
	}
}

// namedFacilities adds to named the facilities edge leads to by name: its
// explicit target and its positive FACILITY context values.
func (n *Network) namedFacilities(edge *Edge, named map[int]bool) {
	if j, ok := n.refs[edge.Target.FacilityRef]; ok && edge.Target.FacilityRef != "" {
		named[j] = true
	}
	for _, entry := range edge.Context {
		if entry.Type != ContextFacility || entry.Operator != "" {
			continue
		}
		for _, value := range n.Values(entry) {
			n.addKnown(named, value)
		}
	}
}

// addKnown adds the facility ref names to set, when the snapshot has it.
func (n *Network) addKnown(set map[int]bool, ref string) {
	if j, ok := n.refs[ref]; ok {
		set[j] = true
	}
}

// classifyOffline tells an offline-ref finding apart by the day its facility
// closed (raw is the facility's value of the closedSince field).
func (n *Network) classifyOffline(finding *Finding, config Config, raw string, connections int) {
	leads := verb(connections, "still leads", "still lead")
	closed, ok := parseDay(raw)
	if !ok {
		finding.State = StateUnknown
		finding.Next = fmt.Sprintf("Set %s on the facility: a past date marks it closed, a future one temporarily offline.",
			config.OfflineClosedSince)
	} else {
		day := closed.Format(time.DateOnly)
		finding.Evidence["closedSince"] = day
		now := config.Now
		if now.IsZero() {
			now = time.Now()
		}
		// Calendar days, in now's own location, as Date.Passed compares them.
		year, month, dayOfMonth := now.Date()
		if !time.Date(year, month, dayOfMonth, 0, 0, 0, 0, time.UTC).Before(closed) {
			finding.State = StateClosed
			finding.Detail = fmt.Sprintf("closed since %s, %s %s to it", day, plural(connections, "connection"), leads)
			finding.Next = "Its connections and the context entries naming it are dead weight: remove them."
		} else {
			finding.State = StateTemporary
			finding.Detail = fmt.Sprintf("offline until it closes on %s, and %s %s to it", day, plural(connections, "connection"), leads)
			finding.Next = "It is closing later, so nothing needs doing yet."
		}
	}
	finding.Evidence["state"] = finding.State
}

// parseDay reads the day a facility closed: YYYY-MM-DD, or an RFC 3339
// timestamp, which custom attributes often hold. The result is that calendar
// day at UTC midnight, as [Date] is, so that the two compare.
func parseDay(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if parsed, err := time.Parse(time.DateOnly, raw); err == nil {
		return parsed, true
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		year, month, day := parsed.Date()
		return time.Date(year, month, day, 0, 0, 0, 0, time.UTC), true
	}
	return time.Time{}, false
}

// duplicateEdges reports connections of one source that are the same
// connection: the same target, the same exclusions and the same context, in
// whatever order.
func (n *Network) duplicateEdges() []Finding {
	byKey := map[string][]string{}
	edges := map[string][]*Edge{}
	for i := range n.snap.Edges {
		edge := &n.snap.Edges[i]
		key := n.edgeKey(edge)
		byKey[key] = append(byKey[key], edge.ID)
		edges[key] = append(edges[key], edge)
	}
	var out []Finding
	for _, key := range sortedStrings(byKey) {
		ids := byKey[key]
		if len(ids) < 2 {
			continue
		}
		source := n.label(key[:strings.IndexByte(key, 0)])
		finding := Finding{
			Rule:       RuleDuplicateEdge,
			Subject:    source,
			Facilities: []string{source},
			Detail:     fmt.Sprintf("%d connections of %s are the same connection: %s", len(ids), source, strings.Join(capped(ids), ", ")),
			// Uncapped, unlike the other findings' evidence: a baseline matches the
			// group id by id, and a capped window would shift when one copy is
			// deleted, reading a shrunk group as new. A group is bounded by one
			// facility's connections; only the prose is cut short.
			Evidence: map[string]any{"connections": ids},
			Next:     "Keep one. Which one the router uses is not defined, so a later edit to one of them may not take effect.",
		}
		// The transit time is not part of the key — the router cannot tell the
		// connections apart either way — but "keep one" would silently drop one of
		// two transit configurations, so say that they differ.
		if transits := distinctTransits(edges[key]); len(transits) > 1 {
			finding.Detail += fmt.Sprintf(", with different transit times (%s)", strings.Join(transits, "; "))
			finding.Evidence["transit"] = transits
			finding.Next = "Keep one, the one with the right transit time. Which one the router uses is not defined, so a later edit to one of them may not take effect."
		}
		out = append(out, finding)
	}
	return out
}

// distinctTransits lists the different transit times of edges, as "1-2 days"
// in the order the edges come, "none" for a connection without one.
func distinctTransits(edges []*Edge) []string {
	var out []string
	for _, edge := range edges {
		transit := "none"
		if edge.Transit != nil {
			transit = transitDays(edge.Transit)
		}
		if !slices.Contains(out, transit) {
			out = append(out, transit)
		}
	}
	return out
}

// transitDays is a transit time for a sentence, as "1-2 days".
func transitDays(transit *Transit) string { return fmt.Sprintf("%g-%g days", transit.Min, transit.Max) }

// edgeKey is what makes two connections the same connection.
func (n *Network) edgeKey(edge *Edge) string {
	sorted := func(values []string) string {
		values = slices.Clone(values)
		slices.Sort(values)
		return strings.Join(values, ",")
	}
	entries := make([]string, len(edge.Context))
	for i, entry := range edge.Context {
		entries[i] = entry.Type + " " + entry.Operator + " " + sorted(n.Values(entry))
	}
	slices.Sort(entries)
	return strings.Join([]string{edge.Source, edge.Target.Type, edge.Target.FacilityRef,
		sorted(edge.Target.ExcludedFacilities), sorted(edge.Target.ExcludedGroups),
		strings.Join(entries, ";")}, "\x00")
}

func (n *Network) has(ref string) bool {
	_, ok := n.refs[ref]
	return ok
}

// label names a facility reference for a person: its tenant id when the
// snapshot knows it, the reference itself otherwise.
func (n *Network) label(ref string) string {
	if i, ok := n.refs[ref]; ok {
		return n.Facility(i).Label()
	}
	return ref
}

// maxEvidence caps the connection ids a finding lists. A dangling group can be
// named by thousands of connections; the count is in the detail.
const maxEvidence = 10

func capped(ids []string) []string {
	if len(ids) <= maxEvidence {
		return ids
	}
	return ids[:maxEvidence]
}

func verb(count int, one, many string) string {
	if count == 1 {
		return one
	}
	return many
}

func plural(count int, noun string) string {
	if count == 1 {
		return "1 " + noun
	}
	// facility → facilities; the nouns passed here are fft's own and all regular
	// otherwise. A user-chosen role name must never come through here — see roleCount.
	if stem, ok := strings.CutSuffix(noun, "y"); ok && !strings.ContainsAny(stem[len(stem)-1:], "aeiou") {
		return fmt.Sprintf("%d %sies", count, stem)
	}
	return fmt.Sprintf("%d %ss", count, noun)
}

// roleCount phrases count members of a role. The built-ins keep their own noun, but
// a custom role is the user's word, which fft cannot inflect: appending an s
// mangles any word that ends in s, x, ch or sh, so it is named as a role of
// facilities instead.
func roleCount(count int, role string) string {
	if slices.Contains(roleNames, role) {
		return plural(count, role)
	}
	return fmt.Sprintf("%s in role %q", plural(count, "facility"), role)
}

// roleNouns is the plural noun phrase for a role, for prose with no count.
func roleNouns(role string) string {
	if slices.Contains(roleNames, role) {
		return role + "s"
	}
	return fmt.Sprintf("facilities in role %q", role)
}

func sortedKeys[V any](byKey map[int]V) []int {
	keys := make([]int, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

func sortedStrings[V any](byKey map[string]V) []string {
	keys := make([]string, 0, len(byKey))
	for key := range byKey {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	return keys
}

// suppressedBy is the index in config.Suppress of the first suppression in force
// that accepts finding, and whether one does: same rule (or expectation name), and the
// same subject, for a where suppression a subject that is a facility the
// selector picks, or for a connection suppression a finding about a connection
// it describes. conns holds the connection matchers, by the index of their
// suppression.
//
// The first match, not every match: a finding is attributed to one
// suppression, so a report's per-suppression counts sum to the findings
// suppressed, and a suppression a broader one above it shadows shows zero.
func (n *Network) suppressedBy(config Config, conns map[int]connectionMatcher, finding Finding) (int, bool) {
	for i, suppression := range config.Suppress {
		if n.suppresses(suppression, conns, i, &finding) {
			return i, true
		}
	}
	return -1, false
}

// suppresses reports whether suppression, the i-th, accepts finding; conns
// holds the connection matchers by the index of their suppression.
func (n *Network) suppresses(suppression Suppression, conns map[int]connectionMatcher, i int, finding *Finding) bool {
	rule := suppression.Rule == finding.Rule || (finding.Rule == RuleExpect && finding.Evidence["expectation"] == suppression.Rule)
	if !rule {
		return false
	}
	if suppression.Connection != nil {
		return finding.edge != nil && conns[i].matches(n, finding.edge)
	}
	if len(suppression.Where) > 0 {
		facilityIndex, ok := n.lookupAny(finding.Subject)
		return ok && n.matches(facilityIndex, suppression.Where)
	}
	if suppression.Facility == finding.Subject {
		return true
	}
	facilityIndex, ok := n.lookupAny(suppression.Facility)
	return ok && n.Facility(facilityIndex).Label() == finding.Subject
}

// roleSet is the facilities a check decided play role, and whether role is one
// at all. An undefined name must not read as some other role: that would check
// an expectation against the wrong facilities and pass or fail it for nothing.
func (r Report) roleSet(role string) (Bitset, bool) { return r.Roles.set(role) }

// set is the facilities that play role; see [Report.roleSet].
func (r Roles) set(role string) (Bitset, bool) {
	switch Kind(role) {
	case KindHub:
		return r.Hubs, true
	case KindSupplier:
		return r.Suppliers, true
	case KindStore:
		return r.Stores, true
	}
	set, ok := r.Custom[role]
	return set, ok
}

// undefinedRole is the finding for an expectation naming a role nobody defined.
// Validate refuses such a file, so only a config built in code gets here; it
// says so rather than letting the expectation pass for lack of members.
func undefinedRole(exp Expectation, role string) Finding {
	return Finding{
		Rule:     RuleExpect,
		Subject:  exp.Name,
		Detail:   fmt.Sprintf("%s: the role %q is neither a built-in role nor defined under roles", exp.Name, role),
		Evidence: map[string]any{"expectation": exp.Name, "role": role},
		Next:     "Define the role under roles, or name one that exists.",
	}
}

// expectations checks each declared expectation: every facility it is about
// is reached by at least AtLeast, and at most AtMost, distinct sources of its
// role, for every order profile, and carries the data its Has says.
func (n *Network) expectations(config Config, report Report) ([]Finding, []Skipped) {
	var out []Finding
	var skipped []Skipped
	for _, exp := range config.Expect {
		// The facilities the expectation is about come first: has is judged on
		// them even when the reach part cannot be.
		targets, ok := n.expectTargets(exp, report)
		if !ok {
			out = append(out, undefinedRole(exp, exp.For.Role))
			continue
		}
		out = append(out, n.expectHas(exp, targets)...)
		if !exp.ReachableFrom.given() {
			continue
		}
		if reason := n.cannotJudgeCost(exp); reason != "" {
			skipped = append(skipped, Skipped{Rule: exp.Name, Reason: reason})
			continue
		}
		if reason := n.cannotJudgeScope(exp, report); reason != "" {
			skipped = append(skipped, Skipped{Rule: exp.Name, Reason: reason})
			continue
		}
		// Only the profiles the expectation is scoped to are evaluated, which also
		// shrinks the work sourceCounts does. An expectation none of them matches
		// yields no finding: validate warns about that against a snapshot.
		profiles := expectationProfiles(exp, report.Profiles)
		if sel := exp.reach().selector(); sel != nil {
			out = append(out, n.expectFromSet(exp, sel, targets, profiles)...)
			continue
		}
		// Only the role form names a role: a named set has none to look up.
		sources, ok := report.roleSet(exp.reach().Role)
		if !ok {
			out = append(out, undefinedRole(exp, exp.reach().Role))
			continue
		}
		counts := n.sourceCounts(sources, targets, profiles, exp.reach().MaxTransitDays, exp.reach().MaxCost)
		out = append(out, n.underReached(exp, profiles, targets, counts)...)
		out = append(out, n.overReached(exp, profiles, sources, targets, counts)...)
	}
	return out, skipped
}

// underReached is the findings for an expectation's lower bound in the role
// form: the targets fewer than AtLeast sources reach, for some order profile.
// counts is indexed by profiles, as [Network.overReached] reads it.
func (n *Network) underReached(exp Expectation, profiles []ProfileCount, targets Bitset, counts [][]int) []Finding {
	type short struct {
		profiles []string
		least    int
	}
	shorts := map[int]*short{}
	for profileIndex, profileCount := range profiles {
		targets.Each(func(i int) {
			have := counts[profileIndex][i]
			if have >= exp.reach().AtLeast {
				return
			}
			found, ok := shorts[i]
			if !ok {
				found = &short{least: have}
				shorts[i] = found
			}
			found.profiles = append(found.profiles, profileCount.Profile.String())
			found.least = min(found.least, have)
		})
	}

	within := withinLimits(exp.reach())
	var out []Finding
	for _, i := range sortedKeys(shorts) {
		shortfall := shorts[i]
		facility := n.Facility(i)
		out = append(out, Finding{
			Rule:       RuleExpect,
			Subject:    facility.Label(),
			Facilities: []string{facility.Label()},
			Profiles:   shortfall.profiles,
			Detail: fmt.Sprintf("%s: %s %s it%s, and at least %d should",
				exp.Name, roleCount(shortfall.least, exp.reach().Role), verb(shortfall.least, "reaches", "reach"),
				within, exp.reach().AtLeast),
			Evidence: map[string]any{"expectation": exp.Name, "have": shortfall.least,
				"want": exp.reach().AtLeast, "profiles": len(shortfall.profiles), "of": len(profiles)},
			Next: fmt.Sprintf("Find the %s whose connections should reach it and the context entry or "+
				"exclusion that leaves it out — or, if the expectation is wrong for it, narrow its 'for'.",
				roleNouns(exp.reach().Role)),
		})
	}
	return out
}

// withinLimits is the limits a reach counts connections under, for a
// sentence: " within 2 days at a cost of at most 4.5", or "" for none. A
// bound counts only connections within them, so its message must say so:
// without it, "at most 0 hubs should" reads as a ban on every hub, which is a
// stricter invariant than the one configured.
func withinLimits(from ExpectFrom) string {
	within := ""
	if days := from.MaxTransitDays; days != nil {
		within = fmt.Sprintf(" within %g days", *days)
	}
	if cost := from.MaxCost; cost != nil {
		within += fmt.Sprintf(" at a cost of at most %g", *cost)
	}
	return within
}

// expectTargets is the facilities exp is about: the members of its for role
// that its for.where picks. ok is false when the role is undefined. A report
// counts an expectation's holds from this same set, so the two cannot differ
// on which stores it is about.
func (n *Network) expectTargets(exp Expectation, report Report) (targets Bitset, ok bool) {
	forSet, ok := report.roleSet(exp.For.Role)
	if !ok {
		return nil, false
	}
	targets = forSet.Clone()
	targets.And(n.Select(&Selector{Where: exp.For.Where}))
	return targets, true
}

// overReached is the findings for an expectation's upper bound: the facilities
// that more than AtMost sources reach, for some order profile.
//
// Like the lower bound it counts only connections that apply to the profile
// for certain. A connection that depends on an item's category or the
// recipient's address applies to some orders of the profile and not to others,
// so it counts toward neither bound: for an exclusion invariant, a reach that
// holds only conditionally is not reported.
//
// profiles are the ones the expectation is scoped to, and counts is indexed by
// them: judging the report's full list against it would read another
// profile's counts, or past the end, once an expectation names profiles.
func (n *Network) overReached(exp Expectation, profiles []ProfileCount, sources, targets Bitset, counts [][]int) []Finding {
	most := exp.reach().AtMost
	if most == nil {
		return nil
	}

	type excess struct {
		profiles []string
		have     int
		// failing is the profiles, by index, the facility is over the bound for.
		failing map[int]bool
	}
	over := map[int]*excess{}
	subjects := n.empty()
	for profileIndex, profileCount := range profiles {
		targets.Each(func(i int) {
			have := counts[profileIndex][i]
			if have <= *most {
				return
			}
			found, ok := over[i]
			if !ok {
				found = &excess{failing: map[int]bool{}}
				over[i] = found
				subjects.Set(i)
			}
			found.profiles = append(found.profiles, profileCount.Profile.String())
			found.have = max(found.have, have)
			found.failing[profileIndex] = true
		})
	}
	if len(over) == 0 {
		return nil
	}

	failing := map[int]map[int]bool{}
	for i, entry := range over {
		failing[i] = entry.failing
	}
	carriers := n.reachingEdges(sources, subjects, profiles, failing, exp.reach().MaxTransitDays,
		exp.reach().MaxCost)

	within := withinLimits(exp.reach())
	// The sources are a role's facilities, or the members of a named set. A
	// custom role is the user's word, which is never inflected (see roleCount).
	count, roles := func(members int) string { return plural(members, "facility") }, "facilities"
	if !exp.reach().namesSet() {
		role := exp.reach().Role
		count, roles = func(members int) string { return roleCount(members, role) }, roleNouns(role)
	}
	var out []Finding
	for _, i := range sortedKeys(over) {
		entry := over[i]
		facility := n.Facility(i)
		by := carriers[i]
		if by == nil {
			by = &reachers{}
		}

		who := count(entry.have)
		if len(by.sources) == 1 {
			who = by.sources[0]
		}
		out = append(out, Finding{
			Rule:       RuleExpect,
			Subject:    facility.Label(),
			Facilities: append([]string{facility.Label()}, capped(by.sources)...),
			Profiles:   entry.profiles,
			Detail: fmt.Sprintf("%s: %s %s it%s, and at most %s should",
				exp.Name, who, verb(entry.have, "reaches", "reach"), within, count(*most)),
			Evidence: map[string]any{"expectation": exp.Name, "have": entry.have, "max": *most,
				"sources": capped(by.sources), "connections": capped(by.connections),
				"profiles": len(entry.profiles), "of": len(profiles)},
			Next: fmt.Sprintf("%s to see the connections that carry it, then find the "+
				"context entry or exclusion — a dropped NOT on a facility group, say — that should keep the %s out; "+
				"or, if the expectation is wrong for it, narrow its 'for'.", reachCommand(facility.Label()), roles),
		})
	}
	return out
}

// reachCommand is the sentence that runs 'fft network reach' for the facility
// called label. A label with no portable spelling is quoted for display only,
// so it must not be offered as a command to paste.
func reachCommand(label string) string {
	if arg, portable := shellquote.Quote(label); portable {
		return fmt.Sprintf("Run `fft network reach --to %s`", arg)
	}
	return fmt.Sprintf("Run `fft network reach --to <facility id>` for %s", label)
}

// reachers is who reaches one facility: the sources by label, sorted, and the
// ids of the connections that carry them, in the order the snapshot lists them.
type reachers struct{ sources, connections []string }

// reachingEdges finds, for each of the subjects, the connections of sources
// that lead to it for the profiles it fails (failing: facility, then profile
// index), judged exactly as [Network.sourceCounts] judges them. It is the slow
// half, which names the sources, so it runs only when a subject is over a
// bound, and such subjects are expected to be few.
func (n *Network) reachingEdges(sources, subjects Bitset, profiles []ProfileCount, failing map[int]map[int]bool, maxDays, maxCost *float64) map[int]*reachers {
	tally := reacherTally{out: map[int]*reachers{}, seenSource: map[int]map[int]bool{}, failing: failing}
	for edgeIndex := range n.snap.Edges {
		edge := &n.snap.Edges[edgeIndex]
		source, ok := n.countedSource(edge, sources, maxDays, maxCost)
		if !ok {
			continue
		}
		hit := n.StaticTargets(edge)
		hit.And(subjects)
		if hit.Empty() {
			continue
		}
		n.addReachers(&tally, edge, source, hit, profiles)
	}
	for _, by := range tally.out {
		slices.Sort(by.sources)
	}
	return tally.out
}

// countedSource is the source of edge when sourceCounts counts the edge: a
// connection from one of sources, to a facility, within maxDays and maxCost
// when they are set.
func (n *Network) countedSource(edge *Edge, sources Bitset, maxDays, maxCost *float64) (int, bool) {
	source, ok := n.refs[edge.Source]
	if !ok || !sources.Has(source) || edge.Target.Type == TypeCustomer {
		return 0, false
	}
	if maxDays != nil && (edge.Transit == nil || edge.Transit.Max > *maxDays) {
		return 0, false
	}
	if maxCost != nil && !withinCost(edge, *maxCost) {
		return 0, false
	}
	return source, true
}

// reacherTally is what [Network.reachingEdges] collects: who reaches each
// subject, and the sources it has named already. failing is reachingEdges'
// own: the profiles, by index, each subject is over its bound for.
type reacherTally struct {
	out        map[int]*reachers
	seenSource map[int]map[int]bool
	failing    map[int]map[int]bool
}

// addReachers adds edge, from source, to every subject in hit it leads to for
// a profile the subject fails.
func (n *Network) addReachers(tally *reacherTally, edge *Edge, source int, hit Bitset, profiles []ProfileCount) {
	for profileIndex, profileCount := range profiles {
		if outcome, _ := n.Applies(edge, profileCount.Profile); outcome != Applies {
			continue
		}
		hit.Each(func(i int) { tally.add(n, i, profileIndex, source, edge) })
	}
}

// add records that edge, from source, reaches the subject at i for the
// profile at profileIndex, if the subject fails that profile.
func (tally *reacherTally) add(network *Network, i, profileIndex, source int, edge *Edge) {
	if !tally.failing[i][profileIndex] {
		return
	}
	by := tally.out[i]
	if by == nil {
		by = &reachers{}
		tally.out[i] = by
		tally.seenSource[i] = map[int]bool{}
	}
	if !tally.seenSource[i][source] {
		tally.seenSource[i][source] = true
		by.sources = append(by.sources, network.Facility(source).Label())
	}
	if !slices.Contains(by.connections, edge.ID) {
		by.connections = append(by.connections, edge.ID)
	}
}

// expectationProfiles are the profiles exp is evaluated for. "of" in a finding's
// evidence counts these, not every profile of the check: "2 of 2" says the
// store fails every profile the expectation is about.
func expectationProfiles(exp Expectation, all []ProfileCount) []ProfileCount {
	if len(exp.Profiles) == 0 {
		return all
	}
	var out []ProfileCount
	for _, profileCount := range all {
		if exp.matchesProfile(profileCount.Profile) {
			out = append(out, profileCount)
		}
	}
	return out
}

// sourceCounts is, per profile and per target, how many distinct sources reach
// it through connections that apply to the profile (and, with maxDays, arrive
// in time; with maxCost, at a price within it). It works source by source, so
// the memory it needs is one set per distinct context signature of one source,
// whatever the network's size.
func (n *Network) sourceCounts(sources, targets Bitset, profiles []ProfileCount, maxDays, maxCost *float64) [][]int {
	counts := make([][]int, len(profiles))
	for profileIndex := range counts {
		counts[profileIndex] = make([]int, n.Len())
	}
	n.eachSourceReach(sources, targets, profiles, maxDays, maxCost, func(_, profileIndex int, reached Bitset) {
		reached.Each(func(i int) { counts[profileIndex][i]++ })
	})
	return counts
}

// sourceReach is, per source and per profile, the targets the source reaches,
// counted as sourceCounts counts them. It keeps one set per source and profile,
// which is affordable only for a set of sources somebody named: a role's worth
// of them is what sourceCounts is for.
func (n *Network) sourceReach(sources, targets Bitset, profiles []ProfileCount, maxDays, maxCost *float64) map[int][]Bitset {
	reach := map[int][]Bitset{}
	n.eachSourceReach(sources, targets, profiles, maxDays, maxCost, func(source, profileIndex int, reached Bitset) {
		if reach[source] == nil {
			reach[source] = make([]Bitset, len(profiles))
		}
		reach[source][profileIndex] = reached.Clone()
	})
	return reach
}

// eachSourceReach calls visit for every source that has a connection and every
// profile, with the targets that source reaches for it. The set is reused
// between calls: a visitor that keeps it must clone it.
func (n *Network) eachSourceReach(sources, targets Bitset, profiles []ProfileCount, maxDays, maxCost *float64, visit func(source, profileIndex int, reached Bitset)) {
	bySource := map[int][]int{}
	for edgeIndex := range n.snap.Edges {
		source, ok := n.countedSource(&n.snap.Edges[edgeIndex], sources, maxDays, maxCost)
		if !ok {
			continue
		}
		bySource[source] = append(bySource[source], edgeIndex)
	}

	// One map for every source, cleared between them: a map that
	// contextSignatures returned would escape, and allocate once per source.
	signatures := map[string]*contextSignature{}
	reachedSet := n.empty()
	for _, source := range sortedKeys(bySource) {
		clear(signatures)
		n.contextSignatures(bySource[source], signatures)
		for profileIndex, profileCount := range profiles {
			clear(reachedSet)
			n.orApplying(signatures, profileCount.Profile, reachedSet)
			reachedSet.And(targets)
			visit(source, profileIndex, reachedSet)
		}
	}
}

// contextSignature is one source's connections that share their
// order-dependent entries: one of them as the representative, and the
// targets they reach together.
type contextSignature struct {
	rep  Edge
	mask Bitset
}

// contextSignatures groups the connections at edgeIndices, one source's, into
// signatures, by their order-dependent entries.
func (n *Network) contextSignatures(edgeIndices []int, signatures map[string]*contextSignature) {
	for _, edgeIndex := range edgeIndices {
		edge := &n.snap.Edges[edgeIndex]
		var key strings.Builder
		dependent := orderDependent(edge.Context, &key)
		signature, ok := signatures[key.String()]
		if !ok {
			signature = &contextSignature{rep: Edge{Context: dependent}, mask: n.empty()}
			signatures[key.String()] = signature
		}
		signature.mask.Or(n.StaticTargets(edge))
	}
}

// orApplying adds to reached the targets of every signature that applies to
// profile for certain.
func (n *Network) orApplying(signatures map[string]*contextSignature, profile Profile, reached Bitset) {
	for _, signature := range signatures {
		if outcome, _ := n.Applies(&signature.rep, profile); outcome == Applies {
			reached.Or(signature.mask)
		}
	}
}

// expectFromSet checks an expectation whose sources are a named set: every
// target is reached, for every profile, by at least AtLeast members of it. A
// finding names the members that do not reach the target, which a count of the
// role cannot: that is the point of naming the set.
//
// profiles are the ones the expectation is scoped to, and everything indexed by
// profile here, the reach and the counts the upper bound reads, is indexed by
// them.
func (n *Network) expectFromSet(exp Expectation, sel *Selector, targets Bitset, profiles []ProfileCount) []Finding {
	from := exp.reach()
	// An offline facility supplies nothing, so a member that is offline cannot
	// count toward atLeast, and is not reported as a member that fails to reach:
	// the roles drop offline facilities the same way.
	selected := n.Select(sel)
	sources := selected.Clone()
	sources.And(n.online)
	var members, offline []int
	sources.Each(func(i int) { members = append(members, i) })
	selected.AndNot(sources)
	selected.Each(func(i int) { offline = append(offline, i) })
	reach := n.sourceReach(sources, targets, profiles, from.MaxTransitDays, from.MaxCost)
	counts := reachCounts(reach, n.Len(), len(profiles))

	judge := namedSetJudge{exp: exp, from: from, members: members, offline: offline,
		reach: reach, profiles: profiles, within: withinLimits(from), missing: map[int]bool{}}
	var out []Finding
	targets.Each(func(i int) {
		if finding, ok := n.namedSetFinding(&judge, i); ok {
			out = append(out, finding)
		}
	})
	return append(out, n.overReached(exp, profiles, sources, targets, counts)...)
}

// namedSetJudge is what [Network.expectFromSet] judges each target by: the
// expectation, its online and offline members, what each member reaches by
// profile, and its limits for a sentence.
type namedSetJudge struct {
	exp      Expectation
	from     ExpectFrom
	members  []int
	offline  []int
	reach    map[int][]Bitset
	profiles []ProfileCount
	within   string
	// missing is shortfall's scratch set, cleared for each target: one map for
	// the expectation rather than one per target.
	missing map[int]bool
}

// namedSetFinding is the finding for the target at i when fewer than AtLeast
// members of the set reach it for some profile.
func (n *Network) namedSetFinding(judge *namedSetJudge, i int) (Finding, bool) {
	// A facility is never its own source, so a target the selector also picks
	// is not a member that fails to reach it, and does not inflate the set.
	others := withoutIndex(judge.members, i)
	off := n.labelsWithout(judge.offline, i)
	set := n.labelsOf(others)

	short := judge.shortfall(others, i)
	if len(short.failing) == 0 {
		return Finding{}, false
	}

	names := n.labelsOf(sortedKeys(short.missing))
	facility := n.Facility(i)
	evidence := map[string]any{"expectation": judge.exp.Name, "have": short.least, "want": judge.from.AtLeast,
		"profiles": len(short.failing), "of": len(judge.profiles), "missing": capped(names)}
	// The set cannot supply atLeast however it is connected when it is too
	// small, so naming the members that miss the target would leave the
	// shortfall unexplained: say what is short, and which selected facilities
	// are offline. A target the selector also picks was left out as a source,
	// not found offline, so the sentence says "besides" it rather than
	// claiming it is not online.
	of := "the set"
	if len(others) < len(judge.members) {
		of += " besides " + facility.Label()
	}
	cause := ""
	if len(off) > 0 && len(others) < judge.from.AtLeast {
		cause = fmt.Sprintf(" (%s %s offline)", listed(off), verb(len(off), "is", "are"))
		evidence["offline"] = capped(off)
	}
	return Finding{
		Rule:       RuleExpect,
		Subject:    facility.Label(),
		Facilities: []string{facility.Label()},
		Profiles:   short.failing,
		Detail:     judge.detail(len(others), names, set, of, cause),
		Evidence:   evidence,
		Next: "Find the connection of each missing facility that should reach it and the context entry or " +
			"exclusion that leaves it out — or, if the expectation is wrong for it, narrow its 'for'.",
	}, true
}

// targetShortfall is how a named set falls short of one target: the profiles
// too few members reach it for, the members that miss it for one of those, and
// the fewest that reach it for any.
type targetShortfall struct {
	failing []string
	// missing is the judge's scratch set, which the next shortfall clears:
	// read it before asking about the next target.
	missing map[int]bool
	least   int
}

// shortfall is how the members others fall short of the target at i.
func (judge *namedSetJudge) shortfall(others []int, i int) targetShortfall {
	short := targetShortfall{missing: judge.missing, least: -1}
	clear(short.missing)
	for profileIndex, profileCount := range judge.profiles {
		lacking := lackingMembers(judge.reach, others, profileIndex, i)
		have := len(others) - len(lacking)
		if have >= judge.from.AtLeast {
			continue
		}
		short.failing = append(short.failing, profileCount.Profile.String())
		for _, member := range lacking {
			short.missing[member] = true
		}
		if short.least < 0 {
			short.least = have
		}
		short.least = min(short.least, have)
	}
	return short
}

// detail is the sentence of a named-set finding: what is short when the set
// has too few online members, otherwise which members miss the target.
func (judge *namedSetJudge) detail(online int, names, set []string, of, cause string) string {
	switch {
	case online == 0:
		return fmt.Sprintf("%s: no facility of %s is online%s, and at least %d should reach it",
			judge.exp.Name, of, cause, judge.from.AtLeast)
	case online < judge.from.AtLeast:
		return fmt.Sprintf("%s: only %d of %s %s online%s, and at least %d should reach it",
			judge.exp.Name, online, of, verb(online, "is", "are"), cause, judge.from.AtLeast)
	}
	return fmt.Sprintf("%s: %s %s it%s, and at least %d of %s should",
		judge.exp.Name, listed(names), verb(len(names), "does not reach", "do not reach"), judge.within, judge.from.AtLeast, listed(set))
}

// lackingMembers is the members that do not reach the target at i for the
// profile at profileIndex.
func lackingMembers(reach map[int][]Bitset, members []int, profileIndex, i int) []int {
	var lacking []int
	for _, member := range members {
		// A member with no connection at all has no entry in reach.
		if reached := reach[member]; reached == nil || !reached[profileIndex].Has(i) {
			lacking = append(lacking, member)
		}
	}
	return lacking
}

// withoutIndex is indices without i, or nil when nothing is left.
func withoutIndex(indices []int, i int) []int {
	var out []int
	for _, index := range indices {
		if index != i {
			out = append(out, index)
		}
	}
	return out
}

// labelsWithout is the labels of the facilities at indices, but i's, or nil
// when nothing is left.
func (n *Network) labelsWithout(indices []int, i int) []string {
	var out []string
	for _, index := range indices {
		if index != i {
			out = append(out, n.Facility(index).Label())
		}
	}
	return out
}

// labelsOf is the labels of the facilities at indices, in their order.
func (n *Network) labelsOf(indices []int) []string {
	out := make([]string, len(indices))
	for j, index := range indices {
		out[j] = n.Facility(index).Label()
	}
	return out
}

// reachCounts is, per profile and per target, how many of the sources in reach
// reach it: what sourceCounts would say for the same sources, without walking
// their connections a second time.
func reachCounts(reach map[int][]Bitset, size, profiles int) [][]int {
	counts := make([][]int, profiles)
	for profileIndex := range counts {
		counts[profileIndex] = make([]int, size)
	}
	for _, perProfile := range reach {
		for profileIndex, reached := range perProfile {
			reached.Each(func(i int) { counts[profileIndex][i]++ })
		}
	}
	return counts
}

// listed joins facility labels for a sentence, naming the first few of a long
// list and counting the rest.
func listed(labels []string) string {
	if len(labels) <= maxEvidence {
		return strings.Join(labels, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(labels[:maxEvidence], ", "), len(labels)-maxEvidence)
}

// drift compares what the config pins with what the heuristics see now. Each
// difference is a question for the team — has the network changed, or was the
// pin wrong? — and the config file is where the answer is written down.
func (n *Network) drift(config Config, report Report) ([]Finding, []Skipped) {
	var out []Finding
	add := func(subject, detail, next string, evidence map[string]any) {
		out = append(out, Finding{Rule: RuleConfigDrift, Subject: subject, Detail: detail, Next: next, Evidence: evidence})
	}
	skipped := n.pinnedHubDrift(config, report, add)
	if len(config.Declared) > 0 {
		n.undeclaredDrift(report, add)
	}
	return out, skipped
}

// pinnedHubDrift adds the drift between the hubs the config pins and the hubs
// the heuristics see, when it pins any, and says when it cannot judge them.
func (n *Network) pinnedHubDrift(config Config, report Report, add func(subject, detail, next string, evidence map[string]any)) []Skipped {
	if !config.pinnedHubs() {
		return nil
	}
	var skipped []Skipped
	candidates := n.Select(&Selector{Type: TypeManaged})
	candidates.And(n.online)
	// notHubs leave the ranking rather than the result, as in InferRoles: the
	// cut is then the one the network has without them, so a wide facility the
	// team has reviewed can neither be reported nor hide a real hub by sitting
	// between the hubs and the stores.
	n.withoutNotHubs(candidates, config.Hub)
	// The file's minJump, when it sets one, is already in config.HubRatio.
	inferred := n.inferHubs(candidates, config.HubRatio)
	setAside := map[int]HubSetAside{}
	for _, hub := range inferred.setAside {
		setAside[hub.Index] = hub
	}

	for _, ref := range config.Hub.Facilities {
		i, ok := n.lookupAny(ref)
		switch {
		case !ok:
			add(ref, "pinned as a hub, and not a facility in the snapshot",
				"Remove it from roles.hub, or correct the id.", map[string]any{"pinned": ref})
		case !n.Facility(i).Online():
			add(n.Facility(i).Label(), fmt.Sprintf("pinned as a hub, and %s", strings.ToLower(n.Facility(i).Status)),
				"Remove it from roles.hub if it is gone for good.", map[string]any{"status": n.Facility(i).Status})
		}
	}
	if unread := n.unreadOf(report.Roles.Hubs); !unread.Empty() {
		// A pinned hub whose connections were not read reaches nobody in the
		// snapshot, which says nothing about whether it is still a hub.
		skipped = append(skipped, Skipped{Rule: RuleConfigDrift + " (pinned hubs)",
			Reason: n.scopeReason(unread)})
	}
	report.Roles.Hubs.Each(func(i int) {
		if hub, ok := setAside[i]; ok {
			// Not "would not call a hub": by reach it is one, and the detail must
			// say what the heuristics held against it.
			add(n.Facility(i).Label(),
				fmt.Sprintf("pinned as a hub, but it reaches %s through %s, which the heuristics set aside as a fallback, not a hub",
					plural(hub.Reach, "facility"), hub.Reason),
				"If it is a supply hub after all, suppress this finding; otherwise take it out of roles.hub and list it under notHubs.",
				map[string]any{"reach": hub.Reach, "connection": hub.Connection})
			return
		}
		if !inferred.hubs.Has(i) && !n.unread.Has(i) {
			reach := n.reachOf(i)
			add(n.Facility(i).Label(),
				fmt.Sprintf("pinned as a hub, but its connections reach %s, which the heuristics would not call a hub", plural(reach, "facility")),
				"If it stopped being a hub, take it out of roles.hub; its stores are then judged without it.",
				map[string]any{"reach": reach, "heuristicCut": inferred.cut})
		}
	})
	inferred.hubs.Each(func(i int) {
		if !report.Roles.Hubs.Has(i) {
			reach := n.reachOf(i)
			add(n.Facility(i).Label(),
				fmt.Sprintf("its connections reach %s, as a hub's do, but roles.hub does not pin it", plural(reach, "facility")),
				"If it has become a hub, add it to roles.hub; until then its stores are not counted as hub-supplied by it.",
				map[string]any{"reach": reach})
		}
	})
	return skipped
}

// undeclaredDrift adds a finding for each profile routed orders carried that
// profiles.declared does not list.
func (n *Network) undeclaredDrift(report Report, add func(subject, detail, next string, evidence map[string]any)) {
	declared := map[string]bool{}
	for _, profileCount := range report.Profiles {
		// By tags alone: a routed order's profile never carries categories
		// or a recipient, and declaring one for a tag set still declares it.
		declared[profileCount.Profile.TagKey()] = true
	}
	for _, profileCount := range n.InferProfiles(Config{}) {
		if profileCount.Orders > 0 && !declared[profileCount.Profile.String()] {
			add(profileCount.Profile.String(),
				fmt.Sprintf("%s routed recently carried this profile, which profiles.declared does not list", plural(profileCount.Orders, "order")),
				"Declare it, so the check covers the orders that actually arrive.",
				map[string]any{"orders": profileCount.Orders})
		}
	}
}
