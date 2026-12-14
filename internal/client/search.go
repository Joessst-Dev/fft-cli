package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"iter"
	"net/http"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// The search API's numbers. The legacy GET list has a *different* default (25):
// the two are not unified into one --limit default, because a user who set
// --size 25 and got 20 would be right to file a bug.
const (
	// MinSize and MaxSize bound `size`. The API rejects anything outside them with
	// an opaque 400, so fft rejects it first, with a sentence.
	MinSize = 1
	MaxSize = 250

	// DefaultSize is what the API uses when `size` is absent.
	DefaultSize = 20

	// PageSize is what [SearchAll] asks for. Well under the maximum, and 5× fewer
	// round trips than the API's own default across a tenant with a few thousand
	// entities.
	PageSize = 100

	// DefaultMaxItems is how far [SearchAll] will follow the cursor before it stops
	// and says so. A runaway cursor must not be able to hang a terminal.
	DefaultMaxItems = 10_000
)

// SearchPayload is the body of every POST /{entity}/search in the API.
//
// This is the leverage point: the shape is identical for facilities, listings,
// stocks, pickjobs and orders — only the query and the sort differ, and those are
// the two type parameters. One generic therefore carries cursor pagination for the
// whole API, and a new entity costs an [Op] and a type alias.
type SearchPayload[Q, S any] struct {
	// Query is the entity's filter. Its zero value marshals to {}, which the API
	// accepts and reads as "everything" — confirmed against the live tenant.
	Query Q `json:"query"`

	// After is the cursor from the previous page's pageInfo.endCursor. [SearchAll]
	// drives it; a caller paging by hand sets it.
	After *string `json:"after,omitempty"`

	// Size is how many items to return: 1–250, 20 if absent.
	Size *int `json:"size,omitempty"`

	// Sort holds *exactly one* element, or is nil. The API's schema says
	// minItems: 1, maxItems: 1, and an empty array comes back as an opaque 400 —
	// so an empty (but non-nil) Sort is refused here, before the request is sent.
	Sort []S `json:"sort,omitempty"`

	// Options asks for the total. Without withTotal:true the response has no
	// `total` field at all — which is why [Page.Total] is a pointer.
	Options *api.SearchOptions `json:"options,omitempty"`
}

// WithTotal asks the API to count the matches, and returns the payload so it can
// be set inline.
func (p SearchPayload[Q, S]) WithTotal() SearchPayload[Q, S] {
	yes := true
	p.Options = &api.SearchOptions{WithTotal: &yes}
	return p
}

// validate refuses a payload the API would reject with a 400 that says nothing.
func (p SearchPayload[Q, S]) validate() error {
	// nil sorts by the server's default; an explicitly empty one is a mistake, and
	// the two are worth distinguishing.
	if p.Sort != nil && len(p.Sort) != 1 {
		return exitcode.UsageError{Err: fmt.Errorf(
			"the API accepts exactly one sort field, not %d", len(p.Sort))}
	}
	if p.Size != nil && (*p.Size < MinSize || *p.Size > MaxSize) {
		return exitcode.UsageError{Err: fmt.Errorf(
			"the page size must be between %d and %d, not %d", MinSize, MaxSize, *p.Size)}
	}
	return nil
}

// Op binds the generic search to one entity's endpoint.
//
// Do is the generated client's method, so the path and the encoding stay in the
// generated code. It takes the body as bytes rather than as an io.Reader because
// [Client.Do] may call it twice: a Reader would be empty the second time.
type Op[T any] struct {
	// Name names the operation in errors ("search the facilities").
	Name string

	// ID is the spec's operationId ("searchFacility"). It is what lets [Search] retry
	// a page that hit a 502: a POST is retried only when this id names an operation
	// the spec classifies as a read. Empty means "not known to be a read", and the
	// page is then sent once, like any other POST.
	ID string

	// Items is the response field holding the entities: "facilities", "stocks",
	// "listings". It is the one part of the response shape that is not uniform.
	Items string

	// Do issues one page.
	Do func(ctx context.Context, raw api.ClientInterface, body []byte) (*http.Response, error)
}

// RawSearchOp is an [Op] for a cursor search known only from the spec: one whose
// tag has no generated client, so there is no typed method to call. path is the
// search's path, with no placeholders.
//
// id must be the spec's operationId, exactly as for [Op.ID]: it is what lets a
// page that hit a 502 be retried, and an id the spec does not classify as a read
// gets no retry.
func RawSearchOp(client *Client, id, name, items, path string) Op[json.RawMessage] {
	return Op[json.RawMessage]{
		Name:  name,
		ID:    id,
		Items: items,
		Do: func(ctx context.Context, _ api.ClientInterface, body []byte) (*http.Response, error) {
			request := RawRequest{Method: http.MethodPost, Path: path, Body: body}
			target, err := request.URL(client.baseURL)
			if err != nil {
				return nil, err
			}
			return client.rawDoer(target, request)(ctx)
		},
	}
}

