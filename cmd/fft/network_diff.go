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
	var opts networkDiffOptions

	cmd := &cobra.Command{
		Use:   "diff --base <snapshot> [--other <snapshot>]",
		Short: "Compare two snapshots: two tenants, or one tenant over time",
		Long:  networkDiffLong,
		Args:  usageArgs(cobra.NoArgs),

		RunE: func(cmd *cobra.Command, _ []string) error {
			return runNetworkDiff(cmd, deps, &opts)
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.base, "base", "", "The snapshot to compare from")
	flags.StringVar(&opts.other, "other", "", "The snapshot to compare with (default: the project's current snapshot)")
	flags.StringSliceVar(&opts.fields, "fields", network.DefaultDiffFields,
		"The facility fields to compare: status, type, name, address.country, address.postalCode, customAttributes.<key>")
	flags.StringSliceVar(&opts.from, "from", nil,
		"The sources whose reach is compared: role:<name>, or type:<TYPE>, <field>=<value> and facility ids (default: role:hub)")
	flags.StringVar(&opts.configPath, "config", network.DefaultConfigFile,
		"The config file whose roles, declared profiles and peers.by to use, when it exists")

	return cmd
}

// networkDiffOptions holds the flags of fft network diff.
type networkDiffOptions struct {
	base       string
	other      string
	configPath string
	fields     []string
	from       []string
}

// runNetworkDiff is fft network diff once its flags are parsed.
func runNetworkDiff(cmd *cobra.Command, deps *Deps, opts *networkDiffOptions) error {
	if err := requireFlag(cmd, "base"); err != nil {
		return err
	}
	if err := checkDiffFields(opts.fields); err != nil {
		return err
	}
	var end network.ConnectionEnd
	if cmd.Flags().Changed("from") {
		var err error
		if end, err = parseEnd(opts.from); err != nil {
			return err
		}
	}

	otherPath, err := snapshotPath(deps, opts.other)
	if err != nil {
		return err
	}
	baseSnap, err := network.Load(opts.base)
	if err != nil {
		return err
	}
	otherSnap, err := network.Load(otherPath)
	if err != nil {
		return err
	}
	baseGraph, otherGraph := network.New(baseSnap), network.New(otherSnap)
	describeDiffSide(deps, "base", opts.base, baseSnap)
	describeDiffSide(deps, "other", otherPath, otherSnap)

	for _, id := range end.Facilities {
		_, inBase := baseGraph.Locate(id)
		_, inOther := otherGraph.Locate(id)
		if !inBase && !inOther {
			return exitcode.UsageError{Err: fmt.Errorf("%s is not a facility in either snapshot", id)}
		}
	}

	named := cmd.Flags().Changed("config")
	baseConfig, err := diffConfig(deps, opts.configPath, named, baseGraph, "")
	if err != nil {
		return err
	}
	otherConfig, err := diffConfig(deps, opts.configPath, named, otherGraph, "other snapshot: ")
	if err != nil {
		return err
	}

	diff, err := network.Diff(baseGraph, otherGraph, baseConfig, otherConfig, network.DiffOptions{Fields: opts.fields, From: end})
	if errors.Is(err, network.ErrBadQuery) {
		return exitcode.UsageError{Err: err}
	}
	if err != nil {
		return err
	}
	diff.Base.Path, diff.Other.Path = opts.base, otherPath

	describeDiff(deps, diff)
	table := diffTable(diff)
	// The document is one object, so -o json prints it whole even when
	// nothing differs: Empty would print [], which is a list's answer.
	if len(table.Rows) == 0 && deps.Printer.Format() == output.Table {
		return deps.Printer.Empty("differences")
	}
	return deps.Printer.Render(table, diff)
}

// checkDiffFields refuses a --fields entry that names no facility field.
func checkDiffFields(fields []string) error {
	for _, field := range fields {
		if !network.ValidDiffField(field) {
			return exitcode.UsageError{Err: fmt.Errorf(
				"--fields %q: want status, type, name, address.country, address.postalCode or customAttributes.<key>", field)}
		}
	}
	return nil
}

