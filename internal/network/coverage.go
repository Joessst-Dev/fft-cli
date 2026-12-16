package network

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

// ErrBadQuery wraps every error MeasureCoverage returns for a query it cannot
// run, so a caller can tell a mistake in what was asked (a usage error) from a
// failure to read the network.
var ErrBadQuery = errors.New("bad coverage query")

// CoverageQuery is what [Network.MeasureCoverage] measures. Its fields mean what
// the same-named fields of an expectation mean, so that a row is one
// expectation's numbers without writing the expectation: From is
// reachableFrom's sources, For and Profiles are the expectation's own, and
// MaxTransitDays is reachableFrom's.
type CoverageQuery struct {
	// From names the sources the way reachableFrom does: a Role, or the selector
	// fields Type, Facilities and Where. The two forms exclude each other.
	From ConnectionEnd
	// For is the facilities whose reach is counted. An empty Role means "store".
	For ExpectFor
	// By is the facility field the targets are grouped by; empty means the
	// config's peers.by.
	By string
	// Profiles narrows the order profiles, as an expectation's profiles does:
	// any matcher matching one picks it. Empty evaluates all of them.
	Profiles []ProfileMatcher
	// MaxTransitDays, when set, counts only connections whose fallback transit
	// time is at most this many days, as reachableFrom's maxTransitDays does.
	MaxTransitDays *float64
	// Missing fills [CoverageRow.Missing]. It is opt-in because the lists are as
	// long as the groups are large, for every source and profile.
	Missing bool
}

// CoverageRow is the reach of one source into one group of targets, for one
// order profile. It equals the findings of the expectation
//
//	for: {role: R, where: {<by>: Group}}
//	profiles: [Profile]
//	reachableFrom: {facilities: [Source], atLeast: 1, maxTransitDays: D}
//
// as Size-Reached findings, whose subjects are Missing. One difference: a source
// in the group is left out of Size, while the expectation reports it as a target
// that nothing else in the set reaches, so it has one more finding than the row
// has missing stores.
type CoverageRow struct {
	Source string `json:"source"`
	Group  string `json:"group"`
	// Profile is Profile.String(): what suppressions and findings name a profile
	// by. Name is the alias the config gives a declared profile, for display.
	Profile string `json:"profile"`
	Name    string `json:"name,omitempty"`
	Reached int    `json:"reached"`
	Size    int    `json:"size"`
	// Transit is, over the reached stores, the smallest and the largest
	// maxTransitDays at which the source still reaches them. It is nil when none
	// of them is reached through a connection that has a transit time.
	Transit *Transit `json:"transit,omitempty"`
	// Untimed counts the reached stores whose only connections have no transit
	// time: maxTransitDays would not count them, and Transit has no number for
	// them.
	Untimed int      `json:"untimed,omitempty"`
	Missing []string `json:"missing,omitempty"`
}

// Key identifies a row across two measurements of the same network, which is
// what comparing them (before and after a change) joins on.
func (r CoverageRow) Key() string { return r.Source + "\x00" + r.Group + "\x00" + r.Profile }

// CoverageTable is a measurement: the rows, and what they were measured over.
type CoverageTable struct {
	Roles Roles
	// By is the field the targets are grouped by.
	By string
	// Sources are the labels that have rows, sorted.
	Sources []string
	// Offline are the selected sources that are offline: an offline facility
	// supplies nothing, so they have no rows, as in reachableFrom.
	Offline []string
	// Unread says why some sources have no rows, when the snapshot's scope left
	// their connections unread: a row for them would say "reaches nothing".
	Unread string
	// Groups are the targets' groups, largest first, as [Network.InferPeers]
	// orders them.
	Groups []PeerGroup
	// Profiles are the profiles evaluated, in the order a check lists them.
	Profiles []ProfileCount
	// Rows are by Sources, then Groups, then Profiles.
	Rows []CoverageRow
}

