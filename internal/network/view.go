package network

import (
	"cmp"
	"maps"
	"reflect"
	"slices"
	"strings"
	"time"

	"github.com/Joessst-Dev/fft-cli/internal/shellquote"
)

// KindAny is a coverage matrix's column for every kind of source at once: the
// view of the no-source rule, where the others are the view of peer-coverage.
const KindAny Kind = "any"

// MaxMissing is how many unreached stores a coverage cell names. A country
// a hub misses entirely would otherwise put thousands of labels in every cell
// of its row, and a report is opened in a browser, not paged through.
const MaxMissing = 200

// View is what `fft network report` draws, worked out in full here: the page
// only lays it out, so the picture cannot disagree with the check that the
// same snapshot and config give.
//
// It holds no wall-clock time. The same snapshot and config give the same
// view, byte for byte, so two reports can be diffed.
type View struct {
	Project    string    `json:"project"`
	SnapshotAt time.Time `json:"snapshotAt"`
	FFTVersion string    `json:"fftVersion"`
	// Scope is the snapshot's --scope when it left some connections unread.
	Scope string `json:"scope,omitempty"`
	// SnapshotFFTVersion is the version of fft that took the snapshot, where
	// FFTVersion is the one drawing it: what a crawl read is that version's.
	// Empty when the snapshot does not say.
	SnapshotFFTVersion string `json:"snapshotFftVersion,omitempty"`
	// Unread describes the facilities whose connections the scope left out,
	// as "3 suppliers"; empty when the snapshot read them all. LeftOut is the
	// coverage columns the network has sources for and the page cannot draw,
	// because some of those sources are among them.
	Unread  string `json:"unread,omitempty"`
	LeftOut []Kind `json:"leftOut,omitempty"`

	Counts  ViewCounts  `json:"counts"`
	Decided ViewDecided `json:"decided"`

	// Peers are the matrix's rows and Profiles its columns, in the order the
	// check uses: largest group first, most common kind of order first.
	Peers    []ViewPeer    `json:"peers"`
	Profiles []ViewProfile `json:"profiles"`
	// Coverage is one matrix per kind of source, hubs first, then one per
	// source a reader may want on its own: each hub, each custom role, each set
	// of sources an expectation's reachableFrom names (see [CoverageMatrix.Group]).
	Coverage []CoverageMatrix `json:"coverage"`
	// SourcesOmitted are the per-source matrices MaxSourceMatrices left out, and
	// SourcesUnread those the snapshot's scope did: a matrix of a source whose
	// connections were not read would show stores it does reach as missed.
	SourcesOmitted []LeftOutSource `json:"sourcesOmitted,omitempty"`
	SourcesUnread  []LeftOutSource `json:"sourcesUnread,omitempty"`
	// TransitLimits are the "reached within N days" the heatmap offers besides
	// any transit time, ascending; every matrix's Within has one entry per limit.
	// Empty when no connection of the matrices' sources has a transit time.
	// TransitLimitsLeftOut are the limits the expectations use that
	// MaxTransitLimits left out.
	TransitLimits        []float64 `json:"transitLimits,omitempty"`
	TransitLimitsLeftOut []float64 `json:"transitLimitsLeftOut,omitempty"`

	// Findings counts the check's findings by rule; Suppressed is how many a
	// suppression accepted, shown so that a report cannot hide them either.
	Findings   map[string]int `json:"findings"`
	Suppressed int            `json:"suppressed"`
	// FindingList is every finding of the check, once each and in the check's
	// order (by rule, then subject), so the page can list them under their rule
	// for a reader who does not run 'fft network check'. Each entry is the
	// check's own finding, as 'fft network check -o json' prints it, with its
	// evidence lists shortened where the check leaves them whole: the index of
	// an entry is stable for a given snapshot and config.
	FindingList []ViewFinding `json:"findingList"`
	// Suppressions are the config's suppressions in force, in the file's order,
	// each with how many of the Suppressed findings it accepted; the counts add
	// up to Suppressed. ExpiredSuppressions are the ones whose until has passed,
	// which suppress nothing and are listed so they are renewed or removed.
	Suppressions        []ViewSuppression `json:"suppressions,omitempty"`
	ExpiredSuppressions []ViewSuppression `json:"expiredSuppressions,omitempty"`
	// Categories spells the snapshot's item categories as a reader knows them,
	// by platform id: the page shows a platform id that sits in a sentence of
	// fft's (an exclusion reason) as the tenant:<id> a config writes. Only a
	// category with a reference or a name is listed; one that is neither reads
	// as its id anyway.
	Categories map[string]ViewCategory `json:"categories,omitempty"`
	// Expectations are the config's expectations in force, base file's
	// included, in the file's order, each with the stores it holds and fails
	// for as the check's expect findings count them.
	Expectations []ViewExpectation `json:"expectations,omitempty"`
	// Skipped are the rules the check could not run on this snapshot, or ran on
	// part of it only, whose zero in Findings is not "found nothing".
	Skipped []Skipped `json:"skipped,omitempty"`
	// Baseline is the check set against an earlier one, when ViewOptions named
	// it: absent otherwise, and so is every mark it puts on FindingList and
	// Expectations.
	Baseline *ViewBaseline `json:"baseline,omitempty"`

	// Facilities describes every facility the view names, by label.
	Facilities map[string]ViewFacility `json:"facilities"`

	// Neighbourhoods explains, for the facilities a reader is likely to ask
	// about, which connections lead there and why the others do not: the
	// --facility ones, every finding's subject, then the stores the coverage
	// cells name. Omitted counts the ones MaxFacilities left out; 'fft network
	// reach' explains any of them.
	Neighbourhoods map[string]Neighbourhood `json:"neighbourhoods"`
	Omitted        int                      `json:"omitted,omitempty"`
	// Explained counts the neighbourhoods by why each facility is explained,
	// which the page states, so a reader knows what the search box can find.
	Explained ViewExplained `json:"explained"`

	// Index lists every facility of the snapshot, which Facilities does not:
	// that describes only the ones the view names. It is what lets the page
	// tell an id that is no facility from a real one it does not explain.
	Index *ViewIndex `json:"index,omitempty"`
}