// Page is one page of search results.
type Page[T any] struct {
	// Items are the entities on this page.
	Items []T

	// PageInfo carries the cursor to the next page, and whether there is one.
	PageInfo api.PageInfo

	// Total is the number of matches — *absent* unless the search asked for it with
	// options.withTotal. A pointer, because "the API did not count" and "the API
	// counted zero" are different answers and a command that renders `Total: 0` for
	// the first one is lying.
	Total *int
}

// Search fetches one page.
func Search[Q, S, T any](ctx context.Context, client *Client, operation Op[T], payload SearchPayload[Q, S]) (Page[T], error) {
	var page Page[T]

	if client == nil || operation.Do == nil {
		return page, fmt.Errorf("%s: there is no API client", operation.Name)
	}
	if err := payload.validate(); err != nil {
		return page, err
	}

	body, err := json.Marshal(payload)
	if err != nil {
		return page, fmt.Errorf("%s: encode the search: %w", operation.Name, err)
	}

	result, err := client.do(ctx, operation.Name, func(ctx context.Context) (*http.Response, error) {
		return operation.Do(ctx, client.api, body)
	}, readOperation(operation.ID))
	if err != nil {
		// Here, not in each command: every curated page, every page of an --all walk
		// and the network crawl send their searches through this function.
		return page, ExplainQueryTooComplex(operation.Name, err)
	}
	return decodePage[T](operation, result.Body)
}

// SearchAll yields every match, following the cursor from page to page.
//
// It stops at maxItems ([DefaultMaxItems] unless [MaxItems] says otherwise) and,
// if that cut anything off, yields a *[TruncatedError] as its last element: a
// truncated list that does not say it was truncated is a wrong answer that looks
// like a right one.
//
// The iteration stops at the first error, which is also yielded. A caller that
// breaks out early simply stops fetching.
func SearchAll[Q, S, T any](ctx context.Context, client *Client, operation Op[T], payload SearchPayload[Q, S], opts ...AllOption) iter.Seq2[T, error] {
	settings := allOptions{maxItems: DefaultMaxItems}
	for _, opt := range opts {
		opt(&settings)
	}

	return func(yield func(T, error) bool) {
		var zero T

		if payload.Size == nil {
			size := PageSize
			payload.Size = &size
		}

		seen := 0
		pages := 0
		cursor := ""

		for {
			page, err := Search(ctx, client, operation, payload)
			if err != nil {
				yield(zero, walkError(ctx, operation.Name, err, pages, seen))
				return
			}
			pages++

			if !yieldItems(page.Items, &seen, settings.maxItems, operation.Name, yield) {
				return
			}

			if !page.PageInfo.HasNextPage {
				return
			}

			// A next page fft cannot address, or one it has already read, is a loop.
			// Better to say so than to fetch the same page until the user gives up.
			next := page.PageInfo.EndCursor
			if next == "" || next == cursor {
				yield(zero, fmt.Errorf("%s: the API reports another page but gives no new cursor to it", operation.Name))
				return
			}

			cursor = next
			payload.After = &cursor
		}
	}
}

// WalkTimeoutError says the whole-command --timeout expired part-way through an
// --all walk. --timeout bounds the walk, not one request, so a large tenant can run
// out of time long after every individual page was answering promptly — and a bare
// "context deadline exceeded" names neither the flag nor how far it got.
//
// Nothing already fetched is lost to the caller of the iterator, but an --all
// command does not print half a list as if it were the list, so the command fails.
// It unwraps to [context.DeadlineExceeded], so it exits 9 like any other timeout: the
// hint is for the person, the code for the script.
type WalkTimeoutError struct {
	Op    string
	Pages int
	Items int
	// Err is what the walk's request returned, kept so the cause is never thrown
	// away. It is the walk context's own error, so it matches DeadlineExceeded.
	Err error
}

func (e *WalkTimeoutError) Error() string {
	return fmt.Sprintf("%s: --timeout expired after %s (%s) of an --all walk",
		e.Op, count(e.Pages, "page"), count(e.Items, "item"))
}

func (e *WalkTimeoutError) Unwrap() error { return e.Err }

// count renders "1 page", "2 pages": the message is read by a person, and
// "after 1 pages" is exactly the case a walk cut off on page two prints.
func count(quantity int, noun string) string {
	if quantity == 1 {
		return fmt.Sprintf("1 %s", noun)
	}
	return fmt.Sprintf("%d %ss", quantity, noun)
}