// MeasureCoverage counts, per source, group of targets and order profile, how
// many targets the source reaches, over which transit times.
//
// It walks connections exactly as reachableFrom does, through the same
// eachSourceReach, so a row never disagrees with the expectation it stands in
// for. Connections that depend on an item's category or the recipient's address
// do not count, as there.
func (n *Network) MeasureCoverage(config Config, query CoverageQuery) (CoverageTable, error) {
	roles := n.InferRoles(config)

	forRole := cmp.Or(query.For.Role, string(KindStore))
	forSet, ok := roles.set(forRole)
	if !ok {
		return CoverageTable{}, undefinedCoverageRole(forRole)
	}
	if err := checkFields(query.For.Where, "for"); err != nil {
		return CoverageTable{}, err
	}
	by := cmp.Or(query.By, config.PeerBy, DefaultConfig().PeerBy)
	if !validField(by) || by == "group" {
		return CoverageTable{}, badQuery("by %q: want address.country, address.postalCode or customAttributes.<key>", by)
	}

	selected, err := n.coverageSources(query.From, roles)
	if err != nil {
		return CoverageTable{}, err
	}
	sources := selected.online

	all := n.InferProfiles(config)
	profiles := expectationProfiles(Expectation{Profiles: query.Profiles}, all)
	if len(query.Profiles) > 0 && len(profiles) == 0 {
		return CoverageTable{}, noProfileMatch(all)
	}

	targets := forSet.Clone()
	targets.And(n.Select(&Selector{Where: query.For.Where}))
	groups := n.groupsOf(targets, by)

	table := CoverageTable{Roles: roles, By: by, Groups: groups, Profiles: profiles}
	for _, i := range selected.offline {
		table.Offline = append(table.Offline, n.Facility(i).Label())
	}
	slices.Sort(table.Offline)

	// A source whose connections the crawl did not read would show "reaches
	// nothing" for lack of data, so it gets no row, as cannotJudgeScope leaves its
	// expectation unjudged.
	if unread := n.unreadOf(sources); !unread.Empty() {
		table.Unread = n.scopeReason(unread)
		sources.AndNot(unread)
	}
	var order []int
	sources.Each(func(i int) { order = append(order, i) })
	slices.SortFunc(order, func(left, right int) int { return strings.Compare(n.Facility(left).Label(), n.Facility(right).Label()) })
	for _, source := range order {
		table.Sources = append(table.Sources, n.Facility(source).Label())
	}

	counter := n.newCoverageCounter(&table, order)
	counter.countReach(sources, targets, query)
	counter.countTransit(sources, targets, query.MaxTransitDays)
	return table, nil
}

// noProfileMatch is the error for a --profiles that matches none of all.
func noProfileMatch(all []ProfileCount) error {
	available := make([]string, len(all))
	for i, profileCount := range all {
		available[i] = profileCount.Profile.String()
	}
	return badQuery("no order profile matches --profiles; the profiles are: %s",
		strings.Join(available, "; "))
}

// coverageCounter fills a coverage table's rows from the walks over its
// sources.
type coverageCounter struct {
	network *Network
	table   *CoverageTable
	// order is the sources, in the table's order, and indexOfSource each
	// one's place in it.
	order         []int
	indexOfSource map[int]int
	// groupOf[i] is the group of the facility at i, -1 for one in none.
	groupOf  []int
	perGroup []int
}

func (n *Network) newCoverageCounter(table *CoverageTable, order []int) coverageCounter {
	groups := table.Groups
	counter := coverageCounter{network: n, table: table, order: order,
		indexOfSource: make(map[int]int, len(order)), groupOf: make([]int, n.Len()), perGroup: make([]int, len(groups))}
	for i := range counter.groupOf {
		counter.groupOf[i] = -1
	}
	for groupIndex, group := range groups {
		group.members.Each(func(i int) { counter.groupOf[i] = groupIndex })
	}
	for sourceIndex, source := range order {
		counter.indexOfSource[source] = sourceIndex
	}

	// Every source gets its rows, whether or not it has a connection: a source
	// that reaches nothing is the answer, not a gap in the table.
	table.Rows = make([]CoverageRow, 0, len(order)*len(groups)*len(table.Profiles))
	for _, source := range order {
		counter.addRows(source)
	}
	return counter
}

// addRows adds the rows of source, one per group and profile.
func (counter *coverageCounter) addRows(source int) {
	table := counter.table
	label := counter.network.Facility(source).Label()
	for _, group := range table.Groups {
		size := group.Size
		if group.members.Has(source) {
			size--
		}
		for _, profileCount := range table.Profiles {
			table.Rows = append(table.Rows, CoverageRow{Source: label, Group: group.Key,
				Profile: profileCount.Profile.String(), Name: profileCount.Profile.Alias, Size: size})
		}
	}
}

