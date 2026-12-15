package network

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/client"
)

// Network is a [Snapshot] indexed for resolving. Building one is linear in the
// snapshot; every answer after that works on bitsets.
//
// It memoises the facility set of each context value list it has resolved, so
// it is not safe for concurrent use.
type Network struct {
	snap   *Snapshot
	refs   map[string]int
	byType map[string]Bitset
	groups map[string]Bitset
	online Bitset
	// unread is the facilities whose connections the snapshot's scope left out.
	unread Bitset

	facilitySets map[int]Bitset
	groupSets    map[int]Bitset
	valueSets    map[int]map[string]bool
}

// New indexes snapshot.
func New(snapshot *Snapshot) *Network {
	network := &Network{
		snap:         snapshot,
		refs:         make(map[string]int, 2*len(snapshot.Facilities)),
		byType:       map[string]Bitset{},
		groups:       make(map[string]Bitset, len(snapshot.Groups)),
		facilitySets: map[int]Bitset{},
		groupSets:    map[int]Bitset{},
		valueSets:    map[int]map[string]bool{},
	}
	for i, facility := range snapshot.Facilities {
		// A context value, a target and an exclusion may name a facility by its
		// platform id or by its tenant id's URN; both lead here.
		network.refs[facility.ID] = i
		if facility.TenantFacilityID != "" {
			network.refs[client.FacilityRef(facility.TenantFacilityID)] = i
		}
		if network.online == nil {
			network.online = network.empty()
		}
		if facility.Online() {
			network.online.Set(i)
		}
		set, ok := network.byType[facility.Type]
		if !ok {
			set = network.empty()
			network.byType[facility.Type] = set
		}
		set.Set(i)
	}
	network.unread = network.empty()
	for i, facility := range snapshot.Facilities {
		if !snapshot.ConnectionsRead(facility) {
			network.unread.Set(i)
		}
	}
	for _, group := range snapshot.Groups {
		set := network.memberSet(group.Members)
		network.groups[group.ID] = set
		if group.TenantID != "" {
			network.groups[group.TenantID] = set
		}
	}
	return network
}

// memberSet is the facilities of a group's members that the snapshot holds.
func (n *Network) memberSet(members []string) Bitset {
	set := n.empty()
	for _, ref := range members {
		if i, ok := n.refs[ref]; ok {
			set.Set(i)
		}
	}
	return set
}

// Snapshot is the snapshot n indexes.
func (n *Network) Snapshot() *Snapshot { return n.snap }

// Len is the number of facilities, and so the bound of every index.
func (n *Network) Len() int { return len(n.snap.Facilities) }

// Facility is the facility at index i.
func (n *Network) Facility(i int) *Facility { return &n.snap.Facilities[i] }

// Lookup finds a facility by platform id or tenant-id URN.
func (n *Network) Lookup(ref string) (int, bool) {
	i, ok := n.refs[ref]
	return i, ok
}

// HasGroup reports whether a facility group exists.
func (n *Network) HasGroup(id string) bool {
	_, ok := n.groups[id]
	return ok
}

// Values is the value list a context entry points at.
func (n *Network) Values(entry ContextEntry) []string { return n.snap.ValueSets[entry.Values] }

func (n *Network) empty() Bitset { return NewBitset(len(n.snap.Facilities)) }

// Profile is a kind of order, as far as connections can tell orders apart: the
// tags it carries and, when the profile declares them, the categories of its
// items and its recipient's country.
type Profile struct {
	Tags []TagValue
	// Categories are the category ids the order's items are in. Empty means the
	// profile does not say, which leaves a CATEGORY entry conditional.
	Categories []string
	// Recipient is where the order is going. Nil means the profile does not say,
	// which leaves the recipient's address entries conditional.
	Recipient *Recipient
	// Alias is the name the config gives a declared profile, for output to show
	// in place of String. It is a label only: String and TagKey leave it out,
	// because findings, suppressions and drift tell profiles apart by those, and
	// renaming a profile must not turn into a different one.
	Alias string

	values map[string]bool
}

// Recipient is the part of the final recipient's address a profile declares.
//
// Only the country is here. A TARGET_COUNTRY entry holds country codes, which a
// profile can state exactly. A TARGET_POSTALCODE entry's values are not
// documented as exact codes, prefixes or ranges, so fft does not guess: such an
// entry stays conditional.
type Recipient struct {
	Country string `yaml:"country,omitempty" json:"country,omitempty"`
}

