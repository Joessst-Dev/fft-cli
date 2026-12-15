package main

import (
	"encoding/csv"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/atomicfile"
	"github.com/Joessst-Dev/fft-cli/internal/buildinfo"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const networkReportLong = `Draw a network snapshot as a page you open in a browser.

The page shows what 'fft network check' assumed (the hubs, the peer groups, the
kinds of order) and a coverage heatmap: one row per peer group of stores, one
column per kind of order, each cell the share of the group's stores a hub (or a
supplier, or any source) reaches. A gap most of a country shares, which no
outlier rule reports, is the dark row. A flag counts the missing stores a
finding names about the cell's sources: no-source, peer-coverage, or an
expectation's reachableFrom. Choose a cell to list the stores it misses, each
with why: a line per source of the heatmap, the reasons 'fft network reach
--to' gives ("HUB-02: excluded: FACILITY NOT lists it"), or for a large set of
sources, the sources bundled by what their connections do. A kind of order is
named as fft-network.yaml writes it: its name, or its tags and its categories
by tenant:<tenantCategoryId> with their names, when the snapshot has them.
Under "Findings by rule" each rule opens into its findings, every one 'fft
network check' reports, with the facility's name, the evidence and the next
step, a filter by rule and a search over ids and names.

Kinds of order whose cells are the same in every peer group share one column,
labelled as 'fft network coverage' labels a folded line ("every profile", or
"restock DE, restock AT +3 more"), so thirty kinds of order that differ in two
are three columns. "Show every profile" gives each its own column again.

The heatmap's source can also be each hub on its own, each custom role, and
each set of sources an expectation's reachableFrom names: "some hub" hides a
store HUB-02 misses while HUB-01 reaches it. These count what 'fft network
coverage --from <source>' counts: a store counts as reached when some member
reaches it, and reach that depends on an item's category or the recipient's
address does not count. The page carries at most 50 of them, and says which
sources it leaves out.

"Reached within [any | 1 | 2 | 3 | 5] days" counts every heatmap at a transit
limit: a cell within 2 days equals 'fft network coverage --from <source>
--max-transit-days 2' for its group and kind of order, and a connection without
a transit time counts at no limit. The limits are 1, 2, 3 and 5 days and every
maxTransitDays the config's expectations use, up to 8 (the expectations' first).
At any transit time a cell shows its transit range ("1-2 d"); at a limit, its
detail lists the stores reached only beyond it, each with its fastest transit,
apart from the stores not reached at all. The check's flags stay with the
stores not reached at all: a store reached only beyond the limit carries no flag
here, even when an expectation with a maxTransitDays reports it (see the
Expectations and Findings).

The header says when the snapshot was taken, in UTC and how long ago (worked
out when the page is opened, so the file itself holds no clock time), its
--scope, and which fft took it and which drew the page. A snapshot of --scope
managed is marked incomplete there, with what the scope left out.

Choose a store to see its neighbourhood: every connection that could lead to
it, as 'fft network reach' lists them, drawn in bundles of the same kind of
source, result and reason. Where one context entry shuts out two thousand
connections, that is one line. It explains the facilities --facility and
--explain ask for first, then every facility a finding names, then the stores
the cells list, up to --max-facilities, and the page says how many it explains
for each reason. Type an id it does not explain and it says whether that is a
facility of the snapshot, which it names, or no facility at all, and for a
real one gives the 'fft network reach' line that explains it.

--explain takes a selector as 'fft network coverage --from' does: role:<name>,
or type:<TYPE>, <field>=<value> and facility ids, comma-separated, which all
must match; repeat it for any of them. Each explained facility adds to the page,
less where stores share the same connections, which the page stores once, and
stderr says how large it is.

With a config file, an Expectations section lists every expectation in force,
the base file's included: the stores it is about, what it requires, the kinds of
order its profiles: covers, and how many stores hold and fail it, counted from
the expect findings 'fft network check' reports. Failing expectations come
first, the ones that hold are folded away. Its details list each failing store
with the finding's reason, a suppressed one marked as such with the
suppression's reason. One the check could not judge is marked not checked.

With a config file, it lists each suppression in force: the rule, what it
matches, its reason, its until date and how many findings it suppressed, which
add up to the header's count. One whose date is within 30 days of the day the
page is opened is marked; expired ones, which suppress nothing, are listed apart.

  fft network report
  fft network report --baseline check.json
  fft network report --facility BER-01 --out gaps.html
  fft network report --explain role:hub --explain type:SUPPLIER
  fft network report -o json | jq '.coverage[] | select(.kind == "hub")'

With --baseline, the page is set against an earlier check as 'fft network
check --baseline' sets it, by the same rules: the header counts what is new and
resolved since that file, each new finding is marked, each rule folds away the
findings it no longer makes, and a filter shows only the new ones. Each
expectation counts its new and resolved findings. A baseline it cannot match is
refused with exit 3, as the check refuses it.

Every number is the check's own, from the same snapshot and config file; the
page only draws them, and names the config file (and any base it extends) it
was drawn with. It is one file with nothing to fetch: it needs no server, works
offline, and its Content-Security-Policy forbids it any request.

The report holds the tenant's network, as the snapshot does. It is written
next to the snapshot, in the cache directory, readable by its owner only; keep
it out of a repository. stdout carries its path, or with -o json the data the
page draws (--out - prints the page instead, so it cannot be
combined with -o json). It sends no request, and exits 0 whatever it shows: 'fft network
check' is the gate.`

func newNetworkReportCmd(deps *Deps) *cobra.Command {
	var opts networkReportOptions

	cmd := &cobra.Command{
		Use:   "report",
		Short: "Draw a network snapshot as a self-contained HTML page",
		Long:  networkReportLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error {
			return runNetworkReport(cmd, deps, &opts)
		},
	}

	opts.cpuProfile = cpuProfileFlag(cmd)
	flags := cmd.Flags()
	flags.StringVar(&opts.out, "out", "", "Write the page here instead of next to the snapshot; '-' prints it on stdout")
	flags.StringArrayVar(&opts.facilities, "facility", nil,
		"Explain this facility's connections too, by tenant id or platform id (repeatable)")
	flags.StringArrayVar(&opts.explain, "explain", nil,
		"Explain the connections of every facility this selector picks too: role:<name>, or type:<TYPE>, "+
			"<field>=<value> and facility ids, comma-separated, which all must match (repeat for any of them)")
	flags.IntVar(&opts.maxFacilities, "max-facilities", network.DefaultMaxFacilities,
		"Explain at most this many facilities' connections")
	flags.StringVar(&opts.snapshotFlag, "snapshot", "", "Read this snapshot instead of the project's file in the cache directory")
	flags.StringVar(&opts.configPath, "config", network.DefaultConfigFile, "The config file to follow, when it exists")
	flags.StringVar(&opts.baseline, "baseline", "",
		"Compare with the output of an earlier check, and mark what changed")

	return cmd
}

// networkReportOptions holds the flags of fft network report.
type networkReportOptions struct {
	snapshotFlag  string
	configPath    string
	out           string
	facilities    []string
	explain       []string
	maxFacilities int
	baseline      string
	cpuProfile    *string
}

// runNetworkReport is fft network report once its flags are parsed.
func runNetworkReport(cmd *cobra.Command, deps *Deps, opts *networkReportOptions) error {
	// Both want stdout, for different things: the page, or the data the
	// page draws. Silently picking one hands an agent markup where it
	// asked for JSON.
	if opts.out == "-" && deps.Printer.Format() != output.Table {
		return exitcode.UsageError{Err: fmt.Errorf(
			"--out - prints the page on stdout; it cannot be combined with -o %s", deps.Printer.Format())}
	}
	if opts.maxFacilities < 1 {
		return exitcode.UsageError{Err: fmt.Errorf("--max-facilities must be at least 1, not %d", opts.maxFacilities)}
	}
	ends, err := parseExplain(opts.explain)
	if err != nil {
		return err
	}
	stop, err := startCPUProfile(deps, *opts.cpuProfile)
	if err != nil {
		return err
	}
	defer stop()
	// Read before the snapshot, as 'check --baseline' does: a baseline
	// that cannot be matched fails at once, with the check's own error.
	var base *network.Baseline
	if opts.baseline != "" {
		if base, err = network.ReadBaseline(opts.baseline); err != nil {
			return err
		}
	}
	path, err := snapshotPath(deps, opts.snapshotFlag)
	if err != nil {
		return err
	}
	snapshot, err := network.Load(path)
	if err != nil {
		return err
	}
	graph := network.New(snapshot)

	view, err := reportView(cmd, deps, graph, opts, path, ends, base)
	if err != nil {
		return err
	}
	page, err := network.RenderReport(view)
	if err != nil {
		return err
	}
	describeReport(deps, view)
	if viewBaseline := view.Baseline; viewBaseline != nil {
		describeBaseline(deps, base.Path, viewBaseline.Counts, viewBaseline.NotCompared, viewBaseline.NowSuppressed)
	}
	describeExplained(deps, view, len(page), len(opts.explain) > 0)
	describeSkipped(deps, view.Skipped)

	return writeReport(deps, opts.out, path, page, view)
}

// reportView is the view the page draws: the config file followed, and the
// facilities --facility and --explain ask to have explained.
func reportView(cmd *cobra.Command, deps *Deps, graph *network.Network, opts *networkReportOptions,
	path string, ends []network.ConnectionEnd, base *network.Baseline,
) (network.View, error) {
	networkConfig := network.DefaultConfig()
	viewOptions := network.ViewOptions{FFTVersion: buildinfo.Version, MaxFacilities: opts.maxFacilities}
	loaded, err := loadNetworkConfig(opts.configPath, cmd.Flags().Changed("config"), graph)
	if err != nil {
		return network.View{}, err
	}
	if loaded != nil {
		// One clock for both halves, so a suppression is in force or
		// expired, never both or neither.
		now := time.Now()
		networkConfig = loaded.Settings(now)
		viewOptions.ExpiredSuppressions = loaded.ExpiredSuppressions(now)
		viewOptions.ConfigFile, viewOptions.ConfigBase = reportConfigNames(loaded)
	}

	for _, ref := range opts.facilities {
		i, ok := graph.Locate(ref)
		if !ok {
			return network.View{}, exitcode.UsageError{Err: fmt.Errorf("%s is not a facility in the snapshot %s", ref, path)}
		}
		viewOptions.Facilities = append(viewOptions.Facilities, i)
	}
	picked, err := selectExplained(deps, graph, networkConfig, path, opts.explain, ends)
	if err != nil {
		return network.View{}, err
	}
	viewOptions.Facilities = append(viewOptions.Facilities, picked...)
	if base != nil {
		viewOptions.Baseline, viewOptions.BaselineSource = base, pageName(base.Path)
	}
	return graph.View(networkConfig, viewOptions), nil
}

// writeReport puts the page where --out says, and says where it went.
func writeReport(deps *Deps, out, path string, page []byte, view network.View) error {
	if out == "-" {
		_, err := deps.Printer.Out().Write(page)
		return err
	}
	if out == "" {
		out = reportPathFor(path)
	}
	if repo := enclosingRepo(out); repo != "" {
		deps.Printer.Warnf("%s is inside the repository at %s. The report holds the tenant's network; "+
			"keep it out of version control.", out, repo)
	}
	// Owner-only, as the snapshot it was drawn from.
	if err := atomicfile.Write(out, page); err != nil {
		return fmt.Errorf("write %s: %w", out, err)
	}

	// Said in every format: under -o json stdout is the data, and this is
	// the only place the page's path is told.
	deps.Printer.Notef("Report written to %s; open it in a browser.", out)
	if deps.Printer.Format() == output.Table {
		_, err := fmt.Fprintln(deps.Printer.Out(), out)
		return err
	}
	raw, err := json.Marshal(view)
	if err != nil {
		return err
	}
	return deps.Printer.RenderRaw(output.Rows{}, raw)
}

// reportPathFor is where the report of the snapshot at path goes by default:
// beside it, so it lives where the snapshot does — the cache directory, unless
// the snapshot was put elsewhere on purpose.
func reportPathFor(path string) string {
	for _, ext := range []string{".snapshot.json.gz", ".json.gz", ".gz"} {
		if base, ok := strings.CutSuffix(path, ext); ok {
			return base + ".report.html"
		}
	}
	return path + ".report.html"
}

// reportConfigNames is how the page names the config file and the base it
// extends: the file as --config gave it, the base as its extends: wrote it.
// The page is a file people pass around, so neither is made absolute, which
// would carry the user's home directory along; an absolute --config is named
// by its file name for the same reason.
func reportConfigNames(loaded *network.LoadedFile) (file, base string) {
	file = pageName(loaded.Path)
	if loaded.Base == "" {
		return file, ""
	}
	// Base is the config's directory joined with what extends: says, so this
	// takes the join back off.
	rel, err := filepath.Rel(filepath.Dir(loaded.Path), loaded.Base)
	if err != nil {
		return file, filepath.Base(loaded.Base)
	}
	return file, filepath.ToSlash(rel)
}

// pageName is how the page names a file the user gave on the command line: as
// given, or by its file name when that was absolute, which would carry the
// user's home directory into a file people pass around.
func pageName(path string) string {
	if filepath.IsAbs(path) {
		return filepath.Base(path)
	}
	return path
}

// enclosingRepo is the root of the git working tree path would be written
// into, or "" when there is none. A report is the tenant's whole network, and
// a file in a working tree is one 'git add .' away from a public repository.
func enclosingRepo(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	for dir := filepath.Dir(abs); ; {
		_, err := os.Stat(filepath.Join(dir, ".git"))
		if err == nil {
			return dir
		}
		if !errors.Is(err, fs.ErrNotExist) {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// describeReport says on stderr what the page will show, and that the check,
// not the report, is what decides.
func describeReport(deps *Deps, view network.View) {
	findings := 0
	for _, count := range view.Findings {
		findings += count
	}
	deps.Printer.Notef("%s in %s, %s of order; %s (fft network check lists them).",
		countOf(view.Counts.Stores, "store"), countOf(len(view.Peers), "peer group"),
		countOf(len(view.Profiles), "kind"), countOf(findings, "finding"))
	if view.Omitted > 0 {
		deps.Printer.Notef("It explains the connections of %d facilities; %d more are left out "+
			"(--max-facilities), and fft network reach --to <facility> explains any of them.",
			len(view.Neighbourhoods), view.Omitted)
	}
	describeSourcesLeftOut(deps, view)
}

// maxSourcesNamed is how many left-out heatmap sources stderr names; the page
// names them all.
const maxSourcesNamed = 10

// describeSourcesLeftOut names the heatmap sources the page has no matrix for,
// so a source missing from its picker is never taken for one it forgot.
//
// A source is named by the --from argument that measures it, not by its label: a
// role's label is a bare name that --from reads as a facility id, and
// 'coverage --from xd' answers an empty table with exit 0 instead of an error.
func describeSourcesLeftOut(deps *Deps, view network.View) {
	if len(view.SourcesOmitted) > 0 {
		names := leftOutNames(view.SourcesOmitted, true)
		if len(names) > maxSourcesNamed {
			names = append(names[:maxSourcesNamed:maxSourcesNamed], "…")
		}
		deps.Printer.Notef("The heatmap shows %d sources on their own; %d more are left out, and "+
			"fft network coverage --from <source> measures any of them: %s.",
			network.MaxSourceMatrices, len(view.SourcesOmitted), strings.Join(names, "; "))
	}
	if len(view.SourcesUnread) > 0 {
		deps.Printer.Notef("The heatmap has no view of %s: the snapshot's scope did not read their connections.",
			strings.Join(leftOutNames(view.SourcesUnread, false), "; "))
	}
}

// leftOutNames is each source as its --from argument (with the flag, when
// asked), or, where it has no portable spelling, as its label and what to name
// by hand.
func leftOutNames(sources []network.LeftOutSource, flag bool) []string {
	out := make([]string, len(sources))
	for i, source := range sources {
		switch {
		case source.From != "" && flag:
			out[i] = "--from " + source.From
		case source.From != "":
			out[i] = source.From
		case source.Group == network.SourceGroupExpectations:
			out[i] = source.Label + " (the sources its reachableFrom names)"
		default:
			out[i] = source.Label + " (no --from spelling: name its facilities)"
		}
	}
	return out
}

// parseExplain reads --explain: each value one selector, its items
// comma-separated and read as --from reads them, so that a selector means the
// same in every command that takes one.
func parseExplain(values []string) ([]network.ConnectionEnd, error) {
	ends := make([]network.ConnectionEnd, 0, len(values))
	for _, value := range values {
		// The same CSV reading pflag gives --from, so a quoted item may hold a comma.
		items, err := csv.NewReader(strings.NewReader(value)).Read()
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, exitcode.UsageError{Err: fmt.Errorf("--explain %q: %w", value, err)}
		}
		end, err := parseEndFlag("--explain", items)
		if err != nil {
			return nil, err
		}
		ends = append(ends, end)
	}
	return ends, nil
}

// selectExplained is the facilities each --explain selector picks, in the order
// given. A selector is refused the way 'fft network coverage --from' refuses it,
// and one that picks nothing is said on stderr: it is no mistake, but a page
// that explains nothing more looks like one.
func selectExplained(deps *Deps, graph *network.Network, networkConfig network.Config, path string,
	values []string, ends []network.ConnectionEnd) ([]int, error) {
	var picked []int
	for i, end := range ends {
		if err := checkExplainedFacilities(graph, end, values[i], path); err != nil {
			return nil, err
		}
		sel, err := graph.Selected(networkConfig, end)
		if errors.Is(err, network.ErrBadQuery) {
			return nil, exitcode.UsageError{Err: fmt.Errorf("--explain %q: %w", values[i], err)}
		}
		if err != nil {
			return nil, err
		}
		if len(sel) == 0 {
			deps.Printer.Notef("--explain %s picks no facility.", values[i])
		}
		picked = append(picked, sel...)
	}
	return picked, nil
}

// largePage is the size past which a report is slow to open. The page is one
// file a browser parses whole, and each explained facility adds to it; the sets of
// connections that stores share are written once, so a facility costs most when
// its connections are its own.
const largePage = 10 * 1000 * 1000

// checkExplainedFacilities refuses an --explain naming a facility the snapshot
// does not have.
func checkExplainedFacilities(graph *network.Network, end network.ConnectionEnd, value, path string) error {
	for _, id := range end.Facilities {
		if _, ok := graph.Locate(id); !ok {
			return exitcode.UsageError{Err: fmt.Errorf("--explain %q: %s is not a facility in the snapshot %s",
				value, id, path)}
		}
	}
	return nil
}

// describeExplained says on stderr which facilities the page explains, by why,
// and how large the page is: a selector such as --explain role:store can make a
// page a browser struggles to open.
func describeExplained(deps *Deps, view network.View, size int, explain bool) {
	explainedCounts := view.Explained
	explained := "1 facility"
	if len(view.Neighbourhoods) != 1 {
		explained = fmt.Sprintf("%d facilities", len(view.Neighbourhoods))
	}
	deps.Printer.Notef("The page explains the connections of %s: %d asked for, %d a finding names, "+
		"%d a coverage cell lists. It is %s.", explained, explainedCounts.Asked, explainedCounts.Findings, explainedCounts.Cells, byteSize(size))
	if explain && size > largePage {
		deps.Printer.Notef("A page this large is slow to open; a narrower --explain or a lower --max-facilities makes it smaller.")
	}
}

// byteSize spells a size in bytes the way a file manager does, in powers of 1000.
func byteSize(size int) string {
	switch {
	case size < 1000:
		return fmt.Sprintf("%d bytes", size)
	case size < 1000*1000:
		return fmt.Sprintf("%.1f kB", float64(size)/1000)
	default:
		return fmt.Sprintf("%.1f MB", float64(size)/1000/1000)
	}
}