// diffConfig reads the config against one snapshot, so that a category it names
// by tenantCategoryId is that snapshot's own. What it pins that the snapshot
// lacks is warned about once per side, the second prefixed.
func diffConfig(deps *Deps, path string, named bool, graph *network.Network, prefix string) (network.Config, error) {
	loaded, err := loadNetworkConfig(path, named, graph)
	if err != nil {
		return network.Config{}, err
	}
	if loaded == nil {
		return network.DefaultConfig(), nil
	}
	if prefix == "" {
		describeConfig(deps, loaded, graph)
	} else {
		for _, problem := range loaded.Unmatched(graph) {
			deps.Printer.Warnf("%s%s: %s", prefix, loaded.Path, problem)
		}
	}
	return loaded.Settings(time.Now()), nil
}

// describeDiffSide says on stderr which snapshot a side is, and warns when its
// scope left some connections unread.
func describeDiffSide(deps *Deps, side, path string, snapshot *network.Snapshot) {
	scope := ""
	if snapshot.Scoped() {
		scope = ", scope " + snapshot.ScopeName()
	}
	deps.Printer.Notef("%s: %s, project %s, taken %s (%s ago%s): %d facilities, %d connections.",
		strings.ToUpper(side[:1])+side[1:], path, snapshot.Source.Project, snapshot.CreatedAt.Format(time.DateTime),
		time.Since(snapshot.CreatedAt).Round(time.Minute), scope, len(snapshot.Facilities), len(snapshot.Edges))
	if unread := snapshot.Unread(); unread != "" {
		deps.Printer.Warnf("The %s snapshot has --scope %s and holds no connections of %s.", side, snapshot.ScopeName(), unread)
	}
}

// describeDiff says on stderr how much differs, and what was left out of the
// comparison.
func describeDiff(deps *Deps, diff network.SnapshotDiff) {
	deps.Printer.Notef("Facilities: %d differ. Connections: %s differ. Reach: %s differ.",
		len(diff.Facilities), countOf(len(diff.Connections), "source"), countOf(len(diff.Reach), "row"))

	// Per source, not per row: a group only one side has stores in makes a row
	// one-sided for a hub both sides measure.
	for _, side := range []struct {
		side  string
		names []string
	}{{"base", diff.ReachOnlyBase}, {"other", diff.ReachOnlyOther}} {
		if len(side.names) > 0 {
			deps.Printer.Notef("Reach is measured in the %s snapshot only for %s: %s.", side.side,
				countOf(len(side.names), "source"), labelList(side.names, 10))
		}
	}
	for _, warning := range diff.Warnings {
		deps.Printer.Warnf("%s.", warning)
	}
	describeSkipped(deps, diff.Skipped)
}

// diffTable is one table for the three sections, whose first column says which
// a row belongs to.
func diffTable(diff network.SnapshotDiff) output.Rows {
	table := output.Rows{Headers: []string{"SECTION", "SUBJECT", "FIELD", "BASE", "OTHER"}}
	add := func(section, subject, field, base, other string) {
		table.Rows = append(table.Rows, []string{section, subject, field, base, other})
	}

	for _, facilityDiff := range diff.Facilities {
		addFacilityDiff(add, facilityDiff)
	}

	for _, sourceDiff := range diff.Connections {
		if sourceDiff.Base != sourceDiff.Other {
			add("connection", sourceDiff.Source, "connections", fmt.Sprint(sourceDiff.Base), fmt.Sprint(sourceDiff.Other))
		}
		for _, change := range sourceDiff.Connections {
			addConnectionDiff(add, connectionSubject(sourceDiff.Source, change), change)
		}
	}

	for _, folded := range foldReach(diff.Reach) {
		subject := fmt.Sprintf("%s %s %s", folded.row.Source, folded.row.Group, profileCell(folded.profiles, len(diff.Profiles)))
		add("reach", subject, "reached", reachCell(folded.row.Base), reachCell(folded.row.Other))
		if len(folded.row.OnlyBase) > 0 || len(folded.row.OnlyOther) > 0 {
			add("reach", subject, "stores", listCell(folded.row.OnlyBase), listCell(folded.row.OnlyOther))
		}
	}
	return table
}

