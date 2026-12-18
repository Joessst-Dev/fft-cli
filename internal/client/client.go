// Package client is the fulfillmenttools API as the rest of fft sees it.
//
// It wraps the generated client (which owns the paths, the models and — crucially
// — the per-parameter query encoding) with the five things every command needs and
// none should reimplement:
//
//   - the error envelope decoded as the JSON *array* it actually is, mapped to an
//     exit code and a hint ([APIError], [Check]);
//   - a retry that knows the difference between a request it may repeat and one it
//     may not ([Client.Do]);
//   - the reactive 401: refresh the token and retry, exactly once;
//   - cursor pagination as one generic, because every /search endpoint in the API
//     has the same shape ([Search], [SearchAll]);
//   - optimistic locking as one generic, because `version` travels in the body and
//     every mutation is therefore a read-then-write ([UpdateVersioned]).
//
// # Why the retry is here and not in a RoundTripper
//
// A RoundTripper is handed a request whose body is a one-shot io.ReadCloser. By
// the time a 401 or a 500 comes back the body has been consumed, and replaying it
// is impossible in the general case. A retry at that layer works in the specs,
// where the body is a bytes.Reader, and silently sends an empty POST in
// production. So the retry lives here, where a request is a [Doer] that can simply
// be called again.
package client

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/auth"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/httplog"
)

// contentTypeJSON is what every fulfillmenttools request body is.
const contentTypeJSON = "application/json"

// Client is one tenant, authenticated.
//
// The generated client underneath is reachable through [Client.API] for the calls
// that need no retry — `fft ping` against /api/status, say. Everything else goes
// through [Client.Do], which is what turns a generated call into one that retries
// safely, refreshes on a 401, and fails with a message the user can act on.
type Client struct {
	api    *api.ClientWithResponses
	source auth.TokenSource
	retry  Retry

	// baseURL and hc are the raw request path ([Client.DoRaw]): the generated client
	// covers eight tags, and the other 490 operations are reached by building the
	// request from spec metadata and sending it with the same signed, logged,
	// TLS-floored HTTP client the generated one uses.
	baseURL string
	hc      *http.Client
}

// Option configures the client.
type Option func(*options)

type options struct {
	source   auth.TokenSource
	hc       *http.Client
	debug    io.Writer
	retry    Retry
	observer func(status int)
}

// WithTokenSource authenticates every request with source.
//
// Without it the client is unauthenticated, which is exactly what `fft ping`
// wants: /api/status is the one endpoint that answers without a token, so it can
// prove connectivity even when the credentials are the thing that is broken.
func WithTokenSource(source auth.TokenSource) Option {
	return func(settings *options) { settings.source = source }
}

// WithHTTPClient replaces the underlying HTTP client.
func WithHTTPClient(httpClient *http.Client) Option {
	return func(settings *options) { settings.hc = httpClient }
}

// WithDebug logs every request and response to out, redacted. This is --debug.
func WithDebug(out io.Writer) Option {
	return func(settings *options) { settings.debug = out }
}

// WithRetry replaces the retry policy. Fields left zero keep their default.
func WithRetry(retry Retry) Option {
	return func(settings *options) { settings.retry = retry }
}

// WithObserver reports the HTTP status of every response the tenant sends back.
//
// It sees each attempt, not each call: a 401 answered by a refresh and a retry is
// two reports, the last of which is what the call finally got. A request that never
// received a response — refused, timed out, cancelled — is not reported at all,
// because there is no status to report and inventing one (0, say) would be a lie a
// history view would faithfully repeat.
//
// observe runs on the goroutine that sent the request and must not block.
func WithObserver(observe func(status int)) Option {
	return func(settings *options) { settings.observer = observe }
}

// New returns the client for the tenant at baseURL.
func New(baseURL string, opts ...Option) (*Client, error) {
	if strings.TrimSpace(baseURL) == "" {
		return nil, fmt.Errorf("the project has no base URL")
	}

	var settings options
	for _, opt := range opts {
		opt(&settings)
	}

	httpClient := settings.hc
	if httpClient == nil {
		httpClient = &http.Client{Transport: transport()}
	}

	// The layering matters. The logger goes underneath the bearer transport so that
	// it sees the Authorization header it must redact; the bearer transport goes on
	// top so that a retried request is signed with the token that was current when
	// it was retried, not when it was first built.
	base := httpClient.Transport
	if base == nil {
		base = transport()
	}
	if settings.debug != nil {
		base = httplog.New(settings.debug, base)
	}
	if settings.source != nil {
		base = &auth.Transport{Source: settings.source, Base: base}
	}
	// Outermost, so that what it reports is what the caller's attempt actually got —
	// after the token was attached, and whatever the layers beneath made of it.
	if settings.observer != nil {
		base = observingTransport{observe: settings.observer, base: base}
	}

	signed := &http.Client{
		Transport:     base,
		Timeout:       httpClient.Timeout,
		CheckRedirect: pinRedirect,
		Jar:           httpClient.Jar,
	}

	generated, err := api.NewClientWithResponses(baseURL, api.WithHTTPClient(signed))
	if err != nil {
		return nil, fmt.Errorf("build the API client for %s: %w", baseURL, err)
	}

	return &Client{
		api:     generated,
		source:  settings.source,
		retry:   settings.retry.withDefaults(),
		baseURL: baseURL,
		hc:      signed,
	}, nil
}

