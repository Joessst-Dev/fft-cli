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

// New indexes s.
func New(s *Snapshot) *Network {
	n := &Network{
		snap:         s,
		refs:         make(map[string]int, 2*len(s.Facilities)),
		byType:       map[string]Bitset{},
		groups:       make(map[string]Bitset, len(s.Groups)),
		facilitySets: map[int]Bitset{},
		groupSets:    map[int]Bitset{},
		valueSets:    map[int]map[string]bool{},
	}
	for i, f := range s.Facilities {
		// A context value, a target and an exclusion may name a facility by its
		// platform id or by its tenant id's URN; both lead here.
		n.refs[f.ID] = i
		if f.TenantFacilityID != "" {
			n.refs[client.FacilityRef(f.TenantFacilityID)] = i
		}
		if n.online == nil {
			n.online = n.empty()
		}
		if f.Online() {
			n.online.Set(i)
		}
		set, ok := n.byType[f.Type]
		if !ok {
			set = n.empty()
			n.byType[f.Type] = set
		}
		set.Set(i)
	}
	n.unread = n.empty()
	for i, f := range s.Facilities {
		if !s.ConnectionsRead(f) {
			n.unread.Set(i)
		}
	}
	for _, g := range s.Groups {
		set := n.empty()
		for _, ref := range g.Members {
			if i, ok := n.refs[ref]; ok {
				set.Set(i)
			}
		}
		n.groups[g.ID] = set
		if g.TenantID != "" {
			n.groups[g.TenantID] = set
		}
	}
	return n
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
func (n *Network) Values(c ContextEntry) []string { return n.snap.ValueSets[c.Values] }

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
	p := Profile{Tags: slices.Clone(tags), values: make(map[string]bool, len(tags))}
	for _, t := range tags {
		p.values[t.Value] = true
	}
	return p
}

