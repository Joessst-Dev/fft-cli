// Package httplog logs HTTP traffic for --debug, with the secrets taken out.
//
// It is a leaf package on purpose. Both the traffic to Google (whose request URL
// carries the Firebase API key and whose request body carries the password) and
// the traffic to fulfillmenttools (whose every request carries a bearer token)
// have to be logged by the same rules, and the two packages that own those
// clients — auth and client — must not import each other. The redaction lives
// here so that there is exactly one implementation of it.
//
// # What is removed
//
// The Authorization header, the ?key= query parameter, and any password, token or
// refresh token appearing as a JSON field or a form field. A --debug dump is the
// single most likely thing a user pastes into a bug report, so the bar is not
// "unlikely to leak" but "cannot".
package httplog

import (
	"bytes"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// Redacted is what a secret is replaced with. It is deliberately conspicuous: a
// reader who sees it knows something was removed, rather than wondering whether
// the value really was empty.
const Redacted = "[REDACTED]"

// maxBody caps how much of a body is logged. Enough to see the shape of a
// request; not enough for a 2,000-facility page to bury the terminal.
const maxBody = 4 << 10

// jsonSecretFields are the JSON string fields whose value is a secret. Google's
// sign-in request carries the password and its answer carries both tokens; the
// fulfillmenttools API carries the OIDC clientSecret, a currentPassword and the
// firebaseWebApiKey as raw request bodies that --debug dumps. The list is named
// rather than inlined so a single place feeds both the regex and the drift gate
// (see [SecretJSONFields]) that asserts it against the API spec.
var jsonSecretFields = []string{
	"password",
	"idToken", "refreshToken", "id_token", "refresh_token", "access_token",
	"clientSecret", "client_secret",
	"currentPassword",
	"firebaseWebApiKey",
	"customToken",
}

var (
	// keyParam matches the ?key= / &key= carrying the Firebase Web API key. Every
	// error the standard library produces from an HTTP request quotes the whole
	// URL, so without this the key lands in the user's terminal — and from there
	// in the bug report they paste it into.
	keyParam = regexp.MustCompile(`(?i)([?&]key=)[^&\s"']*`)

	// jsonSecret matches a sensitive JSON string field. The value class consumes an
	// escaped quote (\") as one unit — a password containing a " must not leak its
	// tail (json.Marshal encodes it as \") — and the closing quote is optional, so
	// a value that runs off the end of a truncated body is redacted rather than
	// printed up to where the buffer was cut.
	jsonSecret = regexp.MustCompile(`(?i)"(` + strings.Join(jsonSecretFields, "|") + `)"(\s*:\s*)"(?:\\.|[^"\\])*"?`)

	// formSecret matches the same secrets in an x-www-form-urlencoded body, which
	// is the shape the token refresh is sent in.
	formSecret = regexp.MustCompile(`(?i)\b(password|refresh_token|id_token|access_token)=[^&\s]*`)
)

// SecretJSONFields returns the JSON field names whose values [Redact] removes.
// It is exported so a drift gate can assert the redactor covers every
// secret-valued field the API spec defines — the swagger is regenerated without
// notice, and a new credential field that nobody adds here would otherwise leak
// into a --debug trace silently.
func SecretJSONFields() []string {
	return slices.Clone(jsonSecretFields)
}

// sensitiveHeaders are logged as their name only. A bearer token is not more
// useful to a reader than the fact that one was sent.
var sensitiveHeaders = map[string]bool{
	"authorization":       true,
	"proxy-authorization": true,
	"cookie":              true,
	"set-cookie":          true,
}

// Redact removes from text the API key, any password or token it carries, and any of
// the extra secrets given that appear in it verbatim.
//
// Very short extras are left alone: replacing every occurrence of a three-letter
// password would mangle the message into uselessness, and the message is the only
// thing the user has to go on.
func Redact(text string, extra ...string) string {
	for _, secret := range extra {
		if len(secret) < 8 {
			continue
		}
		text = strings.ReplaceAll(text, secret, Redacted)
	}

	text = keyParam.ReplaceAllString(text, "${1}"+Redacted)
	text = jsonSecret.ReplaceAllString(text, `"${1}"${2}"`+Redacted+`"`)
	return formSecret.ReplaceAllString(text, "${1}="+Redacted)
}

// Transport logs every request it carries, and the response to it, to w.
//
// It is a RoundTripper rather than a wrapper around the call sites because that is
// the only layer that sees what was *actually* sent: the headers another
// RoundTripper added, the body the generated client encoded. It changes nothing
// about the request.
type Transport struct {
	w    io.Writer
	base http.RoundTripper
	now  func() time.Time

	// mu keeps two concurrent requests from interleaving their lines. A CLI mostly
	// issues one request at a time, but a dump that cannot be read is not a dump.
	mu sync.Mutex
}

var _ http.RoundTripper = (*Transport)(nil)

// New returns a Transport logging to out. A nil base means http.DefaultTransport.
func New(out io.Writer, base http.RoundTripper) *Transport {
	return &Transport{w: out, base: base, now: time.Now}
}

// RoundTrip implements http.RoundTripper.
func (t *Transport) RoundTrip(request *http.Request) (*http.Response, error) {
	if t.w == nil {
		return t.roundTrip(request)
	}

	t.logRequest(request)

	start := t.now()
	response, err := t.roundTrip(request)
	elapsed := t.now().Sub(start).Round(time.Millisecond)

	if err != nil {
		t.printf("< %s (after %s)\n\n", Redact(err.Error()), elapsed)
		return nil, err
	}

	t.logResponse(response, elapsed)
	return response, nil
}

func (t *Transport) roundTrip(request *http.Request) (*http.Response, error) {
	if t.base != nil {
		return t.base.RoundTrip(request)
	}
	return http.DefaultTransport.RoundTrip(request)
}

func (t *Transport) logRequest(request *http.Request) {
	var dump strings.Builder
	// Redacted() masks a password in the URL's userinfo (user:pass@host); Redact
	// then takes out the ?key= and anything handed to it verbatim.
	fmt.Fprintf(&dump, "> %s %s\n", request.Method, Redact(request.URL.Redacted()))
	writeHeaders(&dump, ">", request.Header)

	// request.Body is a one-shot reader that belongs to the transport underneath;
	// only GetBody may be read, and only the standard library sets it — for a body
	// it knows how to replay.
	if snippet, ok := requestBodySnippet(request); ok {
		fmt.Fprintf(&dump, "> %s\n", snippet)
	}

	t.print(dump.String())
}

// requestBodySnippet renders the request body for the log from a replay of it,
// reporting false when there is no body that can be replayed.
func requestBodySnippet(request *http.Request) (string, bool) {
	if request.GetBody == nil {
		return "", false
	}
	body, err := request.GetBody()
	if err != nil {
		return "", false
	}
	defer body.Close()
	return read(body)
}

func (t *Transport) logResponse(response *http.Response, elapsed time.Duration) {
	var dump strings.Builder
	fmt.Fprintf(&dump, "< %s (in %s)\n", response.Status, elapsed)
	writeHeaders(&dump, "<", response.Header)

	// The body belongs to the caller. Only the part that is logged is buffered; the
	// rest still streams, so a --debug run of a large page does not hold it all in
	// memory.
	head, err := io.ReadAll(io.LimitReader(response.Body, maxBody+1))
	if err == nil {
		if snippet, ok := snippet(head); ok {
			fmt.Fprintf(&dump, "< %s\n", snippet)
		}
		response.Body = &joinedBody{head: bytes.NewReader(head), rest: response.Body}
	}

	dump.WriteString("\n")
	t.print(dump.String())
}

// joinedBody re-attaches the bytes the logger read to the ones still on the wire.
// Closing it closes the response body, which is what the caller's defer expects.
type joinedBody struct {
	head *bytes.Reader
	rest io.ReadCloser
}

func (b *joinedBody) Read(buffer []byte) (int, error) {
	if b.head.Len() > 0 {
		return b.head.Read(buffer)
	}
	return b.rest.Read(buffer)
}

func (b *joinedBody) Close() error { return b.rest.Close() }

func writeHeaders(dump *strings.Builder, prefix string, header http.Header) {
	// Sorted, so that two runs of the same command produce a diffable dump.
	for _, name := range slices.Sorted(maps.Keys(header)) {
		value := strings.Join(header.Values(name), ", ")
		if sensitiveHeaders[strings.ToLower(name)] {
			value = Redacted
		}
		fmt.Fprintf(dump, "%s %s: %s\n", prefix, name, Redact(value))
	}
}

// read renders a body for the log, reporting whether there was one at all.
func read(body io.Reader) (string, bool) {
	raw, err := io.ReadAll(io.LimitReader(body, maxBody+1))
	if err != nil {
		return "", false
	}
	return snippet(raw)
}

func snippet(raw []byte) (string, bool) {
	if len(raw) == 0 {
		return "", false
	}

	// A body is quoted on one line: a request is one entry in the dump, and a
	// pretty-printed JSON page would drown every other entry.
	//
	// Redact runs on the whole buffer *before* it is truncated: a secret value
	// whose closing quote falls past the cut would otherwise slip through the
	// pattern (which needs the pair) and print up to where the buffer ended.
	rendered := Redact(strings.Join(strings.Fields(string(raw)), " "))
	if len(raw) > maxBody {
		if len(rendered) > maxBody {
			rendered = rendered[:maxBody]
		}
		rendered += " … (truncated)"
	}
	return rendered, true
}

func (t *Transport) print(text string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	// A failed write to the debug stream is not worth failing the command over: the
	// user asked for a trace, not for a guarantee.
	_, _ = io.WriteString(t.w, text)
}

func (t *Transport) printf(format string, args ...any) {
	t.print(fmt.Sprintf(format, args...))
}
