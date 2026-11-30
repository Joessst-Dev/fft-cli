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
func (n *Network) MeasureCoverage(cfg Config, q CoverageQuery) (CoverageTable, error) {
	roles := n.InferRoles(cfg)

	forRole := cmp.Or(q.For.Role, string(KindStore))
	forSet, ok := roles.set(forRole)
	if !ok {
		return CoverageTable{}, undefinedCoverageRole(forRole)
	}
	if err := checkFields(q.For.Where, "for"); err != nil {
		return CoverageTable{}, err
	}
	by := cmp.Or(q.By, cfg.PeerBy, DefaultConfig().PeerBy)
	if !validField(by) || by == "group" {
		return CoverageTable{}, badQuery("by %q: want address.country, address.postalCode or customAttributes.<key>", by)
	}

	sources, offline, err := n.coverageSources(q.From, roles)
	if err != nil {
		return CoverageTable{}, err
	}

	all := n.InferProfiles(cfg)
	profiles := expectationProfiles(Expectation{Profiles: q.Profiles}, all)
	if len(q.Profiles) > 0 && len(profiles) == 0 {
		available := make([]string, len(all))
		for i, pc := range all {
			available[i] = pc.Profile.String()
		}
		return CoverageTable{}, badQuery("no order profile matches --profiles; the profiles are: %s",
			strings.Join(available, "; "))
	}

	targets := forSet.Clone()
	targets.And(n.Select(&Selector{Where: q.For.Where}))
	groups := n.groupsOf(targets, by)

	table := CoverageTable{Roles: roles, By: by, Groups: groups, Profiles: profiles}
	for _, i := range offline {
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
	slices.SortFunc(order, func(a, b int) int { return strings.Compare(n.Facility(a).Label(), n.Facility(b).Label()) })
	for _, src := range order {
		table.Sources = append(table.Sources, n.Facility(src).Label())
	}

	groupOf := make([]int, n.Len())
	for i := range groupOf {
		groupOf[i] = -1
	}
	for g, grp := range groups {
		grp.members.Each(func(i int) { groupOf[i] = g })
	}
	srcIndex := make(map[int]int, len(order))
	for si, src := range order {
		srcIndex[src] = si
	}

	// Every source gets its rows, whether or not it has a connection: a source
	// that reaches nothing is the answer, not a gap in the table.
	table.Rows = make([]CoverageRow, 0, len(order)*len(groups)*len(profiles))
	for _, src := range order {
		label := n.Facility(src).Label()
		for _, grp := range groups {
			size := grp.Size
			if grp.members.Has(src) {
				size--
			}
			for _, pc := range profiles {
				table.Rows = append(table.Rows, CoverageRow{Source: label, Group: grp.Key,
					Profile: pc.Profile.String(), Name: pc.Profile.Alias, Size: size})
			}
		}
	}
	row := func(si, g, p int) *CoverageRow { return &table.Rows[(si*len(groups)+g)*len(profiles)+p] }

	// The counting passes keep no set per source and profile: a role of thousands
	// of sources over thousands of stores would not fit. A source is never its
	// own source, so it is not counted among what it reaches.
	perGroup := make([]int, len(groups))
	tally := func(src int, reached Bitset) []int {
		clear(perGroup)
		reached.Each(func(i int) {
			if i != src && groupOf[i] >= 0 {
				perGroup[groupOf[i]]++
			}
		})
		return perGroup
	}

	visited := make([]bool, len(order))
	n.eachSourceReach(sources, targets, profiles, q.MaxTransitDays, nil, func(src, p int, reached Bitset) {
		si := srcIndex[src]
		visited[si] = true
		for g, c := range tally(src, reached) {
			row(si, g, p).Reached = c
		}
		if q.Missing {
			n.fillMissing(&table, groups, si, p, src, reached)
		}
	})
	if q.Missing {
		// A source without an applicable connection is never visited, and misses
		// every store.
		for si, src := range order {
			if !visited[si] {
				for p := range profiles {
					n.fillMissing(&table, groups, si, p, src, n.empty())
				}
			}
		}
	}

	ceilings := n.transitCeilings(sources, q.MaxTransitDays)
	// Reach only grows with the ceiling, so walking them upwards finds, per row,
	// the first ceiling that reaches anything and the last one that reaches
	// something new: the smallest and the largest transit among the reached
	// stores. A store reached by a 2-day and a 4-day connection is a 2-day store.
	prev := make([]int, len(table.Rows))
	for _, d := range ceilings {
		n.eachSourceReach(sources, targets, profiles, &d, nil, func(src, p int, reached Bitset) {
			si := srcIndex[src]
			for g, c := range tally(src, reached) {
				k := (si*len(groups)+g)*len(profiles) + p
				if c > prev[k] {
					r := &table.Rows[k]
					if r.Transit == nil {
						r.Transit = &Transit{Min: d}
					}
					r.Transit.Max = d
					prev[k] = c
				}
			}
		})
	}
	for k := range table.Rows {
		// What the timed connections do not reach, the untimed ones did.
		table.Rows[k].Untimed = table.Rows[k].Reached - prev[k]
	}
	return table, nil
}

// fillMissing sets the missing stores of the rows of source si and profile p: the
// members of each group that the source does not reach, and is not.
func (n *Network) fillMissing(t *CoverageTable, groups []PeerGroup, si, p, src int, reached Bitset) {
	for g, grp := range groups {
		miss := grp.members.Clone()
		miss.AndNot(reached)
		var labels []string
		miss.Each(func(i int) {
			if i != src {
				labels = append(labels, n.Facility(i).Label())
			}
		})
		slices.Sort(labels)
		t.Rows[(si*len(groups)+g)*len(t.Profiles)+p].Missing = labels
	}
}

// coverageSources are the online facilities the query names as sources, and the
// selected ones that are offline.
func (n *Network) coverageSources(end ConnectionEnd, roles Roles) (Bitset, []int, error) {
	switch {
	case end.Role != "" && end.namesSet():
		return nil, nil, badQuery("name the sources by a role, or by facilities, type or where, not both")
	case end.Role == "" && !end.namesSet():
		return nil, nil, badQuery("name the sources: a role, or facilities, type or where")
	case end.Role != "":
		set, ok := roles.set(end.Role)
		if !ok {
			return nil, nil, undefinedCoverageRole(end.Role)
		}
		return set.Clone(), nil, nil
	}

	if end.Facilities != nil && len(end.Facilities) == 0 {
		return nil, nil, badQuery("from: the facility list is empty")
	}
	if end.Type != "" && end.Type != TypeManaged && end.Type != TypeSupplier {
		return nil, nil, badQuery("from: type must be %s or %s, not %q", TypeManaged, TypeSupplier, end.Type)
	}
	if err := checkFields(end.Where, "from"); err != nil {
		return nil, nil, err
	}

	// An offline facility supplies nothing, so it is told apart from the sources
	// that have rows, as expectFromSet does.
	selected := n.Select(end.selector())
	sources := selected.Clone()
	sources.And(n.online)
	selected.AndNot(sources)
	var offline []int
	selected.Each(func(i int) { offline = append(offline, i) })
	return sources, offline, nil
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
	slices.SortFunc(groups, func(a, b PeerGroup) int {
		return cmp.Or(cmp.Compare(b.Size, a.Size), strings.Compare(a.Key, b.Key))
	})
	return groups
}

// transitCeilings are the distinct maxTransitDays at which what sources reach can
// change, ascending: the longest transit time of each connection that has one,
// at most limit when it is set. A ceiling between two of them reaches what the
// lower one does.
func (n *Network) transitCeilings(sources Bitset, limit *float64) []float64 {
	var out []float64
	for k := range n.snap.Edges {
		e := &n.snap.Edges[k]
		src, ok := n.refs[e.Source]
		if !ok || !sources.Has(src) || e.Target.Type == TypeCustomer || e.Transit == nil {
			continue
		}
		if limit != nil && e.Transit.Max > *limit {
			continue
		}
		out = append(out, e.Transit.Max)
	}
	slices.Sort(out)
	return slices.Compact(out)
}
