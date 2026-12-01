package network

import (
	"cmp"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
)

// What a difference is: present on one side only, or on both and not the same.
const (
	DiffOnlyBase  = "only-base"
	DiffOnlyOther = "only-other"
	DiffChanged   = "changed"
)

// DefaultDiffFields are the facility fields [Diff] compares unless told
// otherwise: the ones whose change alters what a facility can do.
var DefaultDiffFields = []string{"status", "type", "address.country"}

// ValidDiffField reports whether key names a facility field [Diff] can compare.
func ValidDiffField(key string) bool {
	switch key {
	case "status", "type", "name", "address.country", "address.postalCode":
		return true
	}
	return strings.HasPrefix(key, "customAttributes.") && len(key) > len("customAttributes.")
}

// DiffOptions say what [Diff] compares.
type DiffOptions struct {
	// Fields are the facility fields compared; nil is [DefaultDiffFields].
	Fields []string
	// From names the sources whose reach is compared, as coverage's --from does.
	// The zero value is the role "hub".
	From ConnectionEnd
}

// SnapshotDiff is what differs between two networks, matched by tenant ids: the
// platform ids of a test tenant and a production tenant have nothing in
// common, and the tenant's own ids are what its people call things.
type SnapshotDiff struct {
	Base        DiffSide       `json:"base"`
	Other       DiffSide       `json:"other"`
	Facilities  []FacilityDiff `json:"facilities"`
	Connections []SourceDiff   `json:"connections"`
	Reach       []ReachDiff    `json:"reach"`
	// Profiles are the kinds of order reach was compared on, by the name a row
	// gives them. It is how many a row can be folded over, not part of the
	// document.
	Profiles []string `json:"-"`
	// ReachOnlyBase and ReachOnlyOther are the sources measured on one side only:
	// they have no reach row at all on the other. A source that differs in one
	// group, or in a group the other side has no stores in, is not one of them.
	ReachOnlyBase  []string `json:"-"`
	ReachOnlyOther []string `json:"-"`
	// Skipped is what was not compared, and why. Like a check's, it is for stderr.
	Skipped []Skipped `json:"-"`
	// Warnings are what made the comparison less certain than it looks, such as
	// two facilities of one side sharing a tenant id.
	Warnings []string `json:"-"`
}

// DiffSide says which snapshot a side of the diff is. The command fills Path.
type DiffSide struct {
	Path       string    `json:"path"`
	Project    string    `json:"project"`
	SnapshotAt time.Time `json:"snapshotAt"`
	Scope      string    `json:"scope,omitempty"`
}

// Empty reports whether the two networks do not differ in anything compared.
func (d SnapshotDiff) Empty() bool {
	return len(d.Facilities) == 0 && len(d.Connections) == 0 && len(d.Reach) == 0
}

// FacilityDiff is a facility only one side has, or one whose compared fields
// differ.
type FacilityDiff struct {
	Facility string      `json:"facility"`
	Change   string      `json:"change"`
	Fields   []FieldDiff `json:"fields,omitempty"`
}

// FieldDiff is one facility field's value on each side; "" is a field the
// facility does not have.
type FieldDiff struct {
	Field string `json:"field"`
	Base  string `json:"base"`
	Other string `json:"other"`
}

// SourceDiff is how one facility's connections differ: how many each side has,
// and the connections that have no counterpart or differ from it.
type SourceDiff struct {
	Source      string           `json:"source"`
	Base        int              `json:"base"`
	Other       int              `json:"other"`
	Connections []ConnectionDiff `json:"connections"`
}

// ConnectionDiff is one connection, matched by what it is rather than by its id,
// which is per tenant. Base or Other is nil on the side that has no such
// connection.
type ConnectionDiff struct {
	TargetType string `json:"targetType"`
	// Target is the target facility's tenant id, or "*" for a wildcard.
	Target string `json:"target"`
	// Context is the connection's shape: its entries' types and operators,
	// sorted. Two connections of one source are the same connection when their
	// target and shape are.
	Context []string        `json:"context"`
	Change  string          `json:"change"`
	Base    *ConnectionSide `json:"base"`
	Other   *ConnectionSide `json:"other"`
	// Differs names what differs in a changed connection: "transit",
	// "context FACILITY", "excludedFacilities", "excludedGroups".
	Differs []string  `json:"differs,omitempty"`
	Sets    []SetDiff `json:"sets,omitempty"`
}