// Neighbourhood is every connection that could lead to one facility, counted
// into bundles: Sets[Profiles[k]] for the kind of order View.Profiles[k].
//
// Kinds of order differ in tags only some connections read, so most of a
// facility's kinds of order get the same bundles; each distinct list is carried
// once. On a real network that was three quarters of them, and a report's size
// is what a browser has to load.
type Neighbourhood struct {
	// Role is the facility's own role as a source, empty when it is none.
	Role     Kind       `json:"role,omitempty"`
	Sets     [][]Bundle `json:"sets"`
	Profiles []int      `json:"profiles"`
	// Missed says why a matrix's sources do not reach the facility, for each
	// matrix whose cells name it among the stores they miss, by
	// CoverageMatrix.Source.
	Missed map[string]MissedBy `json:"missed,omitempty"`
	// BySource is why each source a Missed names on its own does not reach the
	// facility: BySource[label][set] are the indexes, into Sets[set], of the
	// bundles its connections are in, which is what 'fft network reach --to'
	// lists for it. Empty when none of them could lead here; null for a set no
	// kind of order it is missed for has. A source is kept here once however
	// many matrices hold it: a hub is in its own and in the hubs'.
	BySource map[string][][]int `json:"bySource,omitempty"`
}

// Bundles is the bundles for the kind of order View.Profiles[profileIndex].
func (nb Neighbourhood) Bundles(profileIndex int) []Bundle { return nb.Sets[nb.Profiles[profileIndex]] }

// ViewCounts is the size of the network, and of each role in it.
type ViewCounts struct {
	Facilities  int `json:"facilities"`
	Online      int `json:"online"`
	Connections int `json:"connections"`
	Hubs        int `json:"hubs"`
	Stores      int `json:"stores"`
	Suppliers   int `json:"suppliers"`
}

// ViewDecided is what the check assumed, which every number in the view rests
// on: which facilities are hubs, how stores are grouped, which kinds of order
// there are.
type ViewDecided struct {
	// Hubs names the hubs, up to MaxMissing of them.
	Hubs    []string `json:"hubs"`
	HubCut  int      `json:"hubCut,omitempty"`
	HubJump float64  `json:"hubJump,omitempty"`
	PeerBy  string   `json:"peerBy"`
	// FromFile says a config file decided some of it, rather than inference
	// alone.
	FromFile bool `json:"fromFile"`
	// ProfilesFrom is where the kinds of order came from, and RoutedOrders how
	// many routed orders they were read from: the page cannot tell declared
	// profiles, which carry no orders, from a snapshot without any.
	ProfilesFrom ProfileOrigin `json:"profilesFrom"`
	RoutedOrders int           `json:"routedOrders,omitempty"`
	// ConfigFile names that file, and ConfigBase the base it extends, as
	// ViewOptions gave them: a report is drawn per tenant, and has to say which
	// file it was drawn with. Both are empty without one.
	ConfigFile string `json:"configFile,omitempty"`
	ConfigBase string `json:"configBase,omitempty"`
	// Expectations and Suppressions are how many of each the check ran with,
	// the suppressions only those still in force, as 'fft network check'
	// counts them on stderr.
	Expectations int `json:"expectations"`
	Suppressions int `json:"suppressions"`
}

// ViewPeer is one row of the coverage matrix: a peer group of stores.
type ViewPeer struct {
	Key  string `json:"key"`
	Size int    `json:"size"`
}

