package main

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

const networkDiffLong = `Compare two network snapshots: two tenants, or one tenant over time.

"What is different between test and production?" and "what changed since last
week?" are the same question. This reads two snapshot files, matches them by the
names people gave things, and says what differs. It sends no request.

  fft network diff --base prod.snapshot.json.gz --other test.snapshot.json.gz
  fft network diff --base last-week.snapshot.json.gz      # --other: the project's current snapshot
  fft network diff --base a.json.gz --other b.json.gz --fields status,customAttributes.kind
  fft network diff --base a.json.gz --other b.json.gz --from HUB-01,HUB-02 -o json

Nothing is matched by platform id, which differs between tenants. A facility is
the same facility when its tenantFacilityId is (a facility without one is matched
by its platform id), a group when its tenant group id is, and a category when its
tenantCategoryId is. Three sections follow:

  facility    a facility only one side has, or one whose fields differ; --fields
              names them (status, type, name, address.country, address.postalCode
              or customAttributes.<key>; default status,type,address.country)
  connection  per source: how many connections each side has, and which differ. A
              connection has no key of its own, so it is the same connection when
              its source, its target and the kinds of entry in its context are the
              same. Among several of one shape, the ones that share the most values
              are paired. A FACILITY list that is shorter on one side names the
              facilities it misses, by tenant id, not two lists of ids.
  reach       per source, group of stores and kind of order: how many stores each
              side reaches and within how many days, and which stores only one side
              reaches. --from names the sources as 'fft network coverage' does; the
              default is the role hub, taken from either side.

Without declared profiles each side's kinds of order are inferred from its own
connections and orders, and the two are compared on the union of them, as tag-only
profiles that mean the same on any tenant. With declared profiles in --config, the
i-th profile of one side is compared with the i-th of the other, each side's
categories resolved against its own snapshot. --config (default fft-network.yaml)
is read once per side.

The table has one row per difference, with the columns SECTION SUBJECT FIELD BASE
OTHER, so 'grep ^reach' picks out one section. Reach rows whose profiles differ the
same way are folded into "every profile"; -o json has the whole document, with both
sides' values and one record per profile. A connection or reach row one side has
and the other lacks shows "-" there.

Exit 0 means the comparison ran, whatever it found: a test tenant is expected to
differ from production, and a difference is not a problem. A source whose
connections one snapshot's scope did not read is not compared, and stderr says so.`

// maxDiffListed is how many facilities a table cell names before it counts the
// rest.
const maxDiffListed = 5

func newNetworkDiffCmd(deps *Deps) *cobra.Command {
	var (
		base       string
		other      string
		configPath string
		fields     []string
		from       []string
	)

	cmd := &cobra.Command{
		Use:   "diff --base <snapshot> [--other <snapshot>]",
		Short: "Compare two snapshots: two tenants, or one tenant over time",
		Long:  networkDiffLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error {
			if err := requireFlag(cmd, "base"); err != nil {
				return err
			}
			for _, f := range fields {
				if !network.ValidDiffField(f) {
					return exitcode.UsageError{Err: fmt.Errorf(
						"--fields %q: want status, type, name, address.country, address.postalCode or customAttributes.<key>", f)}
				}
			}
			var end network.ConnectionEnd
			if cmd.Flags().Changed("from") {
				var err error
				if end, err = parseEnd(from); err != nil {
					return err
				}
			}

			otherPath, err := snapshotPath(deps, other)
			if err != nil {
				return err
			}
			baseSnap, err := network.Load(base)
			if err != nil {
				return err
			}
			otherSnap, err := network.Load(otherPath)
			if err != nil {
				return err
			}
			bn, on := network.New(baseSnap), network.New(otherSnap)
			describeDiffSide(deps, "base", base, baseSnap)
			describeDiffSide(deps, "other", otherPath, otherSnap)

			for _, id := range end.Facilities {
				_, inBase := bn.Locate(id)
				_, inOther := on.Locate(id)
				if !inBase && !inOther {
					return exitcode.UsageError{Err: fmt.Errorf("%s is not a facility in either snapshot", id)}
				}
			}

			named := cmd.Flags().Changed("config")
			baseCfg, err := diffConfig(deps, configPath, named, bn, "")
			if err != nil {
				return err
			}
			otherCfg, err := diffConfig(deps, configPath, named, on, "other snapshot: ")
			if err != nil {
				return err
			}

			d, err := network.Diff(bn, on, baseCfg, otherCfg, network.DiffOptions{Fields: fields, From: end})
			if errors.Is(err, network.ErrBadQuery) {
				return exitcode.UsageError{Err: err}
			}
			if err != nil {
				return err
			}
			d.Base.Path, d.Other.Path = base, otherPath

			describeDiff(deps, d)
			table := diffTable(d)
			// The document is one object, so -o json prints it whole even when
			// nothing differs: Empty would print [], which is a list's answer.
			if len(table.Rows) == 0 && deps.Printer.Format() == output.Table {
				return deps.Printer.Empty("differences")
			}
			return deps.Printer.Render(table, d)
		},
	}

	f := cmd.Flags()
	f.StringVar(&base, "base", "", "The snapshot to compare from")
	f.StringVar(&other, "other", "", "The snapshot to compare with (default: the project's current snapshot)")
	f.StringSliceVar(&fields, "fields", network.DefaultDiffFields,
		"The facility fields to compare: status, type, name, address.country, address.postalCode, customAttributes.<key>")
	f.StringSliceVar(&from, "from", nil,
		"The sources whose reach is compared: role:<name>, or type:<TYPE>, <field>=<value> and facility ids (default: role:hub)")
	f.StringVar(&configPath, "config", network.DefaultConfigFile,
		"The config file whose roles, declared profiles and peers.by to use, when it exists")

	return cmd
}