// API is the generated client, for a call that does not go through [Client.Do].
func (c *Client) API() *api.ClientWithResponses { return c.api }

// pinRedirect refuses a redirect that leaves the origin the request started on.
//
// The tenant bearer token is attached by [auth.Transport] on every hop, not on the
// caller's req.Header, so Go's own cross-domain header stripping never engages — it
// strips only the headers it set from the original request. Without this guard a 3xx
// from the base host to an attacker host would re-attach the live token to that host.
// Origin is scheme+host: the scheme is pinned so a same-host https→http downgrade —
// which would put the token on the wire in cleartext — is refused as well, and the
// host is compared through [originHost] so that host case and a default port
// (:443/:80) do not spuriously read as a different origin and break a legitimate
// gateway redirect. Same-origin redirects are still followed, up to the stdlib limit
// of 10, past which we error exactly as Go's default policy does rather than handing
// back the in-flight 3xx as a success. It is not overridable through [WithHTTPClient]:
// on a token that rides every hop, refusing the off-origin redirect is an invariant,
// not a policy the caller may relax.
func pinRedirect(request *http.Request, via []*http.Request) error {
	origin := via[0].URL
	if request.URL.Scheme != origin.Scheme || originHost(request.URL) != originHost(origin) {
		return fmt.Errorf("refusing cross-origin redirect from %s://%s to %s://%s",
			origin.Scheme, origin.Host, request.URL.Scheme, request.URL.Host)
	}
	if len(via) >= 10 {
		return fmt.Errorf("stopped after %d redirects", len(via))
	}
	return nil
}

// originHost is a URL's host in a form two same-origin URLs share regardless of
// spelling: lower-cased (net/url lower-cases the scheme but not the host), with a
// scheme-default port dropped so ":443"/":80" compares equal to the implicit form.
// net.JoinHostPort re-adds IPv6 brackets, so "[::1]:8443" survives a round trip.
func originHost(target *url.URL) string {
	host := strings.ToLower(target.Hostname())
	port := target.Port()
	if port == "" ||
		(target.Scheme == "https" && port == "443") ||
		(target.Scheme == "http" && port == "80") {
		return host
	}
	return net.JoinHostPort(host, port)
}

// observingTransport hands each response's status to observe.
type observingTransport struct {
	observe func(status int)
	base    http.RoundTripper
}

func (t observingTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(request)
	if err == nil && response != nil {
		t.observe(response.StatusCode)
	}
	return response, err
}

// transport is the default transport for tenant traffic: TLS 1.2 as the floor,
// because the bearer token rides on every request.
func transport() http.RoundTripper {
	roundTripper := http.DefaultTransport.(*http.Transport).Clone()
	roundTripper.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	roundTripper.ResponseHeaderTimeout = 60 * time.Second
	roundTripper.OnProxyConnectResponse = refuseConnect
	return roundTripper
}

// ProxyRefusedError is an explicit proxy (HTTPS_PROXY) declining to open the tunnel
// to the tenant. net/http never hands such a refusal back as a response — it turns
// any non-200 CONNECT reply into a bare transport error, `Get "…": Forbidden` — so
// APIError.Check never sees it. This is the typed error that reaches the user
// instead, with the same hint an in-tunnel intermediary gets.
type ProxyRefusedError struct {
	// Status is the CONNECT response's status code (403, 407, …).
	Status int
	// Proxy is the proxy's host, without credentials.
	Proxy string
}

func (e *ProxyRefusedError) Error() string {
	return fmt.Sprintf("the proxy %s refused to connect to the tenant (HTTP %d %s)", e.Proxy, e.Status, http.StatusText(e.Status))
}

