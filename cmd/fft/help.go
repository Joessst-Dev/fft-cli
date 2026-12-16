package main

import (
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// annotationOperationID is the key a command records the operation it calls under.
//
// It is what ties a cobra command back to the spec, and it does two jobs. It is
// what makes `--help` able to print the endpoint's purpose, its permissions and a
// sample body — none of which fft would otherwise know. And it is what makes
// *shadowing* work: an operation a curated command has claimed does not get a
// generated twin, so `fft facility list` stays the hand-written one and promoting an
// endpoint from Tier 2 to Tier 1 is a pure upgrade rather than a rename.
const annotationOperationID = "operationId"

// annotationOperations lists, comma-separated, every operation a command sends
// when it sends several kinds of request and none of them is the one it stands
// for: `fft network snapshot` crawls facilities, connections, groups, tags,
// strategies, decision logs and orders.
//
// It does one job of annotationOperationID's and deliberately not the others.
// The read-only gate checks every operation listed. Nothing is shadowed, --help
// names no single endpoint, and the TUI's request form does not offer the
// command for any of them: a crawl is not a way of sending one request.
const annotationOperations = "operations"

// annotationGenerated marks a command as one auto-registered from the spec, so a
// spec can tell a curated command from its generated sibling without guessing from
// the name.
const annotationGenerated = "generated"

// helpWidth is where the prose in a help block wraps. 80 is what a terminal is,
// still, when someone has two of them side by side.
const helpWidth = 80

// installHelp gives the whole command tree a help function that knows about the
// spec.
//
// Cobra inherits a help function from the nearest ancestor that has one, so setting
// it on the root covers all 550-odd commands. A command with no operationId gets
// cobra's own help, unchanged — this adds a section, it does not replace the help.
func installHelp(deps *Deps, root *cobra.Command) {
	root.SetHelpFunc(func(cmd *cobra.Command, _ []string) {
		out := cmd.OutOrStdout()

		// Help is answered before PersistentPreRunE, so this is the only chance to say
		// that an installed component's command was dropped — and `fft --help` is where
		// somebody notices it is missing. On stderr, like every other notice.
		deps.flushComponentWarnings(cmd.ErrOrStderr())

		if cmd.Long != "" {
			fmt.Fprintln(out, strings.TrimSpace(cmd.Long))
		} else if cmd.Short != "" {
			fmt.Fprintln(out, cmd.Short)
		}

		if operation, ok := operationOf(cmd); ok {
			fmt.Fprintln(out)

			// The same block `fft api describe` renders, and coloured the same way. Help
			// can run before PersistentPreRunE has built the printer (cobra answers
			// `--help` on the root without one), so an absent printer means no colour —
			// which is also the right answer for a pipe.
			style := output.Style{}
			if deps.Printer != nil {
				style = deps.Printer.Style()
			}
			writeOperation(out, cmd.Root(), operation, style)
		}

		fmt.Fprintln(out)
		fmt.Fprint(out, cmd.UsageString())
	})
}

// operationOf returns the operation a command calls, if it declares one.
func operationOf(cmd *cobra.Command) (api.Operation, bool) {
	id, ok := cmd.Annotations[annotationOperationID]
	if !ok {
		return api.Operation{}, false
	}
	return api.LookupOperation(id)
}

// writeOperation renders what the spec knows about an operation: what it is for,
// what it costs you in permissions, what it takes, and a body you can send.
//
// The same block backs `--help` and `fft api describe`, because they are the same
// question asked twice.
func writeOperation(out io.Writer, root *cobra.Command, operation api.Operation, style output.Style) {
	label := func(text string) string { return style.Bold(text) }

	fmt.Fprintf(out, "%s\n  %s %s\n", label("ENDPOINT"), operation.Method, operation.Path)
	if operation.Deprecated {
		fmt.Fprintf(out, "  %s\n", style.Yellow("This operation is deprecated."))
	}

	if purpose := purposeOf(operation); purpose != "" {
		fmt.Fprintf(out, "\n%s\n%s\n", label("PURPOSE"), indent(wrap(purpose, helpWidth-2), "  "))
	}

	if len(operation.Permissions) > 0 {
		fmt.Fprintf(out, "\n%s\n  %s\n", label("PERMISSIONS"), strings.Join(operation.Permissions, ", "))
	}

	if len(operation.Params) > 0 {
		fmt.Fprintf(out, "\n%s\n", label("PARAMETERS"))
		for _, param := range operation.Params {
			fmt.Fprintf(out, "  %s\n", describeSpecParam(param, style))
		}
	}

	if operation.SampleBody != "" {
		fmt.Fprintf(out, "\n%s\n%s\n", label("EXAMPLE BODY"), indent(strings.TrimRight(operation.SampleBody, "\n"), "  "))
	}

	fmt.Fprintf(out, "\n%s\n%s\n", label("EXAMPLES"), indent(examplesFor(root, operation), "  "))
}

// purposeOf is what the endpoint is for: the summary and the description, without
// repeating one in the other — for many operations the two are the same sentence.
func purposeOf(operation api.Operation) string {
	switch {
	case operation.Description == "":
		return operation.Summary
	case operation.Summary == "", strings.HasPrefix(operation.Description, operation.Summary):
		return operation.Description
	default:
		return operation.Summary + ". " + operation.Description
	}
}

// describeSpecParam is one line of the PARAMETERS block.
func describeSpecParam(param api.Param, style output.Style) string {
	var builder strings.Builder

	fmt.Fprintf(&builder, "--%s", kebab(param.Name))

	kind := string(param.Type)
	if param.Type == api.TypeArray {
		// The encoding is the one thing about an array parameter a caller cannot guess,
		// and getting it wrong is silent. So --help says which one it is.
		encoding := "comma-joined"
		if param.Explode {
			encoding = "repeated"
		}
		kind = fmt.Sprintf("%s of %s, %s", param.Type, param.Item, encoding)
	}
	fmt.Fprintf(&builder, " (%s, %s", param.In, kind)

	if param.Required {
		builder.WriteString(", required")
	}
	builder.WriteString(")")

	if len(param.Enum) > 0 {
		fmt.Fprintf(&builder, ": one of %s", strings.Join(param.Enum, ", "))
	}
	if param.Description != "" {
		fmt.Fprintf(&builder, " — %s", style.Faint(truncateAt(param.Description, 120)))
	}
	return builder.String()
}

// examplesFor writes the two invocations that reach an operation: the generated
// command and the escape hatch. They are shown together because they are not
// interchangeable — the generated one has real flags, and `fft api` works even when
// the spec has an operation this build of fft has never heard of.
func examplesFor(root *cobra.Command, operation api.Operation) string {
	var lines []string

	if cmd := commandFor(root, operation); cmd != nil {
		lines = append(lines, commandExample(cmd, operation))
	}
	lines = append(lines, "fft api "+operation.ID+exampleFlags(operation, false))

	if operation.SampleBody != "" {
		lines = append(lines,
			fmt.Sprintf("fft api %s --example > body.json && fft api %s --file body.json", operation.ID, operation.ID))
	}
	return strings.Join(lines, "\n")
}

// commandExample is how to invoke the command that reaches operation. A curated command
// shadows its generated twin but not its flag set — it may take the id as an
// argument, or build the body from typed flags and have no --file at all — so its
// example is its own usage line, which its author wrote to show exactly that. Only
// a generated command's flags follow mechanically from the spec.
func commandExample(cmd *cobra.Command, operation api.Operation) string {
	if cmd.Annotations[annotationGenerated] == "true" || !cmd.HasParent() {
		return cmd.CommandPath() + exampleFlags(operation, true)
	}
	return cmd.Parent().CommandPath() + " " + cmd.Use
}

// exampleFlags is the required parameters, spelled the way the tier in question
// spells them: --pick-job-id X for a generated command, --param pickJobId=X for the
// escape hatch.
func exampleFlags(operation api.Operation, typed bool) string {
	var builder strings.Builder

	for _, param := range operation.Params {
		if !param.Required {
			continue
		}

		value := "<" + param.Name + ">"
		if len(param.Enum) > 0 {
			value = param.Enum[0]
		}

		switch {
		case typed:
			fmt.Fprintf(&builder, " --%s %s", kebab(param.Name), value)
		case param.In == api.InQuery:
			fmt.Fprintf(&builder, " --query %s=%s", param.Name, value)
		case param.In == api.InHeader:
			fmt.Fprintf(&builder, " --header %s=%s", param.Name, value)
		default:
			fmt.Fprintf(&builder, " --param %s=%s", param.Name, value)
		}
	}

	if operation.BodyRequired {
		builder.WriteString(" --file body.json")
	}
	return builder.String()
}

// wrap breaks prose at width columns, on word boundaries.
func wrap(text string, width int) string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return ""
	}

	var (
		builder strings.Builder
		line    = words[0]
	)
	for _, word := range words[1:] {
		if len(line)+1+len(word) > width {
			builder.WriteString(line)
			builder.WriteByte('\n')
			line = word
			continue
		}
		line += " " + word
	}
	builder.WriteString(line)
	return builder.String()
}

// indent prefixes every line, including the empty ones a sample body has none of
// but a description might.
func indent(text, prefix string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		if line != "" {
			lines[i] = prefix + line
		}
	}
	return strings.Join(lines, "\n")
}

// truncateAt cuts a description that would otherwise wrap a help line three times.
//
// limit is a byte count, so the cut is walked back to a rune boundary: the spec's prose
// is full of curly quotes and em-dashes, and slicing one in half emits a broken rune
// into --help.
func truncateAt(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	for limit > 0 && !utf8.RuneStart(text[limit]) {
		limit--
	}
	return strings.TrimSpace(text[:limit]) + "…"
}