// ViewProfile is one column of the coverage matrix: a kind of order, and how
// many routed orders in the snapshot carried it.
type ViewProfile struct {
	Name string `json:"name"`
	// Alias is the name the config gives a declared profile, which the page
	// shows in place of Name. Name stays the profile's identity: it is the
	// string findings and suppressions name it by.
	Alias string     `json:"alias,omitempty"`
	Tags  []TagValue `json:"tags"`
	// Categories and Recipient are what a declared profile says about its items
	// and recipient. They are data here because Name spells them in a string
	// that is ambiguous for a category id containing a comma or a space.
	Categories []string   `json:"categories,omitempty"`
	Recipient  *Recipient `json:"recipient,omitempty"`
	Orders     int        `json:"orders"`
	// ReachFlags is the flags (--tag, --category, --recipient-country) that put
	// this kind of order to 'fft network reach', shell-quoted: a tag value is tenant text, and the page shows this
	// line for a user to paste. Unportable is set when no quoting keeps a value
	// intact in every shell.
	ReachFlags string `json:"reachFlags"`
	Unportable bool   `json:"unportable,omitempty"`
	// Written is the profile as a config file writes it: Name, with each
	// category spelled as CategoryRefs gives it. The page shows it wherever it
	// names an unaliased profile; Name, keyed on platform ids that differ on
	// every tenant, is not what the reader wrote.
	Written string `json:"written"`
	// CategoryRefs are Categories as a reader knows them, in the same order.
	CategoryRefs []ViewCategory `json:"categoryRefs,omitempty"`
}

// LeftOutSource names a source the view has no matrix for. From is the
// 'fft network coverage --from' argument that measures it, as on
// [CoverageMatrix.From].
type LeftOutSource struct {
	Label string `json:"label"`
	Group string `json:"group"`
	From  string `json:"from,omitempty"`
}

// CoverageMatrix is how many of each peer group's stores one kind of source
// reaches, for each kind of order. Cells is indexed [peer][profile], in the
// order of [View.Peers] and [View.Profiles].
type CoverageMatrix struct {
	// Kind is set on the matrices of a kind of source (group "kinds") only, so
	// that select(.kind == "hub") still finds the one matrix of every hub.
	Kind Kind `json:"kind,omitempty"`
	// Source identifies the matrix among the view's: kind:hub, hub:HUB-01,
	// role:<name> or expect:<name>. Label is what the page calls it, and Group
	// the block of the source picker it is in: kinds, hubs, roles, expectations.
	Source string `json:"source"`
	Label  string `json:"label"`
	Group  string `json:"group"`
	// From is the argument that makes 'fft network coverage --from' count this
	// matrix, shell-quoted: Source and Label are not it (a role's label is a bare
	// name that --from reads as a facility id). Empty on the kinds' matrices,
	// which have no such argument, and where no portable spelling exists.
	From string `json:"from,omitempty"`
	// Sources names the facilities a role or an expectation's set holds, up to
	// MaxBundleSources; SourceCount counts them all.
	Sources     []string `json:"sources,omitempty"`
	SourceCount int      `json:"sourceCount,omitempty"`
	Cells       [][]Cell `json:"cells"`
	// Folds groups the kinds of order whose columns are the same in every peer
	// group, as indices into [View.Profiles]: ascending within a fold, and the
	// folds in order of their first. The page draws a fold as one column, as
	// 'fft network coverage' prints such rows as one line.
	Folds [][]int `json:"folds,omitempty"`
	// Within is the matrix counted at each of [View.TransitLimits], in order.
	Within []WithinLimit `json:"within,omitempty"`
}

// Cell is one peer group and one kind of order.
type Cell struct {
	// Have is how many of the group's stores a source reaches whatever the
	// order's items and recipient; Conditional how many more one reaches only
	// for some. A per-source matrix leaves Conditional zero: it counts what
	// 'fft network coverage --from' counts, which leaves such reach out.
	Have        int `json:"have"`
	Conditional int `json:"conditional,omitempty"`
	// Missing names the stores Have leaves out, up to MaxMissing (a per-source
	// matrix: MaxSourceMissing, sorted); More counts the rest.
	Missing []string `json:"missing,omitempty"`
	More    int      `json:"more,omitempty"`
	// Flagged is how many of the missing stores a finding of the check reports
	// for this kind of order and about a source of this matrix: no-source (about
	// every source), peer-coverage (about the kind of source it names) or an
	// expectation's lower bound (about the sources its reachableFrom names). A
	// cell can miss stores no finding names: a gap most of a group shares is no
	// outlier, and the matrix is what shows it.
	Flagged int `json:"flagged,omitempty"`
	// FlaggedBy counts Flagged by rule. A store two rules name counts once in
	// Flagged and once under each rule here, so these can add up to more.
	FlaggedBy map[string]int `json:"flaggedBy,omitempty"`
	// Transit is, over the reached stores, the smallest and the largest transit
	// at which the source reaches them, and Untimed counts the reached stores
	// only connections without a transit time lead to: [CoverageRow.Transit]
	// and [CoverageRow.Untimed], for the cell's group and kind of order.
	Transit *Transit `json:"transit,omitempty"`
	Untimed int      `json:"untimed,omitempty"`
	// Beyond are the reached stores with a transit time some transit limit
	// leaves out, slowest first, up to MaxBeyond: at a limit, the first
	// Have-Within.Have-Untimed of them (as many as are listed) are the stores
	// reached only beyond it, and the untimed ones are too.
	Beyond []BeyondStore `json:"beyond,omitempty"`
}