// diffConfig reads the config against one snapshot, so that a category it names
// by tenantCategoryId is that snapshot's own. What it pins that the snapshot
// lacks is warned about once per side, the second prefixed.
func diffConfig(deps *Deps, path string, named bool, n *network.Network, prefix string) (network.Config, error) {
	lf, err := loadNetworkConfig(path, named, n)
	if err != nil {
		return network.Config{}, err
	}
	if lf == nil {
		return network.DefaultConfig(), nil
	}
	if prefix == "" {
		describeConfig(deps, lf, n)
	} else {
		for _, p := range lf.Unmatched(n) {
			deps.Printer.Warnf("%s%s: %s", prefix, lf.Path, p)
		}
	}
	return lf.Settings(time.Now()), nil
}

// describeDiffSide says on stderr which snapshot a side is, and warns when its
// scope left some connections unread.
func describeDiffSide(deps *Deps, side, path string, s *network.Snapshot) {
	scope := ""
	if s.Scoped() {
		scope = ", scope " + s.ScopeName()
	}
	deps.Printer.Notef("%s: %s, project %s, taken %s (%s ago%s): %d facilities, %d connections.",
		strings.ToUpper(side[:1])+side[1:], path, s.Source.Project, s.CreatedAt.Format(time.DateTime),
		time.Since(s.CreatedAt).Round(time.Minute), scope, len(s.Facilities), len(s.Edges))
	if unread := s.Unread(); unread != "" {
		deps.Printer.Warnf("The %s snapshot has --scope %s and holds no connections of %s.", side, s.ScopeName(), unread)
	}
}

// describeDiff says on stderr how much differs, and what was left out of the
// comparison.
func describeDiff(deps *Deps, d network.Comparison) {
	deps.Printer.Notef("Facilities: %d differ. Connections: %s differ. Reach: %s differ.",
		len(d.Facilities), countOf(len(d.Connections), "source"), countOf(len(d.Reach), "row"))

	// A source that has reach rows on one side only is a facility or a hub that
	// the other side does not have, or does not have as one.
	var onlyBase, onlyOther []string
	for _, r := range d.Reach {
		switch r.Change {
		case network.DiffOnlyBase:
			onlyBase = append(onlyBase, r.Source)
		case network.DiffOnlyOther:
			onlyOther = append(onlyOther, r.Source)
		}
	}
	for _, s := range []struct {
		side  string
		names []string
	}{{"base", onlyBase}, {"other", onlyOther}} {
		names := slices.Compact(s.names)
		if len(names) > 0 {
			deps.Printer.Notef("Reach is measured in the %s snapshot only for %s: %s.", s.side,
				countOf(len(names), "source"), labelList(names, 10))
		}
	}
	for _, w := range d.Warnings {
		deps.Printer.Warnf("%s.", w)
	}
	describeSkipped(deps, d.Skipped)
}

