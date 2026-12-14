package network

import (
	"fmt"
)

// scopeEffect is what a rule can still say on a snapshot that did not read every
// facility's connections ([ScopeManaged]).
type scopeEffect int

const (
	// scopeUnaffected rules read no connections, or only ones every scope reads.
	scopeUnaffected scopeEffect = iota + 1
	// scopePartial rules judge each connection on its own: what they find in the
	// connections that were read is true, and the rest they never saw. They run,
	// and stderr says what they did not cover. A rule that compares a connection
	// with its peers is not one of them: it is only as true as its peer group is
	// complete.
	scopePartial
	// scopeNeedsAll rules judge a facility by every connection that reaches it,
	// or a connection by every peer of its source kind, so one unread source can
	// turn "reached" into a false finding, or a bound exceeded into a pass. They
	// skip what depends on unread sources.
	scopeNeedsAll
)

// ruleScope classifies every rule by what a scoped snapshot does to it. It is a
// census: a spec fails while a rule id is missing, so a rule added later cannot
// report clean on connections the crawl never read.
var ruleScope = map[string]scopeEffect{
	RuleNoSource:     scopeNeedsAll,
	RulePeerCoverage: scopeNeedsAll,
	RuleExpect:       scopeNeedsAll,
	// Group membership and the roles, which every scope reads.
	RuleFacilityUngrouped: scopeUnaffected,
	// Hub drift reads the connections of the online managed facilities it
	// ranks, which every scope reads; a pinned hub that is not one is skipped.
	RuleConfigDrift: scopeNeedsAll,

	RuleDanglingRef:             scopePartial,
	RuleOfflineRef:              scopePartial,
	RuleDuplicateEdge:           scopePartial,
	RuleConnectionNeverDelivers: scopePartial,

	// Peer groups are keyed by source kind, and a role selector can put a
	// supplier among the hubs, so the groups are checked, not assumed whole.
	RuleConnectionNoCutoff:    scopeNeedsAll,
	RuleConnectionCostOutlier: scopeNeedsAll,

	RuleStrategyInUse:     scopeUnaffected,
	RuleStrategyCategory:  scopeUnaffected,
	RuleStrategyInactive:  scopeUnaffected,
	RuleStrategyExpired:   scopeUnaffected,
	RuleStrategyFallback:  scopeUnaffected,
	RuleStrategyNoRating:  scopeUnaffected,
	RuleToolkitHardcodeID: scopeUnaffected,
}

// Unread is the facilities whose connections the snapshot does not hold, because
// its scope left them out. It is empty for a complete snapshot.
func (n *Network) Unread() Bitset { return n.unread.Clone() }

// unreadIn is how many of sets' members' connections the crawl did not read.
func (n *Network) unreadIn(sets ...Bitset) int { return n.unreadOf(sets...).Count() }

// unreadOf is the members of sets whose connections the crawl did not read.
func (n *Network) unreadOf(sets ...Bitset) Bitset {
	all := n.empty()
	for _, set := range sets {
		all.Or(set)
	}
	all.And(n.unread)
	return all
}

// scopeReason says why a rule could not judge some facilities: the scope that
// left their connections out, and who they are.
func (n *Network) scopeReason(unread Bitset) string {
	var facilities []Facility
	unread.Each(func(i int) { facilities = append(facilities, *n.Facility(i)) })
	return fmt.Sprintf("the snapshot has --scope %s, and did not read the connections of %s",
		n.snap.ScopeName(), describeFacilities(facilities))
}

// partialReason is the note a partial rule carries: what it did not cover.
func (n *Network) partialReason() string { return n.scopeReason(n.unread) }

// typeNouns name a facility type for a person, for [describeFacilities].
var typeNouns = map[string]string{TypeManaged: "managed facility", TypeSupplier: "supplier"}