// ViewFinding is one finding of the check, embedded so that its fields are the
// ones 'fft network check -o json' prints and the two cannot drift apart.
type ViewFinding struct {
	Finding
	// Cut counts, for each evidence list the view shortened to its first
	// maxEvidence entries, how many it left out. The check caps most lists
	// itself; a duplicate-edge group's connections it keeps whole for the
	// baseline, and a report is a page a browser loads.
	Cut map[string]int `json:"cut,omitempty"`
	// Baseline is BaselineNew or BaselineUnchanged when the view was compared
	// with a baseline: the key and values 'fft network check --baseline -o
	// json' marks a finding with.
	Baseline string `json:"baseline,omitempty"`
}

// viewFinding is finding as the view carries it: its string-list evidence
// capped, on a copy, so the check's own finding is left as the check made it.
func viewFinding(finding Finding) ViewFinding {
	out := ViewFinding{Finding: finding}
	for key, value := range finding.Evidence {
		ids, ok := value.([]string)
		if !ok || len(ids) <= maxEvidence {
			continue
		}
		if out.Cut == nil {
			out.Evidence = maps.Clone(finding.Evidence)
			out.Cut = map[string]int{}
		}
		out.Evidence[key] = capped(ids)
		out.Cut[key] = len(ids) - maxEvidence
	}
	return out
}

// ViewFacility describes one facility the view names.
type ViewFacility struct {
	Name    string `json:"name,omitempty"`
	Type    string `json:"type"`
	Status  string `json:"status"`
	Country string `json:"country,omitempty"`
	// Rules are the rules with a finding about it, in the check's rule order.
	Rules []string `json:"rules,omitempty"`
	// ReachArg is the label as 'fft network reach --to' takes it, shell-quoted
	// for the line the page offers to paste: a facility id is tenant text.
	// Unportable is set when no quoting keeps it intact in every shell.
	ReachArg   string `json:"reachArg"`
	Unportable bool   `json:"unportable,omitempty"`
}

// DefaultMaxFacilities is how many neighbourhoods a view explains unless told
// otherwise. Each is a few kilobytes, and a report is one file a browser loads.
const DefaultMaxFacilities = 500

// ViewOptions is what a view needs that the network does not hold.
type ViewOptions struct {
	// FFTVersion is the version of fft that draws the report.
	FFTVersion string
	// Facilities are explained first, whatever the check found: the ones the
	// reader asked for, by index, with --facility or --explain ([Network.Selected]).
	Facilities []int
	// MaxFacilities caps the neighbourhoods; zero or less is
	// DefaultMaxFacilities.
	MaxFacilities int
	// ExpiredSuppressions are the config's suppressions whose date has passed
	// (see [LoadedFile.ExpiredSuppressions]). The config a view is drawn from
	// has already dropped them, and whether a date has passed is the caller's
	// clock, which the view does not read.
	ExpiredSuppressions []Suppression
	// ConfigFile and ConfigBase name the config file the Config came from and
	// the base it extends, as the page shows them. A Config knows no path, and
	// the page is a file people share, so the caller picks names that carry no
	// more of the user's disk than they wrote.
	ConfigFile, ConfigBase string
	// Baseline is an earlier check to compare with ([ReadBaseline]), and
	// BaselineSource how the page names it, for the reason ConfigFile is
	// picked by the caller.
	Baseline       *Baseline
	BaselineSource string
}

