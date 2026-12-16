package network

import (
	"cmp"
	"encoding/binary"
	"maps"
	"slices"
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/shellquote"
)

// The blocks of a report's source picker, as [CoverageMatrix.Group] names them.
const (
	SourceGroupKinds        = "kinds"
	SourceGroupHubs         = "hubs"
	SourceGroupRoles        = "roles"
	SourceGroupExpectations = "expectations"
)

// MaxSourceMatrices is how many per-source matrices a view carries besides the
// kinds'. Each is a matrix of the whole network, and a tenant with a hundred
// hubs would otherwise get a page of hundreds of megabytes.
const MaxSourceMatrices = 50

// MaxSourceMissing is how many unreached stores a per-source cell names. A hub
// that serves one country misses every other country's stores, in every
// column: on 40 groups and 10 kinds of order, fifty matrices of MaxMissing
// names each would be some 60 MB for a browser to load, and of this many about
// 6 MB. 'fft network coverage --from <source> --missing' lists them all.
const MaxSourceMissing = 20

// kindLabels are what a report calls the matrix of a kind of source.
var kindLabels = map[Kind]string{KindHub: "Hubs", KindSupplier: "Suppliers", KindAny: "Any source"}

// viewSource is one per-source matrix to be: who is in it, and what it is called.
type viewSource struct {
	key, label, group string
	// from is the 'coverage --from' argument that counts this source, or empty
	// when it has no portable spelling.
	from    string
	members Bitset
	// named says the matrix lists its members: a role or a set, where a hub is
	// its own label.
	named bool
	// aliases are the keys of the other expectations that share this set.
	aliases []string
}

// sourceMatrices adds a matrix per hub, per custom role and per set of sources
// an expectation names, up to MaxSourceMatrices of them.
//
// They are counted as 'fft network coverage --from' counts, through the same
// eachSourceReach walk MeasureCoverage takes, over the check's profiles and the
// report's peer groups, which are MeasureCoverage's groups for the stores by the
// config's peers.by. A matrix of several sources counts a store as reached when
// some member reaches it, as the kinds' matrices do: that is what an
// expectation's atLeast: 1 asks, and a store missing there is missing from
// every member's own coverage rows. Two things follow from walking connections
// as reachableFrom does: reach that depends on an item's category or the
// recipient's address does not count (Conditional stays zero), and a source is
// not its own source, so a store in the set is reached only if another member
// reaches it, as the expectation would report it.
//
// It returns the members of each matrix it adds, by CoverageMatrix.Source.
func (n *Network) sourceMatrices(view *View, config Config, report Report, flags flagIndex) map[string]Bitset {
	all := n.viewSources(config, report.Roles)

	// A source whose connections the crawl did not read would show "reaches
	// nothing" for lack of data, so it gets no matrix, as a kind's column does.
	var sources []viewSource
	for _, source := range all {
		if n.unreadIn(source.members) > 0 {
			view.SourcesUnread = append(view.SourcesUnread, source.leftOut())
			continue
		}
		sources = append(sources, source)
	}
	// The cap keeps the sources a team named first: the sets its expectations
	// guard, then its roles, and only then the hubs, which a large network has
	// dozens of.
	priority := map[string]int{SourceGroupExpectations: 0, SourceGroupRoles: 1, SourceGroupHubs: 2}
	byPriority := slices.Clone(sources)
	slices.SortStableFunc(byPriority, func(left, right viewSource) int { return cmp.Compare(priority[left.group], priority[right.group]) })
	kept := map[string]bool{}
	for position, source := range byPriority {
		if position < MaxSourceMatrices {
			kept[source.key] = true
		} else {
			view.SourcesOmitted = append(view.SourcesOmitted, source.leftOut())
		}
	}
	sources = slices.DeleteFunc(sources, func(source viewSource) bool { return !kept[source.key] })
	if len(sources) == 0 {
		return nil
	}

	sets := make([]Bitset, len(sources))
	for sourceIndex, source := range sources {
		sets[sourceIndex] = source.members
	}
	reached := n.setsReach(sets, report.Roles.Stores, report.Profiles, nil)

	stores := n.peerStores(report.Peers)
	for sourceIndex, source := range sources {
		matrix := n.perSourceMatrix(view, report, source, reached[sourceIndex], flags)
		matrix.Folds = foldByReach(reached[sourceIndex], stores)
		view.Coverage = append(view.Coverage, matrix)
	}
	members := make(map[string]Bitset, len(sources))
	for _, source := range sources {
		members[source.key] = source.members
	}
	return members
}