// describeFacilities counts facilities in the plainest words that fit: "3 suppliers"
// when they are all suppliers, "3 facilities" when they are not of one type.
func describeFacilities(facilities []Facility) string {
	noun := ""
	for i, facility := range facilities {
		this, ok := typeNouns[facility.Type]
		if !ok || (i > 0 && this != noun) {
			return plural(len(facilities), "facility")
		}
		noun = this
	}
	if noun == "" {
		noun = "facility"
	}
	return plural(len(facilities), noun)
}

// Unread describes the facilities whose connections the snapshot does not hold,
// as "3 suppliers"; it is empty for a snapshot that read them all.
func (s *Snapshot) Unread() string {
	var facilities []Facility
	for _, facility := range s.Facilities {
		if !s.ConnectionsRead(facility) {
			facilities = append(facilities, facility)
		}
	}
	if len(facilities) == 0 {
		return ""
	}
	return describeFacilities(facilities)
}

// scopeKinds is the source kinds whose members' connections were all read, and
// the skips for those that were not. Coverage by a kind is only measurable when
// every source of that kind was read.
func (n *Network) scopeKinds(report Report, kinds []Kind, run func(string) bool) ([]Kind, []Skipped) {
	var read []Kind
	var skipped []Skipped
	for _, kind := range kinds {
		set, _ := report.Roles.set(string(kind))
		unread := n.unreadOf(set)
		if unread.Empty() {
			read = append(read, kind)
			continue
		}
		if run(RulePeerCoverage) {
			skipped = append(skipped, Skipped{Rule: RulePeerCoverage + " (" + string(kind) + ")",
				Reason: n.scopeReason(unread)})
		}
	}
	return read, skipped
}

// unreadKinds is the source kinds that have a member whose connections were not
// read, with those members. Rules that compare a connection with the others of
// its source kind cannot judge such a kind.
func (n *Network) unreadKinds(report Report) map[Kind]Bitset {
	if n.unread.Empty() {
		return nil
	}
	out := map[Kind]Bitset{}
	for _, kind := range []Kind{KindHub, KindStore, KindSupplier} {
		set, _ := report.Roles.set(string(kind))
		if unread := n.unreadOf(set); !unread.Empty() {
			out[kind] = unread
		}
	}
	return out
}

// peerSkips is the notes for rule's peer groups that unread left out, in a
// fixed order.
func (n *Network) peerSkips(rule string, unread map[Kind]Bitset) []Skipped {
	var out []Skipped
	for _, kind := range []Kind{KindHub, KindStore, KindSupplier} {
		if unreadSet, ok := unread[kind]; ok {
			out = append(out, Skipped{Rule: rule + " (" + string(kind) + ")", Reason: n.scopeReason(unreadSet)})
		}
	}
	return out
}

// partialSkips is the notes for the partial rules that ran on a scoped snapshot.
func (n *Network) partialSkips(run func(string) bool) []Skipped {
	if n.unread.Empty() {
		return nil
	}
	var out []Skipped
	for _, id := range RuleIDs() {
		if ruleScope[id] == scopePartial && run(id) {
			out = append(out, Skipped{Rule: id, Reason: n.partialReason(), Partial: true})
		}
	}
	return out
}

// cannotJudgeScope says why an expectation cannot be judged on a scoped
// snapshot, "" when it can: some of its sources' connections were not read, so
// an atLeast would report facilities they do reach, and an atMost would miss the
// reach that breaks it.
func (n *Network) cannotJudgeScope(exp Expectation, report Report) string {
	var sources Bitset
	if sel := exp.reach().selector(); sel != nil {
		sources = n.Select(sel)
		sources.And(n.online)
	} else if set, ok := report.roleSet(exp.reach().Role); ok {
		sources = set
	} else {
		// An undefined role is a finding of its own, whatever the scope.
		return ""
	}
	if unread := n.unreadOf(sources); !unread.Empty() {
		return n.scopeReason(unread)
	}
	return ""
}
