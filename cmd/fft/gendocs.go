package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/component"
	"github.com/Joessst-Dev/fft-cli/internal/docsmd"
)

// newGenDocsCmd writes the Markdown CLI reference the documentation site renders.
//
// It is hidden and makes no request: it walks a freshly built command tree and
// prints it. `make docs` runs it, and CI fails the build if its output is not
// already committed — the same no-drift contract `make generate` has. It is
// hand-rolled rather than built on cobra/doc because that package's man-page half
// pulls go-md2man into the binary, and because owning the format lets the pages
// carry a VitePress title and drop the dated "auto generated" footer that would
// make every run a diff.
func newGenDocsCmd(deps *Deps) *cobra.Command {
	return &cobra.Command{
		Use:    "gen-docs <dir>",
		Short:  "Generate the Markdown CLI reference (internal)",
		Hidden: true,
		Args:   usageArgs(cobra.ExactArgs(1)),
		RunE: func(_ *cobra.Command, args []string) error {
			return generateDocs(deps, args[0])
		},
	}
}

// generateDocs renders every curated command under dir, one file each. The
// directory is wiped first so a renamed or removed command leaves no orphan page
// behind — an orphan would pass the drift gate (the file is unchanged) while the
// site kept advertising a command that no longer exists.
func generateDocs(deps *Deps, dir string) error {
	root := newRootCmd(withoutInstalledComponents(deps))
	pruneGenerated(root)

	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("clear %s: %w", dir, err)
	}
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return fmt.Errorf("create %s: %w", dir, err)
	}

	var walk func(cmd *cobra.Command) error
	walk = func(cmd *cobra.Command) error {
		if cmd.Hidden || cmd.Name() == "help" {
			return nil
		}
		if err := writeCommandPage(dir, cmd); err != nil {
			return err
		}
		for _, child := range cmd.Commands() {
			if err := walk(child); err != nil {
				return err
			}
		}
		return nil
	}
	return walk(root)
}

// withoutInstalledComponents copies deps with an empty component root, so that the
// tree the reference is rendered from is the one fft ships.
//
// The drift gate is the whole reason. `make docs` output is committed and CI fails
// on a diff, so a reference that included whatever the developer running it happened
// to have installed would fail the build on somebody else's machine, for a reason
// invisible in the diff. A first-party component still appears — it is compiled in,
// registered whether or not it is installed, and part of what fft is.
func withoutInstalledComponents(deps *Deps) *Deps {
	clone := *deps
	clone.Components = component.Open("")
	return &clone
}

// pruneGenerated strips the Tier-2 generated commands from the tree so the
// reference documents only the hand-written surface. The ~570 generated
// operations are reachable and documented through `fft api` and the Discovery
// guide; a page each would bury the curated commands the reference exists for.
//
// Generated commands are mixed into the curated resource parents (fft facility
// carries the hand-written `list` next to the generated `get-all-facilities`), so
// this removes them by their annotation wherever they hang, then drops any resource
// group left empty — the tag-derived groups (picking, handover, …) that hold
// nothing but generated commands.
func pruneGenerated(root *cobra.Command) {
	for _, parent := range root.Commands() {
		removeGenerated(parent)
	}
	for _, child := range root.Commands() {
		if child.GroupID == groupResource && len(child.Commands()) == 0 {
			root.RemoveCommand(child)
		}
	}
}

// removeGenerated removes parent's generated children.
func removeGenerated(parent *cobra.Command) {
	for _, child := range parent.Commands() {
		if child.Annotations[annotationGenerated] == "true" {
			parent.RemoveCommand(child)
		}
	}
}

// writeCommandPage renders one command to <dir>/<path>.md, where <path> is the
// command path with spaces turned to underscores — the convention cobra/doc uses,
// so intra-reference links stay predictable.
func writeCommandPage(dir string, cmd *cobra.Command) error {
	path := cmd.CommandPath()
	name := strings.ReplaceAll(path, " ", "_")

	var builder strings.Builder

	// editLink: false because this page has no editable source. A guide page
	// generated from the skill names that asset in a source: key and its edit
	// link goes there; a reference page is rendered from the command tree, so
	// the only thing to "edit" would be this drift-gated file itself.
	fmt.Fprintf(&builder, "---\ntitle: %s\neditLink: false\n---\n\n", path)
	fmt.Fprintf(&builder, "# %s\n\n", path)

	if cmd.Short != "" {
		fmt.Fprintf(&builder, "%s\n\n", cmd.Short)
	}
	if long := strings.TrimSpace(cmd.Long); long != "" && long != cmd.Short {
		fmt.Fprintf(&builder, "%s\n\n", long)
	}

	fmt.Fprintf(&builder, "## Usage\n\n```\n%s\n```\n\n", strings.TrimSpace(cmd.UseLine()))

	if example := strings.TrimSpace(cmd.Example); example != "" {
		fmt.Fprintf(&builder, "## Examples\n\n```sh\n%s\n```\n\n", example)
	}

	if local := cmd.NonInheritedFlags().FlagUsages(); strings.TrimSpace(local) != "" {
		fmt.Fprintf(&builder, "## Flags\n\n```\n%s```\n\n", local)
	}

	if children := documentedChildren(cmd); len(children) > 0 {
		writeSubcommands(&builder, children)
	}

	if cmd.HasParent() {
		builder.WriteString("## See also\n\n")
		parent := cmd.Parent()
		fmt.Fprintf(&builder, "- [%s](./%s.md) — parent command\n\n", parent.CommandPath(),
			strings.ReplaceAll(parent.CommandPath(), " ", "_"))
	}

	// Global flags live on the root page; repeating them on every page would be
	// noise, and hardcoding their names here would be a drift the gate can't see.
	if cmd.HasParent() && strings.TrimSpace(cmd.InheritedFlags().FlagUsages()) != "" {
		builder.WriteString("> This command also accepts the [global flags](./fft.md#flags).\n")
	}

	return os.WriteFile(filepath.Join(dir, name+".md"), []byte(docsmd.EscapeAngles(builder.String())), 0o600)
}

// writeSubcommands writes the page's list of links to its subcommands.
func writeSubcommands(builder *strings.Builder, children []*cobra.Command) {
	builder.WriteString("## Subcommands\n\n")
	for _, child := range children {
		fmt.Fprintf(builder, "- [%s](./%s.md)", child.CommandPath(),
			strings.ReplaceAll(child.CommandPath(), " ", "_"))
		if child.Short != "" {
			fmt.Fprintf(builder, " — %s", child.Short)
		}
		builder.WriteString("\n")
	}
	builder.WriteString("\n")
}

// documentedChildren are the subcommands a page links to, in a stable order: the
// visible ones, minus cobra's own help command.
func documentedChildren(cmd *cobra.Command) []*cobra.Command {
	var out []*cobra.Command
	for _, child := range cmd.Commands() {
		if child.Hidden || child.Name() == "help" {
			continue
		}
		out = append(out, child)
	}
	slices.SortFunc(out, func(left, right *cobra.Command) int { return strings.Compare(left.Name(), right.Name()) })
	return out
}
