package network

import (
	"cmp"
	"slices"
	"strings"
)

// MaxTransitLimits is how many "reached within N days" a report offers besides
// any transit time. Each is a copy of every matrix's counts, and a config whose
// expectations guard a dozen promises would otherwise multiply the page by it.
const MaxTransitLimits = 8

// MaxBeyond is how many of the stores a cell reaches only beyond some transit
// limit it names, slowest first; the rest it counts. As many as a per-source
// cell names missing stores (MaxSourceMissing), and for the same reason.
const MaxBeyond = MaxSourceMissing

// defaultTransitLimits are the limits offered whatever the expectations say:
// the next day, the delivery promises that are common, and a working week.
var defaultTransitLimits = []float64{1, 2, 3, 5}

// WithinLimit is a matrix counted at one transit limit.
type WithinLimit struct {
	// Have is, by [peer][profile] as [CoverageMatrix.Cells], how many of the
	// group's stores the source reaches through connections whose transit is at
	// most the limit: [CoverageRow.Reached] for 'fft network coverage
	// --max-transit-days'. Every other store is missing at the limit: the cell's
	// Missing, its Untimed, and the first Have-Within.Have-Untimed of its
	// Beyond.
	Have [][]int `json:"have"`
	// Folds are [CoverageMatrix.Folds] at the limit: a fold of any transit time
	// split where its columns differ within it.
	Folds [][]int `json:"folds,omitempty"`
}

// BeyondStore is a store a cell reaches, but only beyond some transit limit.
// Days is its fastest transit from the cell's sources: the smallest
// maxTransitDays that still reaches it.
type BeyondStore struct {
	Store string  `json:"store"`
	Days  float64 `json:"days"`
}

// transitLimits are the limits a view offers: the defaults and every
// maxTransitDays the expectations use, ascending. Past MaxTransitLimits the
// expectations' own come first, since a team wrote them down; the left-out
// ones are the expectations' that did not fit.
func transitLimits(config Config) (offered, leftOut []float64) {
	var named []float64
	for _, exp := range config.Expect {
		if days := exp.reach().MaxTransitDays; days != nil {
			named = append(named, *days)
		}
	}
	slices.Sort(named)
	named = slices.Compact(named)
	if len(named) > MaxTransitLimits {
		named, leftOut = named[:MaxTransitLimits], named[MaxTransitLimits:]
	}
	offered = slices.Clone(named)
	for _, limit := range defaultTransitLimits {
		if len(offered) < MaxTransitLimits && !slices.Contains(offered, limit) {
			offered = append(offered, limit)
		}
	}
	slices.Sort(offered)
	return offered, leftOut
}

// withinSets is, by matrix, limit and profile, what the matrix's sources reach
// within the limit: what folding at a limit compares, as foldByReach compares
// what they reach at all.
type withinSets [][][]Bitset