// View runs the check and works out everything a report draws.
func (n *Network) View(config Config, opts ViewOptions) View {
	report := n.Check(config)

	// The view works on several facilities and limits at once: see warmSets.
	n.warmSets()
	view := n.newView(config, opts, report)
	name := func(i int) string {
		facility := n.Facility(i)
		if _, ok := view.Facilities[facility.Label()]; !ok {
			arg, portable := shellquote.Quote(facility.Label())
			view.Facilities[facility.Label()] = ViewFacility{
				Name: facility.Name, Type: facility.Type, Status: facility.Status, Country: facility.Country,
				ReachArg: arg, Unportable: !portable,
			}
		}
		return facility.Label()
	}
	report.Roles.Hubs.Each(func(i int) {
		if len(view.Decided.Hubs) < MaxMissing {
			view.Decided.Hubs = append(view.Decided.Hubs, name(i))
		}
	})
	for i, peerGroup := range report.Peers {
		view.Peers[i] = ViewPeer{Key: peerGroup.Key, Size: peerGroup.Size}
	}
	view.Decided.ProfilesFrom, view.Decided.RoutedOrders = ProfileOriginOf(config, report.Profiles)
	categories := n.viewCategories()
	viewProfiles(&view, report, categories)

	for _, finding := range report.Findings {
		view.Findings[finding.Rule]++
	}
	flags := n.flags(config, report)

	kinds := n.drawnKinds(report)
	view.LeftOut = leftOut(report, kinds)
	reached := n.kindCoverage(&view, report, kinds, flags, name)

	stores := n.peerStores(report.Peers)
	for matrixIndex := range kinds {
		view.Coverage[matrixIndex].Folds = foldByReach(reached[matrixIndex], stores)
	}

	members := n.sourceMatrices(&view, config, report, flags)
	within := n.transitFilter(&view, config, report, reached, members)

	profiles := make([]Profile, len(report.Profiles))
	for i, profileCount := range report.Profiles {
		profiles[i] = profileCount.Profile
	}
	classes := n.edgeClasses(report.Roles, profiles)
	view.Index = n.viewIndex(report.Peers)
	n.explain(&view, report, opts, classes)
	n.explainMissed(&view, report, members, classes)
	n.listFindings(&view, report, name)
	view.Suppressions, view.ExpiredSuppressions = viewSuppressions(config.Suppress, report.SuppressedBy, opts.ExpiredSuppressions, categories)
	addNamedCategories(&view, categories)
	n.viewExpectations(&view, config, report)
	n.viewBaseline(&view, config, report, opts, n.describer(name))

	// The findings come sorted by rule, so each facility's rules do too.
	for _, finding := range report.Findings {
		facility, ok := view.Facilities[finding.Subject]
		if !ok || slices.Contains(facility.Rules, finding.Rule) {
			continue
		}
		facility.Rules = append(facility.Rules, finding.Rule)
		view.Facilities[finding.Subject] = facility
	}
	foldColumns(&view)
	foldWithin(&view, within)
	return view
}

// newView is the view's header: what the snapshot and the check decided,
// before any matrix is drawn.
func (n *Network) newView(config Config, opts ViewOptions, report Report) View {
	snapshot := n.snap
	view := View{
		Project:    snapshot.Source.Project,
		SnapshotAt: snapshot.CreatedAt,
		FFTVersion: opts.FFTVersion,
		Scope:      snapshot.Scope,

		SnapshotFFTVersion: snapshot.FFTVersion,
		Unread:             snapshot.Unread(),
		Counts: ViewCounts{
			Facilities:  len(snapshot.Facilities),
			Connections: len(snapshot.Edges),
			Hubs:        report.Roles.Hubs.Count(),
			Stores:      report.Roles.Stores.Count(),
			Suppliers:   report.Roles.Suppliers.Count(),
		},
		Decided: ViewDecided{
			Hubs:     []string{},
			HubCut:   report.Roles.HubCut,
			HubJump:  report.Roles.HubJump,
			PeerBy:   cmp.Or(config.PeerBy, DefaultConfig().PeerBy),
			FromFile: config.FromFile,
		},
		Peers:          make([]ViewPeer, len(report.Peers)),
		Profiles:       make([]ViewProfile, len(report.Profiles)),
		Coverage:       []CoverageMatrix{},
		Findings:       map[string]int{},
		Suppressed:     len(report.Suppressed),
		FindingList:    make([]ViewFinding, 0, len(report.Findings)),
		Skipped:        report.Skipped,
		Facilities:     map[string]ViewFacility{},
		Neighbourhoods: map[string]Neighbourhood{},
	}
	if config.FromFile {
		view.Decided.ConfigFile, view.Decided.ConfigBase = opts.ConfigFile, opts.ConfigBase
	}
	view.Decided.Expectations, view.Decided.Suppressions = len(config.Expect), len(config.Suppress)
	for i := range snapshot.Facilities {
		if snapshot.Facilities[i].Online() {
			view.Counts.Online++
		}
	}
	return view
}

// viewProfiles fills the view's profile list, one per profile the check ran.
func viewProfiles(view *View, report Report, categories viewCategories) {
	for i, profileCount := range report.Profiles {
		tags := profileCount.Profile.Tags
		if tags == nil {
			tags = []TagValue{}
		}
		flags, portable := reachFlags(profileCount.Profile)
		view.Profiles[i] = ViewProfile{
			Name: profileCount.Profile.String(), Alias: profileCount.Profile.Alias, Tags: tags, Categories: profileCount.Profile.Categories, Recipient: profileCount.Profile.Recipient,
			Orders: profileCount.Orders, ReachFlags: flags, Unportable: !portable,
		}
		view.Profiles[i].Written, view.Profiles[i].CategoryRefs = categories.written(profileCount.Profile)
	}
}