// NewProfile is the profile of an order carrying tags.
func NewProfile(tags []TagValue) Profile {
	profile := Profile{Tags: slices.Clone(tags), values: make(map[string]bool, len(tags))}
	for _, t := range tags {
		profile.values[t.Value] = true
	}
	return profile
}

// With is p for an order whose items are in categories and whose recipient is
// at recipient, either of which may be empty. The categories are sorted and
// deduplicated so that the same declaration is always the same profile.
func (p Profile) With(categories []string, recipient *Recipient) Profile {
	p.Categories = slices.Compact(slices.Sorted(slices.Values(categories)))
	p.Recipient = nil
	if recipient != nil && recipient.Country != "" {
		copied := *recipient
		p.Recipient = &copied
	}
	return p
}

// String is the profile as id=value pairs, the form `fft network reach --tag`
// takes them in, followed by the categories and the recipient when it declares
// them: orderType=restock category=A,B recipient.country=DE. Findings,
// suppressions and report columns tell profiles apart by this string, so it
// names everything that can change a verdict.
func (p Profile) String() string {
	parts := make([]string, 0, 3)
	if len(p.Tags) > 0 {
		pairs := make([]string, len(p.Tags))
		for i, t := range p.Tags {
			pairs[i] = t.ID + "=" + t.Value
		}
		parts = append(parts, strings.Join(pairs, ","))
	}
	if len(p.Categories) > 0 {
		parts = append(parts, "category="+strings.Join(p.Categories, ","))
	}
	if p.Recipient != nil {
		parts = append(parts, "recipient.country="+p.Recipient.Country)
	}
	if len(parts) == 0 {
		return "(no tags)"
	}
	return strings.Join(parts, " ")
}

// TagKey is the profile's tags alone, as [Profile.String] spells a profile
// without categories or a recipient. The decision logs only ever record tags,
// so this is the form a declared profile is compared with a routed one in.
func (p Profile) TagKey() string { return NewProfile(p.Tags).String() }

// matches reports whether the order carries any of values.
//
// A TAG_REFERENCE entry lists the tag's allowed values, and the router compares
// them with the values on the order. Which tag a value belongs to is a tenant's
// naming convention, not a rule, so the comparison is on the value alone.
func (p Profile) matches(values []string) (string, bool) {
	for _, value := range values {
		if p.values[value] {
			return value, true
		}
	}
	return "", false
}

// decides reports whether p says enough to evaluate a context entry of type contextType,
// instead of leaving it conditional.
func (p Profile) decides(contextType string) bool {
	switch contextType {
	case ContextTag:
		return true
	case ContextCategory:
		return len(p.Categories) > 0
	case ContextTargetCountry:
		return p.Recipient != nil
	}
	return false
}

// overlap is how much of what a profile declares an entry's value list names.
type overlap uint8

const (
	// overlapNone: the entry lists nothing the profile has.
	overlapNone overlap = iota
	// overlapSome: it lists some of what the profile declares but not all. Only
	// CATEGORY can land here, because it is a property of the item: with several
	// categories, some items match the entry and the rest do not.
	overlapSome
	// overlapAll: it lists everything the profile has, so it holds for every order.
	overlapAll
)

// matchesEntry is [Profile.matches] for any context type p decides: the values
// of the entry the order has, and whether that is all of them, some, or none.
//
// A single-valued property (a tag, the recipient's country) is all or none. A
// CATEGORY entry is judged against every declared category: deciding it on one
// would let a lane count as covered while the items in the others have no source.
func (p Profile) matchesEntry(contextType string, values []string) ([]string, overlap) {
	switch contextType {
	case ContextCategory:
		return categoryOverlap(p.Categories, values)
	case ContextTargetCountry:
		return countryOverlap(p.Recipient.Country, values)
	}
	if matched, ok := p.matches(values); ok {
		return []string{matched}, overlapAll
	}
	return nil, overlapNone
}

// categoryOverlap is [Profile.matchesEntry] for a CATEGORY entry.
func categoryOverlap(categories, values []string) ([]string, overlap) {
	var listed []string
	for _, category := range categories {
		if slices.Contains(values, category) {
			listed = append(listed, category)
		}
	}
	switch len(listed) {
	case 0:
		return nil, overlapNone
	case len(categories):
		return listed, overlapAll
	}
	return listed, overlapSome
}