// transitFilter counts every matrix at each transit limit, and fills each
// cell's transit range and the stores it reaches only slowly.
//
// A limit is counted as 'fft network coverage --max-transit-days' counts it:
// through setsReach, which walks connections with eachSourceReach as the
// sourceMatrices do, over the matrix's sources (a kind's matrix: the hubs, the
// suppliers, or all three roles for any source). A store counts as reached
// within the limit when some source reaches it through connections whose
// transit is at most the limit; reach that depends on an item's category or the
// recipient's address does not count, as it does not at any transit time.
//
// kindReach is the kinds' matrices' reach at any transit time, by kind and
// profile, as View worked it out; members are the per-source matrices' sources.
func (n *Network) transitFilter(view *View, config Config, report Report, kindReach [][]Bitset, members map[string]Bitset) withinSets {
	if len(view.Coverage) == 0 {
		return nil
	}
	sets, union := n.matrixSources(view.Coverage, report.Roles, members)
	ceilings := n.transitCeilings(union, nil)
	if len(ceilings) == 0 {
		// No connection has a transit time: every limit would count nothing.
		return nil
	}
	limits, leftOut := transitLimits(config)
	view.TransitLimits, view.TransitLimitsLeftOut = limits, leftOut

	// anyReach is each matrix's reach at any transit time, the cells' Have: a
	// store a limit drops was reached, and Have-Within.Have counts them.
	anyReach := make([][]Bitset, len(view.Coverage))
	var perSource []Bitset
	var perSourceAt []int
	for matrixIndex, matrix := range view.Coverage {
		if matrix.Kind != "" {
			anyReach[matrixIndex] = kindReach[matrixIndex]
			continue
		}
		perSource = append(perSource, sets[matrixIndex])
		perSourceAt = append(perSourceAt, matrixIndex)
	}
	for position, got := range n.setsReach(perSource, report.Roles.Stores, report.Profiles, nil) {
		anyReach[perSourceAt[position]] = got
	}

	stores := n.peerStores(report.Peers)
	// Every store the walk meets is in a peer group: InferPeers groups them all.
	groupOf := make([]int, n.Len())
	for groupIndex, peerGroup := range report.Peers {
		peerGroup.members.Each(func(i int) { groupOf[i] = groupIndex })
	}
	walk := n.newTransitWalk(view, report, limits, groupOf)

	// Reach only grows with the ceiling, and changes only at one, so walking
	// the ceilings upwards meets every store at its fastest transit, as
	// MeasureCoverage's Transit does; the limits are walked with them, so a
	// limit's count is setsReach's own at that limit.
	points := slices.Concat(ceilings, limits)
	slices.Sort(points)
	points = slices.Compact(points)
	// The walks at the points are independent; their results are folded in
	// ascending order, as each fold needs the one before. They run a batch of
	// workers(0) at a time and each batch is folded before the next is walked,
	// so only that many results are alive at once, as the serial loop held one:
	// a tenant with hour-grained transit times has hundreds of points.
	batch := max(1, workers(0))
	for batchStart := 0; batchStart < len(points); batchStart += batch {
		batchEnd := min(batchStart+batch, len(points))
		reachedAt := make([][][]Bitset, batchEnd-batchStart)
		forEach(batchEnd-batchStart, func(offset int) {
			reachedAt[offset] = n.setsReach(sets, report.Roles.Stores, report.Profiles, &points[batchStart+offset])
		})
		for offset, reached := range reachedAt {
			days := points[batchStart+offset]
			reachedAt[offset] = nil
			walk.fold(reached, days)
		}
	}

	for matrixIndex := range view.Coverage {
		walk.countUntimed(matrixIndex, anyReach[matrixIndex], stores)
		walk.listBeyond(matrixIndex)
	}
	return walk.within
}

// matrixSources is, by matrix, its sources (a kind's matrix: the hubs, the
// suppliers, or all three roles), and the union of them all.
func (n *Network) matrixSources(coverage []CoverageMatrix, roles Roles, members map[string]Bitset) (sets []Bitset, union Bitset) {
	every := roles.Hubs.Clone()
	every.Or(roles.Stores)
	every.Or(roles.Suppliers)
	byKind := map[Kind]Bitset{KindHub: roles.Hubs, KindSupplier: roles.Suppliers, KindAny: every}

	sets = make([]Bitset, len(coverage))
	union = n.empty()
	for matrixIndex, matrix := range coverage {
		if matrix.Kind != "" {
			sets[matrixIndex] = byKind[matrix.Kind]
		} else {
			sets[matrixIndex] = members[matrix.Source]
		}
		union.Or(sets[matrixIndex])
	}
	return sets, union
}

// slowStore is a reached store, the facility at i, and its fastest transit.
type slowStore struct {
	i    int
	days float64
}

// transitWalk is transitFilter's state while it walks the transit points
// upwards and folds each point's reach into the view.
type transitWalk struct {
	network  *Network
	view     *View
	peers    []PeerGroup
	profiles int
	limits   []float64
	// groupOf[i] is the peer group of the store at i.
	groupOf []int
	// slower[matrix][group][profile] are the reached stores whose fastest
	// transit is above the smallest limit: the only ones with a transit time a
	// limit can drop.
	slower [][][][]slowStore
	within withinSets
	// prev[matrix][profile] is what the matrix reached at the point before.
	prev [][]Bitset
}