// ConnectionSide is a connection as one side has it, its references in tenant
// ids so that the two sides can be read against one another.
type ConnectionSide struct {
	ID                 string          `json:"id"`
	Transit            *Transit        `json:"transit,omitempty"`
	Context            []PortableEntry `json:"context"`
	ExcludedFacilities []string        `json:"excludedFacilities,omitempty"`
	ExcludedGroups     []string        `json:"excludedGroups,omitempty"`
}

// PortableEntry is a context entry with its values in tenant ids, sorted.
type PortableEntry struct {
	Type     string   `json:"type"`
	Operator string   `json:"operator,omitempty"`
	Values   []string `json:"values"`
}

// SetDiff is how one list of a connection differs: the values only one side
// lists, which is what a reader wants in place of two id dumps.
type SetDiff struct {
	Field     string   `json:"field"`
	OnlyBase  []string `json:"onlyBase"`
	OnlyOther []string `json:"onlyOther"`
}

// ReachDiff is how one source's reach into one group of stores differs for one
// kind of order. Base and Other are the coverage rows of each side (without
// their store lists, which are OnlyBase and OnlyOther), nil on a side that has
// no such row.
type ReachDiff struct {
	Source  string `json:"source"`
	Group   string `json:"group"`
	Profile string `json:"profile"`
	Change  string `json:"change"`
	// Base and Other carry each side's own Profile string: a declared profile
	// names a category by its id, which differs between tenants.
	Base  *CoverageRow `json:"base"`
	Other *CoverageRow `json:"other"`
	// OnlyBase are the stores the base reaches and the other does not.
	OnlyBase  []string `json:"onlyBase"`
	OnlyOther []string `json:"onlyOther"`
}

// Diff compares two networks, each read with its own config: roles and declared
// profiles are resolved against the snapshot they are applied to, which is what
// lets one file describe two tenants.
//
// A facility is the same facility on both sides when its tenant id is, a group
// when its tenant group id is, a category when its tenantCategoryId is. A
// facility with no tenant id is matched by its platform id, which is how one
// tenant's snapshots, taken at different times, still line up.
func Diff(base, other *Network, baseCfg, otherCfg Config, opts DiffOptions) (SnapshotDiff, error) {
	fields := opts.Fields
	if fields == nil {
		fields = DefaultDiffFields
	}
	for _, f := range fields {
		if !ValidDiffField(f) {
			return SnapshotDiff{}, badQuery("--fields %q: want status, type, name, address.country, address.postalCode or customAttributes.<key>", f)
		}
	}

	d := &differ{base: newDiffSide("base", base), other: newDiffSide("other", other)}
	out := SnapshotDiff{
		Base:        diffSideOf(base.snap),
		Other:       diffSideOf(other.snap),
		Facilities:  []FacilityDiff{},
		Connections: []SourceDiff{},
		Reach:       []ReachDiff{},
	}
	out.Warnings = append(out.Warnings, d.base.duplicates...)
	out.Warnings = append(out.Warnings, d.other.duplicates...)
	// alignCategories may replace the maps; a profile's label wants the real ones.
	baseCategories := d.base.categories
	out.Warnings = append(out.Warnings, d.alignCategories()...)

	out.Facilities = d.facilities(fields)
	out.Connections, out.Skipped = d.connections()

	baseCfg, otherCfg, profiles, err := alignProfiles(base, other, baseCfg, otherCfg, baseCategories)
	if err != nil {
		return SnapshotDiff{}, err
	}
	reach, skipped, err := d.reach(baseCfg, otherCfg, profiles, opts.From)
	if err != nil {
		return SnapshotDiff{}, err
	}
	out.Reach = reach.rows
	out.ReachOnlyBase, out.ReachOnlyOther = reach.onlyBase, reach.onlyOther
	out.Profiles = profiles
	out.Skipped = append(out.Skipped, skipped...)
	return out, nil
}

