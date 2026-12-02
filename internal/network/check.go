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

// Check runs the rules cfg selects over the network.
func (n *Network) Check(cfg Config) Report {
	r := Report{Roles: n.InferRoles(cfg)}
	r.Peers = n.InferPeers(cfg, r.Roles)
	r.Profiles = n.InferProfiles(cfg)

	run := func(rule string) bool { return len(cfg.Rules) == 0 || slices.Contains(cfg.Rules, rule) }

	if run(RuleNoSource) || run(RulePeerCoverage) {
		kinds, skipped := n.scopeKinds(r, []Kind{KindHub, KindSupplier}, run)
		r.Skipped = append(r.Skipped, skipped...)
		noSource, peer, coverage := n.coverage(cfg, r, kinds)
		r.Coverage = coverage
		if run(RuleNoSource) {
			// A store is unreached only if no source reaches it, which nobody can
			// say while some sources' connections are unread: the one that reaches
			// it may be among them.
			if unread := n.unreadOf(r.Roles.Hubs, r.Roles.Stores, r.Roles.Suppliers); !unread.Empty() {
				r.Skipped = append(r.Skipped, Skipped{Rule: RuleNoSource, Reason: n.scopeReason(unread)})
			} else {
				r.Findings = append(r.Findings, noSource...)
			}
		}
		if run(RulePeerCoverage) {
			r.Findings = append(r.Findings, peer...)
		}
	}
	if run(RuleFacilityUngrouped) {
		r.Findings = append(r.Findings, n.ungrouped(cfg, r)...)
	}
	if run(RuleDanglingRef) {
		r.Findings = append(r.Findings, n.danglingRefs()...)
	}
	if run(RuleOfflineRef) {
		r.Findings = append(r.Findings, n.offlineRefs(cfg)...)
	}
	if run(RuleDuplicateEdge) {
		r.Findings = append(r.Findings, n.duplicateEdges()...)
	}
	if run(RuleExpect) {
		findings, skipped := n.expectations(cfg, r)
		r.Findings = append(r.Findings, findings...)
		r.Skipped = append(r.Skipped, skipped...)
	}
	if slices.ContainsFunc(RuleIDs(), func(id string) bool { return strings.HasPrefix(id, "strategy-") && run(id) }) ||
		run(RuleToolkitHardcodeID) {
		r.Findings = append(r.Findings, n.strategyRules(run)...)
	}
	if slices.ContainsFunc(connectionRuleIDs, run) {
		findings, skipped := n.connectionRules(r, run)
		r.Findings = append(r.Findings, findings...)
		r.Skipped = append(r.Skipped, skipped...)
	}
	if run(RuleConfigDrift) && cfg.FromFile {
		findings, skipped := n.drift(cfg, r)
		r.Findings = append(r.Findings, findings...)
		r.Skipped = append(r.Skipped, skipped...)
	}
	r.Skipped = append(r.Skipped, n.partialSkips(run)...)

	conns := n.connectionMatchers(cfg, r)
	kept := r.Findings[:0]
	for _, f := range r.Findings {
		if by, ok := n.suppressedBy(cfg, conns, f); ok {
			r.Suppressed = append(r.Suppressed, f)
			r.SuppressedBy = append(r.SuppressedBy, by)
		} else {
			kept = append(kept, f)
		}
	}
	r.Findings = kept

	// By rule, then by subject: the same snapshot gives the same report, line for
	// line, so two runs can be diffed.
	order := RuleIDs()
	slices.SortStableFunc(r.Findings, func(a, b Finding) int {
		return cmp.Or(cmp.Compare(slices.Index(order, a.Rule), slices.Index(order, b.Rule)),
			strings.Compare(a.Subject, b.Subject))
	})
	return r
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
		e := &n.snap.Edges[i]
		src, ok := n.refs[e.Source]
		if !ok || e.Target.Type == TypeCustomer {
			continue
		}
		kind, ok := roles.kind(src)
		if !ok {
			continue
		}

		var key strings.Builder
		key.WriteString(string(kind))
		var dependent []ContextEntry
		for _, c := range e.Context {
			if knownOperator(c.Operator) && (c.Type == ContextFacility || c.Type == ContextFacilityGroup) {
				continue
			}
			dependent = append(dependent, c)
			fmt.Fprintf(&key, "|%s %s %d", c.Type, c.Operator, c.Values)
		}

		g, ok := byKey[key.String()]
		if !ok {
			g = &coverGroup{kind: kind, rep: Edge{Context: dependent}, mask: n.empty()}
			byKey[key.String()] = g
			groups = append(groups, g)
		}
		g.mask.Or(n.StaticTargets(e))
	}
	return groups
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
func (n *Network) reachFor(groups []*coverGroup, p Profile) profileReach {
	pr := profileReach{
		reach:         map[Kind]Bitset{KindHub: n.empty(), KindStore: n.empty(), KindSupplier: n.empty()},
		conditional:   n.empty(),
		conditionalBy: map[Kind]Bitset{KindHub: n.empty(), KindStore: n.empty(), KindSupplier: n.empty()},
	}
	for _, g := range groups {
		switch v, _ := n.Applies(&g.rep, p); v {
		case Applies:
			pr.reach[g.kind].Or(g.mask)
		case Conditional:
			pr.conditional.Or(g.mask)
			pr.conditionalBy[g.kind].Or(g.mask)
		}
	}
	return pr
}