// ExitCode says whether trying again can help. The request never reached the tenant,
// so neither 4 (auth) nor 5 (permission) is true of it. A 5xx is the proxy being down
// or overloaded, which passes, so a script should back off (9). Anything else — 403,
// 407 — is the proxy's policy or its credentials for us, which a retry will not
// change, so it stays a plain failure.
func (e *ProxyRefusedError) ExitCode() int {
	if e.Status >= http.StatusInternalServerError {
		return exitcode.Unavailable
	}
	return exitcode.General
}

// Hint implements the same hint interface APIError does.
func (e *ProxyRefusedError) Hint() string { return intermediaryHint }

const intermediaryHint = "The request did not reach the tenant, so this account's permissions are not the cause. Check the proxy or firewall settings (HTTPS_PROXY / NO_PROXY) or ask whoever runs it."

// refuseConnect is Transport.OnProxyConnectResponse: it is called for every CONNECT
// reply, including the 200 that means success.
func refuseConnect(_ context.Context, proxyURL *url.URL, _ *http.Request, response *http.Response) error {
	if response.StatusCode == http.StatusOK {
		return nil
	}
	// Host only: a proxy URL may carry user:password, which must not reach a terminal.
	return &ProxyRefusedError{Status: response.StatusCode, Proxy: proxyURL.Host}
}

// APIError is a non-2xx answer from fulfillmenttools.
//
// The error envelope is a JSON *array* of ErrorInner — [{"summary":"…"}] — and not
// an object. Decoding it into a struct succeeds and produces {} for every error,
// which is how an API turns "no facility matching request X was found" into
// silence.
type APIError struct {
	// Status is the HTTP status code.
	Status int
	// Errors is the decoded envelope. It is empty when the body was not one — a
	// proxy's HTML 502, say.
	Errors []api.ErrorInner
	// Envelope is whether the body was a JSON array at all — the tenant's shape —
	// even an empty one, which leaves Errors empty. Intermediary keys on this and
	// not on len(Errors), so that a tenant's `[]` is not blamed on a proxy.
	Envelope bool
	// Body is the raw response, kept only when it could not be decoded, so that
	// the user is told *something* rather than "HTTP 502".
	Body string
}

func (e *APIError) Error() string {
	if conflict, ok := e.Conflict(); ok {
		return fmt.Sprintf("version conflict: you sent v%d, current is v%d", conflict.Sent, conflict.Current)
	}

	if e.Intermediary() {
		message := fmt.Sprintf("a proxy or gateway between fft and the tenant refused the request (HTTP %d)", e.Status)
		if e.Body != "" {
			message += ": " + e.Body
		}
		return message
	}

	if len(e.Errors) == 0 {
		if e.Body == "" {
			return fmt.Sprintf("the API returned HTTP %d", e.Status)
		}
		return fmt.Sprintf("the API returned HTTP %d: %s", e.Status, e.Body)
	}

	summaries := make([]string, 0, len(e.Errors))
	for _, inner := range e.Errors {
		summaries = append(summaries, inner.Summary)
	}
	return fmt.Sprintf("the API returned HTTP %d: %s", e.Status, strings.Join(summaries, "; "))
}

// Conflict reports the two versions a 409 carries. ok is false for anything else — including a 409 whose
// envelope, for once, did not carry them.
//
// This is the gift the array envelope brings: the server tells us exactly how
// stale we were, so the user is told too, instead of "409 Conflict".
func (e *APIError) Conflict() (VersionConflict, bool) {
	if e.Status != http.StatusConflict {
		return VersionConflict{}, false
	}

	for _, inner := range e.Errors {
		if inner.RequestVersion != nil && inner.Version != nil {
			return VersionConflict{Sent: *inner.RequestVersion, Current: *inner.Version}, true
		}
	}
	return VersionConflict{}, false
}

// VersionConflict is the pair of versions a 409 carries: the one the request
// sent and the one the server holds.
type VersionConflict struct {
	Sent    int64
	Current int64
}

// Intermediary reports an auth-class refusal (401, 403, 407) that did not come
// from the tenant: a corporate egress proxy, firewall or gateway answered instead.
//
// The tenant's errors always carry the JSON-array envelope, so a body that is not
// a JSON array is the tell — an empty array still is one. An empty body is
// deliberately not counted — the tenant has been seen to answer bare, and blaming a
// proxy for a real permission failure would send the user off to the wrong team.
// 407 is the exception: only a proxy sends it.
func (e *APIError) Intermediary() bool {
	switch e.Status {
	case http.StatusProxyAuthRequired:
		return true
	case http.StatusUnauthorized, http.StatusForbidden:
		return !e.Envelope && e.Body != ""
	default:
		return false
	}
}

