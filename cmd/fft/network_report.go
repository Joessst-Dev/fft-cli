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
outlier rule reports, is the dark row. Choose a cell to list the stores it
misses.

Choose a store to see its neighbourhood: every connection that could lead to
it, as 'fft network reach' lists them, drawn in bundles of the same kind of
source, result and reason. Where one context entry shuts out two thousand
connections, that is one line. It explains the facilities --facility and
--explain ask for first, then every facility a finding names, then the stores
the cells list, up to --max-facilities, and the page says how many it explains
for each reason. Type an id it does not explain and it says so, with the
'fft network reach' line that explains it.

--explain takes a selector as 'fft network coverage --from' does: role:<name>,
or type:<TYPE>, <field>=<value> and facility ids, comma-separated, which all
must match; repeat it for any of them. Each explained facility adds a few
kilobytes to the page, and stderr says how large it is.

  fft network report
  fft network report --facility BER-01 --out gaps.html
  fft network report --explain role:hub --explain type:SUPPLIER
  fft network report -o json | jq '.coverage[] | select(.kind == "hub")'

Every number is the check's own, from the same snapshot and fft-network.yaml;
the page only draws them. It is one file with nothing to fetch: it needs no
server, works offline, and its Content-Security-Policy forbids it any request.

The report holds the tenant's network, as the snapshot does. It is written
next to the snapshot, in the cache directory, readable by its owner only; keep
it out of a repository. stdout carries its path, or with -o json the data the
page draws (--out - prints the page instead, so it cannot be
combined with -o json). It sends no request, and exits 0 whatever it shows: 'fft network
check' is the gate.`