// gap is one store's coverage problem, collected across profiles.
type gap struct {
	profiles    []string
	conditional bool
	group       string
	share       string
}

// coverage runs the two reachability rules: no-source (no online source
// reaches a store at all) and peer-coverage (a store lacks a kind of source
// nearly all of its peers have).
//
// kinds are the source kinds peer-coverage judges: those whose connections the
// snapshot holds in full.
func (n *Network) coverage(cfg Config, r Report, kinds []Kind) (noSource, peer []Finding, coverage []Coverage) {
	groups := n.coverGroups(r.Roles)

	none := map[int]*gap{}
	lacking := map[Kind]map[int]*gap{KindHub: {}, KindSupplier: {}}
	worst := map[string]*Coverage{}

	for _, pc := range r.Profiles {
		p := pc.Profile
		pr := n.reachFor(groups, p)
		reach, conditional, conditionalBy := pr.reach, pr.conditional, pr.conditionalBy

		reached := pr.any()
		r.Roles.Stores.Each(func(i int) {
			if reached.Has(i) {
				return
			}
			g, ok := none[i]
			if !ok {
				g = &gap{}
				none[i] = g
			}
			g.profiles = append(g.profiles, p.String())
			g.conditional = g.conditional || conditional.Has(i)
		})

		for _, kind := range kinds {
			sources := r.Roles.Hubs
			if kind == KindSupplier {
				sources = r.Roles.Suppliers
			}
			if sources.Empty() {
				continue
			}
			for _, pg := range r.Peers {
				covered := pg.members.Clone()
				covered.And(reach[kind])
				have := covered.Count()

				key := string(kind) + "\x00" + pg.Key
				if w, ok := worst[key]; !ok || have < w.Have {
					worst[key] = &Coverage{Kind: kind, Group: pg.Key, Have: have, Size: pg.Size, Profile: p.String()}
				}

				if pg.Size < cfg.PeerMinSize || float64(have)/float64(pg.Size) < cfg.PeerShare || have == pg.Size {
					continue
				}
				missing := pg.members.Clone()
				missing.AndNot(reach[kind])
				missing.Each(func(i int) {
					g, ok := lacking[kind][i]
					if !ok {
						g = &gap{group: pg.Key, share: share(have, pg.Size)}
						lacking[kind][i] = g
					}
					g.profiles = append(g.profiles, p.String())
					g.conditional = g.conditional || conditionalBy[kind].Has(i)
				})
			}
		}
	}

	all := len(r.Profiles)
	for _, i := range sortedKeys(none) {
		g := none[i]
		f := n.Facility(i)
		detail := "no online source reaches it"
		if g.conditional {
			detail += ", except connections that depend on an item's category or the recipient"
		}
		noSource = append(noSource, Finding{
			Rule:       RuleNoSource,
			Subject:    f.Label(),
			Facilities: []string{f.Label()},
			Profiles:   g.profiles,
			Detail:     fmt.Sprintf("%s, for %d of %d order profiles", detail, len(g.profiles), all),
			Evidence:   map[string]any{"profiles": len(g.profiles), "of": all, "conditional": g.conditional},
			Next: "Read the connections that should reach it — the hubs' and suppliers' — and find the " +
				"context entry or exclusion that leaves it out. Fixing it is the network owner's decision.",
		})
	}
	for _, kind := range kinds {
		for _, i := range sortedKeys(lacking[kind]) {
			g := lacking[kind][i]
			f := n.Facility(i)
			detail := fmt.Sprintf("no %s reaches it, though one reaches %s of its peers in %s",
				kind, g.share, g.group)
			if g.conditional {
				detail += ", except connections that depend on an item's category or the recipient"
			}
			peer = append(peer, Finding{
				Rule:       RulePeerCoverage,
				Subject:    f.Label(),
				Facilities: []string{f.Label()},
				Profiles:   g.profiles,
				Detail:     detail,
				Evidence: map[string]any{"kind": string(kind), "peerGroup": g.group, "peerShare": g.share,
					"profiles": len(g.profiles), "of": all, "conditional": g.conditional},
				Next: fmt.Sprintf("Compare it with a peer in %s that a %s does reach: the difference is in "+
					"the %s's connections — a context entry, an exclusion, or a group it is missing from.",
					g.group, kind, kind),
			})
		}
	}

	for _, w := range worst {
		coverage = append(coverage, *w)
	}
	slices.SortFunc(coverage, func(a, b Coverage) int {
		return cmp.Or(strings.Compare(string(a.Kind), string(b.Kind)), cmp.Compare(b.Size, a.Size),
			strings.Compare(a.Group, b.Group))
	})
	return noSource, peer, coverage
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
	note := func(what, ref string, e *Edge) {
		key := what + "\x00" + ref
		u, ok := uses[key]
		if !ok {
			u = &use{what: what, sources: map[string]bool{}}
			uses[key] = u
		}
		u.connections = append(u.connections, e.ID)
		u.sources[n.label(e.Source)] = true
	}

	allowed := map[string]bool{}
	for _, t := range n.snap.Tags {
		for _, v := range t.AllowedValues {
			allowed[v] = true
		}
	}

	for i := range n.snap.Edges {
		e := &n.snap.Edges[i]
		if ref := e.Target.FacilityRef; ref != "" && !n.has(ref) {
			note("target facility", ref, e)
		}
		for _, ref := range e.Target.ExcludedFacilities {
			if !n.has(ref) {
				note("excluded facility", ref, e)
			}
		}
		for _, g := range e.Target.ExcludedGroups {
			if !n.HasGroup(g) {
				note("excluded facility group", g, e)
			}
		}
		for _, c := range e.Context {
			for _, v := range n.Values(c) {
				switch {
				case c.Type == ContextFacility && !n.has(v):
					note("FACILITY context value", v, e)
				case c.Type == ContextFacilityGroup && !n.HasGroup(v):
					note("FACILITY_GROUP context value", v, e)
				case c.Type == ContextTag && len(allowed) > 0 && !allowed[v]:
					note("TAG_REFERENCE context value", v, e)
				}
			}
		}
	}

	var out []Finding
	for _, key := range sortedStrings(uses) {
		u := uses[key]
		ref := key[strings.IndexByte(key, 0)+1:]
		out = append(out, Finding{
			Rule:       RuleDanglingRef,
			Subject:    ref,
			Facilities: sortedStrings(u.sources),
			Detail: fmt.Sprintf("the %s %s names nothing in the network, in %s",
				u.what, ref, plural(len(u.connections), "connection")),
			Evidence: map[string]any{"kind": u.what, "connections": capped(u.connections)},
			Next: "It was deleted or mistyped. A positive entry naming only it matches nothing; " +
				"an exclusion or NOT naming it does nothing. Correct it or remove it.",
		})
	}
	return out
}