func (n *Network) newTransitWalk(view *View, report Report, limits []float64, groupOf []int) *transitWalk {
	walk := &transitWalk{network: n, view: view, peers: report.Peers, profiles: len(report.Profiles), limits: limits, groupOf: groupOf,
		slower: make([][][][]slowStore, len(view.Coverage)), within: make(withinSets, len(view.Coverage))}
	for matrixIndex := range view.Coverage {
		matrix := &view.Coverage[matrixIndex]
		walk.slower[matrixIndex] = make([][][]slowStore, len(report.Peers))
		for groupIndex := range walk.slower[matrixIndex] {
			walk.slower[matrixIndex][groupIndex] = make([][]slowStore, len(report.Profiles))
		}
		walk.within[matrixIndex] = make([][]Bitset, len(limits))
		matrix.Within = make([]WithinLimit, len(limits))
		for limitIndex := range limits {
			matrix.Within[limitIndex] = newWithinLimit(len(report.Peers), len(report.Profiles))
		}
	}
	walk.prev = make([][]Bitset, len(view.Coverage))
	for matrixIndex := range walk.prev {
		walk.prev[matrixIndex] = make([]Bitset, len(report.Profiles))
		for profileIndex := range walk.prev[matrixIndex] {
			walk.prev[matrixIndex][profileIndex] = n.empty()
		}
	}
	return walk
}

// newWithinLimit is a limit's counts, zero for every peer group and profile.
func newWithinLimit(peers, profiles int) WithinLimit {
	have := make([][]int, peers)
	for groupIndex := range have {
		have[groupIndex] = make([]int, profiles)
	}
	return WithinLimit{Have: have}
}

// fold folds the reach at the point days, reached[matrix][profile], into
// every matrix's cells.
func (walk *transitWalk) fold(reached [][]Bitset, days float64) {
	limitIndex := slices.Index(walk.limits, days)
	for matrixIndex := range walk.view.Coverage {
		for profileIndex := range walk.profiles {
			walk.foldCell(matrixIndex, profileIndex, reached[matrixIndex][profileIndex], days, limitIndex)
		}
	}
}

// foldCell folds got, what a matrix reaches for a profile at the point days,
// into its column; limitIndex is the limit days is, or -1.
func (walk *transitWalk) foldCell(matrixIndex, profileIndex int, got Bitset, days float64, limitIndex int) {
	// Never more than anyReach: a limit only drops connections, a kind's
	// sources are the ones reachFor files under it (the roles do not overlap),
	// and the targets are the stores, every one of them in a peer group.
	fresh := got.Clone()
	fresh.AndNot(walk.prev[matrixIndex][profileIndex])
	fresh.Each(func(i int) {
		groupIndex := walk.groupOf[i]
		cell := &walk.view.Coverage[matrixIndex].Cells[groupIndex][profileIndex]
		if cell.Transit == nil {
			cell.Transit = &Transit{Min: days}
		}
		cell.Transit.Max = days
		if days > walk.limits[0] {
			walk.slower[matrixIndex][groupIndex][profileIndex] = append(walk.slower[matrixIndex][groupIndex][profileIndex], slowStore{i, days})
		}
	})
	walk.prev[matrixIndex][profileIndex] = got
	if limitIndex < 0 {
		return
	}
	walk.within[matrixIndex][limitIndex] = append(walk.within[matrixIndex][limitIndex], got)
	for groupIndex, peerGroup := range walk.peers {
		in := peerGroup.members.Clone()
		in.And(got)
		walk.view.Coverage[matrixIndex].Within[limitIndex].Have[groupIndex][profileIndex] = in.Count()
	}
}

// countUntimed counts in a matrix's cells the stores of stores that only an
// untimed connection reaches, anyReach[p] being what it reaches for profile p
// at any transit time.
//
// What no timed connection reaches, an untimed one did. Every limit drops
// them, but they are counted, not named: a catch-all connection without a
// transit time would otherwise name MaxBeyond stores in every cell of every
// matrix.
func (walk *transitWalk) countUntimed(matrixIndex int, anyReach []Bitset, stores Bitset) {
	cells := walk.view.Coverage[matrixIndex].Cells
	for profileIndex := range walk.profiles {
		untimed := anyReach[profileIndex].Clone()
		untimed.And(stores)
		untimed.AndNot(walk.prev[matrixIndex][profileIndex])
		untimed.Each(func(i int) { cells[walk.groupOf[i]][profileIndex].Untimed++ })
	}
}