func diffSideOf(s *Snapshot) DiffSide {
	return DiffSide{Project: s.Source.Project, SnapshotAt: s.CreatedAt, Scope: s.Scope}
}

// diffSide is a network with the maps that turn its platform ids into tenant ids.
type diffSide struct {
	name string
	n    *Network
	// byLabel is the facility of each label: the first in snapshot order, so a
	// tenant id two facilities share does not make a diff depend on map order.
	byLabel    map[string]int
	duplicates []string
	groups     map[string]string
	categories map[string]string
}

func newDiffSide(name string, n *Network) *diffSide {
	s := &diffSide{name: name, n: n, byLabel: make(map[string]int, n.Len()),
		groups: map[string]string{}, categories: map[string]string{}}
	for i := range n.snap.Facilities {
		label := n.Facility(i).Label()
		if _, dup := s.byLabel[label]; dup {
			s.duplicates = append(s.duplicates, fmt.Sprintf(
				"two facilities of the %s snapshot are called %s; only the first is compared", name, label))
			continue
		}
		s.byLabel[label] = i
	}
	for _, g := range n.snap.Groups {
		label := cmp.Or(g.TenantID, g.ID)
		s.groups[g.ID] = label
		if g.TenantID != "" {
			s.groups[g.TenantID] = label
		}
	}
	if n.snap.ItemCategoriesRead {
		for _, c := range n.snap.ItemCategories {
			if c.TenantID != "" {
				s.categories[c.ID] = TenantCategoryPrefix + c.TenantID
			}
		}
	}
	return s
}

// labels are the facilities' labels, sorted.
func (s *diffSide) labels() []string {
	out := make([]string, 0, len(s.byLabel))
	for l := range s.byLabel {
		out = append(out, l)
	}
	slices.Sort(out)
	return out
}

func (s *diffSide) facilityField(i int, key string) string {
	f := s.n.Facility(i)
	switch key {
	case "status":
		return f.Status
	case "type":
		return f.Type
	case "name":
		return f.Name
	}
	return s.n.field(i, key)
}

// portable is a context value in the form both tenants share.
func (s *diffSide) portable(entryType, value string) string {
	switch entryType {
	case ContextFacility:
		return s.n.label(value)
	case ContextFacilityGroup:
		return mapOr(s.groups, value)
	case ContextCategory:
		return mapOr(s.categories, value)
	}
	return value
}

func portableList(m map[string]string, values []string) []string {
	if len(values) == 0 {
		return values
	}
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = mapOr(m, v)
	}
	return out
}

func mapOr(m map[string]string, key string) string {
	if v, ok := m[key]; ok {
		return v
	}
	return key
}

type differ struct{ base, other *diffSide }

// alignCategories keeps both sides in one id space for CATEGORY values. A side
// whose item categories were not read cannot map a platform id to its tenant
// id, so mapping only the other side would report every CATEGORY connection as
// changed, even for one tenant compared with itself. When either side cannot
// map, neither does: both compare by platform id, which is right across time
// on one tenant and meaningless across two. It returns a warning when a CATEGORY
// value is actually compared.
func (d *differ) alignCategories() []string {
	if d.base.n.snap.ItemCategoriesRead && d.other.n.snap.ItemCategoriesRead {
		return nil
	}
	d.base.categories = map[string]string{}
	d.other.categories = map[string]string{}

	if !d.base.usesCategory() && !d.other.usesCategory() {
		return nil
	}
	var names []string
	for _, s := range []*diffSide{d.base, d.other} {
		if !s.n.snap.ItemCategoriesRead {
			names = append(names, s.name)
		}
	}
	subject := "the " + names[0] + " snapshot has"
	if len(names) > 1 {
		subject = "the " + strings.Join(names, " and ") + " snapshots have"
	}
	return []string{fmt.Sprintf(
		"%s no item categories, so CATEGORY values are compared by platform id and differ between two tenants; take a new snapshot (needs CATEGORY_READ)",
		subject)}
}