// countryOverlap is [Profile.matchesEntry] for a recipient's country.
func countryOverlap(country string, values []string) ([]string, overlap) {
	// Case-insensitive: the profile's country is validated upper case, but
	// a connection can be configured with either.
	for _, value := range values {
		if strings.EqualFold(value, country) {
			return []string{value}, overlapAll
		}
	}
	return nil, overlapNone
}

// Verdict is whether a connection applies to an order profile.
type Verdict uint8

const (
	// Applies: the connection is usable for the profile, to the facilities in
	// [Reach.Targets].
	Applies Verdict = iota
	// Excluded: a context entry rules the profile out, whatever the facility.
	Excluded
	// Conditional: the connection applies only to some orders of the profile —
	// it depends on an item's category or the recipient's address, which the
	// profile does not say. It is never counted as coverage, and never as a gap.
	Conditional
)

func (v Verdict) String() string {
	switch v {
	case Applies:
		return "applies"
	case Excluded:
		return "excluded"
	default:
		return "conditional"
	}
}

// Reach is what a connection does for one order profile.
type Reach struct {
	// Targets are the facilities the connection leads to. Nil for a CUSTOMER
	// target, which leads to no facility.
	Targets Bitset
	Verdict Verdict
	// Entry is the index of the context entry that excluded the profile or made
	// the connection conditional, or -1.
	Entry int
}

// Reach resolves edge for profile: which facilities it leads to, if it applies at all.
//
// The rules are the router's, as connections-semantics.md records them: entries
// combine with AND and the values of one entry with OR; FACILITY and
// FACILITY_GROUP match the receiving facility; NOT means none of the values may
// match; a tag the order lacks passes NOT and fails a positive entry.
func (n *Network) Reach(edge *Edge, profile Profile) Reach {
	verdict, entry := n.Applies(edge, profile)
	if verdict == Excluded {
		return Reach{Verdict: Excluded, Entry: entry}
	}
	return Reach{Targets: n.StaticTargets(edge), Verdict: verdict, Entry: entry}
}

// Applies is the half of [Network.Reach] that depends on the order: whether edge
// applies to profile at all, and if not, or only conditionally, because of which
// context entry (-1 for none).
func (n *Network) Applies(edge *Edge, profile Profile) (Verdict, int) {
	result := Reach{Verdict: Applies, Entry: -1}
	for i := range edge.Context {
		switch n.entryVerdict(&edge.Context[i], &profile) {
		case Conditional:
			result.conditional(i)
		case Excluded:
			return Excluded, i
		}
	}
	return result.Verdict, result.Entry
}

// entryVerdict is what one context entry does to whether a connection applies
// to profile; Applies when it changes nothing.
func (n *Network) entryVerdict(entry *ContextEntry, profile *Profile) Verdict {
	switch {
	case !knownOperator(entry.Operator):
		return Conditional
	case profile.decides(entry.Type):
		_, found := profile.matchesEntry(entry.Type, n.Values(*entry))
		switch {
		case found == overlapSome:
			return Conditional
		case (found == overlapAll) == (entry.Operator == OperatorNot):
			return Excluded
		}
		return Applies
	case entry.Type == ContextFacility, entry.Type == ContextFacilityGroup:
		return Applies
	default:
		// CATEGORY and the recipient's address when the profile does not
		// declare them, and any type the API grows later: true for some
		// orders of this profile, false for others.
		return Conditional
	}
}

// StaticTargets is the half of [Network.Reach] that does not depend on the
// order: the facilities edge leads to whenever it applies. It is nil for a
// CUSTOMER target. A check resolves it once per connection and reuses it for
// every order profile.
func (n *Network) StaticTargets(edge *Edge) Bitset {
	if edge.Target.Type == TypeCustomer {
		return nil
	}
	targets := n.targets(edge)
	for _, entry := range edge.Context {
		if !knownOperator(entry.Operator) {
			continue
		}
		var set Bitset
		switch entry.Type {
		case ContextFacility:
			set = n.facilitySet(entry.Values)
		case ContextFacilityGroup:
			set = n.groupSet(entry.Values)
		default:
			continue
		}
		if entry.Operator == OperatorNot {
			targets.AndNot(set)
		} else {
			targets.And(set)
		}
	}
	return targets
}

func (r *Reach) conditional(entry int) {
	if r.Verdict == Applies {
		r.Verdict, r.Entry = Conditional, entry
	}
}

func knownOperator(operator string) bool { return operator == "" || operator == OperatorNot }