// offlineRefs reports every offline facility a connection still leads to, once
// per facility: an explicit target, or a positive FACILITY context value. With
// cfg.OfflineClosedSince it also says whether the facility is closed, closes
// later, or has no date to tell by.
func (n *Network) offlineRefs(cfg Config) []Finding {
	refs := map[int][]string{}
	for i := range n.snap.Edges {
		e := &n.snap.Edges[i]
		named := map[int]bool{}
		if j, ok := n.refs[e.Target.FacilityRef]; ok && e.Target.FacilityRef != "" {
			named[j] = true
		}
		for _, c := range e.Context {
			if c.Type != ContextFacility || c.Operator != "" {
				continue
			}
			for _, v := range n.Values(c) {
				if j, ok := n.refs[v]; ok {
					named[j] = true
				}
			}
		}
		for j := range named {
			if !n.Facility(j).Online() {
				refs[j] = append(refs[j], e.ID)
			}
		}
	}

	var out []Finding
	for _, j := range sortedKeys(refs) {
		f := n.Facility(j)
		finding := Finding{
			Rule:       RuleOfflineRef,
			Subject:    f.Label(),
			Facilities: []string{f.Label()},
			Detail: fmt.Sprintf("it is %s, and %s still lead to it",
				strings.ToLower(f.Status), plural(len(refs[j]), "connection")),
			Evidence: map[string]any{"status": f.Status, "connections": capped(refs[j])},
			Next: "If it is gone for good, its connections and the context entries naming it are dead " +
				"weight; if it is coming back, nothing needs doing.",
		}
		if cfg.OfflineClosedSince != "" {
			n.classifyOffline(&finding, cfg, n.field(j, cfg.OfflineClosedSince), len(refs[j]))
		}
		out = append(out, finding)
	}
	return out
}

// classifyOffline tells an offline-ref finding apart by the day its facility
// closed (raw is the facility's value of the closedSince field).
func (n *Network) classifyOffline(f *Finding, cfg Config, raw string, connections int) {
	leads := verb(connections, "still leads", "still lead")
	closed, ok := parseDay(raw)
	if !ok {
		f.State = StateUnknown
		f.Next = fmt.Sprintf("Set %s on the facility: a past date marks it closed, a future one temporarily offline.",
			cfg.OfflineClosedSince)
	} else {
		day := closed.Format(time.DateOnly)
		f.Evidence["closedSince"] = day
		now := cfg.Now
		if now.IsZero() {
			now = time.Now()
		}
		// Calendar days, in now's own location, as Date.Passed compares them.
		y, m, d := now.Date()
		if !time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Before(closed) {
			f.State = StateClosed
			f.Detail = fmt.Sprintf("closed since %s, %s %s to it", day, plural(connections, "connection"), leads)
			f.Next = "Its connections and the context entries naming it are dead weight: remove them."
		} else {
			f.State = StateTemporary
			f.Detail = fmt.Sprintf("offline until it closes on %s, and %s %s to it", day, plural(connections, "connection"), leads)
			f.Next = "It is closing later, so nothing needs doing yet."
		}
	}
	f.Evidence["state"] = f.State
}

