package network

import "slices"

// ViewExplained counts the facilities a view's neighbourhoods explain, by why
// each was chosen. A facility with more than one reason counts under the first
// in this order, which is the order they are chosen in, so the three add up to
// len(View.Neighbourhoods).
type ViewExplained struct {
	// Asked are the facilities --facility and --explain named.
	Asked int `json:"asked"`
	// Findings are the subjects of the check's findings about a facility.
	Findings int `json:"findings"`
	// Cells are the stores the coverage cells list as missing.
	Cells int `json:"cells"`
}

// Selected is every facility end names, online or offline, in snapshot order:
// the members of a role, or what a selector picks.
//
// It reads end exactly as 'fft network coverage --from' reads its sources,
// through the same coverageSources, and refuses what that refuses with the same
// error, which wraps [ErrBadQuery]. Unlike a source, an offline facility counts:
// connections that lead to one in vain are worth explaining too.
func (n *Network) Selected(config Config, end ConnectionEnd) ([]int, error) {
	sources, err := n.coverageSources(end, n.InferRoles(config))
	if err != nil {
		return nil, err
	}
	selected := sources.offline
	sources.online.Each(func(i int) { selected = append(selected, i) })
	slices.Sort(selected)
	return selected, nil
}