// targets is the set edge's target names before its context narrows it: one
// facility, or every facility of the target type, less the exclusions. The
// source is never its own target.
func (n *Network) targets(edge *Edge) Bitset {
	var set Bitset
	if edge.Target.FacilityRef != "" {
		set = n.empty()
		if i, ok := n.refs[edge.Target.FacilityRef]; ok {
			set.Set(i)
		}
	} else if all, ok := n.byType[edge.Target.Type]; ok {
		set = all.Clone()
	} else {
		set = n.empty()
	}

	if i, ok := n.refs[edge.Source]; ok {
		set.AndNot(single(n.Len(), i))
	}
	for _, ref := range edge.Target.ExcludedFacilities {
		if i, ok := n.refs[ref]; ok {
			set.AndNot(single(n.Len(), i))
		}
	}
	for _, group := range edge.Target.ExcludedGroups {
		set.AndNot(n.groups[group])
	}
	return set
}

func single(size, i int) Bitset {
	set := NewBitset(size)
	set.Set(i)
	return set
}

// facilitySet is the facilities a FACILITY value list names. A value that names
// no facility in the snapshot matches nothing; the dangling-ref rule reports it.
func (n *Network) facilitySet(values int) Bitset {
	if set, ok := n.facilitySets[values]; ok {
		return set
	}
	set := n.empty()
	for _, ref := range n.snap.ValueSets[values] {
		if i, ok := n.refs[ref]; ok {
			set.Set(i)
		}
	}
	n.facilitySets[values] = set
	return set
}

// warmSets fills the caches facilitySet and groupSet keep, for every value list a
// connection's context holds. They fill on first use and are not safe to fill
// from two goroutines, so a view that works on several at once fills them first;
// afterwards they are only read.
func (n *Network) warmSets() {
	for edgeIndex := range n.snap.Edges {
		for _, entry := range n.snap.Edges[edgeIndex].Context {
			n.warmEntry(entry.Type, entry.Values)
		}
	}
}

// warmEntry fills the caches for the value list of one context entry.
func (n *Network) warmEntry(contextType string, values int) {
	// Explain reads facilitySet for a group entry too, before it picks groupSet.
	switch contextType {
	case ContextFacility:
		n.facilitySet(values)
	case ContextFacilityGroup:
		n.facilitySet(values)
		n.groupSet(values)
	}
}

// groupSet is the members of every group a FACILITY_GROUP value list names.
func (n *Network) groupSet(values int) Bitset {
	if set, ok := n.groupSets[values]; ok {
		return set
	}
	set := n.empty()
	for _, group := range n.snap.ValueSets[values] {
		set.Or(n.groups[group])
	}
	n.groupSets[values] = set
	return set
}

// Reason is why a connection does or does not lead to one facility for one
// order profile.
type Reason struct {
	Applies     bool
	Conditional bool
	// Entry is the context entry the reason is about, or -1 when it is the
	// target's own definition.
	Entry int
	Why   string
}

// Explain says why edge does or does not lead to the facility at index i for profile.
// It names the first thing that rules the facility out, in the order the router
// would meet it: the target, its exclusions, then each context entry.
func (n *Network) Explain(edge *Edge, i int, profile Profile) Reason {
	facility := n.Facility(i)
	if j, ok := n.refs[edge.Source]; ok && j == i {
		return explained(-1, "it is the connection's own source")
	}
	switch {
	case edge.Target.Type == TypeCustomer:
		return explained(-1, "the connection leads to the customer, not to a facility")
	case edge.Target.FacilityRef != "":
		if j, ok := n.refs[edge.Target.FacilityRef]; !ok || j != i {
			return explained(-1, "the connection targets %s only", edge.Target.FacilityRef)
		}
	case edge.Target.Type != facility.Type:
		return explained(-1, "the connection targets %s facilities, and this is a %s", edge.Target.Type, facility.Type)
	}
	for _, ref := range edge.Target.ExcludedFacilities {
		if j, ok := n.refs[ref]; ok && j == i {
			return explained(-1, "the target's excludedFacilityRefs lists it")
		}
	}
	for _, group := range edge.Target.ExcludedGroups {
		if n.groups[group].Has(i) {
			return explained(-1, "the target's excludedFacilityGroupRefs lists group %s, which contains it", group)
		}
	}

	return n.explainContext(edge.Context, i, profile)
}