// drawnKinds is the kind columns the view draws.
//
// A column is drawn only where the snapshot holds every connection it is
// about: on a scoped snapshot a supplier column would show the suppliers'
// unread connections as stores nobody reaches. The skipped rules say why.
func (n *Network) drawnKinds(report Report) []Kind {
	kinds := []Kind{}
	if !report.Roles.Hubs.Empty() && n.unreadIn(report.Roles.Hubs) == 0 {
		kinds = append(kinds, KindHub)
	}
	if !report.Roles.Suppliers.Empty() && n.unreadIn(report.Roles.Suppliers) == 0 {
		kinds = append(kinds, KindSupplier)
	}
	if n.unreadIn(report.Roles.Hubs, report.Roles.Stores, report.Roles.Suppliers) == 0 {
		kinds = append(kinds, KindAny)
	}
	return kinds
}

// kindCoverage appends a coverage matrix per kind and fills its cells.
//
// It returns reached[k][p], what kind k reaches for profile p, kept to fold
// the columns by the stores they miss, not by the names a cell can hold.
func (n *Network) kindCoverage(view *View, report Report, kinds []Kind, flags flagIndex, name func(int) string) [][]Bitset {
	for _, kind := range kinds {
		matrix := CoverageMatrix{Kind: kind, Source: "kind:" + string(kind), Label: kindLabels[kind], Group: SourceGroupKinds,
			Cells: make([][]Cell, len(report.Peers))}
		for i := range matrix.Cells {
			matrix.Cells[i] = make([]Cell, len(report.Profiles))
		}
		view.Coverage = append(view.Coverage, matrix)
	}
	anySource := report.Roles.Hubs.Clone()
	anySource.Or(report.Roles.Stores)
	anySource.Or(report.Roles.Suppliers)
	kindSources := map[Kind]Bitset{KindHub: report.Roles.Hubs, KindSupplier: report.Roles.Suppliers, KindAny: anySource}
	hits := make([][]bool, len(kinds))
	for matrixIndex, kind := range kinds {
		hits[matrixIndex] = flags.hits(kindSources[kind], "kind:"+string(kind))
	}

	reached := make([][]Bitset, len(kinds))
	for matrixIndex := range reached {
		reached[matrixIndex] = make([]Bitset, len(report.Profiles))
	}
	groups := n.coverGroups(report.Roles)
	for profileIndex, profileCount := range report.Profiles {
		resolved := n.reachFor(groups, profileCount.Profile)
		column := kindColumn{profileIndex: profileIndex, profile: profileCount.Profile.String()}
		for matrixIndex, kind := range kinds {
			column.reach, column.conditional = resolved.ofKind(kind)
			reached[matrixIndex][profileIndex] = column.reach
			n.fillKindColumn(view.Coverage[matrixIndex].Cells, report.Peers, column, hits[matrixIndex], flags, name)
		}
	}
	return reached
}

// kindColumn is one profile's column of a kind matrix: the profile, and what
// the kind reaches for it outright and only for some orders.
type kindColumn struct {
	profileIndex       int
	profile            string
	reach, conditional Bitset
}

// ofKind is what sources of kind reach, and reach only for some items or
// recipients; KindAny is every kind at once.
func (pr profileReach) ofKind(kind Kind) (reach, conditional Bitset) {
	reach, conditional = pr.any(), pr.conditional
	if kind != KindAny {
		reach, conditional = pr.reach[kind], pr.conditionalBy[kind]
	}
	return reach, conditional
}

// fillKindColumn fills column's cell of every peer group in a kind matrix's
// cells, hit being the matrix's flagged findings.
func (n *Network) fillKindColumn(cells [][]Cell, peers []PeerGroup, column kindColumn, hit []bool, flags flagIndex, name func(int) string) {
	for groupIndex, peerGroup := range peers {
		cell := &cells[groupIndex][column.profileIndex]
		missing := peerGroup.members.Clone()
		missing.AndNot(column.reach)
		cell.Have = peerGroup.Size - missing.Count()
		missing.Each(func(i int) {
			if column.conditional.Has(i) {
				cell.Conditional++
			}
			flags.count(cell, hit, n.Facility(i).Label(), column.profile)
			if len(cell.Missing) < MaxMissing {
				cell.Missing = append(cell.Missing, name(i))
			} else {
				cell.More++
			}
		})
	}
}

// addNamedCategories carries into the view the categories the page cannot
// draw from their id alone: those referred to otherwise, or named.
func addNamedCategories(view *View, categories viewCategories) {
	for id, category := range categories {
		if category.Ref == id && category.Name == "" {
			continue
		}
		if view.Categories == nil {
			view.Categories = map[string]ViewCategory{}
		}
		view.Categories[id] = category
	}
}

// leftOut is the coverage columns the network has sources for that are not
// in drawn: the ones a scope left without every source's connections. A
// network with no supplier never had a supplier column, and loses nothing.
func leftOut(report Report, drawn []Kind) []Kind {
	var out []Kind
	for _, kind := range []Kind{KindHub, KindSupplier, KindAny} {
		if (kind == KindHub && report.Roles.Hubs.Empty()) || (kind == KindSupplier && report.Roles.Suppliers.Empty()) {
			continue
		}
		if !slices.Contains(drawn, kind) {
			out = append(out, kind)
		}
	}
	return out
}

