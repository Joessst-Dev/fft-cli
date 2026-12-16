package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
)

// contentTypeJSON is what every fulfillmenttools request body is.
const contentTypeJSON = "application/json"

// entityDoc is an API entity as JSON, decoded but not modelled.
//
// Every mutating command works on this rather than on the generated models. The
// spec is versionless and moves without notice, so a generated struct knows only
// the fields of the last regeneration, and encoding/json drops every other field
// on decode. A PUT that round-tripped an entity through such a struct would
// silently *delete* whatever the API added since: data loss wearing a type system.
//
// So an entity is carried as the API sent it, and only the fields fft actually
// changes are touched.
type entityDoc map[string]any

// decodeDoc reads an entity (or a request body) as a document.
//
// UseNumber keeps every number exactly as written. Without it a version of
// 9007199254740993 becomes a float64 and comes back as 9007199254740992, which
// is the kind of bug that only ever bites in production.
func decodeDoc(raw []byte, what string) (entityDoc, error) {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()

	var doc entityDoc
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("decode %s: %w", what, err)
	}
	if doc == nil {
		return nil, fmt.Errorf("decode %s: it is null, not a JSON object", what)
	}
	return doc, nil
}

// docVersion reads the optimistic-locking version off an entity. what names the
// entity in the failure, because "it has no version" is only actionable if the
// user is told what "it" was.
func docVersion(doc entityDoc, what string) (int, error) {
	number, ok := doc["version"].(json.Number)
	if !ok {
		return 0, fmt.Errorf("the %s has no version, so it cannot be updated safely", what)
	}

	version, err := number.Int64()
	if err != nil {
		return 0, fmt.Errorf("the %s's version %q is not a whole number: %w", what, number, err)
	}
	return int(version), nil
}

// versionedDoc is an entity read ahead of a write, with the version to send back.
type versionedDoc = client.Versioned[entityDoc]

// decodeVersioned is an entity read ahead of a write. It fails when the version
// is missing, because a write needs one to send back and there is no safe default.
func decodeVersioned(raw []byte, noun string) (versionedDoc, error) {
	doc, err := decodeDoc(raw, "the "+noun)
	if err != nil {
		return versionedDoc{}, err
	}

	version, err := docVersion(doc, noun)
	if err != nil {
		return versionedDoc{}, err
	}
	return versionedDoc{Entity: doc, Version: version}, nil
}

// readDoc reads a request body from a file (or stdin, for "-") as a document. A
// body that is not a JSON object is the user's file at fault, so it is a usage
// error and not a failure.
func readDoc(deps *Deps, path string) (entityDoc, error) {
	raw, err := readBody(deps, path)
	if err != nil {
		return nil, err
	}

	doc, err := decodeDoc(raw, path)
	if err != nil {
		return nil, exitcode.UsageError{Err: err}
	}
	return doc, nil
}

// docString reads a string field, or "" when it is absent or is not one.
func docString(doc entityDoc, key string) string {
	text, _ := doc[key].(string)
	return text
}

// tenantClient resolves the active project and builds an authenticated client
// for it — the first three lines of every command that talks to the tenant.
func tenantClient(deps *Deps) (*client.Client, error) {
	session, err := deps.tokenSource()
	if err != nil {
		return nil, err
	}
	return deps.apiClient(session.project, session.source)
}

// sendDoc issues a request whose body is doc, and returns the API's answer
// verbatim. The raw bytes are what -o json prints; re-encoding a decoded form
// would drop whatever fft has no field for.
//
// The answer is deliberately *not* decoded here. A 2xx with an empty body is a
// legitimate answer — the actions endpoint and some PATCHes give one — and
// failing to parse it would fail a command whose write had already landed, whose
// natural remedy is to run the mutation a second time. On a create, that means a
// duplicate. Nothing needs the decoded form anyway: the callers render the bytes.
func sendDoc(ctx context.Context, apiClient *client.Client, operation string, body []byte,
	send func(ctx context.Context, body io.Reader) (*http.Response, error),
) ([]byte, error) {
	result, err := apiClient.Do(ctx, operation, func(ctx context.Context) (*http.Response, error) {
		// A fresh Reader per attempt: Do may call this twice, and a Reader consumed
		// by the first attempt would send an empty body on the second.
		return send(ctx, bytes.NewReader(body))
	})
	if err != nil {
		return nil, err
	}
	return result.Body, nil
}

// sendEntity marshals doc and sends it. It is sendDoc for the common case where
// the body is a document fft assembled rather than bytes it read from a file.
func sendEntity(ctx context.Context, apiClient *client.Client, operation string, doc entityDoc,
	send func(ctx context.Context, body io.Reader) (*http.Response, error),
) ([]byte, error) {
	body, err := json.Marshal(doc)
	if err != nil {
		return nil, fmt.Errorf("%s: encode the request: %w", operation, err)
	}
	return sendDoc(ctx, apiClient, operation, body, send)
}