// perSourceMatrix is the coverage matrix of one source, reach[p] being what it
// reaches for profile p, its folds left to the caller.
func (n *Network) perSourceMatrix(view *View, report Report, source viewSource, reach []Bitset, flags flagIndex) CoverageMatrix {
	matrix := CoverageMatrix{Source: source.key, Label: source.label, Group: source.group, From: source.from, Cells: make([][]Cell, len(report.Peers))}
	hit := flags.hits(source.members, source.key, source.aliases...)
	if source.named {
		matrix.SourceCount = source.members.Count()
		matrix.Sources = make([]string, 0, min(matrix.SourceCount, MaxBundleSources))
		source.members.Each(func(i int) { matrix.Sources = append(matrix.Sources, n.Facility(i).Label()) })
		slices.Sort(matrix.Sources)
		matrix.Sources = matrix.Sources[:min(len(matrix.Sources), MaxBundleSources)]
	}
	for groupIndex, peerGroup := range report.Peers {
		matrix.Cells[groupIndex] = make([]Cell, len(report.Profiles))
		for profileIndex, profileCount := range report.Profiles {
			profile := profileCount.Profile.String()
			missing := peerGroup.members.Clone()
			missing.AndNot(reach[profileIndex])
			cell := &matrix.Cells[groupIndex][profileIndex]
			cell.Have = peerGroup.Size - missing.Count()
			n.listSourceMissing(view, cell, missing, hit, flags, profile)
		}
	}
	return matrix
}

// listSourceMissing counts the flags of the stores missing from cell, and
// names the first of them.
func (n *Network) listSourceMissing(view *View, cell *Cell, missing Bitset, hit []bool, flags flagIndex, profile string) {
	var missingIndices []int
	missing.Each(func(i int) { missingIndices = append(missingIndices, i) })
	// Sorted before the cap, so the names are the first of what
	// 'fft network coverage --missing' lists.
	slices.SortFunc(missingIndices, func(left, right int) int { return strings.Compare(n.Facility(left).Label(), n.Facility(right).Label()) })
	for _, i := range missingIndices {
		flags.count(cell, hit, n.Facility(i).Label(), profile)
	}
	for position, i := range missingIndices {
		if position == MaxSourceMissing {
			cell.More = len(missingIndices) - position
			break
		}
		cell.Missing = append(cell.Missing, view.describe(n, i))
	}
}

// viewSources are the per-source matrices a view could carry, in the order the
// page shows them: each hub when there is more than one (one hub is the hubs'
// matrix), each custom role, then each distinct set of sources the
// expectations' reachableFrom names by selector. An expectation that names a
// role is that role's matrix. Expectations that name the same facilities share
// one matrix, called by all their names.
func (n *Network) viewSources(config Config, roles Roles) []viewSource {
	var out []viewSource
	if roles.Hubs.Count() > 1 {
		var hubs []viewSource
		roles.Hubs.Each(func(i int) {
			set := n.empty()
			set.Set(i)
			label := n.Facility(i).Label()
			hubs = append(hubs, viewSource{key: "hub:" + label, label: label, group: SourceGroupHubs,
				from: fromArg(fromItem{label, fromFacility}), members: set})
		})
		slices.SortFunc(hubs, func(left, right viewSource) int { return strings.Compare(left.label, right.label) })
		out = append(out, hubs...)
	}
	for _, name := range roles.CustomNames() {
		out = append(out, viewSource{key: "role:" + name, label: name, group: SourceGroupRoles,
			from: fromArg(fromItem{"role:" + name, fromRole}), members: roles.Custom[name], named: true})
	}

	bySet := map[string]int{}
	for _, exp := range config.Expect {
		from := exp.ReachableFrom
		if !from.given() || !from.namesSet() {
			continue
		}
		// Validate refuses a selector coverageSources cannot read, so only a
		// config built in code gets an error here, and its expectation is
		// reported by the check already.
		sources, err := n.coverageSources(from.end(), roles)
		if err != nil {
			continue
		}
		set := sources.online
		key := setKey(set)
		if existing, ok := bySet[key]; ok {
			out[existing].label += ", " + exp.Name
			out[existing].aliases = append(out[existing].aliases, "expect:"+exp.Name)
			continue
		}
		bySet[key] = len(out)
		out = append(out, viewSource{key: "expect:" + exp.Name, label: exp.Name, group: SourceGroupExpectations,
			from: fromArg(selectorItems(from.end())...), members: set, named: true})
	}
	return out
}