func newNetworkReportCmd(deps *Deps) *cobra.Command {
	var (
		snapshot      string
		configPath    string
		out           string
		facilities    []string
		explain       []string
		maxFacilities int
	)

	cmd := &cobra.Command{
		Use:   "report",
		Short: "Draw a network snapshot as a self-contained HTML page",
		Long:  networkReportLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error {
			// Both want stdout, for different things: the page, or the data the
			// page draws. Silently picking one hands an agent markup where it
			// asked for JSON.
			if out == "-" && deps.Printer.Format() != output.Table {
				return exitcode.UsageError{Err: fmt.Errorf(
					"--out - prints the page on stdout; it cannot be combined with -o %s", deps.Printer.Format())}
			}
			if maxFacilities < 1 {
				return exitcode.UsageError{Err: fmt.Errorf("--max-facilities must be at least 1, not %d", maxFacilities)}
			}
			ends, err := parseExplain(explain)
			if err != nil {
				return err
			}
			path, err := snapshotPath(deps, snapshot)
			if err != nil {
				return err
			}
			s, err := network.Load(path)
			if err != nil {
				return err
			}
			n := network.New(s)

			cfg := network.DefaultConfig()
			lf, err := loadNetworkConfig(configPath, cmd.Flags().Changed("config"), n)
			if err != nil {
				return err
			}
			if lf != nil {
				cfg = lf.Settings(time.Now())
			}

			opts := network.ViewOptions{FFTVersion: buildinfo.Version, MaxFacilities: maxFacilities}
			for _, ref := range facilities {
				i, ok := n.Locate(ref)
				if !ok {
					return exitcode.UsageError{Err: fmt.Errorf("%s is not a facility in the snapshot %s", ref, path)}
				}
				opts.Facilities = append(opts.Facilities, i)
			}
			picked, err := selectExplained(deps, n, cfg, path, explain, ends)
			if err != nil {
				return err
			}
			opts.Facilities = append(opts.Facilities, picked...)

			v := n.View(cfg, opts)
			page, err := network.RenderReport(v)
			if err != nil {
				return err
			}
			describeReport(deps, v)
			describeExplained(deps, v, len(page), len(explain) > 0)
			describeSkipped(deps, v.Skipped)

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
			raw, err := json.Marshal(v)
			if err != nil {
				return err
			}
			return deps.Printer.RenderRaw(output.Rows{}, raw)
		},
	}

	f := cmd.Flags()
	f.StringVar(&out, "out", "", "Write the page here instead of next to the snapshot; '-' prints it on stdout")
	f.StringArrayVar(&facilities, "facility", nil,
		"Explain this facility's connections too, by tenant id or platform id (repeatable)")
	f.StringArrayVar(&explain, "explain", nil,
		"Explain the connections of every facility this selector picks too: role:<name>, or type:<TYPE>, "+
			"<field>=<value> and facility ids, comma-separated, which all must match (repeat for any of them)")
	f.IntVar(&maxFacilities, "max-facilities", network.DefaultMaxFacilities,
		"Explain at most this many facilities' connections")
	f.StringVar(&snapshot, "snapshot", "", "Read this snapshot instead of the project's file in the cache directory")
	f.StringVar(&configPath, "config", network.DefaultConfigFile, "The config file to follow, when it exists")

	return cmd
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

// enclosingRepo is the root of the git working tree path would be written
// into, or "" when there is none. A report is the tenant's whole network, and
// a file in a working tree is one 'git add .' away from a public repository.
func enclosingRepo(path string) string {
	abs, err := filepath.Abs(path)
	if err != nil {
		return ""
	}
	for dir := filepath.Dir(abs); ; {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return dir
		} else if !errors.Is(err, fs.ErrNotExist) {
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
func describeReport(deps *Deps, v network.View) {
	findings := 0
	for _, c := range v.Findings {
		findings += c
	}
	deps.Printer.Notef("%s in %s, %s of order; %s (fft network check lists them).",
		countOf(v.Counts.Stores, "store"), countOf(len(v.Peers), "peer group"),
		countOf(len(v.Profiles), "kind"), countOf(findings, "finding"))
	if v.Omitted > 0 {
		deps.Printer.Notef("It explains the connections of %d facilities; %d more are left out "+
			"(--max-facilities), and fft network reach --to <facility> explains any of them.",
			len(v.Neighbourhoods), v.Omitted)
	}
}

// parseExplain reads --explain: each value one selector, its items
// comma-separated and read as --from reads them, so that a selector means the
// same in every command that takes one.
func parseExplain(values []string) ([]network.ConnectionEnd, error) {
	ends := make([]network.ConnectionEnd, 0, len(values))
	for _, v := range values {
		// The same CSV reading pflag gives --from, so a quoted item may hold a comma.
		items, err := csv.NewReader(strings.NewReader(v)).Read()
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, exitcode.UsageError{Err: fmt.Errorf("--explain %q: %w", v, err)}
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
func selectExplained(deps *Deps, n *network.Network, cfg network.Config, path string,
	values []string, ends []network.ConnectionEnd) ([]int, error) {
	var picked []int
	for k, end := range ends {
		for _, id := range end.Facilities {
			if _, ok := n.Locate(id); !ok {
				return nil, exitcode.UsageError{Err: fmt.Errorf("--explain %q: %s is not a facility in the snapshot %s",
					values[k], id, path)}
			}
		}
		sel, err := n.Selected(cfg, end)
		if errors.Is(err, network.ErrBadQuery) {
			return nil, exitcode.UsageError{Err: fmt.Errorf("--explain %q: %w", values[k], err)}
		}
		if err != nil {
			return nil, err
		}
		if len(sel) == 0 {
			deps.Printer.Notef("--explain %s picks no facility.", values[k])
		}
		picked = append(picked, sel...)
	}
	return picked, nil
}

// largePage is the size past which a report is slow to open. The page is one
// file a browser parses whole, and each explained facility adds a few kilobytes.
const largePage = 10 * 1000 * 1000

// describeExplained says on stderr which facilities the page explains, by why,
// and how large the page is: a selector such as --explain role:store can make a
// page a browser struggles to open.
func describeExplained(deps *Deps, v network.View, size int, explain bool) {
	e := v.Explained
	explained := "1 facility"
	if len(v.Neighbourhoods) != 1 {
		explained = fmt.Sprintf("%d facilities", len(v.Neighbourhoods))
	}
	deps.Printer.Notef("The page explains the connections of %s: %d asked for, %d a finding names, "+
		"%d a coverage cell lists. It is %s.", explained, e.Asked, e.Findings, e.Cells, byteSize(size))
	if explain && size > largePage {
		deps.Printer.Notef("A page this large is slow to open; a narrower --explain or a lower --max-facilities makes it smaller.")
	}
}

// byteSize spells a size in bytes the way a file manager does, in powers of 1000.
func byteSize(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d bytes", n)
	case n < 1000*1000:
		return fmt.Sprintf("%.1f kB", float64(n)/1000)
	default:
		return fmt.Sprintf("%.1f MB", float64(n)/1000/1000)
	}
}