// usesCategory reports whether any connection of the side carries a CATEGORY entry.
func (s *diffSide) usesCategory() bool {
	for _, e := range s.n.snap.Edges {
		for _, c := range e.Context {
			if c.Type == ContextCategory {
				return true
			}
		}
	}
	return false
}

func (d *differ) facilities(fields []string) []FacilityDiff {
	out := []FacilityDiff{}
	seen := map[string]bool{}
	for _, label := range slices.Concat(d.base.labels(), d.other.labels()) {
		if seen[label] {
			continue
		}
		seen[label] = true
		bi, inBase := d.base.byLabel[label]
		oi, inOther := d.other.byLabel[label]
		switch {
		case !inOther:
			out = append(out, FacilityDiff{Facility: label, Change: DiffOnlyBase})
		case !inBase:
			out = append(out, FacilityDiff{Facility: label, Change: DiffOnlyOther})
		default:
			var changed []FieldDiff
			for _, f := range fields {
				b, o := d.base.facilityField(bi, f), d.other.facilityField(oi, f)
				if b != o {
					changed = append(changed, FieldDiff{Field: f, Base: b, Other: o})
				}
			}
			if len(changed) > 0 {
				out = append(out, FacilityDiff{Facility: label, Change: DiffChanged, Fields: changed})
			}
		}
	}
	slices.SortFunc(out, func(a, b FacilityDiff) int { return strings.Compare(a.Facility, b.Facility) })
	return out
}

// edgeView is a connection with its references in tenant ids and its lists
// sorted, so that two connections can be compared as values.
type edgeView struct {
	side    ConnectionSide
	shape   []string
	key     string
	finger  string
	targetT string
	target  string
}

func (s *diffSide) view(e *Edge) edgeView {
	v := edgeView{targetT: e.Target.Type, target: "*"}
	if e.Target.FacilityRef != "" {
		v.target = s.n.label(e.Target.FacilityRef)
	}
	v.side = ConnectionSide{ID: e.ID, Transit: e.Transit, Context: []PortableEntry{},
		ExcludedFacilities: s.portableSet(ContextFacility, e.Target.ExcludedFacilities),
		ExcludedGroups:     s.portableSet(ContextFacilityGroup, e.Target.ExcludedGroups)}
	for _, c := range e.Context {
		v.side.Context = append(v.side.Context, PortableEntry{Type: c.Type, Operator: c.Operator,
			Values: s.portableSet(c.Type, s.n.Values(c))})
	}
	// Entries of one type and operator align by their values, not by the order the
	// API listed them in, which is not part of what a connection means.
	slices.SortFunc(v.side.Context, func(a, b PortableEntry) int {
		return cmp.Or(strings.Compare(a.Type, b.Type), strings.Compare(a.Operator, b.Operator),
			slices.Compare(a.Values, b.Values))
	})
	for _, c := range v.side.Context {
		v.shape = append(v.shape, strings.TrimSpace(c.Type+" "+c.Operator))
	}
	v.key = strings.Join([]string{v.targetT, v.target, strings.Join(v.shape, "\x01")}, "\x00")
	b, _ := json.Marshal(struct {
		T *Transit
		C []PortableEntry
		F []string
		G []string
	}{v.side.Transit, v.side.Context, v.side.ExcludedFacilities, v.side.ExcludedGroups})
	v.finger = string(b)
	return v
}