// putVersioned writes doc back through [client.UpdateVersioned], stamping the
// version on the way out, and returns the API's answer verbatim.
//
// The answer is captured on the way past, because UpdateVersioned is generic over
// the decoded entity and -o json must print the bytes the API sent, not fft's
// re-encoding of them.
func putVersioned(ctx context.Context, apiClient *client.Client, operation string,
	get client.GetFn[entityDoc], mutate func(*entityDoc) error, expected *int,
	send func(ctx context.Context, body io.Reader) (*http.Response, error),
) ([]byte, error) {
	var raw []byte

	put := func(ctx context.Context, doc entityDoc, version int) (entityDoc, error) {
		doc["version"] = version

		answer, err := sendEntity(ctx, apiClient, operation, doc, send)
		if err != nil {
			return nil, err
		}
		raw = answer
		return nil, nil
	}

	if _, err := client.UpdateVersioned(ctx, get, put, mutate, expected); err != nil {
		return nil, err
	}
	return raw, nil
}

// replaceWith is the mutation of a write whose body is decided up front: whatever
// was read, replacement is what gets sent.
func replaceWith(replacement entityDoc) func(*entityDoc) error {
	return func(doc *entityDoc) error {
		*doc = replacement
		return nil
	}
}

// renderEntity renders one entity: the API's own JSON under -o json, a one-row
// table otherwise.
//
// A 2xx with no body is a legitimate answer to a mutation. There is nothing to
// render, the notice on stderr has already said what happened, and inventing a row
// for it would be worse than printing none.
func renderEntity(deps *Deps, raw []byte,
	rows func(style output.Style, items []json.RawMessage) (output.Rows, error),
) error {
	if len(bytes.TrimSpace(raw)) == 0 {
		return nil
	}

	table, err := rows(deps.Printer.Style(), []json.RawMessage{raw})
	if err != nil {
		return err
	}
	return deps.Printer.RenderRaw(table, raw)
}

// viewRows builds a table by decoding each item into the view V and rendering it
// with row. An entity fft cannot parse is a bug worth reporting, not a row worth
// skipping, so a decode failure fails the whole table.
func viewRows[V any](items []json.RawMessage, noun string, headers []string, row func(V) []string) (output.Rows, error) {
	rows := make([][]string, 0, len(items))

	for i, item := range items {
		var view V
		if err := json.Unmarshal(item, &view); err != nil {
			return output.Rows{}, fmt.Errorf("decode %s %d of %d: %w", noun, i+1, len(items), err)
		}
		rows = append(rows, row(view))
	}
	return output.Rows{Headers: headers, Rows: rows}, nil
}

// readBody reads a request body from a file, or from stdin when path is "-".
func readBody(deps *Deps, path string) ([]byte, error) {
	var (
		raw []byte
		err error
	)

	if path == "-" {
		raw, err = io.ReadAll(deps.In)
	} else {
		raw, err = os.ReadFile(path)
	}
	if err != nil {
		return nil, exitcode.UsageError{Err: fmt.Errorf("read %s: %w", path, err)}
	}

	if !json.Valid(raw) {
		return nil, exitcode.UsageError{Err: fmt.Errorf("%s does not contain valid JSON", path)}
	}
	return raw, nil
}

// enumValues is [enumValue] for every value of a repeatable flag, typed as the
// filter that sends them.
func enumValues[T ~string](flag string, values, allowed []string) ([]T, error) {
	out := make([]T, 0, len(values))
	for _, value := range values {
		valid, err := enumValue(flag, value, allowed)
		if err != nil {
			return nil, err
		}
		out = append(out, T(valid))
	}
	return out, nil
}

// enumValue normalises a user's flag value to the API's spelling, or says which
// values it would have accepted. Case is forgiven: --status active is what a
// human types, and refusing it teaches nothing.
func enumValue(flag, value string, allowed []string) (string, error) {
	up := strings.ToUpper(strings.TrimSpace(value))
	for _, candidate := range allowed {
		if up == candidate {
			return candidate, nil
		}
	}
	return "", exitcode.UsageError{Err: fmt.Errorf("unknown --%s value %q: want one of %s",
		flag, value, strings.Join(allowed, ", "))}
}

// field renders an absent value as a dash. An empty cell reads as a rendering
// bug; a dash reads as "the API did not send one", which is what it means.
func field(style output.Style, value string) string {
	if value == "" {
		return style.Faint("-")
	}
	return value
}

// ptr is the one-liner the generated models need everywhere: their optional
// fields are pointers, and Go has no address-of for a literal.
func ptr[T any](value T) *T { return &value }