// listBeyond names in each of a matrix's cells the first of the stores it
// reaches only slowly.
func (walk *transitWalk) listBeyond(matrixIndex int) {
	for groupIndex, row := range walk.slower[matrixIndex] {
		for profileIndex, slows := range row {
			walk.network.addBeyond(walk.view, &walk.view.Coverage[matrixIndex].Cells[groupIndex][profileIndex], slows)
		}
	}
}

// addBeyond names in cell the first MaxBeyond of slows.
func (n *Network) addBeyond(view *View, cell *Cell, slows []slowStore) {
	// Slowest first, so the stores a limit drops are always the first of the
	// list; as slow as each other, by id.
	slices.SortFunc(slows, func(left, right slowStore) int {
		return cmp.Or(cmp.Compare(right.days, left.days),
			strings.Compare(n.Facility(left.i).Label(), n.Facility(right.i).Label()))
	})
	for _, store := range slows[:min(len(slows), MaxBeyond)] {
		cell.Beyond = append(cell.Beyond, BeyondStore{Store: view.describe(n, store.i), Days: store.days})
	}
}

// foldWithin folds each matrix's columns at each transit limit: a fold of any
// transit time, split where its columns reach different stores within the
// limit, or list different stores beyond it. It runs on the finished folds,
// after foldColumns.
func foldWithin(view *View, within withinSets) {
	for matrixIndex := range view.Coverage {
		matrix := &view.Coverage[matrixIndex]
		for limitIndex := range matrix.Within {
			limit := &matrix.Within[limitIndex]
			limit.Folds = foldsWithin(matrix, limit.Have, within[matrixIndex][limitIndex])
		}
	}
}

// foldsWithin is matrix's folds at one limit, have being the limit's counts
// and reached[p] what column p reaches within it.
func foldsWithin(matrix *CoverageMatrix, have [][]int, reached []Bitset) [][]int {
	var out [][]int
	for _, fold := range matrix.Folds {
		out = append(out, splitWithin(matrix.Cells, have, reached, fold)...)
	}
	slices.SortFunc(out, func(left, right []int) int { return left[0] - right[0] })
	return out
}

// splitWithin splits fold into the groups of its columns that reach the same
// stores within a limit, reached[p] being what column p reaches within it, and
// list the same beyond it, in order of each group's first.
func splitWithin(cells [][]Cell, have [][]int, reached []Bitset, fold []int) [][]int {
	var split [][]int
	for _, profileIndex := range fold {
		found := slices.IndexFunc(split, func(group []int) bool {
			return slices.Equal(reached[group[0]], reached[profileIndex]) && sameWithin(cells, have, group[0], profileIndex)
		})
		if found < 0 {
			split = append(split, []int{profileIndex})
			continue
		}
		split[found] = append(split[found], profileIndex)
	}
	return split
}

// sameWithin says columns left and right list the same stores beyond a limit,
// with the same transit, in every group: foldWithin compared what they reach
// within it, so the counts agree already, but not the days a slow store takes.
func sameWithin(cells [][]Cell, have [][]int, left, right int) bool {
	for groupIndex, row := range cells {
		leftCell, rightCell := row[left], row[right]
		if !slices.Equal(leftCell.BeyondAt(have[groupIndex][left]), rightCell.BeyondAt(have[groupIndex][right])) {
			return false
		}
	}
	return true
}

// BeyondAt is the stores with a transit time that a limit drops from c, given
// how many of the group's stores its sources reach within the limit
// ([WithinLimit.Have]): the first Have-within-Untimed of Beyond, as many as it
// lists. The rest the limit drops are the Untimed.
func (c Cell) BeyondAt(within int) []BeyondStore {
	return c.Beyond[:max(0, min(len(c.Beyond), c.Have-within-c.Untimed))]
}
