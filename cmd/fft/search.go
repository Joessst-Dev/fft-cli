package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// refinedError is an error whose hint a command has replaced with a sharper one.
// writeError prints the hint of the outermost error that has one, so wrapping is
// all it takes for the command's line to win over the client's generic one.
type refinedError struct {
	err  error
	hint string
}

func (e *refinedError) Error() string { return e.err.Error() }
func (e *refinedError) Unwrap() error { return e.err }
func (e *refinedError) Hint() string  { return e.hint }

// refineQueryTooComplex swaps the client's generic "Query too complex" hint for one
// that names this entity's own narrow filter. Every other error passes through
// untouched, and the wrapped error stays reachable, so the message, the walk's
// progress and the exit code are the client's.
func refineQueryTooComplex(err error, hint string) error {
	var tooComplex *client.QueryTooComplexError
	if !errors.As(err, &tooComplex) {
		return err
	}
	return &refinedError{err: err, hint: hint}
}

// listView is how one entity's list command renders a page.
//
// Every POST /{entity}/search in the API has the same envelope, so the paging,
// the totals, the truncation notice and the output contract are written once
// here; an entity supplies only its noun and its table.
type listView struct {
	// Noun names the entities, plural: "facilities", "listings", "stocks". It is
	// what an empty result and a truncation notice are phrased with.
	Noun string

	// Rows builds the table from the API's own JSON. An entity fft cannot parse is
	// a bug worth reporting, not a row worth skipping — so this may fail.
	Rows func(style output.Style, items []json.RawMessage) (output.Rows, error)
}

// pageFlags are the pagination flags every search-backed command shares.
type pageFlags struct {
	size     int
	all      bool
	total    bool
	maxItems int
}

// register installs the flags. noun is the plural the help text is phrased with, and
// defaultSize is what the *endpoint* does when --size is absent.
//
// The default is a parameter rather than a constant because the API has two of them:
// a cursor search defaults to 20 ([client.DefaultSize]) and a GET list defaults to 25
// ([client.DefaultListSize]). fft does not get to average them. A help text that
// promised 20 to a command that would be given 25 is a small lie, and it is exactly
// the kind a user only discovers by counting the rows.
func (p *pageFlags) register(flags *pflag.FlagSet, noun string, defaultSize int) {
	p.registerSized(flags, noun, fmt.Sprintf(" (default %d)", defaultSize))
}

// registerWithFile is register for a command whose --file body may carry a size of
// its own. The request form shows the usage beside that body, and a default of 20
// next to a body saying 10 has to say which one wins.
func (p *pageFlags) registerWithFile(flags *pflag.FlagSet, noun string, defaultSize int) {
	p.registerSized(flags, noun, fmt.Sprintf(", in place of the file's size (default: the file's, else %d)", defaultSize))
}

func (p *pageFlags) registerSized(flags *pflag.FlagSet, noun, sizeDefault string) {
	flags.IntVar(&p.size, "size", 0,
		fmt.Sprintf("%s per page, %d–%d%s",
			strings.ToUpper(noun[:1])+noun[1:], client.MinSize, client.MaxSize, sizeDefault))
	flags.BoolVar(&p.all, "all", false, "Page to the end and return every match, not just the first page (--timeout bounds the whole walk; raise it for large lists)")
	flags.BoolVar(&p.total, "total", false, "Also count the matches, and report the total on stderr")
	flags.IntVar(&p.maxItems, "max-items", client.DefaultMaxItems,
		fmt.Sprintf("With --all, stop after this many %s", noun))
}

// apply folds the flags into the search payload.
//
// sized reports whether --size was given at all, which is not the same as its
// value being non-zero: --size 0 is out of range, and letting it fall through as
// "unset" would silently give the user the API's default of 20 while --size 500
// is refused. Both ends of the range have to fail the same way.
func applyPage[Q, S any](page pageFlags, payload client.SearchPayload[Q, S], sized bool) client.SearchPayload[Q, S] {
	if sized {
		size := page.size
		payload.Size = &size
	}

	// withTotal is only asked for on a single page. Under --all the count is the
	// number of entities fft actually yielded, so asking the API to count them
	// again on every page of the cursor would be paying for an answer we already
	// have.
	if page.total && !page.all {
		payload = payload.WithTotal()
	}
	return payload
}

// checkMaxItems refuses a --max-items that cannot be honoured.
//
// Zero would page the API and print nothing, which looks exactly like an empty
// tenant. And --max-items without --all does nothing at all: it caps the cursor,
// and without --all there is no cursor to cap. A flag that silently does nothing is
// discovered weeks later by someone whose cap has never once applied, so it is a
// usage error instead.
func checkMaxItems(cmd *cobra.Command, page pageFlags) error {
	if !cmd.Flags().Changed("max-items") {
		return nil
	}

	switch {
	case page.maxItems < 1:
		return exitcode.UsageError{Err: fmt.Errorf(
			"--max-items must be at least 1, and %d is not", page.maxItems)}

	case !page.all:
		return exitcode.UsageError{Err: fmt.Errorf(
			"--max-items only means something with --all: it caps how far the cursor is followed, and without --all there is one page. Use --size to change the size of that page")}
	}
	return nil
}