// parseDay reads the day a facility closed: YYYY-MM-DD, or an RFC 3339
// timestamp, which custom attributes often hold. The result is that calendar
// day at UTC midnight, as [Date] is, so that the two compare.
func parseDay(raw string) (time.Time, bool) {
	raw = strings.TrimSpace(raw)
	if t, err := time.Parse(time.DateOnly, raw); err == nil {
		return t, true
	}
	if t, err := time.Parse(time.RFC3339, raw); err == nil {
		y, m, d := t.Date()
		return time.Date(y, m, d, 0, 0, 0, 0, time.UTC), true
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
		e := &n.snap.Edges[i]
		key := n.edgeKey(e)
		byKey[key] = append(byKey[key], e.ID)
		edges[key] = append(edges[key], e)
	}
	var out []Finding
	for _, key := range sortedStrings(byKey) {
		ids := byKey[key]
		if len(ids) < 2 {
			continue
		}
		source := n.label(key[:strings.IndexByte(key, 0)])
		f := Finding{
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
			f.Detail += fmt.Sprintf(", with different transit times (%s)", strings.Join(transits, "; "))
			f.Evidence["transit"] = transits
			f.Next = "Keep one, the one with the right transit time. Which one the router uses is not defined, so a later edit to one of them may not take effect."
		}
		out = append(out, f)
	}
	return out
}

