package main

import (
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/output"
	"github.com/Joessst-Dev/fft-cli/internal/template"
)

const templateShowLong = `Describe a saved template: what it is for, what it sends, and what you can change.

This prints the whole template — the envelope, its declared parameters and the body
as saved. 'fft template render' prints only the body, with the parameters applied;
this is the one to read before you type a --set.

-o json and -o yaml print the file's own contents, so 'fft template show x -o json'
round-trips through 'fft template save x --file -', plus a "resolved" object naming
the template that was read: its name, its scope (project or user) and its file. A
project template hides a user template of the same name, so the scope is the one
the name resolved to, not necessarily the one you saved.`

func newTemplateShowCmd(deps *Deps) *cobra.Command {
	return &cobra.Command{
		Use:               "show <name>",
		Short:             "Describe a saved template",
		Long:              templateShowLong,
		Args:              usageArgs(cobra.ExactArgs(1)),
		ValidArgsFunction: completeTemplateNames,
		RunE: func(cmd *cobra.Command, args []string) error {
			store, err := templateStore()
			if err != nil {
				return err
			}

			saved, err := store.Resolve(args[0])
			if err != nil {
				return err
			}

			warnProjectMismatch(deps, saved)
			warnShadowing(deps, store, saved)

			if deps.Printer.Format() != output.Table {
				// The file's own encoded bytes, not the Go Saved value: Encode already
				// key-sorts and, critically, never round-trips a json.Number through a
				// Go struct where -o yaml would quote it and -o json would re-marshal
				// it. RenderRaw re-indents rather than re-encoding, the same way a read
				// command avoids re-encoding the API's own document.
				raw, err := json.Marshal(shownTemplate{Template: saved.Template, Resolved: resolvedTemplate{
					Name:  saved.Name,
					Scope: saved.Scope,
					Path:  saved.Path,
				}})
				if err != nil {
					return err
				}
				return deps.Printer.RenderRaw(output.Rows{}, raw)
			}

			writeTemplate(cmd.OutOrStdout(), saved, deps.Printer.Style())
			return nil
		},
	}
}

// shownTemplate is what `fft template show -o json` prints: the template file's
// fields, and which file they were read from.
//
// The file's fields stay at the top level, so that the document is still one
// `template save --file -` and `template.Decode` read as a template — both ignore
// the extra key, and the digest, taken over the decoded template, does not move.
type shownTemplate struct {
	*template.Template

	// Resolved says which template the name resolved to. It cannot be read from
	// the list printed a moment earlier: a project template of the same name may
	// have appeared since, and it hides the user one.
	Resolved resolvedTemplate `json:"resolved"`
}

// resolvedTemplate names the template `show` read.
type resolvedTemplate struct {
	Name  string         `json:"name"`
	Scope template.Scope `json:"scope"`
	Path  string         `json:"path"`
}

// writeTemplate renders the labelled block `fft template show` prints, in the
// shape `fft api describe` uses for an operation — the same question about a
// different noun deserves the same answer layout.
func writeTemplate(out io.Writer, saved template.Saved, style output.Style) {
	label := func(text string) string { return style.Bold(text) }

	fmt.Fprintf(out, "%s\n  %s (%s scope)\n  %s\n",
		label("TEMPLATE"), saved.Name, saved.Scope, style.Faint(saved.Path))

	// Description, OperationID and Project come from the template file, which for
	// the project scope arrives via git clone — untrusted relative to whoever is
	// running show to read it before trusting it. PURPOSE alone can keep the
	// newlines output.Sanitize preserves: wrap() runs strings.Fields on the
	// description first, which collapses them before indent() re-adds one
	// prefixed line at a time, so an embedded newline can never reach column 0.
	// OperationID and Project print with only their first line indented, so a
	// newline in either would forge a second, unindented block — SanitizeCell
	// folds it to a space instead.
	if description := output.Sanitize(saved.Description); description != "" {
		fmt.Fprintf(out, "\n%s\n%s\n", label("PURPOSE"), indent(wrap(description, helpWidth-2), "  "))
	}

	if operationID := output.SanitizeCell(saved.OperationID); operationID != "" {
		fmt.Fprintf(out, "\n%s\n  %s", label("OPERATION"), operationID)
		if operation, ok := api.LookupOperation(saved.OperationID); ok {
			fmt.Fprintf(out, "  %s %s", operation.Method, operation.Path)
		} else {
			fmt.Fprintf(out, "  %s", style.Yellow("(this fft does not know it)"))
		}
		fmt.Fprintln(out)
	}

	if project := output.SanitizeCell(saved.Project); project != "" {
		fmt.Fprintf(out, "\n%s\n  %s\n", label("SAVED UNDER"), project)
	}

	if names := paramNames(saved); len(names) > 0 {
		fmt.Fprintf(out, "\n%s\n", label("PARAMETERS"))

		// Measured on the string that is actually printed, in runes: len(name)
		// counts the bytes of a multi-byte rune twice over and counts the control
		// bytes SanitizeCell is about to drop, either of which pads the column
		// against characters the terminal never draws and skews every row.
		width := 0
		for _, name := range names {
			width = max(width, utf8.RuneCountInString(output.SanitizeCell(name)))
		}
		for _, name := range names {
			fmt.Fprintf(out, "  %s\n", describeTemplateParam(name, saved.Params[name], width, style))
		}
	}

	if digest, err := template.Digest(saved.Template); err == nil {
		fmt.Fprintf(out, "\n%s\n  %s\n", label("DIGEST"), digest)
	}

	if body, err := json.MarshalIndent(saved.Body, "", "  "); err == nil {
		fmt.Fprintf(out, "\n%s\n%s\n", label("BODY"), indent(string(body), "  "))
	}
}

// describeTemplateParam is one line of the PARAMETERS block: what to call it,
// where it goes, and whether the template will refuse to render without it.
func describeTemplateParam(name string, param template.Param, width int, style output.Style) string {
	var builder strings.Builder

	// Name and path are the two aligned columns of this block, so they are cells:
	// a newline in either — a hand-written template declares its own parameter
	// names, and Decode only refuses a dot and a backslash in one — would break
	// the alignment out of the block entirely.
	safe := output.SanitizeCell(name)
	builder.WriteString(style.Bold(safe))
	pad := max(0, width-utf8.RuneCountInString(safe))
	fmt.Fprintf(&builder, "%s  %s", strings.Repeat(" ", pad), style.Faint(output.SanitizeCell(param.Path)))

	switch {
	case param.Required:
		fmt.Fprintf(&builder, "  %s", style.Yellow("required"))
	case param.Default != nil:
		if def, err := json.Marshal(param.Default); err == nil {
			fmt.Fprintf(&builder, "  default %s", string(def))
		}
	}

	// Only the first line of this whole return value gets a "  " prefix (see the
	// caller), so an embedded newline here would forge output ahead of the real
	// BODY section rather than staying inside the block — SanitizeCell, not
	// Sanitize.
	if description := output.SanitizeCell(param.Description); description != "" {
		fmt.Fprintf(&builder, "\n    %s", style.Faint(description))
	}
	return builder.String()
}