// rowIndex is the place in Rows of the row of a source, group and profile.
func (counter *coverageCounter) rowIndex(sourceIndex, groupIndex, profileIndex int) int {
	return (sourceIndex*len(counter.table.Groups)+groupIndex)*len(counter.table.Profiles) + profileIndex
}

// tally counts by group what source reaches, into a slice the next tally
// reuses.
//
// The counting passes keep no set per source and profile: a role of thousands
// of sources over thousands of stores would not fit. A source is never its
// own source, so it is not counted among what it reaches.
func (counter *coverageCounter) tally(source int, reached Bitset) []int {
	clear(counter.perGroup)
	reached.Each(func(i int) {
		if i != source && counter.groupOf[i] >= 0 {
			counter.perGroup[counter.groupOf[i]]++
		}
	})
	return counter.perGroup
}

// countReach fills each row's Reached at the query's transit limit, and its
// Missing when the query asks for it.
func (counter *coverageCounter) countReach(sources, targets Bitset, query CoverageQuery) {
	network, table := counter.network, counter.table
	visited := make([]bool, len(counter.order))
	network.eachSourceReach(sources, targets, table.Profiles, query.MaxTransitDays, nil, func(source, profileIndex int, reached Bitset) {
		sourceIndex := counter.indexOfSource[source]
		visited[sourceIndex] = true
		for groupIndex, count := range counter.tally(source, reached) {
			table.Rows[counter.rowIndex(sourceIndex, groupIndex, profileIndex)].Reached = count
		}
		if query.Missing {
			network.fillMissing(table, table.Groups, sourceIndex, profileIndex, source, reached)
		}
	})
	if !query.Missing {
		return
	}
	// A source without an applicable connection is never visited, and misses
	// every store.
	for sourceIndex, source := range counter.order {
		if visited[sourceIndex] {
			continue
		}
		for profileIndex := range table.Profiles {
			network.fillMissing(table, table.Groups, sourceIndex, profileIndex, source, network.empty())
		}
	}
}

// countTransit fills each row's Transit and Untimed, limit being the query's
// transit limit.
func (counter *coverageCounter) countTransit(sources, targets Bitset, limit *float64) {
	network, table := counter.network, counter.table
	ceilings := network.transitCeilings(sources, limit)
	// Reach only grows with the ceiling, so walking them upwards finds, per row,
	// the first ceiling that reaches anything and the last one that reaches
	// something new: the smallest and the largest transit among the reached
	// stores. A store reached by a 2-day and a 4-day connection is a 2-day store.
	prev := make([]int, len(table.Rows))
	for _, ceiling := range ceilings {
		network.eachSourceReach(sources, targets, table.Profiles, &ceiling, nil, func(source, profileIndex int, reached Bitset) {
			counter.widenTransit(prev, ceiling, source, profileIndex, reached)
		})
	}
	for rowIndex := range table.Rows {
		// What the timed connections do not reach, the untimed ones did.
		table.Rows[rowIndex].Untimed = table.Rows[rowIndex].Reached - prev[rowIndex]
	}
}

// widenTransit widens to ceiling the transit of each row of source and the
// profile at profileIndex where it reaches more than at the ceiling before;
// prev holds each row's count there.
func (counter *coverageCounter) widenTransit(prev []int, ceiling float64, source, profileIndex int, reached Bitset) {
	sourceIndex := counter.indexOfSource[source]
	for groupIndex, count := range counter.tally(source, reached) {
		rowIndex := counter.rowIndex(sourceIndex, groupIndex, profileIndex)
		if count <= prev[rowIndex] {
			continue
		}
		row := &counter.table.Rows[rowIndex]
		if row.Transit == nil {
			row.Transit = &Transit{Min: ceiling}
		}
		row.Transit.Max = ceiling
		prev[rowIndex] = count
	}
}