// Hint tells the user how to finish the walk.
func (e *WalkTimeoutError) Hint() string {
	return "--timeout bounds the whole command, not one request: raise it (for example --timeout 10m) for a large list."
}

// walkError names what cut an --all walk short: a deadline, or the API refusing a
// page as too complex. Any other error passes through untouched, because only
// those two are worth saying how far the walk got.
//
// It asks the walk's own context, not the error: the transport's per-request
// header timeout also matches [context.DeadlineExceeded] through errors.Is while
// the walk's context is still live, and blaming --timeout for that — then
// advising a larger one — would name the wrong cause and discard the real one.
func walkError(ctx context.Context, operation string, err error, pages, items int) error {
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return &WalkTimeoutError{Op: operation, Pages: pages, Items: items, Err: err}
	}

	// After the deadline rule, so a timeout is still a timeout. A refusal of the very
	// first page is not part-way through anything: it stays the plain error.
	var tooComplex *QueryTooComplexError
	if pages > 0 && errors.As(err, &tooComplex) {
		walked := *tooComplex
		walked.Walk, walked.Pages, walked.Items = true, pages, items
		return &walked
	}
	return err
}

// AllOption configures [SearchAll].
type AllOption func(*allOptions)

type allOptions struct{ maxItems int }

// MaxItems caps how many items [SearchAll] yields. A value below 1 is ignored.
func MaxItems(limit int) AllOption {
	return func(settings *allOptions) {
		if limit > 0 {
			settings.maxItems = limit
		}
	}
}

// TruncatedError says that a search matched more than [SearchAll] was allowed to
// yield. It is not a failure of the request — the items already yielded are real —
// it is the reason there are no more.
type TruncatedError struct {
	MaxItems int
	Op       string
}

func (e *TruncatedError) Error() string {
	return fmt.Sprintf("there are more results: %s stopped after %d items", e.Op, e.MaxItems)
}

// Hint tells the user how to see the rest.
func (e *TruncatedError) Hint() string {
	return "Narrow the search with a filter, or raise --max-items."
}

// yieldItems hands one page's items to yield, counting each into seen, and reports
// whether the walk goes on. It stops when the consumer does, or at maxItems with a
// *[TruncatedError] as the last element.
func yieldItems[T any](items []T, seen *int, maxItems int, operation string, yield func(T, error) bool) bool {
	var zero T
	for _, item := range items {
		if *seen >= maxItems {
			yield(zero, &TruncatedError{MaxItems: maxItems, Op: operation})
			return false
		}
		if !yield(item, nil) {
			return false
		}
		*seen++
	}
	return true
}

// decodePage reads the paginated envelope.
//
// The envelope is uniform but for the name of the array: facilities, stocks,
// listings. So the field is looked up by the name the [Op] gives, rather than
// guessing that it is the one key that is not pageInfo — a rule a future field on
// the response would quietly break.
func decodePage[T any](operation Op[T], body []byte) (Page[T], error) {
	var page Page[T]

	var fields map[string]json.RawMessage
	if err := json.Unmarshal(body, &fields); err != nil {
		return page, fmt.Errorf("%s: decode the search result: %w", operation.Name, err)
	}

	items, ok := fields[operation.Items]
	if !ok {
		return page, fmt.Errorf("%s: the search result has no %q field", operation.Name, operation.Items)
	}
	if err := json.Unmarshal(items, &page.Items); err != nil {
		return page, fmt.Errorf("%s: decode the %s: %w", operation.Name, operation.Items, err)
	}

	if info, ok := fields["pageInfo"]; ok {
		if err := json.Unmarshal(info, &page.PageInfo); err != nil {
			return page, fmt.Errorf("%s: decode the page info: %w", operation.Name, err)
		}
	}

	total, err := decodeTotal(fields["total"])
	if err != nil {
		return page, fmt.Errorf("%s: decode the total: %w", operation.Name, err)
	}
	page.Total = total

	return page, nil
}

// decodeTotal distinguishes an absent total from a total of zero. The API omits
// the field entirely unless the search asked for it.
func decodeTotal(raw json.RawMessage) (*int, error) {
	if len(raw) == 0 || string(raw) == "null" {
		return nil, nil
	}

	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return nil, err
	}
	// The schema types it as a number rather than an integer, so it is read as one
	// and narrowed here, where a fractional count would be a bug worth reporting.
	value, err := number.Int64()
	if err != nil {
		return nil, err
	}

	total := int(value)
	return &total, nil
}