// diffRowAdder adds one row to the diff table.
type diffRowAdder func(section, subject, field, base, other string)

// addFacilityDiff adds the rows of one facility that differs.
func addFacilityDiff(add diffRowAdder, facilityDiff network.FacilityDiff) {
	switch facilityDiff.Change {
	case network.DiffOnlyBase:
		add("facility", facilityDiff.Facility, "present", "yes", "no")
	case network.DiffOnlyOther:
		add("facility", facilityDiff.Facility, "present", "no", "yes")
	default:
		for _, fieldDiff := range facilityDiff.Fields {
			add("facility", facilityDiff.Facility, fieldDiff.Field, diffDash(fieldDiff.Base), diffDash(fieldDiff.Other))
		}
	}
}

// addConnectionDiff adds the rows of one connection that differs.
func addConnectionDiff(add diffRowAdder, subject string, change network.ConnectionDiff) {
	switch change.Change {
	case network.DiffOnlyBase:
		add("connection", subject, "present", "yes", "no")
	case network.DiffOnlyOther:
		add("connection", subject, "present", "no", "yes")
	default:
		if slices.Contains(change.Differs, "transit") {
			add("connection", subject, "transit", diffTransit(change.Base.Transit), diffTransit(change.Other.Transit))
		}
		for _, set := range change.Sets {
			add("connection", subject, set.Field, listCell(set.OnlyBase), listCell(set.OnlyOther))
		}
	}
}

// connectionSubject names a connection by what identifies it: where it leads
// and what its context asks about.
func connectionSubject(source string, change network.ConnectionDiff) string {
	to := change.TargetType
	if change.Target != "*" {
		to += " " + change.Target
	}
	subject := source + " -> " + to
	if len(change.Context) > 0 {
		subject += " (" + strings.Join(change.Context, ", ") + ")"
	}
	return subject
}

func diffDash(text string) string {
	if text == "" {
		return "-"
	}
	return text
}

func diffTransit(transit *network.Transit) string { return coverageTransit(transit, 0) }

// reachCell is what a side reaches: how many stores, and in how many days. A
// side that has no row says so.
func reachCell(row *network.CoverageRow) string {
	if row == nil {
		return "-"
	}
	cell := fmt.Sprintf("%d/%d", row.Reached, row.Size)
	if transit := coverageTransit(row.Transit, row.Untimed); transit != "-" {
		cell += " " + transit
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
	for _, diff := range rows {
		if !mergeReach(out, diff) {
			out = append(out, foldedReach{row: diff, profiles: []string{diff.Profile}})
		}
	}
	return out
}

// mergeReach adds diff's profile to the folded row that diff is the same as, if any.
func mergeReach(out []foldedReach, diff network.ReachDiff) bool {
	for last := len(out) - 1; last >= 0 && out[last].row.Source == diff.Source && out[last].row.Group == diff.Group; last-- {
		if sameReachDiff(out[last].row, diff) {
			out[last].profiles = append(out[last].profiles, diff.Profile)
			return true
		}
	}
	return false
}

func sameReachDiff(left, right network.ReachDiff) bool {
	return left.Change == right.Change && sameRow(left.Base, right.Base) && sameRow(left.Other, right.Other) &&
		slices.Equal(left.OnlyBase, right.OnlyBase) && slices.Equal(left.OnlyOther, right.OnlyOther)
}

// sameRow compares two sides' numbers; the profile each row names is not one.
func sameRow(left, right *network.CoverageRow) bool {
	if left == nil || right == nil {
		return left == right
	}
	return sameCoverage(*left, *right)
}