// explainContext is Explain's verdict on a connection's context, once its
// target is known to name the facility at i and not to exclude it. It reads
// nothing of the connection but its context, and nothing of i but the facility
// lists a FACILITY or FACILITY_GROUP entry holds, so a report works it out once
// for every connection that shares a context.
func (n *Network) explainContext(context []ContextEntry, i int, profile Profile) Reason {
	conditional := Reason{Entry: -1}
	for entryIndex := range context {
		reason, final := n.entryReason(&context[entryIndex], entryIndex, i, &profile, conditional.Entry < 0)
		if final {
			return reason
		}
		if reason.Entry >= 0 {
			conditional = reason
		}
	}

	if conditional.Entry >= 0 {
		conditional.Applies, conditional.Conditional = true, true
		return conditional
	}
	return Reason{Applies: true, Entry: -1, Why: "every context entry passes"}
}

// entryReason is explainContext's word on the entry at entryIndex: a reason
// that settles the connection (final), one that makes it conditional, or none
// (Entry -1). A conditional reason is worked out only when wantConditional is
// set, since only the first one is reported.
func (n *Network) entryReason(entry *ContextEntry, entryIndex, i int, profile *Profile, wantConditional bool) (Reason, bool) {
	values := n.Values(*entry)
	not := entry.Operator == OperatorNot
	switch {
	case !knownOperator(entry.Operator):
		if wantConditional {
			return explained(entryIndex, "context[%d] has the operator %s, which fft cannot evaluate", entryIndex, entry.Operator), false
		}
	case profile.decides(entry.Type):
		listed, found := profile.matchesEntry(entry.Type, values)
		switch {
		case found == overlapSome && wantConditional:
			return explained(entryIndex, "context[%d] %s%s: %s", entryIndex, entry.Type, notSuffix(not), profile.partial(listed)), false
		case not && found == overlapAll:
			return explained(entryIndex, "context[%d] %s NOT: %s", entryIndex, entry.Type, profile.holds(entry.Type, listed)), true
		case !not && found == overlapNone:
			return explained(entryIndex, "context[%d] %s: %s", entryIndex, entry.Type, profile.lacks(entry.Type, values)), true
		}
	case entry.Type == ContextFacility || entry.Type == ContextFacilityGroup:
		set := n.facilitySet(entry.Values)
		if entry.Type == ContextFacilityGroup {
			set = n.groupSet(entry.Values)
		}
		switch in := set.Has(i); {
		case not && in:
			return explained(entryIndex, "context[%d] %s NOT lists it", entryIndex, entry.Type), true
		case !not && !in:
			return explained(entryIndex, "context[%d] %s does not list it", entryIndex, entry.Type), true
		}
	default:
		if wantConditional {
			return explained(entryIndex, "context[%d] %s depends on the order line or the recipient, not on tags", entryIndex, entry.Type), false
		}
	}
	return Reason{Entry: -1}, false
}

func explained(entry int, format string, args ...any) Reason {
	return Reason{Entry: entry, Why: fmt.Sprintf(format, args...)}
}

func notSuffix(not bool) string {
	if not {
		return " NOT"
	}
	return ""
}

// holds says what the profile has that a NOT entry names.
func (p Profile) holds(contextType string, listed []string) string {
	joined := strings.Join(listed, ", ")
	switch contextType {
	case ContextCategory:
		if len(listed) > 1 {
			return "the order lines are in categories " + joined
		}
		return "the order line is in category " + joined
	case ContextTargetCountry:
		return "the recipient is in " + joined
	}
	return "the order carries " + joined
}

// partial says why an entry that lists only some of the profile's categories
// decides nothing: it holds for the items in those and not for the rest.
func (p Profile) partial(listed []string) string {
	verb := "is"
	if len(listed) > 1 {
		verb = "are"
	}
	return fmt.Sprintf("only %s of the order's categories %s listed, so it depends on the item", strings.Join(listed, ", "), verb)
}

// lacks says why a positive entry lists nothing the profile has.
func (p Profile) lacks(contextType string, values []string) string {
	switch contextType {
	case ContextCategory:
		return "the order line is in none of " + list(values)
	case ContextTargetCountry:
		return "the recipient is in " + p.Recipient.Country + ", not in " + list(values)
	}
	return "the order carries none of " + list(values)
}

// list shortens a value list for a sentence. A FACILITY entry can list hundreds.
func list(values []string) string {
	const show = 3
	if len(values) <= show {
		return strings.Join(values, ", ")
	}
	return fmt.Sprintf("%s (and %d more)", strings.Join(values[:show], ", "), len(values)-show)
}