// portableSet is values in tenant ids, sorted and without repeats.
func (s *diffSide) portableSet(entryType string, values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, len(values))
	for i, v := range values {
		out[i] = s.portable(entryType, v)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// edgesByLabel are each facility's connections, as views, for the sources whose
// connections the snapshot read.
func (s *diffSide) edgesByLabel() map[string][]edgeView {
	out := map[string][]edgeView{}
	for k := range s.n.snap.Edges {
		e := &s.n.snap.Edges[k]
		i, ok := s.n.refs[e.Source]
		if !ok {
			continue
		}
		label := s.n.Facility(i).Label()
		if s.byLabel[label] != i {
			continue
		}
		out[label] = append(out[label], s.view(e))
	}
	return out
}

// bucket is the connections of one source that have one shape. One bucket may
// hold several connections: a source commonly has a connection per supplier-
// -group or per tag value, all with the same kinds of entry and none with a key.
type bucket struct{ base, other []edgeView }

type keyed struct {
	key string
	cd  ConnectionDiff
}

func (d *differ) connections() ([]SourceDiff, []Skipped) {
	out := []SourceDiff{}
	var skipped []Skipped

	// A source only one side has is the facility section's finding. A source whose
	// connections one side did not read has no connections there, which says
	// nothing about the tenant.
	var shared []string
	unread := map[string][]Facility{"base": nil, "other": nil}
	for _, label := range d.base.labels() {
		oi, ok := d.other.byLabel[label]
		if !ok {
			continue
		}
		bi := d.base.byLabel[label]
		bad := false
		for _, s := range []struct {
			side *diffSide
			i    int
		}{{d.base, bi}, {d.other, oi}} {
			if s.side.n.unread.Has(s.i) {
				unread[s.side.name] = append(unread[s.side.name], *s.side.n.Facility(s.i))
				bad = true
			}
		}
		if !bad {
			shared = append(shared, label)
		}
	}
	for _, side := range []*diffSide{d.base, d.other} {
		if fs := unread[side.name]; len(fs) > 0 {
			skipped = append(skipped, Skipped{Rule: "connections", Reason: fmt.Sprintf(
				"the %s snapshot has --scope %s, and did not read the connections of %s",
				side.name, side.n.snap.ScopeName(), describeFacilities(fs))})
		}
	}

	baseEdges, otherEdges := d.base.edgesByLabel(), d.other.edgesByLabel()
	for _, label := range shared {
		buckets := map[string]*bucket{}
		add := func(views []edgeView, isBase bool) {
			for _, v := range views {
				b := buckets[v.key]
				if b == nil {
					b = &bucket{}
					buckets[v.key] = b
				}
				if isBase {
					b.base = append(b.base, v)
				} else {
					b.other = append(b.other, v)
				}
			}
		}
		add(baseEdges[label], true)
		add(otherEdges[label], false)

		var found []keyed
		for _, b := range buckets {
			found = append(found, pairBucket(b)...)
		}
		slices.SortFunc(found, func(a, b keyed) int { return strings.Compare(a.key, b.key) })
		sd := SourceDiff{Source: label, Base: len(baseEdges[label]), Other: len(otherEdges[label]),
			Connections: []ConnectionDiff{}}
		for _, f := range found {
			sd.Connections = append(sd.Connections, f.cd)
		}
		if sd.Base != sd.Other || len(sd.Connections) > 0 {
			out = append(out, sd)
		}
	}
	return out, skipped
}

// pairBucket decides which connection of one side is which of the other's.
// Identical ones are the same connection and are not reported. Of the rest, the
// pairs that share the most values go first: a FACILITY list of 40 facilities
// that lost two is that connection changed, not one connection gone and another
// new. What cannot be paired is only on one side.
func pairBucket(b *bucket) []keyed {
	var out []keyed
	baseLeft := make([]bool, len(b.base))
	otherLeft := make([]bool, len(b.other))
	for i := range baseLeft {
		baseLeft[i] = true
	}
	for j := range otherLeft {
		otherLeft[j] = true
	}
	for i, bv := range b.base {
		for j, ov := range b.other {
			if otherLeft[j] && baseLeft[i] && bv.finger == ov.finger {
				baseLeft[i], otherLeft[j] = false, false
			}
		}
	}

	type pair struct{ i, j, score int }
	var pairs []pair
	for i, bv := range b.base {
		if !baseLeft[i] {
			continue
		}
		for j, ov := range b.other {
			if otherLeft[j] {
				pairs = append(pairs, pair{i, j, sharedValues(bv, ov)})
			}
		}
	}
	slices.SortFunc(pairs, func(x, y pair) int {
		return cmp.Or(cmp.Compare(y.score, x.score),
			strings.Compare(b.base[x.i].finger, b.base[y.i].finger),
			strings.Compare(b.other[x.j].finger, b.other[y.j].finger),
			cmp.Compare(x.i, y.i), cmp.Compare(x.j, y.j))
	})
	for _, p := range pairs {
		if !baseLeft[p.i] || !otherLeft[p.j] {
			continue
		}
		baseLeft[p.i], otherLeft[p.j] = false, false
		bv, ov := b.base[p.i], b.other[p.j]
		cd := connectionDiff(bv, DiffChanged)
		cd.Base, cd.Other = &bv.side, &ov.side
		cd.Differs, cd.Sets = differences(bv.side, ov.side)
		out = append(out, keyed{bv.key + "\x02" + DiffChanged + "\x02" + bv.finger + "\x02" + ov.finger, cd})
	}
	for i, bv := range b.base {
		if baseLeft[i] {
			cd := connectionDiff(bv, DiffOnlyBase)
			cd.Base = &bv.side
			out = append(out, keyed{bv.key + "\x02" + DiffOnlyBase + "\x02" + bv.finger, cd})
		}
	}
	for j, ov := range b.other {
		if otherLeft[j] {
			cd := connectionDiff(ov, DiffOnlyOther)
			cd.Other = &ov.side
			out = append(out, keyed{ov.key + "\x02" + DiffOnlyOther + "\x02" + ov.finger, cd})
		}
	}
	return out
}

func connectionDiff(v edgeView, change string) ConnectionDiff {
	return ConnectionDiff{TargetType: v.targetT, Target: v.target, Context: append([]string{}, v.shape...), Change: change}
}

// sharedValues is how many values two connections of one shape list in common,
// over their entries and exclusions: how alike they are.
func sharedValues(a, b edgeView) int {
	n := 0
	for k := range a.side.Context {
		_, _, s := compareSorted(a.side.Context[k].Values, b.side.Context[k].Values)
		n += s
	}
	_, _, s := compareSorted(a.side.ExcludedFacilities, b.side.ExcludedFacilities)
	n += s
	_, _, s = compareSorted(a.side.ExcludedGroups, b.side.ExcludedGroups)
	return n + s
}

// compareSorted splits two sorted lists into what only a has, what only b has,
// and how many they share.
func compareSorted(a, b []string) (onlyA, onlyB []string, shared int) {
	onlyA, onlyB = []string{}, []string{}
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch c := strings.Compare(a[i], b[j]); {
		case c == 0:
			shared++
			i++
			j++
		case c < 0:
			onlyA = append(onlyA, a[i])
			i++
		default:
			onlyB = append(onlyB, b[j])
			j++
		}
	}
	onlyA = append(onlyA, a[i:]...)
	onlyB = append(onlyB, b[j:]...)
	return onlyA, onlyB, shared
}

