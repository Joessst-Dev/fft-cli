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
	for _, field := range fields {
		if !ValidDiffField(field) {
			return SnapshotDiff{}, badQuery("--fields %q: want status, type, name, address.country, address.postalCode or customAttributes.<key>", field)
		}
	}

	sides := &differ{base: newDiffSide("base", base), other: newDiffSide("other", other)}
	out := SnapshotDiff{
		Base:        diffSideOf(base.snap),
		Other:       diffSideOf(other.snap),
		Facilities:  []FacilityDiff{},
		Connections: []SourceDiff{},
		Reach:       []ReachDiff{},
	}
	out.Warnings = append(out.Warnings, sides.base.duplicates...)
	out.Warnings = append(out.Warnings, sides.other.duplicates...)
	// alignCategories may replace the maps; a profile's label wants the real ones.
	baseCategories := sides.base.categories
	out.Warnings = append(out.Warnings, sides.alignCategories()...)

	out.Facilities = sides.facilities(fields)
	out.Connections, out.Skipped = sides.connections()

	aligned, err := alignProfiles(base, other, baseCfg, otherCfg, baseCategories)
	if err != nil {
		return SnapshotDiff{}, err
	}
	reach, err := sides.reach(aligned, opts.From)
	if err != nil {
		return SnapshotDiff{}, err
	}
	out.Reach = reach.rows
	out.ReachOnlyBase, out.ReachOnlyOther = reach.onlyBase, reach.onlyOther
	out.Profiles = aligned.labels
	out.Skipped = append(out.Skipped, reach.skipped...)
	return out, nil
}