// buildFn produces the search payload once the client exists.
//
// Most commands know their query before they have a client and use [staticQuery].
// `fft listing list` does not: the listing search can only filter on facilityRef,
// so a --facility given as a tenantFacilityId has to be *resolved* to a platform
// id first — which takes a request, which takes a client.
type buildFn[Q, S any] func(ctx context.Context, apiClient *client.Client) (client.SearchPayload[Q, S], error)

// staticQuery is the buildFn of a command whose query needs nothing from the API.
func staticQuery[Q, S any](payload client.SearchPayload[Q, S]) buildFn[Q, S] {
	return func(context.Context, *client.Client) (client.SearchPayload[Q, S], error) {
		return payload, nil
	}
}

// runSearch is the body of every `list` and every `search`: they differ only in
// where the query came from.
func runSearch[Q, S any](cmd *cobra.Command, deps *Deps, operation client.Op[json.RawMessage],
	build buildFn[Q, S], page pageFlags, view listView,
) error {
	if err := checkMaxItems(cmd, page); err != nil {
		return err
	}

	apiClient, err := tenantClient(deps)
	if err != nil {
		return err
	}

	ctx, cancel := deps.Context(cmd)
	defer cancel()

	payload, err := build(ctx, apiClient)
	if err != nil {
		return err
	}
	payload = applyPage(page, payload, cmd.Flags().Changed("size"))

	if page.all {
		return renderSeq(deps, client.SearchAll(ctx, apiClient, operation, payload, client.MaxItems(page.maxItems)), page, view)
	}
	return renderPage(ctx, deps, apiClient, operation, payload, view)
}

// listOpFn produces the ListOp once the client exists.
//
// It is [buildFn] for the GET lists, and it exists for the same reason: `fft
// connection list --target BER-01` has to *resolve* that target to a platform id
// before it can be a query filter, which takes a request, which takes a client.
type listOpFn func(ctx context.Context, apiClient *client.Client) (client.ListOp[json.RawMessage], error)

// runList is the body of a `list` backed by a GET that pages by startAfterId.
//
// It is [runSearch] for the API's other pagination model: the same flags, the same
// output contract, the same truncation notice. Only the cursor differs, and
// internal/client/list.go is where that difference lives.
func runList(cmd *cobra.Command, deps *Deps, build listOpFn, page pageFlags, view listView) error {
	if err := checkMaxItems(cmd, page); err != nil {
		return err
	}

	apiClient, err := tenantClient(deps)
	if err != nil {
		return err
	}

	ctx, cancel := deps.Context(cmd)
	defer cancel()

	operation, err := build(ctx, apiClient)
	if err != nil {
		return err
	}

	// --size 0 is out of range, and letting it fall through as "unset" would silently
	// give the user the API's default while --size 500 is refused. Both ends of the
	// range have to fail the same way, so the flag's presence is read off Changed and
	// not off its value. Same bargain as applyPage.
	size := 0
	if cmd.Flags().Changed("size") {
		size = page.size
	}

	if page.all {
		return renderSeq(deps, client.ListAll(ctx, apiClient, operation, size, client.MaxItems(page.maxItems)), page, view)
	}

	result, err := client.List(ctx, apiClient, operation, "", size)
	if err != nil {
		return err
	}

	// This envelope always carries a total, so --total costs nothing extra — but it is
	// still only printed when it was asked for. A command that started volunteering a
	// count would be a command whose output changed for everyone who never wanted one.
	if page.total {
		deps.Printer.Notef("Total: %d", result.Total)
	}

	// The total is also how this model knows there is more: there is no hasNextPage to
	// read, so "did I see all of them?" is a subtraction.
	if result.Total > len(result.Items) && deps.Printer.Format() == output.Table {
		noteMoreItems(deps, view.Noun, result.Total, operation.Unpageable)
	}

	return renderList(deps, view, result.Items)
}

// noteMoreItems says how to read the items one page left out.
func noteMoreItems(deps *Deps, noun string, total int, unpageable bool) {
	if !unpageable {
		deps.Printer.Notef("There are more %s. Pass --all to fetch them.", noun)
		return
	}
	// --all is still the remedy when everything fits in the one page it reads:
	// it asks for MaxSize at once, where a plain run gets the API's default.
	// Beyond that no flag helps, only a narrower query.
	if total <= client.MaxSize {
		deps.Printer.Notef("There are more %s. Pass --all to read them in one page (the API cannot page past the first page).", noun)
	} else {
		deps.Printer.Notef("There are more %s than one page of %d can hold, and the API cannot page past the first page. Narrow with a filter.", noun, client.MaxSize)
	}
}