// differences names what differs between two connections of one shape, and for
// each list the values only one side has. A shape's entries align by index.
func differences(a, b ConnectionSide) ([]string, []SetDiff) {
	var differs []string
	var sets []SetDiff
	if (a.Transit == nil) != (b.Transit == nil) || (a.Transit != nil && *a.Transit != *b.Transit) {
		differs = append(differs, "transit")
	}
	set := func(field string, x, y []string) {
		if slices.Equal(x, y) {
			return
		}
		onlyX, onlyY, _ := compareSorted(x, y)
		differs = append(differs, field)
		sets = append(sets, SetDiff{Field: field, OnlyBase: onlyX, OnlyOther: onlyY})
	}
	for k := range a.Context {
		set("context "+strings.TrimSpace(a.Context[k].Type+" "+a.Context[k].Operator), a.Context[k].Values, b.Context[k].Values)
	}
	set("excludedFacilities", a.ExcludedFacilities, b.ExcludedFacilities)
	set("excludedGroups", a.ExcludedGroups, b.ExcludedGroups)
	return differs, sets
}

// alignProfiles makes both sides measure the same kinds of order, and says what
// each is called.
//
// With declared profiles, the i-th of one side is the i-th of the other: the
// same file, so the same kind of order, whose categories each side resolved
// against its own snapshot. Without them each side infers its own, from the tags
// its connections ask for and the orders it routed, and two tenants would
// compare a test network's kinds of order with production's. So both measure the
// union, as tag-only profiles, which mean the same on either tenant.
func alignProfiles(base, other *Network, bc, oc Config, categories map[string]string) (Config, Config, []string, error) {
	if len(bc.Declared) > 0 || len(oc.Declared) > 0 {
		if len(bc.Declared) != len(oc.Declared) {
			return bc, oc, nil, badQuery("the two configs declare %d and %d order profiles; they must be the same file",
				len(bc.Declared), len(oc.Declared))
		}
		labels := make([]string, len(bc.Declared))
		for i, p := range bc.Declared {
			// The config's categories were resolved to the base snapshot's platform ids,
			// which name nothing on the other tenant.
			p.Categories = portableList(categories, p.Categories)
			labels[i] = cmp.Or(p.Alias, p.String())
		}
		return bc, oc, labels, nil
	}

	var union []Profile
	var labels []string
	seen := map[string]bool{}
	for _, n := range []struct {
		n   *Network
		cfg Config
	}{{base, bc}, {other, oc}} {
		for _, pc := range n.n.InferProfiles(n.cfg) {
			if key := pc.Profile.String(); !seen[key] {
				seen[key] = true
				union = append(union, NewProfile(pc.Profile.Tags))
				labels = append(labels, key)
			}
		}
	}
	bc.Declared, oc.Declared = union, union
	return bc, oc, labels, nil
}