// With is p for an order whose items are in categories and whose recipient is
// at recipient, either of which may be empty. The categories are sorted and
// deduplicated so that the same declaration is always the same profile.
func (p Profile) With(categories []string, recipient *Recipient) Profile {
	p.Categories = slices.Compact(slices.Sorted(slices.Values(categories)))
	p.Recipient = nil
	if recipient != nil && recipient.Country != "" {
		r := *recipient
		p.Recipient = &r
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
	for _, v := range values {
		if p.values[v] {
			return v, true
		}
	}
	return "", false
}

// decides reports whether p says enough to evaluate a context entry of type t,
// instead of leaving it conditional.
func (p Profile) decides(t string) bool {
	switch t {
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
func (p Profile) matchesEntry(t string, values []string) ([]string, overlap) {
	switch t {
	case ContextCategory:
		var listed []string
		for _, c := range p.Categories {
			if slices.Contains(values, c) {
				listed = append(listed, c)
			}
		}
		switch len(listed) {
		case 0:
			return nil, overlapNone
		case len(p.Categories):
			return listed, overlapAll
		}
		return listed, overlapSome
	case ContextTargetCountry:
		// Case-insensitive: the profile's country is validated upper case, but
		// a connection can be configured with either.
		for _, v := range values {
			if strings.EqualFold(v, p.Recipient.Country) {
				return []string{v}, overlapAll
			}
		}
		return nil, overlapNone
	}
	if v, ok := p.matches(values); ok {
		return []string{v}, overlapAll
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

// Reach resolves e for p: which facilities it leads to, if it applies at all.
//
// The rules are the router's, as connections-semantics.md records them: entries
// combine with AND and the values of one entry with OR; FACILITY and
// FACILITY_GROUP match the receiving facility; NOT means none of the values may
// match; a tag the order lacks passes NOT and fails a positive entry.
func (n *Network) Reach(e *Edge, p Profile) Reach {
	verdict, entry := n.Applies(e, p)
	if verdict == Excluded {
		return Reach{Verdict: Excluded, Entry: entry}
	}
	return Reach{Targets: n.StaticTargets(e), Verdict: verdict, Entry: entry}
}

// Applies is the half of [Network.Reach] that depends on the order: whether e
// applies to p at all, and if not, or only conditionally, because of which
// context entry (-1 for none).
func (n *Network) Applies(e *Edge, p Profile) (Verdict, int) {
	r := Reach{Verdict: Applies, Entry: -1}
	for i, c := range e.Context {
		switch {
		case !knownOperator(c.Operator):
			r.conditional(i)
		case p.decides(c.Type):
			_, o := p.matchesEntry(c.Type, n.Values(c))
			switch {
			case o == overlapSome:
				r.conditional(i)
			case (o == overlapAll) == (c.Operator == OperatorNot):
				return Excluded, i
			}
		case c.Type == ContextFacility, c.Type == ContextFacilityGroup:
		default:
			// CATEGORY and the recipient's address when the profile does not
			// declare them, and any type the API grows later: true for some
			// orders of this profile, false for others.
			r.conditional(i)
		}
	}
	return r.Verdict, r.Entry
}

// StaticTargets is the half of [Network.Reach] that does not depend on the
// order: the facilities e leads to whenever it applies. It is nil for a
// CUSTOMER target. A check resolves it once per connection and reuses it for
// every order profile.
func (n *Network) StaticTargets(e *Edge) Bitset {
	if e.Target.Type == TypeCustomer {
		return nil
	}
	targets := n.targets(e)
	for _, c := range e.Context {
		if !knownOperator(c.Operator) {
			continue
		}
		var set Bitset
		switch c.Type {
		case ContextFacility:
			set = n.facilitySet(c.Values)
		case ContextFacilityGroup:
			set = n.groupSet(c.Values)
		default:
			continue
		}
		if c.Operator == OperatorNot {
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

func knownOperator(op string) bool { return op == "" || op == OperatorNot }

// targets is the set e's target names before its context narrows it: one
// facility, or every facility of the target type, less the exclusions. The
// source is never its own target.
func (n *Network) targets(e *Edge) Bitset {
	var set Bitset
	if e.Target.FacilityRef != "" {
		set = n.empty()
		if i, ok := n.refs[e.Target.FacilityRef]; ok {
			set.Set(i)
		}
	} else if all, ok := n.byType[e.Target.Type]; ok {
		set = all.Clone()
	} else {
		set = n.empty()
	}

	if i, ok := n.refs[e.Source]; ok {
		set.AndNot(single(n.Len(), i))
	}
	for _, ref := range e.Target.ExcludedFacilities {
		if i, ok := n.refs[ref]; ok {
			set.AndNot(single(n.Len(), i))
		}
	}
	for _, g := range e.Target.ExcludedGroups {
		set.AndNot(n.groups[g])
	}
	return set
}

func single(size, i int) Bitset {
	b := NewBitset(size)
	b.Set(i)
	return b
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
	for k := range n.snap.Edges {
		for _, c := range n.snap.Edges[k].Context {
			// Explain reads facilitySet for a group entry too, before it picks groupSet.
			switch c.Type {
			case ContextFacility:
				n.facilitySet(c.Values)
			case ContextFacilityGroup:
				n.facilitySet(c.Values)
				n.groupSet(c.Values)
			}
		}
	}
}

// groupSet is the members of every group a FACILITY_GROUP value list names.
func (n *Network) groupSet(values int) Bitset {
	if set, ok := n.groupSets[values]; ok {
		return set
	}
	set := n.empty()
	for _, g := range n.snap.ValueSets[values] {
		set.Or(n.groups[g])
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

// Explain says why e does or does not lead to the facility at index i for p.
// It names the first thing that rules the facility out, in the order the router
// would meet it: the target, its exclusions, then each context entry.
func (n *Network) Explain(e *Edge, i int, p Profile) Reason {
	f := n.Facility(i)
	out := func(entry int, format string, args ...any) Reason {
		return Reason{Entry: entry, Why: fmt.Sprintf(format, args...)}
	}

	if j, ok := n.refs[e.Source]; ok && j == i {
		return out(-1, "it is the connection's own source")
	}
	switch {
	case e.Target.Type == TypeCustomer:
		return out(-1, "the connection leads to the customer, not to a facility")
	case e.Target.FacilityRef != "":
		if j, ok := n.refs[e.Target.FacilityRef]; !ok || j != i {
			return out(-1, "the connection targets %s only", e.Target.FacilityRef)
		}
	case e.Target.Type != f.Type:
		return out(-1, "the connection targets %s facilities, and this is a %s", e.Target.Type, f.Type)
	}
	for _, ref := range e.Target.ExcludedFacilities {
		if j, ok := n.refs[ref]; ok && j == i {
			return out(-1, "the target's excludedFacilityRefs lists it")
		}
	}
	for _, g := range e.Target.ExcludedGroups {
		if n.groups[g].Has(i) {
			return out(-1, "the target's excludedFacilityGroupRefs lists group %s, which contains it", g)
		}
	}

	return n.explainContext(e.Context, i, p)
}

// explainContext is Explain's verdict on a connection's context, once its
// target is known to name the facility at i and not to exclude it. It reads
// nothing of the connection but its context, and nothing of i but the facility
// lists a FACILITY or FACILITY_GROUP entry holds, so a report works it out once
// for every connection that shares a context.
func (n *Network) explainContext(context []ContextEntry, i int, p Profile) Reason {
	out := func(entry int, format string, args ...any) Reason {
		return Reason{Entry: entry, Why: fmt.Sprintf(format, args...)}
	}
	conditional := Reason{Entry: -1}
	for k, c := range context {
		values := n.Values(c)
		not := c.Operator == OperatorNot
		switch {
		case !knownOperator(c.Operator):
			if conditional.Entry < 0 {
				conditional = out(k, "context[%d] has the operator %s, which fft cannot evaluate", k, c.Operator)
			}
		case p.decides(c.Type):
			listed, o := p.matchesEntry(c.Type, values)
			switch {
			case o == overlapSome:
				if conditional.Entry < 0 {
					conditional = out(k, "context[%d] %s%s: %s", k, c.Type, notSuffix(not), p.partial(listed))
				}
			case not && o == overlapAll:
				return out(k, "context[%d] %s NOT: %s", k, c.Type, p.holds(c.Type, listed))
			case !not && o == overlapNone:
				return out(k, "context[%d] %s: %s", k, c.Type, p.lacks(c.Type, values))
			}
		case c.Type == ContextFacility || c.Type == ContextFacilityGroup:
			set := n.facilitySet(c.Values)
			if c.Type == ContextFacilityGroup {
				set = n.groupSet(c.Values)
			}
			switch in := set.Has(i); {
			case not && in:
				return out(k, "context[%d] %s NOT lists it", k, c.Type)
			case !not && !in:
				return out(k, "context[%d] %s does not list it", k, c.Type)
			}
		default:
			if conditional.Entry < 0 {
				conditional = out(k, "context[%d] %s depends on the order line or the recipient, not on tags", k, c.Type)
			}
		}
	}

	if conditional.Entry >= 0 {
		conditional.Applies, conditional.Conditional = true, true
		return conditional
	}
	return Reason{Applies: true, Entry: -1, Why: "every context entry passes"}
}

func notSuffix(not bool) string {
	if not {
		return " NOT"
	}
	return ""
}

// holds says what the profile has that a NOT entry names.
func (p Profile) holds(t string, listed []string) string {
	v := strings.Join(listed, ", ")
	switch t {
	case ContextCategory:
		if len(listed) > 1 {
			return "the order lines are in categories " + v
		}
		return "the order line is in category " + v
	case ContextTargetCountry:
		return "the recipient is in " + v
	}
	return "the order carries " + v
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
func (p Profile) lacks(t string, values []string) string {
	switch t {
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