func renderPage[Q, S any](ctx context.Context, deps *Deps, apiClient *client.Client, operation client.Op[json.RawMessage],
	payload client.SearchPayload[Q, S], view listView,
) error {
	result, err := client.Search(ctx, apiClient, operation, payload)
	if err != nil {
		return err
	}

	// Absent is not zero. Without options.withTotal the API sends no total at all,
	// and printing "Total: 0" for a page of 20 entities would be a lie fft told
	// itself first.
	if result.Total != nil {
		deps.Printer.Notef("Total: %d", *result.Total)
	}
	if result.PageInfo.HasNextPage && deps.Printer.Format() == output.Table {
		deps.Printer.Notef("There are more %s. Pass --all to fetch them.", view.Noun)
	}

	return renderList(deps, view, result.Items)
}

// renderSeq is --all, over either pagination model: it drains the walk, which
// pages a cursor or startAfterId and is bounded by --max-items either way.
func renderSeq(deps *Deps, seq iter.Seq2[json.RawMessage, error], page pageFlags, view listView) error {
	var (
		items      []json.RawMessage
		truncated  *client.TruncatedError
		unpageable *client.UnpageableError
	)

	for item, err := range seq {
		switch {
		// A truncation is not a failure: every entity already yielded is real. It
		// ends the iteration and is reported — loudly, and on stderr — because a
		// truncated list that does not say so is a wrong answer that looks right.
		case errors.As(err, &truncated):
		case errors.As(err, &unpageable):
		case err != nil:
			return err
		default:
			items = append(items, item)
		}
		if truncated != nil || unpageable != nil {
			break
		}
	}

	if unpageable != nil {
		deps.Printer.Warnf("%s. %s", unpageable, unpageable.Hint())
	}

	if truncated != nil {
		deps.Printer.Warnf("%s. %s", truncated, truncated.Hint())
	}

	// --all read every match, so the count *is* the total — but only if it reached
	// the end. A truncated run knows how many it fetched and nothing about how many
	// it did not, and reporting the former as the latter would be a wrong number
	// stated with confidence. An unpageable list is the exception: it did not count
	// the rest either, but the API did, and the same envelope's total is what the
	// single-page path reports, so --all agrees with it.
	switch {
	case page.total && unpageable != nil:
		deps.Printer.Notef("Total: %d", unpageable.Total)
	case page.total && truncated == nil:
		deps.Printer.Notef("Total: %d", len(items))
	}

	return renderList(deps, view, items)
}

// renderList is where the output contract is kept: the table is fft's view model,
// -o json is the API's own bytes, and an empty result leaves stdout empty while
// saying so on stderr.
func renderList(deps *Deps, view listView, items []json.RawMessage) error {
	if len(items) == 0 {
		return deps.Printer.Empty(view.Noun)
	}

	rows, err := view.Rows(deps.Printer.Style(), items)
	if err != nil {
		return err
	}

	// []json.RawMessage marshals to the array of entities exactly as the API wrote
	// them — no field is reshaped, and none is dropped.
	raw, err := json.Marshal(items)
	if err != nil {
		return fmt.Errorf("encode the %s: %w", view.Noun, err)
	}

	return deps.Printer.RenderRaw(rows, raw)
}

// parseSort turns --sort field:asc into the API's sort object.
//
// The API's sort is a *struct* with exactly one field set, not a string, so
// "name:desc" becomes {Name: "DESC"} — and it accepts exactly one field, which is
// why every caller returns a slice of at most one. set assigns the direction to
// the named field, or reports that the field cannot be sorted on.
func parseSort[S any](value string, fields []string, set func(*S, string, string) bool) ([]S, error) {
	if strings.TrimSpace(value) == "" {
		return nil, nil
	}

	name, order, ok := strings.Cut(value, ":")
	if !ok {
		return nil, exitcode.UsageError{Err: fmt.Errorf(
			"--sort %q is not field:asc or field:desc: for example --sort %s:asc", value, fields[0])}
	}

	dir := strings.ToUpper(strings.TrimSpace(order))
	if dir != "ASC" && dir != "DESC" {
		return nil, exitcode.UsageError{Err: fmt.Errorf(
			"--sort %q: the direction must be asc or desc, not %q", value, order)}
	}

	var sort S
	if !set(&sort, strings.ToLower(strings.TrimSpace(name)), dir) {
		return nil, exitcode.UsageError{Err: fmt.Errorf("cannot sort by %q: want one of %s",
			name, strings.Join(fields, ", "))}
	}
	return []S{sort}, nil
}