// ExitCode implements the interface exitcode.FromError looks for, so a script can
// tell "you are not permitted" from "it does not exist" without parsing text.
func (e *APIError) ExitCode() int {
	switch {
	case e.Status == http.StatusUnauthorized:
		return exitcode.Auth
	case e.Status == http.StatusForbidden:
		return exitcode.Forbidden
	case e.Status == http.StatusNotFound:
		return exitcode.NotFound
	case e.Status == http.StatusConflict:
		return exitcode.Conflict
	case e.Status >= http.StatusInternalServerError:
		return exitcode.Unavailable
	default:
		return exitcode.General
	}
}

// Hint names the command that would fix the failure, where there is one.
func (e *APIError) Hint() string {
	if conflict, ok := e.Conflict(); ok {
		return fmt.Sprintf("Re-run the command to read the current version, or pass --if-version %d.", conflict.Current)
	}

	if e.Intermediary() {
		return intermediaryHint
	}

	switch e.Status {
	case http.StatusUnauthorized:
		return "Run 'fft auth refresh', or 'fft project add <name> --force' to sign in again."
	case http.StatusForbidden:
		return "Run 'fft auth whoami' to see which permissions this account actually has."
	case http.StatusTooManyRequests:
		return "The API is rate-limiting this tenant. Try again in a moment."
	default:
		return ""
	}
}

// TransportError is a request that never got an answer: the connection was refused
// or reset, the name did not resolve, the TLS handshake failed, a proxy would not
// open the tunnel. The upstream is unreachable, which a script should treat as
// transient and retry later, so it exits 9 rather than the 1 of an unclassified
// failure.
//
// A cancellation is the exception: it is the user pressing ^C, not the network, and
// [exitcode.FromError] checks for it before it asks the error, so it still exits 130.
type TransportError struct {
	// Op names the operation in a sentence ("list the facilities").
	Op string
	// Err is what the HTTP client returned. It is a *url.Error, so the message keeps
	// the URL, which is the point of a network failure.
	Err error
}

func (e *TransportError) Error() string { return fmt.Sprintf("%s: %v", e.Op, e.Err) }
func (e *TransportError) Unwrap() error { return e.Err }

// ExitCode is Unavailable: upstream did not answer.
func (e *TransportError) ExitCode() int { return exitcode.Unavailable }

// RequestError reports a request that never got an answer.
//
// http.Client wraps every transport failure in a *url.Error, which prints as
// `Get "https://…/api/…": <cause>`. When the cause is fft's own — a token it could
// not mint, a proxy's refusal — that prefix buries the one sentence the user needs
// ("sign in again") behind a URL they did not type. So an error that already knows
// its exit code is returned as it is, with its hint intact; a genuine network
// failure keeps the URL, because there the URL is the point, and is a
// [TransportError].
//
// The token source runs inside the round trip, so its failures arrive as a
// *url.Error too. One that is not itself a network failure — a locked keychain, a
// failed cache write — never left the machine, so it is wrapped without the URL and
// without claiming the upstream was at fault: a script retrying on 9 would loop on
// something a retry cannot fix. One that is (Google's token endpoint unreachable)
// is still a transport failure.
func RequestError(operation string, err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return fmt.Errorf("%s: %w", operation, err)
	}

	var coded interface{ ExitCode() int }
	if errors.As(urlErr.Err, &coded) {
		if cause, ok := coded.(error); ok {
			return cause
		}
	}

	var tokenErr *auth.TokenError
	if errors.As(urlErr.Err, &tokenErr) {
		var inner *url.Error
		if !errors.As(tokenErr.Err, &inner) {
			return fmt.Errorf("%s: %w", operation, tokenErr.Err)
		}
	}
	return &TransportError{Op: operation, Err: err}
}

// maxBody caps how much of an error body is quoted back at the user. A proxy that
// answers with a megabyte of HTML should not fill the terminal.
const maxBody = 512

// Check turns a non-2xx response into an *APIError, and returns nil for a 2xx.
func Check(status int, body []byte) error {
	if status >= 200 && status < 300 {
		return nil
	}

	apiErr := &APIError{Status: status}
	// A JSON `null` also unmarshals into a slice without error, so the leading
	// bracket is what says "array", not the absence of a decode error.
	apiErr.Envelope = bytes.HasPrefix(bytes.TrimSpace(body), []byte("[")) && json.Unmarshal(body, &apiErr.Errors) == nil
	if !apiErr.Envelope || len(apiErr.Errors) == 0 {
		apiErr.Errors = nil
		apiErr.Body = truncate(strings.TrimSpace(string(body)), maxBody)
	}
	return apiErr
}

func truncate(text string, limit int) string {
	if len(text) <= limit {
		return text
	}
	return text[:limit] + "…"
}