type reachKey struct {
	source, group string
	profile       int
}

// measured is one side's coverage rows by key, and the stores of each group.
type measured struct {
	rows    map[reachKey]*CoverageRow
	members map[string][]string
}

func (d *differ) measure(side *diffSide, cfg Config, by string, labels []string) (measured, error) {
	m := measured{rows: map[reachKey]*CoverageRow{}, members: map[string][]string{}}
	if len(labels) == 0 {
		return m, nil
	}
	table, err := side.n.MeasureCoverage(cfg, CoverageQuery{
		From: ConnectionEnd{Facilities: labels}, For: ExpectFor{Role: string(KindStore)}, By: by, Missing: true})
	if err != nil {
		return m, err
	}
	profile := map[string]int{}
	for i, pc := range table.Profiles {
		if _, ok := profile[pc.Profile.String()]; !ok {
			profile[pc.Profile.String()] = i
		}
	}
	for _, g := range table.Groups {
		var members []string
		g.members.Each(func(i int) { members = append(members, side.n.Facility(i).Label()) })
		slices.Sort(members)
		m.members[g.Key] = members
	}
	for k := range table.Rows {
		r := table.Rows[k]
		m.rows[reachKey{r.Source, r.Group, profile[r.Profile]}] = &r
	}
	return m, nil
}

// reached is the stores a row's source reaches: the group, less the source
// itself, which coverage leaves out of the count, and less what it misses.
func (m measured) reached(r *CoverageRow) []string {
	missing := make(map[string]bool, len(r.Missing))
	for _, l := range r.Missing {
		missing[l] = true
	}
	out := []string{}
	for _, l := range m.members[r.Group] {
		if l != r.Source && !missing[l] {
			out = append(out, l)
		}
	}
	return out
}

// reachResult is the reach section: the rows that differ, and the sources only
// one side measured.
type reachResult struct {
	rows                []ReachDiff
	onlyBase, onlyOther []string
}