func diffSideOf(snapshot *Snapshot) DiffSide {
	return DiffSide{Project: snapshot.Source.Project, SnapshotAt: snapshot.CreatedAt, Scope: snapshot.Scope}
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

func newDiffSide(name string, network *Network) *diffSide {
	side := &diffSide{name: name, n: network, byLabel: make(map[string]int, network.Len()),
		groups: map[string]string{}, categories: map[string]string{}}
	for i := range network.snap.Facilities {
		label := network.Facility(i).Label()
		if _, dup := side.byLabel[label]; dup {
			side.duplicates = append(side.duplicates, fmt.Sprintf(
				"two facilities of the %s snapshot are called %s; only the first is compared", name, label))
			continue
		}
		side.byLabel[label] = i
	}
	for _, group := range network.snap.Groups {
		label := cmp.Or(group.TenantID, group.ID)
		side.groups[group.ID] = label
		if group.TenantID != "" {
			side.groups[group.TenantID] = label
		}
	}
	if !network.snap.ItemCategoriesRead {
		return side
	}
	for _, category := range network.snap.ItemCategories {
		if category.TenantID != "" {
			side.categories[category.ID] = TenantCategoryPrefix + category.TenantID
		}
	}
	return side
}

// labels are the facilities' labels, sorted.
func (s *diffSide) labels() []string {
	out := make([]string, 0, len(s.byLabel))
	for label := range s.byLabel {
		out = append(out, label)
	}
	slices.Sort(out)
	return out
}

func (s *diffSide) facilityField(i int, key string) string {
	facility := s.n.Facility(i)
	switch key {
	case "status":
		return facility.Status
	case "type":
		return facility.Type
	case "name":
		return facility.Name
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

func portableList(mapping map[string]string, values []string) []string {
	if len(values) == 0 {
		return values
	}
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = mapOr(mapping, value)
	}
	return out
}

func mapOr(mapping map[string]string, key string) string {
	if value, ok := mapping[key]; ok {
		return value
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
	for _, side := range []*diffSide{d.base, d.other} {
		if !side.n.snap.ItemCategoriesRead {
			names = append(names, side.name)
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
	for _, edge := range s.n.snap.Edges {
		if hasCategoryEntry(edge.Context) {
			return true
		}
	}
	return false
}

func hasCategoryEntry(entries []ContextEntry) bool {
	for _, entry := range entries {
		if entry.Type == ContextCategory {
			return true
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
		if diff, differs := d.facilityDiff(label, fields); differs {
			out = append(out, diff)
		}
	}
	slices.SortFunc(out, func(left, right FacilityDiff) int { return strings.Compare(left.Facility, right.Facility) })
	return out
}

// facilityDiff compares the facility label on both sides by fields, and
// reports whether it differs.
func (d *differ) facilityDiff(label string, fields []string) (FacilityDiff, bool) {
	baseIndex, inBase := d.base.byLabel[label]
	otherIndex, inOther := d.other.byLabel[label]
	switch {
	case !inOther:
		return FacilityDiff{Facility: label, Change: DiffOnlyBase}, true
	case !inBase:
		return FacilityDiff{Facility: label, Change: DiffOnlyOther}, true
	}
	changed := d.changedFields(baseIndex, otherIndex, fields)
	return FacilityDiff{Facility: label, Change: DiffChanged, Fields: changed}, len(changed) > 0
}

// changedFields is each of fields whose value differs between the base's
// facility at baseIndex and the other's at otherIndex.
func (d *differ) changedFields(baseIndex, otherIndex int, fields []string) []FieldDiff {
	var changed []FieldDiff
	for _, field := range fields {
		baseValue, otherValue := d.base.facilityField(baseIndex, field), d.other.facilityField(otherIndex, field)
		if baseValue != otherValue {
			changed = append(changed, FieldDiff{Field: field, Base: baseValue, Other: otherValue})
		}
	}
	return changed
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

func (s *diffSide) view(edge *Edge) edgeView {
	viewed := edgeView{targetT: edge.Target.Type, target: "*"}
	if edge.Target.FacilityRef != "" {
		viewed.target = s.n.label(edge.Target.FacilityRef)
	}
	viewed.side = ConnectionSide{ID: edge.ID, Transit: edge.Transit, Context: []PortableEntry{},
		ExcludedFacilities: s.portableSet(ContextFacility, edge.Target.ExcludedFacilities),
		ExcludedGroups:     s.portableSet(ContextFacilityGroup, edge.Target.ExcludedGroups)}
	for _, entry := range edge.Context {
		viewed.side.Context = append(viewed.side.Context, PortableEntry{Type: entry.Type, Operator: entry.Operator,
			Values: s.portableSet(entry.Type, s.n.Values(entry))})
	}
	// Entries of one type and operator align by their values, not by the order the
	// API listed them in, which is not part of what a connection means.
	slices.SortFunc(viewed.side.Context, func(left, right PortableEntry) int {
		return cmp.Or(strings.Compare(left.Type, right.Type), strings.Compare(left.Operator, right.Operator),
			slices.Compare(left.Values, right.Values))
	})
	for _, entry := range viewed.side.Context {
		viewed.shape = append(viewed.shape, strings.TrimSpace(entry.Type+" "+entry.Operator))
	}
	viewed.key = strings.Join([]string{viewed.targetT, viewed.target, strings.Join(viewed.shape, "\x01")}, "\x00")
	encoded, _ := json.Marshal(struct {
		T *Transit
		C []PortableEntry
		F []string
		G []string
	}{viewed.side.Transit, viewed.side.Context, viewed.side.ExcludedFacilities, viewed.side.ExcludedGroups})
	viewed.finger = string(encoded)
	return viewed
}

// portableSet is values in tenant ids, sorted and without repeats.
func (s *diffSide) portableSet(entryType string, values []string) []string {
	if len(values) == 0 {
		return nil
	}
	out := make([]string, len(values))
	for i, value := range values {
		out[i] = s.portable(entryType, value)
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// edgesByLabel are each facility's connections, as views, for the sources whose
// connections the snapshot read.
func (s *diffSide) edgesByLabel() map[string][]edgeView {
	out := map[string][]edgeView{}
	for edgeIndex := range s.n.snap.Edges {
		edge := &s.n.snap.Edges[edgeIndex]
		i, ok := s.n.refs[edge.Source]
		if !ok {
			continue
		}
		label := s.n.Facility(i).Label()
		if s.byLabel[label] != i {
			continue
		}
		out[label] = append(out[label], s.view(edge))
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

	// A source only one side has is the facility section's finding. A source whose
	// connections one side did not read has no connections there, which says
	// nothing about the tenant.
	var shared []string
	unread := map[string][]Facility{"base": nil, "other": nil}
	for _, label := range d.base.labels() {
		otherIndex, ok := d.other.byLabel[label]
		if !ok {
			continue
		}
		baseIndex := d.base.byLabel[label]
		baseUnread := d.base.noteUnread(unread, baseIndex)
		otherUnread := d.other.noteUnread(unread, otherIndex)
		if !baseUnread && !otherUnread {
			shared = append(shared, label)
		}
	}
	skipped := d.unreadSkips("connections", unread)

	baseEdges, otherEdges := d.base.edgesByLabel(), d.other.edgesByLabel()
	for _, label := range shared {
		if diff, changed := sourceDiff(label, baseEdges[label], otherEdges[label]); changed {
			out = append(out, diff)
		}
	}
	return out, skipped
}

// noteUnread reports whether the side did not read the connections of its
// facility at i, and lists the facility in unread under the side's name if so.
func (s *diffSide) noteUnread(unread map[string][]Facility, i int) bool {
	if !s.n.unread.Has(i) {
		return false
	}
	unread[s.name] = append(unread[s.name], *s.n.Facility(i))
	return true
}

// unreadSkips says, side by side, which facilities' connections rule could
// not compare because the side did not read them.
func (d *differ) unreadSkips(rule string, unread map[string][]Facility) []Skipped {
	var skipped []Skipped
	for _, side := range []*diffSide{d.base, d.other} {
		if facilities := unread[side.name]; len(facilities) > 0 {
			skipped = append(skipped, Skipped{Rule: rule, Reason: fmt.Sprintf(
				"the %s snapshot has --scope %s, and did not read the connections of %s",
				side.name, side.n.snap.ScopeName(), describeFacilities(facilities))})
		}
	}
	return skipped
}

// sourceDiff compares the connections of the source label on both sides, and
// reports whether they differ.
func sourceDiff(label string, baseViews, otherViews []edgeView) (SourceDiff, bool) {
	buckets := map[string]*bucket{}
	addToBuckets(buckets, baseViews, true)
	addToBuckets(buckets, otherViews, false)

	var found []keyed
	for _, shape := range buckets {
		found = append(found, pairBucket(shape)...)
	}
	slices.SortFunc(found, func(left, right keyed) int { return strings.Compare(left.key, right.key) })
	diff := SourceDiff{Source: label, Base: len(baseViews), Other: len(otherViews),
		Connections: []ConnectionDiff{}}
	for _, keyedDiff := range found {
		diff.Connections = append(diff.Connections, keyedDiff.cd)
	}
	return diff, diff.Base != diff.Other || len(diff.Connections) > 0
}

// addToBuckets files views by their shape, as the base's or the other's.
func addToBuckets(buckets map[string]*bucket, views []edgeView, isBase bool) {
	for _, viewed := range views {
		shape := buckets[viewed.key]
		if shape == nil {
			shape = &bucket{}
			buckets[viewed.key] = shape
		}
		if isBase {
			shape.base = append(shape.base, viewed)
		} else {
			shape.other = append(shape.other, viewed)
		}
	}
}

// pairBucket decides which connection of one side is which of the other's.
// Identical ones are the same connection and are not reported. Of the rest, the
// pairs that share the most values go first: a FACILITY list of 40 facilities
// that lost two is that connection changed, not one connection gone and another
// new. What cannot be paired is only on one side.
func pairBucket(shape *bucket) []keyed {
	var out []keyed
	baseLeft := make([]bool, len(shape.base))
	otherLeft := make([]bool, len(shape.other))
	for i := range baseLeft {
		baseLeft[i] = true
	}
	for j := range otherLeft {
		otherLeft[j] = true
	}
	for i, baseView := range shape.base {
		matchIdentical(baseView.finger, i, shape.other, baseLeft, otherLeft)
	}

	var pairs []candidatePair
	for i, baseView := range shape.base {
		if baseLeft[i] {
			pairs = appendCandidates(pairs, i, baseView, shape.other, otherLeft)
		}
	}
	slices.SortFunc(pairs, func(left, right candidatePair) int {
		return cmp.Or(cmp.Compare(right.score, left.score),
			strings.Compare(shape.base[left.i].finger, shape.base[right.i].finger),
			strings.Compare(shape.other[left.j].finger, shape.other[right.j].finger),
			cmp.Compare(left.i, right.i), cmp.Compare(left.j, right.j))
	})
	for _, candidate := range pairs {
		if !baseLeft[candidate.i] || !otherLeft[candidate.j] {
			continue
		}
		baseLeft[candidate.i], otherLeft[candidate.j] = false, false
		baseView, otherView := shape.base[candidate.i], shape.other[candidate.j]
		change := connectionDiff(baseView, DiffChanged)
		change.Base, change.Other = &baseView.side, &otherView.side
		change.Differs, change.Sets = differences(baseView.side, otherView.side)
		out = append(out, keyed{baseView.key + "\x02" + DiffChanged + "\x02" + baseView.finger + "\x02" + otherView.finger, change})
	}
	for i, baseView := range shape.base {
		if baseLeft[i] {
			change := connectionDiff(baseView, DiffOnlyBase)
			change.Base = &baseView.side
			out = append(out, keyed{baseView.key + "\x02" + DiffOnlyBase + "\x02" + baseView.finger, change})
		}
	}
	for j, otherView := range shape.other {
		if otherLeft[j] {
			change := connectionDiff(otherView, DiffOnlyOther)
			change.Other = &otherView.side
			out = append(out, keyed{otherView.key + "\x02" + DiffOnlyOther + "\x02" + otherView.finger, change})
		}
	}
	return out
}

// matchIdentical pairs the base's connection i, whose fingerprint is finger,
// with the others' it is identical to, while both are left unpaired.
func matchIdentical(finger string, i int, others []edgeView, baseLeft, otherLeft []bool) {
	for j, otherView := range others {
		if otherLeft[j] && baseLeft[i] && finger == otherView.finger {
			baseLeft[i], otherLeft[j] = false, false
		}
	}
}

// candidatePair is the base's connection i and the other's j, and how many
// values they share.
type candidatePair struct{ i, j, score int }

// appendCandidates appends to pairs the base's connection i, baseView, paired
// with each of others still left unpaired.
func appendCandidates(pairs []candidatePair, i int, baseView edgeView, others []edgeView, otherLeft []bool) []candidatePair {
	for j, otherView := range others {
		if otherLeft[j] {
			pairs = append(pairs, candidatePair{i, j, sharedValues(baseView, otherView)})
		}
	}
	return pairs
}

func connectionDiff(viewed edgeView, change string) ConnectionDiff {
	return ConnectionDiff{TargetType: viewed.targetT, Target: viewed.target, Context: append([]string{}, viewed.shape...), Change: change}
}

// sharedValues is how many values two connections of one shape list in common,
// over their entries and exclusions: how alike they are.
func sharedValues(left, right edgeView) int {
	count := 0
	for index := range left.side.Context {
		count += compareSorted(left.side.Context[index].Values, right.side.Context[index].Values).shared
	}
	count += compareSorted(left.side.ExcludedFacilities, right.side.ExcludedFacilities).shared
	return count + compareSorted(left.side.ExcludedGroups, right.side.ExcludedGroups).shared
}

// sortedComparison is two sorted lists split into what only left has, what
// only right has, and how many they share.
type sortedComparison struct {
	onlyLeft  []string
	onlyRight []string
	shared    int
}

// compareSorted compares two sorted lists.
func compareSorted(left, right []string) sortedComparison {
	compared := sortedComparison{onlyLeft: []string{}, onlyRight: []string{}}
	i, j := 0, 0
	for i < len(left) && j < len(right) {
		switch order := strings.Compare(left[i], right[j]); {
		case order == 0:
			compared.shared++
			i++
			j++
		case order < 0:
			compared.onlyLeft = append(compared.onlyLeft, left[i])
			i++
		default:
			compared.onlyRight = append(compared.onlyRight, right[j])
			j++
		}
	}
	compared.onlyLeft = append(compared.onlyLeft, left[i:]...)
	compared.onlyRight = append(compared.onlyRight, right[j:]...)
	return compared
}

// differences names what differs between two connections of one shape, and for
// each list the values only one side has. A shape's entries align by index.
func differences(left, right ConnectionSide) ([]string, []SetDiff) {
	var differs []string
	var sets []SetDiff
	if (left.Transit == nil) != (right.Transit == nil) || (left.Transit != nil && *left.Transit != *right.Transit) {
		differs = append(differs, "transit")
	}
	set := func(field string, leftValues, rightValues []string) {
		if slices.Equal(leftValues, rightValues) {
			return
		}
		compared := compareSorted(leftValues, rightValues)
		differs = append(differs, field)
		sets = append(sets, SetDiff{Field: field, OnlyBase: compared.onlyLeft, OnlyOther: compared.onlyRight})
	}
	for index := range left.Context {
		set("context "+strings.TrimSpace(left.Context[index].Type+" "+left.Context[index].Operator), left.Context[index].Values, right.Context[index].Values)
	}
	set("excludedFacilities", left.ExcludedFacilities, right.ExcludedFacilities)
	set("excludedGroups", left.ExcludedGroups, right.ExcludedGroups)
	return differs, sets
}

// alignedProfiles is both sides' configs, made to measure the same kinds of
// order, and what each kind is called.
type alignedProfiles struct {
	base   Config
	other  Config
	labels []string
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
func alignProfiles(base, other *Network, baseConfig, otherConfig Config, categories map[string]string) (alignedProfiles, error) {
	if len(baseConfig.Declared) > 0 || len(otherConfig.Declared) > 0 {
		if len(baseConfig.Declared) != len(otherConfig.Declared) {
			return alignedProfiles{}, badQuery("the two configs declare %d and %d order profiles; they must be the same file",
				len(baseConfig.Declared), len(otherConfig.Declared))
		}
		labels := make([]string, len(baseConfig.Declared))
		for i, profile := range baseConfig.Declared {
			// The config's categories were resolved to the base snapshot's platform ids,
			// which name nothing on the other tenant.
			profile.Categories = portableList(categories, profile.Categories)
			labels[i] = cmp.Or(profile.Alias, profile.String())
		}
		return alignedProfiles{base: baseConfig, other: otherConfig, labels: labels}, nil
	}

	union := profileUnion{seen: map[string]bool{}}
	union.add(base.InferProfiles(baseConfig))
	union.add(other.InferProfiles(otherConfig))
	baseConfig.Declared, otherConfig.Declared = union.profiles, union.profiles
	return alignedProfiles{base: baseConfig, other: otherConfig, labels: union.labels}, nil
}

// profileUnion is the inferred profiles of both sides, each once, as the
// tag-only profiles alignProfiles measures, with their labels.
type profileUnion struct {
	seen     map[string]bool
	profiles []Profile
	labels   []string
}

func (union *profileUnion) add(inferred []ProfileCount) {
	for _, profileCount := range inferred {
		if key := profileCount.Profile.String(); !union.seen[key] {
			union.seen[key] = true
			union.profiles = append(union.profiles, NewProfile(profileCount.Profile.Tags))
			union.labels = append(union.labels, key)
		}
	}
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

func (d *differ) measure(side *diffSide, config Config, by string, labels []string) (measured, error) {
	result := measured{rows: map[reachKey]*CoverageRow{}, members: map[string][]string{}}
	if len(labels) == 0 {
		return result, nil
	}
	table, err := side.n.MeasureCoverage(config, CoverageQuery{
		From: ConnectionEnd{Facilities: labels}, For: ExpectFor{Role: string(KindStore)}, By: by, Missing: true})
	if err != nil {
		return result, err
	}
	profile := map[string]int{}
	for i, profileCount := range table.Profiles {
		if _, ok := profile[profileCount.Profile.String()]; !ok {
			profile[profileCount.Profile.String()] = i
		}
	}
	for _, group := range table.Groups {
		var members []string
		group.members.Each(func(i int) { members = append(members, side.n.Facility(i).Label()) })
		slices.Sort(members)
		result.members[group.Key] = members
	}
	for rowIndex := range table.Rows {
		row := table.Rows[rowIndex]
		result.rows[reachKey{row.Source, row.Group, profile[row.Profile]}] = &row
	}
	return result, nil
}

// reached is the stores a row's source reaches: the group, less the source
// itself, which coverage leaves out of the count, and less what it misses.
func (m measured) reached(row *CoverageRow) []string {
	missing := make(map[string]bool, len(row.Missing))
	for _, label := range row.Missing {
		missing[label] = true
	}
	out := []string{}
	for _, label := range m.members[row.Group] {
		if label != row.Source && !missing[label] {
			out = append(out, label)
		}
	}
	return out
}

// reachResult is the reach section: the rows that differ, the sources only one
// side measured, and what it skipped for a source a side did not read.
type reachResult struct {
	rows                []ReachDiff
	onlyBase, onlyOther []string
	skipped             []Skipped
}

func (d *differ) reach(aligned alignedProfiles, from ConnectionEnd) (reachResult, error) {
	if from.Role == "" && !from.namesSet() {
		from.Role = string(KindHub)
	}
	baseConfig, otherConfig := aligned.base, aligned.other
	by := cmp.Or(baseConfig.PeerBy, DefaultConfig().PeerBy)

	// The sources are chosen on each side, then measured on both: a hub the other
	// side does not have as one is a difference in reach, not a row to leave out.
	labels := map[string]bool{}
	if err := d.base.addSources(labels, from, baseConfig); err != nil {
		return reachResult{}, err
	}
	if err := d.other.addSources(labels, from, otherConfig); err != nil {
		return reachResult{}, err
	}

	unread := map[string][]Facility{}
	var sources []string
	for _, label := range slices.Sorted(mapKeys(labels)) {
		baseUnread := d.base.noteUnreadLabel(unread, label)
		otherUnread := d.other.noteUnreadLabel(unread, label)
		if !baseUnread && !otherUnread {
			sources = append(sources, label)
		}
	}
	skipped := d.unreadSkips("reach", unread)

	baseMeasured, err := d.measure(d.base, baseConfig, by, d.base.ownLabels(sources))
	if err != nil {
		return reachResult{}, err
	}
	otherMeasured, err := d.measure(d.other, otherConfig, by, d.other.ownLabels(sources))
	if err != nil {
		return reachResult{}, err
	}

	groups := map[string]bool{}
	for _, sideMeasured := range []measured{baseMeasured, otherMeasured} {
		for group := range sideMeasured.members {
			groups[group] = true
		}
	}
	// A source is measured on one side only when it has no row at all on the other;
	// a group one side has no stores in leaves the source measured on both.
	result := onlyMeasured(sources, baseMeasured.sources(), otherMeasured.sources())

	out := []ReachDiff{}
	for _, source := range sources {
		for _, group := range slices.Sorted(mapKeys(groups)) {
			out = appendReachDiffs(out, source, group, aligned.labels, baseMeasured, otherMeasured)
		}
	}
	result.rows = out
	result.skipped = skipped
	return result, nil
}

// addSources adds to labels the labels of the side's sources from, by the
// roles config infers.
func (s *diffSide) addSources(labels map[string]bool, from ConnectionEnd, config Config) error {
	sources, err := s.n.coverageSources(from, s.n.InferRoles(config))
	if err != nil {
		return err
	}
	sources.online.Each(func(i int) { labels[s.n.Facility(i).Label()] = true })
	return nil
}

// noteUnreadLabel is noteUnread for the facility label, which a side that
// lacks it did read nothing of.
func (s *diffSide) noteUnreadLabel(unread map[string][]Facility, label string) bool {
	i, ok := s.byLabel[label]
	return ok && s.noteUnread(unread, i)
}

// ownLabels is the labels the side has.
func (s *diffSide) ownLabels(labels []string) []string {
	var out []string
	for _, label := range labels {
		if _, ok := s.byLabel[label]; ok {
			out = append(out, label)
		}
	}
	return out
}

// onlyMeasured is the reach section with the sources of sources that only
// one side measured, by whether each has a row there.
func onlyMeasured(sources []string, baseHas, otherHas map[string]bool) reachResult {
	result := reachResult{}
	for _, source := range sources {
		switch {
		case baseHas[source] && !otherHas[source]:
			result.onlyBase = append(result.onlyBase, source)
		case otherHas[source] && !baseHas[source]:
			result.onlyOther = append(result.onlyOther, source)
		}
	}
	return result
}

// sources is every source the side has a row of.
func (m measured) sources() map[string]bool {
	out := map[string]bool{}
	for key := range m.rows {
		out[key.source] = true
	}
	return out
}

// appendReachDiffs appends to out the rows of source and group that differ,
// one per profile.
func appendReachDiffs(out []ReachDiff, source, group string, profiles []string, baseMeasured, otherMeasured measured) []ReachDiff {
	for profileIndex, label := range profiles {
		if diff, differs := reachDiff(reachKey{source, group, profileIndex}, label, baseMeasured, otherMeasured); differs {
			out = append(out, diff)
		}
	}
	return out
}

// reachDiff compares the row of key on both sides, label naming its profile,
// and reports whether it differs.
func reachDiff(key reachKey, label string, baseMeasured, otherMeasured measured) (ReachDiff, bool) {
	baseRow, otherRow := baseMeasured.rows[key], otherMeasured.rows[key]
	if baseRow == nil && otherRow == nil {
		return ReachDiff{}, false
	}
	diff := ReachDiff{Source: key.source, Group: key.group, Profile: label, OnlyBase: []string{}, OnlyOther: []string{}}
	var baseReached, otherReached []string
	if baseRow != nil {
		baseReached = baseMeasured.reached(baseRow)
	}
	if otherRow != nil {
		otherReached = otherMeasured.reached(otherRow)
	}
	switch {
	case otherRow == nil:
		diff.Change = DiffOnlyBase
	case baseRow == nil:
		diff.Change = DiffOnlyOther
	default:
		diff.Change = DiffChanged
	}
	compared := compareSorted(baseReached, otherReached)
	diff.OnlyBase, diff.OnlyOther = compared.onlyLeft, compared.onlyRight
	if baseRow != nil && otherRow != nil && sameReach(baseRow, otherRow) && len(diff.OnlyBase) == 0 && len(diff.OnlyOther) == 0 {
		return ReachDiff{}, false
	}
	// The store lists are the diff's own; carrying them in the rows too
	// would print every store of every group on both sides.
	if baseRow != nil {
		copied := *baseRow
		copied.Missing = nil
		diff.Base = &copied
	}
	if otherRow != nil {
		copied := *otherRow
		copied.Missing = nil
		diff.Other = &copied
	}
	return diff, true
}

func sameReach(left, right *CoverageRow) bool {
	if (left.Transit == nil) != (right.Transit == nil) || (left.Transit != nil && *left.Transit != *right.Transit) {
		return false
	}
	return left.Reached == right.Reached && left.Size == right.Size && left.Untimed == right.Untimed
}

func mapKeys[V any](mapping map[string]V) func(yield func(string) bool) {
	return func(yield func(string) bool) {
		for key := range mapping {
			if !yield(key) {
				return
			}
		}
	}
}