// diffTable is one table for the three sections, whose first column says which
// a row belongs to.
func diffTable(d network.Comparison) output.Rows {
	table := output.Rows{Headers: []string{"SECTION", "SUBJECT", "FIELD", "BASE", "OTHER"}}
	add := func(section, subject, field, base, other string) {
		table.Rows = append(table.Rows, []string{section, subject, field, base, other})
	}

	for _, f := range d.Facilities {
		switch f.Change {
		case network.DiffOnlyBase:
			add("facility", f.Facility, "present", "yes", "no")
		case network.DiffOnlyOther:
			add("facility", f.Facility, "present", "no", "yes")
		default:
			for _, fd := range f.Fields {
				add("facility", f.Facility, fd.Field, diffDash(fd.Base), diffDash(fd.Other))
			}
		}
	}

	for _, s := range d.Connections {
		if s.Base != s.Other {
			add("connection", s.Source, "connections", fmt.Sprint(s.Base), fmt.Sprint(s.Other))
		}
		for _, c := range s.Connections {
			subject := connectionSubject(s.Source, c)
			switch c.Change {
			case network.DiffOnlyBase:
				add("connection", subject, "present", "yes", "no")
			case network.DiffOnlyOther:
				add("connection", subject, "present", "no", "yes")
			default:
				if slices.Contains(c.Differs, "transit") {
					add("connection", subject, "transit", diffTransit(c.Base.Transit), diffTransit(c.Other.Transit))
				}
				for _, set := range c.Sets {
					add("connection", subject, set.Field, listCell(set.OnlyBase), listCell(set.OnlyOther))
				}
			}
		}
	}

	for _, r := range foldReach(d.Reach) {
		subject := fmt.Sprintf("%s %s %s", r.row.Source, r.row.Group, profileCell(r.profiles, len(d.Profiles)))
		add("reach", subject, "reached", reachCell(r.row.Base), reachCell(r.row.Other))
		if len(r.row.OnlyBase) > 0 || len(r.row.OnlyOther) > 0 {
			add("reach", subject, "stores", listCell(r.row.OnlyBase), listCell(r.row.OnlyOther))
		}
	}
	return table
}

// connectionSubject names a connection by what identifies it: where it leads
// and what its context asks about.
func connectionSubject(source string, c network.ConnectionDiff) string {
	to := c.TargetType
	if c.Target != "*" {
		to += " " + c.Target
	}
	subject := source + " -> " + to
	if len(c.Context) > 0 {
		subject += " (" + strings.Join(c.Context, ", ") + ")"
	}
	return subject
}

func diffDash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

func diffTransit(t *network.Transit) string { return coverageTransit(t, 0) }

// reachCell is what a side reaches: how many stores, and in how many days. A
// side that has no row says so.
func reachCell(r *network.CoverageRow) string {
	if r == nil {
		return "-"
	}
	cell := fmt.Sprintf("%d/%d", r.Reached, r.Size)
	if t := coverageTransit(r.Transit, r.Untimed); t != "-" {
		cell += " " + t
	}
	return cell
}

// listCell names the first few facilities of a list, and counts the whole of it
// when there are more: a hub that loses a country misses thousands of stores.
func listCell(labels []string) string {
	switch {
	case len(labels) == 0:
		return "-"
	case len(labels) <= maxDiffListed:
		return strings.Join(labels, ", ")
	}
	return fmt.Sprintf("%s, … (%d)", strings.Join(labels[:maxDiffListed], ", "), len(labels))
}

// foldedReach is the reach rows of one source and group that differ in the same
// way, so the table can say "every profile" instead of repeating the line.
type foldedReach struct {
	row      network.ReachDiff
	profiles []string
}

// foldReach merges, within each source and group, the rows whose difference is
// the same. Like foldCoverage it is the table's view only: -o json keeps one
// record per profile.
func foldReach(rows []network.ReachDiff) []foldedReach {
	var out []foldedReach
	for _, r := range rows {
		merged := false
		for k := len(out) - 1; k >= 0 && out[k].row.Source == r.Source && out[k].row.Group == r.Group; k-- {
			if sameReachDiff(out[k].row, r) {
				out[k].profiles = append(out[k].profiles, r.Profile)
				merged = true
				break
			}
		}
		if !merged {
			out = append(out, foldedReach{row: r, profiles: []string{r.Profile}})
		}
	}
	return out
}

func sameReachDiff(a, b network.ReachDiff) bool {
	return a.Change == b.Change && sameRow(a.Base, b.Base) && sameRow(a.Other, b.Other) &&
		slices.Equal(a.OnlyBase, b.OnlyBase) && slices.Equal(a.OnlyOther, b.OnlyOther)
}

// sameRow compares two sides' numbers; the profile each row names is not one.
func sameRow(a, b *network.CoverageRow) bool {
	if a == nil || b == nil {
		return a == b
	}
	return sameCoverage(*a, *b)
}