func (d *differ) reach(bc, oc Config, profiles []string, from ConnectionEnd) (reachResult, []Skipped, error) {
	if from.Role == "" && !from.namesSet() {
		from.Role = string(KindHub)
	}
	by := cmp.Or(bc.PeerBy, DefaultConfig().PeerBy)

	// The sources are chosen on each side, then measured on both: a hub the other
	// side does not have as one is a difference in reach, not a row to leave out.
	labels := map[string]bool{}
	for _, s := range []struct {
		side *diffSide
		cfg  Config
	}{{d.base, bc}, {d.other, oc}} {
		set, _, err := s.side.n.coverageSources(from, s.side.n.InferRoles(s.cfg))
		if err != nil {
			return reachResult{}, nil, err
		}
		set.Each(func(i int) { labels[s.side.n.Facility(i).Label()] = true })
	}

	var skipped []Skipped
	unread := map[string][]Facility{}
	var sources []string
	for _, label := range slices.Sorted(mapKeys(labels)) {
		bad := false
		for _, side := range []*diffSide{d.base, d.other} {
			if i, ok := side.byLabel[label]; ok && side.n.unread.Has(i) {
				unread[side.name] = append(unread[side.name], *side.n.Facility(i))
				bad = true
			}
		}
		if !bad {
			sources = append(sources, label)
		}
	}
	for _, side := range []*diffSide{d.base, d.other} {
		if fs := unread[side.name]; len(fs) > 0 {
			skipped = append(skipped, Skipped{Rule: "reach", Reason: fmt.Sprintf(
				"the %s snapshot has --scope %s, and did not read the connections of %s",
				side.name, side.n.snap.ScopeName(), describeFacilities(fs))})
		}
	}

	present := func(side *diffSide) []string {
		var out []string
		for _, l := range sources {
			if _, ok := side.byLabel[l]; ok {
				out = append(out, l)
			}
		}
		return out
	}
	bm, err := d.measure(d.base, bc, by, present(d.base))
	if err != nil {
		return reachResult{}, nil, err
	}
	om, err := d.measure(d.other, oc, by, present(d.other))
	if err != nil {
		return reachResult{}, nil, err
	}

	groups := map[string]bool{}
	for _, m := range []measured{bm, om} {
		for g := range m.members {
			groups[g] = true
		}
	}
	// A source is measured on one side only when it has no row at all on the other;
	// a group one side has no stores in leaves the source measured on both.
	has := func(m measured) map[string]bool {
		out := map[string]bool{}
		for k := range m.rows {
			out[k.source] = true
		}
		return out
	}
	bHas, oHas := has(bm), has(om)
	res := reachResult{}
	for _, src := range sources {
		switch {
		case bHas[src] && !oHas[src]:
			res.onlyBase = append(res.onlyBase, src)
		case oHas[src] && !bHas[src]:
			res.onlyOther = append(res.onlyOther, src)
		}
	}

	out := []ReachDiff{}
	for _, src := range sources {
		for _, g := range slices.Sorted(mapKeys(groups)) {
			for p, label := range profiles {
				k := reachKey{src, g, p}
				b, o := bm.rows[k], om.rows[k]
				if b == nil && o == nil {
					continue
				}
				rd := ReachDiff{Source: src, Group: g, Profile: label, OnlyBase: []string{}, OnlyOther: []string{}}
				var bs, os []string
				if b != nil {
					bs = bm.reached(b)
				}
				if o != nil {
					os = om.reached(o)
				}
				switch {
				case o == nil:
					rd.Change = DiffOnlyBase
				case b == nil:
					rd.Change = DiffOnlyOther
				default:
					rd.Change = DiffChanged
				}
				rd.OnlyBase, rd.OnlyOther, _ = compareSorted(bs, os)
				if b != nil && o != nil && sameReach(b, o) && len(rd.OnlyBase) == 0 && len(rd.OnlyOther) == 0 {
					continue
				}
				// The store lists are the diff's own; carrying them in the rows too
				// would print every store of every group on both sides.
				if b != nil {
					c := *b
					c.Missing = nil
					rd.Base = &c
				}
				if o != nil {
					c := *o
					c.Missing = nil
					rd.Other = &c
				}
				out = append(out, rd)
			}
		}
	}
	res.rows = out
	return res, skipped, nil
}

func sameReach(a, b *CoverageRow) bool {
	if (a.Transit == nil) != (b.Transit == nil) || (a.Transit != nil && *a.Transit != *b.Transit) {
		return false
	}
	return a.Reached == b.Reached && a.Size == b.Size && a.Untimed == b.Untimed
}

func mapKeys[V any](m map[string]V) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}