// listFindings carries every finding into the view, and describes each facility
// one names, so the page can put a name next to every id whether or not the
// facility is a store a cell lists or one the neighbourhood cap kept.
func (n *Network) listFindings(view *View, report Report, name func(int) string) {
	describe := n.describer(name)
	for _, finding := range report.Findings {
		view.FindingList = append(view.FindingList, viewFinding(finding))
		describe(finding.Subject)
		for _, label := range finding.Facilities {
			describe(label)
		}
	}
}

// describer describes, through name, the facility a finding names by label.
func (n *Network) describer(name func(int) string) func(string) {
	return func(label string) {
		// Only a label that is the facility's own: a subject can be a reference
		// that names no facility, or a profile, and a lookup that resolves some
		// other spelling of an id would describe it under a different key.
		if i, ok := n.Locate(label); ok && n.Facility(i).Label() == label {
			name(i)
		}
	}
}

// reachFlags spells a profile as the flags of 'fft network reach' that rebuild
// it: --tag for each tag, --category for each category, --recipient-country for
// the recipient. Each is quoted, with a leading space apiece so the string
// appends to a command line.
func reachFlags(profile Profile) (flags string, portable bool) {
	var text strings.Builder
	portable = true
	add := func(flag, value string) {
		arg, ok := shellquote.Quote(value)
		text.WriteString(" --" + flag + " " + arg)
		portable = portable && ok
	}
	for _, tag := range profile.Tags {
		add("tag", tag.ID+"="+tag.Value)
	}
	for _, category := range profile.Categories {
		add("category", category)
	}
	if profile.Recipient != nil {
		add("recipient-country", profile.Recipient.Country)
	}
	return text.String(), portable
}

// facilityRules are the rules whose subject is a facility a reader will want
// explained: one that is not reached, or one connections lead to in vain.
var facilityRules = []string{RuleNoSource, RulePeerCoverage, RuleExpect, RuleOfflineRef}

// explain fills the view's neighbourhoods: the facilities asked for, then the
// findings' subjects, then the stores the coverage cells name, up to the cap.
func (n *Network) explain(view *View, report Report, opts ViewOptions, classes *classIndex) {
	limit := opts.MaxFacilities
	if limit <= 0 {
		limit = DefaultMaxFacilities
	}
	chooser := &facilityChooser{seen: map[int]bool{}, limit: limit, omitted: &view.Omitted}
	for _, i := range opts.Facilities {
		chooser.choose(i, &view.Explained.Asked)
	}
	for _, finding := range report.Findings {
		if !slices.Contains(facilityRules, finding.Rule) {
			continue
		}
		if i, ok := n.Locate(finding.Subject); ok {
			chooser.choose(i, &view.Explained.Findings)
		}
	}
	for _, matrix := range view.Coverage {
		n.chooseCells(chooser, matrix.Cells, &view.Explained.Cells)
	}
	chosen := chooser.chosen

	// Each facility's bundles are its own work, and the view is put together from
	// them in the order the facilities were chosen.
	explained := make([]Neighbourhood, len(chosen))
	forEach(len(chosen), func(position int) {
		i := chosen[position]
		role, _ := report.Roles.kind(i)
		neighbourhood := Neighbourhood{Role: role, Sets: [][]Bundle{}, Profiles: make([]int, len(report.Profiles))}
		perFacility := classes.forFacility(i)
		for profileIndex := range report.Profiles {
			bundles := perFacility.bundlesTo(profileIndex)
			set := slices.IndexFunc(neighbourhood.Sets, func(candidate []Bundle) bool { return reflect.DeepEqual(candidate, bundles) })
			if set < 0 {
				set = len(neighbourhood.Sets)
				neighbourhood.Sets = append(neighbourhood.Sets, bundles)
			}
			neighbourhood.Profiles[profileIndex] = set
		}
		explained[position] = neighbourhood
	})
	for position, i := range chosen {
		facility := n.Facility(i)
		view.Neighbourhoods[facility.Label()] = explained[position]
		if _, ok := view.Facilities[facility.Label()]; !ok {
			arg, portable := shellquote.Quote(facility.Label())
			view.Facilities[facility.Label()] = ViewFacility{
				Name: facility.Name, Type: facility.Type, Status: facility.Status, Country: facility.Country,
				ReachArg: arg, Unportable: !portable,
			}
		}
	}
}

// facilityChooser picks the facilities explain draws, each once and up to
// limit, counting the ones past it in omitted.
type facilityChooser struct {
	seen    map[int]bool
	chosen  []int
	limit   int
	omitted *int
}

// choose counts i towards reason, the first time it is chosen and while there
// is room.
func (chooser *facilityChooser) choose(i int, reason *int) {
	if chooser.seen[i] {
		return
	}
	chooser.seen[i] = true
	if len(chooser.chosen) < chooser.limit {
		chooser.chosen = append(chooser.chosen, i)
		*reason++
	} else {
		*chooser.omitted++
	}
}