// distinctTransits lists the different transit times of edges, as "1-2 days"
// in the order the edges come, "none" for a connection without one.
func distinctTransits(edges []*Edge) []string {
	var out []string
	for _, e := range edges {
		t := "none"
		if e.Transit != nil {
			t = transitDays(e.Transit)
		}
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}

// transitDays is a transit time for a sentence, as "1-2 days".
func transitDays(t *Transit) string { return fmt.Sprintf("%g-%g days", t.Min, t.Max) }

// edgeKey is what makes two connections the same connection.
func (n *Network) edgeKey(e *Edge) string {
	sorted := func(v []string) string {
		v = slices.Clone(v)
		slices.Sort(v)
		return strings.Join(v, ",")
	}
	entries := make([]string, len(e.Context))
	for i, c := range e.Context {
		entries[i] = c.Type + " " + c.Operator + " " + sorted(n.Values(c))
	}
	slices.Sort(entries)
	return strings.Join([]string{e.Source, e.Target.Type, e.Target.FacilityRef,
		sorted(e.Target.ExcludedFacilities), sorted(e.Target.ExcludedGroups),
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

func verb(n int, one, many string) string {
	if n == 1 {
		return one
	}
	return many
}

func plural(n int, noun string) string {
	if n == 1 {
		return "1 " + noun
	}
	// facility → facilities; the nouns passed here are fft's own and all regular
	// otherwise. A user-chosen role name must never come through here — see roleCount.
	if stem, ok := strings.CutSuffix(noun, "y"); ok && !strings.ContainsAny(stem[len(stem)-1:], "aeiou") {
		return fmt.Sprintf("%d %sies", n, stem)
	}
	return fmt.Sprintf("%d %ss", n, noun)
}

// roleCount phrases n members of a role. The built-ins keep their own noun, but
// a custom role is the user's word, which fft cannot inflect: appending an s
// mangles any word that ends in s, x, ch or sh, so it is named as a role of
// facilities instead.
func roleCount(n int, role string) string {
	if slices.Contains(roleNames, role) {
		return plural(n, role)
	}
	return fmt.Sprintf("%s in role %q", plural(n, "facility"), role)
}

// roleNouns is the plural noun phrase for a role, for prose with no count.
func roleNouns(role string) string {
	if slices.Contains(roleNames, role) {
		return role + "s"
	}
	return fmt.Sprintf("facilities in role %q", role)
}

func sortedKeys[V any](m map[int]V) []int {
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func sortedStrings[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

// suppressedBy is the index in cfg.Suppress of the first suppression in force
// that accepts f, and whether one does: same rule (or expectation name), and the
// same subject, for a where suppression a subject that is a facility the
// selector picks, or for a connection suppression a finding about a connection
// it describes. conns holds the connection matchers, by the index of their
// suppression.
//
// The first match, not every match: a finding is attributed to one
// suppression, so a report's per-suppression counts sum to the findings
// suppressed, and a suppression a broader one above it shadows shows zero.
func (n *Network) suppressedBy(cfg Config, conns map[int]connectionMatcher, f Finding) (int, bool) {
	for i, s := range cfg.Suppress {
		rule := s.Rule == f.Rule || (f.Rule == RuleExpect && f.Evidence["expectation"] == s.Rule)
		if !rule {
			continue
		}
		if s.Connection != nil {
			if f.edge != nil && conns[i].matches(n, f.edge) {
				return i, true
			}
			continue
		}
		if len(s.Where) > 0 {
			if fi, ok := n.lookupAny(f.Subject); ok && n.matches(fi, s.Where) {
				return i, true
			}
			continue
		}
		if s.Facility == f.Subject {
			return i, true
		}
		if fi, ok := n.lookupAny(s.Facility); ok && n.Facility(fi).Label() == f.Subject {
			return i, true
		}
	}
	return -1, false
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
func (n *Network) expectations(cfg Config, r Report) ([]Finding, []Skipped) {
	var out []Finding
	var skipped []Skipped
	for _, exp := range cfg.Expect {
		// The facilities the expectation is about come first: has is judged on
		// them even when the reach part cannot be.
		targets, ok := n.expectTargets(exp, r)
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
		if reason := n.cannotJudgeScope(exp, r); reason != "" {
			skipped = append(skipped, Skipped{Rule: exp.Name, Reason: reason})
			continue
		}
		// Only the profiles the expectation is scoped to are evaluated, which also
		// shrinks the work sourceCounts does. An expectation none of them matches
		// yields no finding: validate warns about that against a snapshot.
		profiles := expectationProfiles(exp, r.Profiles)
		if sel := exp.reach().selector(); sel != nil {
			out = append(out, n.expectFromSet(exp, sel, targets, profiles)...)
			continue
		}
		// Only the role form names a role: a named set has none to look up.
		sources, ok := r.roleSet(exp.reach().Role)
		if !ok {
			out = append(out, undefinedRole(exp, exp.reach().Role))
			continue
		}
		counts := n.sourceCounts(sources, targets, profiles, exp.reach().MaxTransitDays, exp.reach().MaxCost)

		type short struct {
			profiles []string
			least    int
		}
		shorts := map[int]*short{}
		for p, pc := range profiles {
			targets.Each(func(i int) {
				have := counts[p][i]
				if have >= exp.reach().AtLeast {
					return
				}
				s, ok := shorts[i]
				if !ok {
					s = &short{least: have}
					shorts[i] = s
				}
				s.profiles = append(s.profiles, pc.Profile.String())
				s.least = min(s.least, have)
			})
		}

		within := ""
		if d := exp.reach().MaxTransitDays; d != nil {
			within = fmt.Sprintf(" within %g days", *d)
		}
		if c := exp.reach().MaxCost; c != nil {
			within += fmt.Sprintf(" at a cost of at most %g", *c)
		}
		for _, i := range sortedKeys(shorts) {
			s := shorts[i]
			f := n.Facility(i)
			out = append(out, Finding{
				Rule:       RuleExpect,
				Subject:    f.Label(),
				Facilities: []string{f.Label()},
				Profiles:   s.profiles,
				Detail: fmt.Sprintf("%s: %s %s it%s, and at least %d should",
					exp.Name, roleCount(s.least, exp.reach().Role), verb(s.least, "reaches", "reach"),
					within, exp.reach().AtLeast),
				Evidence: map[string]any{"expectation": exp.Name, "have": s.least,
					"want": exp.reach().AtLeast, "profiles": len(s.profiles), "of": len(profiles)},
				Next: fmt.Sprintf("Find the %s whose connections should reach it and the context entry or "+
					"exclusion that leaves it out — or, if the expectation is wrong for it, narrow its 'for'.",
					roleNouns(exp.reach().Role)),
			})
		}
		out = append(out, n.overReached(exp, profiles, sources, targets, counts)...)
	}
	return out, skipped
}

// expectTargets is the facilities exp is about: the members of its for role
// that its for.where picks. ok is false when the role is undefined. A report
// counts an expectation's holds from this same set, so the two cannot differ
// on which stores it is about.
func (n *Network) expectTargets(exp Expectation, r Report) (targets Bitset, ok bool) {
	forSet, ok := r.roleSet(exp.For.Role)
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
	for p, pc := range profiles {
		targets.Each(func(i int) {
			have := counts[p][i]
			if have <= *most {
				return
			}
			x, ok := over[i]
			if !ok {
				x = &excess{failing: map[int]bool{}}
				over[i] = x
				subjects.Set(i)
			}
			x.profiles = append(x.profiles, pc.Profile.String())
			x.have = max(x.have, have)
			x.failing[p] = true
		})
	}
	if len(over) == 0 {
		return nil
	}

	failing := map[int]map[int]bool{}
	for i, x := range over {
		failing[i] = x.failing
	}
	carriers := n.reachingEdges(sources, subjects, profiles, failing, exp.reach().MaxTransitDays,
		exp.reach().MaxCost)

	within := ""
	if d := exp.reach().MaxTransitDays; d != nil {
		within = fmt.Sprintf(" within %g days", *d)
	}
	// The upper bound counts only connections within the ceiling, so the
	// message must say so: without it, "at most 0 hubs should" reads as a ban
	// on every hub, which is a stricter invariant than the one configured.
	if c := exp.reach().MaxCost; c != nil {
		within += fmt.Sprintf(" at a cost of at most %g", *c)
	}
	// The sources are a role's facilities, or the members of a named set. A
	// custom role is the user's word, which is never inflected (see roleCount).
	count, roles := func(n int) string { return plural(n, "facility") }, "facilities"
	if !exp.reach().namesSet() {
		role := exp.reach().Role
		count, roles = func(n int) string { return roleCount(n, role) }, roleNouns(role)
	}
	var out []Finding
	for _, i := range sortedKeys(over) {
		x := over[i]
		f := n.Facility(i)
		by := carriers[i]
		if by == nil {
			by = &reachers{}
		}

		who := count(x.have)
		if len(by.sources) == 1 {
			who = by.sources[0]
		}
		// A label with no portable spelling is quoted for display only, so it
		// must not be offered as a command to paste.
		next := fmt.Sprintf("Run `fft network reach --to <facility id>` for %s", f.Label())
		if arg, portable := shellquote.Quote(f.Label()); portable {
			next = fmt.Sprintf("Run `fft network reach --to %s`", arg)
		}
		out = append(out, Finding{
			Rule:       RuleExpect,
			Subject:    f.Label(),
			Facilities: append([]string{f.Label()}, capped(by.sources)...),
			Profiles:   x.profiles,
			Detail: fmt.Sprintf("%s: %s %s it%s, and at most %s should",
				exp.Name, who, verb(x.have, "reaches", "reach"), within, count(*most)),
			Evidence: map[string]any{"expectation": exp.Name, "have": x.have, "max": *most,
				"sources": capped(by.sources), "connections": capped(by.connections),
				"profiles": len(x.profiles), "of": len(profiles)},
			Next: fmt.Sprintf("%s to see the connections that carry it, then find the "+
				"context entry or exclusion — a dropped NOT on a facility group, say — that should keep the %s out; "+
				"or, if the expectation is wrong for it, narrow its 'for'.", next, roles),
		})
	}
	return out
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
	out := map[int]*reachers{}
	seenSource := map[int]map[int]bool{}
	for k := range n.snap.Edges {
		e := &n.snap.Edges[k]
		src, ok := n.refs[e.Source]
		if !ok || !sources.Has(src) || e.Target.Type == TypeCustomer {
			continue
		}
		if maxDays != nil && (e.Transit == nil || e.Transit.Max > *maxDays) {
			continue
		}
		if maxCost != nil && !withinCost(e, *maxCost) {
			continue
		}
		hit := n.StaticTargets(e)
		hit.And(subjects)
		if hit.Empty() {
			continue
		}
		for p, pc := range profiles {
			if v, _ := n.Applies(e, pc.Profile); v != Applies {
				continue
			}
			hit.Each(func(i int) {
				if !failing[i][p] {
					return
				}
				by := out[i]
				if by == nil {
					by = &reachers{}
					out[i] = by
					seenSource[i] = map[int]bool{}
				}
				if !seenSource[i][src] {
					seenSource[i][src] = true
					by.sources = append(by.sources, n.Facility(src).Label())
				}
				if !slices.Contains(by.connections, e.ID) {
					by.connections = append(by.connections, e.ID)
				}
			})
		}
	}
	for _, by := range out {
		slices.Sort(by.sources)
	}
	return out
}

// expectationProfiles are the profiles exp is evaluated for. "of" in a finding's
// evidence counts these, not every profile of the check: "2 of 2" says the
// store fails every profile the expectation is about.
func expectationProfiles(exp Expectation, all []ProfileCount) []ProfileCount {
	if len(exp.Profiles) == 0 {
		return all
	}
	var out []ProfileCount
	for _, pc := range all {
		if exp.matchesProfile(pc.Profile) {
			out = append(out, pc)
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
	for p := range counts {
		counts[p] = make([]int, n.Len())
	}
	n.eachSourceReach(sources, targets, profiles, maxDays, maxCost, func(_, p int, reached Bitset) {
		reached.Each(func(i int) { counts[p][i]++ })
	})
	return counts
}

// sourceReach is, per source and per profile, the targets the source reaches,
// counted as sourceCounts counts them. It keeps one set per source and profile,
// which is affordable only for a set of sources somebody named: a role's worth
// of them is what sourceCounts is for.
func (n *Network) sourceReach(sources, targets Bitset, profiles []ProfileCount, maxDays, maxCost *float64) map[int][]Bitset {
	reach := map[int][]Bitset{}
	n.eachSourceReach(sources, targets, profiles, maxDays, maxCost, func(src, p int, reached Bitset) {
		if reach[src] == nil {
			reach[src] = make([]Bitset, len(profiles))
		}
		reach[src][p] = reached.Clone()
	})
	return reach
}

// eachSourceReach calls visit for every source that has a connection and every
// profile, with the targets that source reaches for it. The set is reused
// between calls: a visitor that keeps it must clone it.
func (n *Network) eachSourceReach(sources, targets Bitset, profiles []ProfileCount, maxDays, maxCost *float64, visit func(src, p int, reached Bitset)) {
	bySource := map[int][]int{}
	for k := range n.snap.Edges {
		e := &n.snap.Edges[k]
		src, ok := n.refs[e.Source]
		if !ok || !sources.Has(src) || e.Target.Type == TypeCustomer {
			continue
		}
		if maxDays != nil && (e.Transit == nil || e.Transit.Max > *maxDays) {
			continue
		}
		if maxCost != nil && !withinCost(e, *maxCost) {
			continue
		}
		bySource[src] = append(bySource[src], k)
	}

	buf := n.empty()
	for _, src := range sortedKeys(bySource) {
		type sig struct {
			rep  Edge
			mask Bitset
		}
		sigs := map[string]*sig{}
		for _, k := range bySource[src] {
			e := &n.snap.Edges[k]
			var key strings.Builder
			var dependent []ContextEntry
			for _, c := range e.Context {
				if knownOperator(c.Operator) && (c.Type == ContextFacility || c.Type == ContextFacilityGroup) {
					continue
				}
				dependent = append(dependent, c)
				fmt.Fprintf(&key, "|%s %s %d", c.Type, c.Operator, c.Values)
			}
			g, ok := sigs[key.String()]
			if !ok {
				g = &sig{rep: Edge{Context: dependent}, mask: n.empty()}
				sigs[key.String()] = g
			}
			g.mask.Or(n.StaticTargets(e))
		}
		for p, pc := range profiles {
			clear(buf)
			for _, g := range sigs {
				if v, _ := n.Applies(&g.rep, pc.Profile); v == Applies {
					buf.Or(g.mask)
				}
			}
			buf.And(targets)
			visit(src, p, buf)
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
	rf := exp.reach()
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
	reach := n.sourceReach(sources, targets, profiles, rf.MaxTransitDays, rf.MaxCost)
	counts := reachCounts(reach, n.Len(), len(profiles))

	within := ""
	if d := rf.MaxTransitDays; d != nil {
		within = fmt.Sprintf(" within %g days", *d)
	}
	if c := rf.MaxCost; c != nil {
		within += fmt.Sprintf(" at a cost of at most %g", *c)
	}

	var out []Finding
	targets.Each(func(i int) {
		// A facility is never its own source, so a target the selector also picks
		// is not a member that fails to reach it, and does not inflate the set.
		var mem []int
		for _, m := range members {
			if m != i {
				mem = append(mem, m)
			}
		}
		var off []string
		for _, m := range offline {
			if m != i {
				off = append(off, n.Facility(m).Label())
			}
		}
		set := make([]string, len(mem))
		for k, m := range mem {
			set[k] = n.Facility(m).Label()
		}

		var failing []string
		missing := map[int]bool{}
		least := -1
		for p, pc := range profiles {
			var lacking []int
			for _, m := range mem {
				// A member with no connection at all has no entry in reach.
				if reached := reach[m]; reached == nil || !reached[p].Has(i) {
					lacking = append(lacking, m)
				}
			}
			have := len(mem) - len(lacking)
			if have >= rf.AtLeast {
				continue
			}
			failing = append(failing, pc.Profile.String())
			for _, m := range lacking {
				missing[m] = true
			}
			if least < 0 {
				least = have
			}
			least = min(least, have)
		}
		if len(failing) == 0 {
			return
		}

		names := make([]string, 0, len(missing))
		for _, m := range sortedKeys(missing) {
			names = append(names, n.Facility(m).Label())
		}
		f := n.Facility(i)
		evidence := map[string]any{"expectation": exp.Name, "have": least, "want": rf.AtLeast,
			"profiles": len(failing), "of": len(profiles), "missing": capped(names)}
		// The set cannot supply atLeast however it is connected when it is too
		// small, so naming the members that miss the target would leave the
		// shortfall unexplained: say what is short, and which selected facilities
		// are offline. A target the selector also picks was left out as a source,
		// not found offline, so the sentence says "besides" it rather than
		// claiming it is not online.
		of := "the set"
		if len(mem) < len(members) {
			of += " besides " + f.Label()
		}
		cause := ""
		if len(off) > 0 && len(mem) < rf.AtLeast {
			cause = fmt.Sprintf(" (%s %s offline)", listed(off), verb(len(off), "is", "are"))
			evidence["offline"] = capped(off)
		}
		var detail string
		switch {
		case len(mem) == 0:
			detail = fmt.Sprintf("%s: no facility of %s is online%s, and at least %d should reach it",
				exp.Name, of, cause, rf.AtLeast)
		case len(mem) < rf.AtLeast:
			detail = fmt.Sprintf("%s: only %d of %s %s online%s, and at least %d should reach it",
				exp.Name, len(mem), of, verb(len(mem), "is", "are"), cause, rf.AtLeast)
		default:
			detail = fmt.Sprintf("%s: %s %s it%s, and at least %d of %s should",
				exp.Name, listed(names), verb(len(names), "does not reach", "do not reach"), within, rf.AtLeast, listed(set))
		}
		out = append(out, Finding{
			Rule:       RuleExpect,
			Subject:    f.Label(),
			Facilities: []string{f.Label()},
			Profiles:   failing,
			Detail:     detail,
			Evidence:   evidence,
			Next: "Find the connection of each missing facility that should reach it and the context entry or " +
				"exclusion that leaves it out — or, if the expectation is wrong for it, narrow its 'for'.",
		})
	})
	return append(out, n.overReached(exp, profiles, sources, targets, counts)...)
}

// reachCounts is, per profile and per target, how many of the sources in reach
// reach it: what sourceCounts would say for the same sources, without walking
// their connections a second time.
func reachCounts(reach map[int][]Bitset, size, profiles int) [][]int {
	counts := make([][]int, profiles)
	for p := range counts {
		counts[p] = make([]int, size)
	}
	for _, perProfile := range reach {
		for p, reached := range perProfile {
			reached.Each(func(i int) { counts[p][i]++ })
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
func (n *Network) drift(cfg Config, r Report) ([]Finding, []Skipped) {
	var out []Finding
	var skipped []Skipped
	add := func(subject, detail, next string, evidence map[string]any) {
		out = append(out, Finding{Rule: RuleConfigDrift, Subject: subject, Detail: detail, Next: next, Evidence: evidence})
	}

	if cfg.pinnedHubs() {
		candidates := n.Select(&Selector{Type: TypeManaged})
		candidates.And(n.online)
		// notHubs leave the ranking rather than the result, as in InferRoles: the
		// cut is then the one the network has without them, so a wide facility the
		// team has reviewed can neither be reported nor hide a real hub by sitting
		// between the hubs and the stores.
		n.withoutNotHubs(candidates, cfg.Hub)
		// The file's minJump, when it sets one, is already in cfg.HubRatio.
		inferred, cut, _, aside := n.inferHubs(candidates, cfg.HubRatio)
		setAside := map[int]HubSetAside{}
		for _, a := range aside {
			setAside[a.Index] = a
		}

		for _, ref := range cfg.Hub.Facilities {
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
		if unread := n.unreadOf(r.Roles.Hubs); !unread.Empty() {
			// A pinned hub whose connections were not read reaches nobody in the
			// snapshot, which says nothing about whether it is still a hub.
			skipped = append(skipped, Skipped{Rule: RuleConfigDrift + " (pinned hubs)",
				Reason: n.scopeReason(unread)})
		}
		r.Roles.Hubs.Each(func(i int) {
			if a, ok := setAside[i]; ok {
				// Not "would not call a hub": by reach it is one, and the detail must
				// say what the heuristics held against it.
				add(n.Facility(i).Label(),
					fmt.Sprintf("pinned as a hub, but it reaches %s through %s, which the heuristics set aside as a fallback, not a hub",
						plural(a.Reach, "facility"), a.Reason),
					"If it is a supply hub after all, suppress this finding; otherwise take it out of roles.hub and list it under notHubs.",
					map[string]any{"reach": a.Reach, "connection": a.Connection})
				return
			}
			if !inferred.Has(i) && !n.unread.Has(i) {
				reach := n.reachOf(i)
				add(n.Facility(i).Label(),
					fmt.Sprintf("pinned as a hub, but its connections reach %s, which the heuristics would not call a hub", plural(reach, "facility")),
					"If it stopped being a hub, take it out of roles.hub; its stores are then judged without it.",
					map[string]any{"reach": reach, "heuristicCut": cut})
			}
		})
		inferred.Each(func(i int) {
			if !r.Roles.Hubs.Has(i) {
				reach := n.reachOf(i)
				add(n.Facility(i).Label(),
					fmt.Sprintf("its connections reach %s, as a hub's do, but roles.hub does not pin it", plural(reach, "facility")),
					"If it has become a hub, add it to roles.hub; until then its stores are not counted as hub-supplied by it.",
					map[string]any{"reach": reach})
			}
		})
	}

	if len(cfg.Declared) > 0 {
		declared := map[string]bool{}
		for _, pc := range r.Profiles {
			// By tags alone: a routed order's profile never carries categories
			// or a recipient, and declaring one for a tag set still declares it.
			declared[pc.Profile.TagKey()] = true
		}
		for _, pc := range n.InferProfiles(Config{}) {
			if pc.Orders > 0 && !declared[pc.Profile.String()] {
				add(pc.Profile.String(),
					fmt.Sprintf("%s routed recently carried this profile, which profiles.declared does not list", plural(pc.Orders, "order")),
					"Declare it, so the check covers the orders that actually arrive.",
					map[string]any{"orders": pc.Orders})
			}
		}
	}
	return out, skipped
}