// fillMissing sets the missing stores of the rows of source sourceIndex and
// profile profileIndex: the members of each group that the source does not
// reach, and is not.
func (n *Network) fillMissing(table *CoverageTable, groups []PeerGroup, sourceIndex, profileIndex, source int, reached Bitset) {
	for groupIndex, group := range groups {
		miss := group.members.Clone()
		miss.AndNot(reached)
		var labels []string
		miss.Each(func(i int) {
			if i != source {
				labels = append(labels, n.Facility(i).Label())
			}
		})
		slices.Sort(labels)
		table.Rows[(sourceIndex*len(groups)+groupIndex)*len(table.Profiles)+profileIndex].Missing = labels
	}
}

// selectedSources are the facilities a query names as sources: the online ones,
// and the selected ones that are offline.
type selectedSources struct {
	online  Bitset
	offline []int
}

// coverageSources are the sources the query names.
func (n *Network) coverageSources(end ConnectionEnd, roles Roles) (selectedSources, error) {
	switch {
	case end.Role != "" && end.namesSet():
		return selectedSources{}, badQuery("name the sources by a role, or by facilities, type or where, not both")
	case end.Role == "" && !end.namesSet():
		return selectedSources{}, badQuery("name the sources: a role, or facilities, type or where")
	case end.Role != "":
		set, ok := roles.set(end.Role)
		if !ok {
			return selectedSources{}, undefinedCoverageRole(end.Role)
		}
		return selectedSources{online: set.Clone()}, nil
	}

	if end.Facilities != nil && len(end.Facilities) == 0 {
		return selectedSources{}, badQuery("from: the facility list is empty")
	}
	if end.Type != "" && end.Type != TypeManaged && end.Type != TypeSupplier {
		return selectedSources{}, badQuery("from: type must be %s or %s, not %q", TypeManaged, TypeSupplier, end.Type)
	}
	if err := checkFields(end.Where, "from"); err != nil {
		return selectedSources{}, err
	}

	// An offline facility supplies nothing, so it is told apart from the sources
	// that have rows, as expectFromSet does.
	selected := n.Select(end.selector())
	sources := selected.Clone()
	sources.And(n.online)
	selected.AndNot(sources)
	var offline []int
	selected.Each(func(i int) { offline = append(offline, i) })
	return selectedSources{online: sources, offline: offline}, nil
}

// checkFields refuses a where that names a facility field there is none of.
func checkFields(where map[string]string, what string) error {
	for _, key := range slices.Sorted(maps.Keys(where)) {
		if !validField(key) {
			return badQuery("%s: unknown field %q: want address.country, address.postalCode, group or customAttributes.<key>",
				what, key)
		}
	}
	return nil
}

func badQuery(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrBadQuery, fmt.Sprintf(format, args...))
}

func undefinedCoverageRole(role string) error {
	return badQuery("the role %q is neither a built-in role nor defined under roles in fft-network.yaml", role)
}

// groupsOf groups set by the facility field by, largest group first, keyed and
// ordered as [Network.InferPeers] does for the stores, so a table's groups are
// the ones a check names.
func (n *Network) groupsOf(set Bitset, by string) []PeerGroup {
	byKey := map[string]Bitset{}
	set.Each(func(i int) {
		key := cmp.Or(n.field(i, by), noValue)
		members, ok := byKey[key]
		if !ok {
			members = n.empty()
			byKey[key] = members
		}
		members.Set(i)
	})
	groups := make([]PeerGroup, 0, len(byKey))
	for key, members := range byKey {
		groups = append(groups, PeerGroup{Key: key, Size: members.Count(), members: members})
	}
	slices.SortFunc(groups, func(left, right PeerGroup) int {
		return cmp.Or(cmp.Compare(right.Size, left.Size), strings.Compare(left.Key, right.Key))
	})
	return groups
}

// transitCeilings are the distinct maxTransitDays at which what sources reach can
// change, ascending: the longest transit time of each connection that has one,
// at most limit when it is set. A ceiling between two of them reaches what the
// lower one does.
func (n *Network) transitCeilings(sources Bitset, limit *float64) []float64 {
	var out []float64
	for edgeIndex := range n.snap.Edges {
		edge := &n.snap.Edges[edgeIndex]
		source, ok := n.refs[edge.Source]
		if !ok || !sources.Has(source) || edge.Target.Type == TypeCustomer || edge.Transit == nil {
			continue
		}
		if limit != nil && edge.Transit.Max > *limit {
			continue
		}
		out = append(out, edge.Transit.Max)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