func (s viewSource) leftOut() LeftOutSource {
	return LeftOutSource{Label: s.label, Group: s.group, From: s.from}
}

// fromItem is one item of a --from argument, and what it is meant to read back
// as. --from splits on commas, trims blanks, and takes any item with a role: or
// type: prefix, or an =, for a selector, so a facility id spelled like one cannot
// be named: a hint that named it would measure something else without a word.
type fromItem struct{ text, kind string }

const (
	fromFacility = "facility"
	fromRole     = "role"
	fromType     = "type"
	fromWhere    = "where"
)

// selectorItems spells a selector the way 'coverage --from' reads it.
func selectorItems(end ConnectionEnd) []fromItem {
	var items []fromItem
	if end.Type != "" {
		items = append(items, fromItem{"type:" + end.Type, fromType})
	}
	for _, field := range slices.Sorted(maps.Keys(end.Where)) {
		items = append(items, fromItem{field + "=" + end.Where[field], fromWhere})
	}
	for _, id := range end.Facilities {
		items = append(items, fromItem{id, fromFacility})
	}
	return items
}

// fromArg is items as one shell-quoted --from argument, or "" when some item
// would not be read back as what it is, or has no portable spelling. Not naming
// a source is the honest answer there; the page and stderr say how to name it.
func fromArg(items ...fromItem) string {
	if len(items) == 0 {
		return ""
	}
	texts := make([]string, len(items))
	for i, it := range items {
		if it.text == "" || strings.TrimSpace(it.text) != it.text || strings.Contains(it.text, ",") {
			return ""
		}
		_, isRole := strings.CutPrefix(it.text, "role:")
		isType := strings.HasPrefix(it.text, "type:")
		field, value, isWhere := strings.Cut(it.text, "=")
		var ok bool
		switch it.kind {
		case fromFacility:
			ok = !isRole && !isType && !isWhere
		case fromRole:
			ok = isRole && len(it.text) > len("role:")
		case fromType:
			ok = isType && len(it.text) > len("type:")
		case fromWhere:
			ok = !isRole && !isType && isWhere && field != "" && value != ""
		}
		if !ok {
			return ""
		}
		texts[i] = it.text
	}
	arg, portable := shellquote.Quote(strings.Join(texts, ","))
	if !portable {
		return ""
	}
	return arg
}

// setsReach is, for each set of sources and each profile, what some member of
// the set reaches among targets, walking connections as eachSourceReach does
// for reachableFrom: only those within maxDays when it is set. A source is
// never its own source, so a member is reached only if another member reaches
// it.
func (n *Network) setsReach(sets []Bitset, targets Bitset, profiles []ProfileCount, maxDays *float64) [][]Bitset {
	union := n.empty()
	for _, set := range sets {
		union.Or(set)
	}
	reached := make([][]Bitset, len(sets))
	for setIndex := range reached {
		reached[setIndex] = make([]Bitset, len(profiles))
		for profileIndex := range reached[setIndex] {
			reached[setIndex][profileIndex] = n.empty()
		}
	}
	n.eachSourceReach(union, targets, profiles, maxDays, nil, func(source, profileIndex int, got Bitset) {
		for setIndex := range sets {
			if !sets[setIndex].Has(source) {
				continue
			}
			acc := reached[setIndex][profileIndex]
			had := acc.Has(source)
			acc.Or(got)
			// A source is never its own source; another member may still reach it.
			if !had && got.Has(source) {
				acc[source/64] &^= 1 << (uint(source) % 64)
			}
		}
	})
	return reached
}

// setKey is a set as a map key.
func setKey(set Bitset) string {
	key := make([]byte, 0, 8*len(set))
	for _, word := range set {
		key = binary.LittleEndian.AppendUint64(key, word)
	}
	return string(key)
}

// describe adds the facility at i to the view's facilities, once, and is its
// label.
func (v *View) describe(network *Network, i int) string {
	facility := network.Facility(i)
	if _, ok := v.Facilities[facility.Label()]; ok {
		return facility.Label()
	}
	arg, portable := shellquote.Quote(facility.Label())
	v.Facilities[facility.Label()] = ViewFacility{
		Name: facility.Name, Type: facility.Type, Status: facility.Status, Country: facility.Country,
		ReachArg: arg, Unportable: !portable,
	}
	return facility.Label()
}