// chooseCells chooses every store a matrix's cells name as missing.
func (n *Network) chooseCells(chooser *facilityChooser, cells [][]Cell, reason *int) {
	for _, row := range cells {
		for _, cell := range row {
			n.chooseLocated(chooser, cell.Missing, reason)
		}
	}
}

// chooseLocated chooses each of labels the network can locate.
func (n *Network) chooseLocated(chooser *facilityChooser, labels []string, reason *int) {
	for _, label := range labels {
		if i, ok := n.Locate(label); ok {
			chooser.choose(i, reason)
		}
	}
}

// ViewSuppression is one suppression from the config, as the report lists it.
type ViewSuppression struct {
	// Rule is the rule id or the expectation's name.
	Rule string `json:"rule"`
	// Matches is what it accepts, in words: the facility, the where selector or
	// the connections it names. A category is spelled as the config writes it
	// (see Categories).
	Matches string `json:"matches"`
	// Categories are the categories a connection match names, as a reader knows
	// them, so the page can show the platform id the check matches on beside
	// the reference Matches spells.
	Categories []ViewCategory `json:"categories,omitempty"`
	Reason     string         `json:"reason"`
	// Until is its last day, YYYY-MM-DD. The view carries the date and not
	// "ends soon": that depends on the day the page is read, and the view holds
	// no clock.
	Until string `json:"until,omitempty"`
	// Count is how many findings it suppressed in this snapshot, each counted
	// for the first suppression that accepts it. An expired one has none.
	Count int `json:"count"`
}

// viewSuppressions lists the suppressions in force with the number of findings
// each accepted (by[k] is the one that took the k-th suppressed finding), and
// the expired ones apart.
func viewSuppressions(inForce []Suppression, by []int, expired []Suppression, categories viewCategories) (live, gone []ViewSuppression) {
	if len(inForce) > 0 {
		live = make([]ViewSuppression, len(inForce))
		for i, suppression := range inForce {
			live[i] = viewSuppression(suppression, categories)
		}
		for _, i := range by {
			live[i].Count++
		}
	}
	for _, suppression := range expired {
		gone = append(gone, viewSuppression(suppression, categories))
	}
	return live, gone
}

func viewSuppression(suppression Suppression, categories viewCategories) ViewSuppression {
	out := ViewSuppression{Rule: suppression.Rule, Reason: suppression.Reason}
	out.Matches, out.Categories = suppression.written(categories)
	if !suppression.Until.IsZero() {
		out.Until = suppression.Until.Format(time.DateOnly)
	}
	return out
}

// written is what the suppression accepts, in words, from its own fields:
// "facility BER-01", "where address.country=DE", "connections from role
// supplier to facilities XD-01". The categories of a connection match are
// spelled as the config writes them, and returned as a reader knows them.
func (s Suppression) written(categories viewCategories) (string, []ViewCategory) {
	switch {
	case s.Connection != nil:
		return s.Connection.written(categories)
	case len(s.Where) > 0:
		return "where " + whereString(s.Where), nil
	default:
		return "facility " + s.Facility, nil
	}
}

// String spells the match in words, for a person reading a report.
func (m ConnectionMatch) String() string {
	words, _ := m.written(nil)
	return words
}

// written is String with each category spelled as categories gives it. A
// category the snapshot does not know keeps its id: it is the only name fft
// has for it.
func (m ConnectionMatch) written(categories viewCategories) (string, []ViewCategory) {
	parts := []string{"connections"}
	if m.From != nil {
		parts = append(parts, "from "+m.From.String())
	}
	if m.To != nil {
		parts = append(parts, "to "+m.To.String())
	}
	var refs []ViewCategory
	if m.Categories != nil {
		var spelled []string
		refs, spelled = categories.spell(m.Categories)
		parts = append(parts, "in categories "+strings.Join(spelled, ", "))
	}
	return strings.Join(parts, " "), refs
}

// String spells the end in words: its role, or its selector's fields.
func (e ConnectionEnd) String() string {
	if !e.namesSet() {
		return "role " + e.Role
	}
	var parts []string
	if e.Type != "" {
		parts = append(parts, "type "+e.Type)
	}
	if e.Facilities != nil {
		parts = append(parts, "facilities "+strings.Join(e.Facilities, ", "))
	}
	if len(e.Where) > 0 {
		parts = append(parts, "where "+whereString(e.Where))
	}
	return strings.Join(parts, " ")
}

// whereString is a where selector as key=value pairs, sorted by key so the
// same config gives the same words.
func whereString(where map[string]string) string {
	pairs := make([]string, 0, len(where))
	for _, key := range sortedStrings(where) {
		pairs = append(pairs, key+"="+where[key])
	}
	return strings.Join(pairs, ", ")
}
