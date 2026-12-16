package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Joessst-Dev/fft-cli/internal/api"
	"github.com/Joessst-Dev/fft-cli/internal/auth"
)

// maxResponse caps how much of a response is read into memory. A search page of
// 250 facilities is a few hundred kilobytes; anything vastly larger is a captive
// portal or a proxy error page, and reading it unbounded is a denial of service we
// would be performing on ourselves.
const maxResponse = 64 << 20

// Doer issues one attempt of a request.
//
// It must build a *fresh* request every time it is called, because [Client.Do]
// calls it again to retry and an http.Request body is a one-shot reader. Every
// generated api.ClientInterface method satisfies this: each call marshals the body
// anew. A Doer that closes over an io.Reader does not, and would retry by sending
// an empty body.
type Doer func(ctx context.Context) (*http.Response, error)

// Result is a 2xx answer: everything a caller could want from it, with the body
// already read and the connection already returned to the pool.
type Result struct {
	Status int
	Header http.Header
	Body   []byte
}

// Retry is the retry policy. A zero Retry means the defaults.
//
// # The idempotency rule
//
// A 429 is retried for every method: the request provably did not happen. A 5xx or
// a dropped connection is retried only for GET, PUT and DELETE — a POST that
// answered 500 may still have created the facility, and re-sending it would create
// a second one. There is no way to tell from the outside, so fft does not guess:
// it surfaces the error and lets the user look.
//
// The exception is a POST the spec says changes nothing — a cursor search, which
// posts its query because a query string cannot hold one. Re-sending a search
// creates nothing, so [Search] retries it as it would a GET. That is decided by
// operationId through [api.Operation.Mutates], never by the method or the path, so
// a POST nobody has classified stays unretried.
type Retry struct {
	// MaxAttempts is how many requests may be sent in total, the first included.
	MaxAttempts int

	// Base is the first backoff interval; it doubles from there.
	Base time.Duration

	// Max caps one backoff interval.
	Max time.Duration

	// MaxWait is the longest Retry-After fft will honour. A rate limit measured in
	// minutes is not something a CLI should sit and wait out — it is something the
	// user should be told about.
	MaxWait time.Duration

	// Sleep waits, or returns the context's error if the wait is cancelled. It is a
	// seam: nil means a real sleep, and specs replace it so that a spec exercising
	// a Retry-After of one second does not take one second.
	Sleep func(ctx context.Context, delay time.Duration) error
}

// Retry defaults. Three attempts because a CLI that hangs on a struggling API is
// worse than one that fails and lets the user re-run it.
const (
	defaultMaxAttempts = 3
	defaultBase        = 200 * time.Millisecond
	defaultMax         = 5 * time.Second
	defaultMaxWait     = 30 * time.Second
)

func (r Retry) withDefaults() Retry {
	if r.MaxAttempts <= 0 {
		r.MaxAttempts = defaultMaxAttempts
	}
	if r.Base <= 0 {
		r.Base = defaultBase
	}
	if r.Max <= 0 {
		r.Max = defaultMax
	}
	if r.MaxWait <= 0 {
		r.MaxWait = defaultMaxWait
	}
	if r.Sleep == nil {
		r.Sleep = sleep
	}
	return r
}

// Do issues the request, retrying it where that is safe, and turns the answer into
// a *Result or an error a user can act on.
//
// operation names the request in errors ("list the facilities"), so that a failure
// reads as a sentence rather than as a URL.
func (c *Client) Do(ctx context.Context, operation string, do Doer) (*Result, error) {
	return c.do(ctx, operation, do, false)
}

// do is [Client.Do] with one more fact: readOnly says the request is known to change
// nothing, whatever its method, so a 5xx or a dropped connection may be retried.
// Only a caller that has looked the operation up may say so — see [readOperation].
func (c *Client) do(ctx context.Context, operation string, do Doer, readOnly bool) (*Result, error) {
	if do == nil {
		return nil, fmt.Errorf("%s: no request to send", operation)
	}
	call := &attempts{policy: c.retry.withDefaults(), operation: operation, readOnly: readOnly}

	for {
		result, again, err := c.attempt(ctx, call, do)
		if err != nil {
			return nil, err
		}
		if !again {
			return result, nil
		}
	}
}

// attempts is what one [Client.do] call carries from one attempt to the next.
type attempts struct {
	policy    Retry
	operation string
	readOnly  bool
	sent      int

	// The reactive 401 gets exactly one chance. The bool — not a counter, not a
	// condition on the response — is what makes a refresh loop structurally
	// impossible: a second 401 cannot reach the refresh branch, whatever the server
	// does.
	refreshed bool
}

// attempt sends the request once and turns the outcome into the call's result or
// its error, or reports again: another attempt is due, and any wait before it is
// already over.
func (c *Client) attempt(ctx context.Context, call *attempts, do Doer) (*Result, bool, error) {
	response, err := do(ctx)
	call.sent++

	if err != nil {
		if err := call.afterFailure(ctx, err); err != nil {
			return nil, false, err
		}
		return nil, true, nil
	}

	result, err := read(response)
	if err != nil {
		return nil, false, fmt.Errorf("%s: %w", call.operation, err)
	}

	again, err := c.retryAnswer(ctx, call, response, result)
	if err != nil {
		return nil, false, err
	}
	if again {
		return nil, true, nil
	}

	if err := Check(result.Status, result.Body); err != nil {
		return nil, false, err
	}
	return result, false, nil
}

// afterFailure handles a request that got no answer: nil once it has waited out the
// backoff before another attempt, or the error the call ends with.
func (call *attempts) afterFailure(ctx context.Context, err error) error {
	policy := call.policy
	// A cancelled context is the user pressing ^C or --timeout expiring. It is
	// not a flaky network, and retrying it would only delay the exit.
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if call.sent < policy.MaxAttempts && retryable(err) && (call.readOnly || idempotent(methodOf(err))) {
		return policy.Sleep(ctx, policy.backoff(call.sent))
	}
	return RequestError(call.operation, err)
}

// retryAnswer reports whether an answer is one to send the request again for, once
// it has refreshed the token or waited as the answer requires.
func (c *Client) retryAnswer(ctx context.Context, call *attempts, response *http.Response, result *Result) (bool, error) {
	policy := call.policy
	switch {
	case result.Status == http.StatusUnauthorized && !call.refreshed && c.renewer() != nil:
		call.refreshed = true
		if err := c.refresh(ctx); err != nil {
			return false, err
		}
		return true, nil

	case result.Status == http.StatusTooManyRequests && call.sent < policy.MaxAttempts:
		// A 429 is safe to retry whatever the method: the request did not happen.
		wait, ok := policy.throttle(result.Header, call.sent)
		if !ok {
			return false, nil
		}
		if err := policy.Sleep(ctx, wait); err != nil {
			return false, err
		}
		return true, nil

	case result.Status >= http.StatusInternalServerError &&
		call.sent < policy.MaxAttempts &&
		(call.readOnly || idempotent(response.Request.Method)):
		if err := policy.Sleep(ctx, policy.backoff(call.sent)); err != nil {
			return false, err
		}
		return true, nil
	}
	return false, nil
}

// Fetch issues the request and decodes its JSON answer into T.
func Fetch[T any](ctx context.Context, client *Client, operation string, do Doer) (T, error) {
	var out T
	if client == nil {
		return out, fmt.Errorf("%s: there is no API client", operation)
	}

	result, err := client.Do(ctx, operation, do)
	if err != nil {
		return out, err
	}
	if len(result.Body) == 0 {
		return out, fmt.Errorf("%s: the API answered with an empty body", operation)
	}
	if err := json.Unmarshal(result.Body, &out); err != nil {
		return out, fmt.Errorf("%s: decode the API's answer: %w", operation, err)
	}
	return out, nil
}

// renewer is the token source, if it is one that can be forced to mint a fresh
// token. A static FFT_ID_TOKEN is not: there is nothing behind it to renew from,
// so a 401 on it is final and retrying would only send the same dead token twice.
func (c *Client) renewer() auth.Renewer {
	renewer, _ := c.source.(auth.Renewer)
	return renewer
}

// refresh forces a new token after a 401. The next attempt picks it up through the
// bearer transport, which asks the source for a token on every request.
func (c *Client) refresh(ctx context.Context) error {
	_, err := c.renewer().Renew(ctx)
	return err
}

// read consumes and closes the response body, which is what returns the connection
// to the pool. Everything after this point works on bytes.
func read(response *http.Response) (*Result, error) {
	defer response.Body.Close()

	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponse))
	if err != nil {
		return nil, fmt.Errorf("read the API's answer: %w", err)
	}
	return &Result{Status: response.StatusCode, Header: response.Header, Body: body}, nil
}

// idempotent reports whether a request of this method may be sent twice.
//
// POST and PATCH may not. POST /api/facilities and POST /api/stocks are creates:
// a 500 does not mean the facility was not created, it means we were not told.
// An empty method is not idempotent either — see [methodOf], which fails closed.
func idempotent(method string) bool {
	switch method {
	case http.MethodGet, http.MethodPut, http.MethodDelete, http.MethodHead, http.MethodOptions:
		return true
	default:
		return false
	}
}

// readOperation reports whether the operationId names an operation the spec says
// changes nothing. An id it does not know — an empty one included — is not a read:
// the retry decision fails closed exactly as the read-only gate does.
func readOperation(id string) bool {
	operation, ok := api.LookupOperation(id)
	return ok && !operation.Mutates()
}

// methodOf recovers the request's method from a transport failure, where there is
// no response to read it off.
//
// http.Client builds every such failure as a *url.Error whose Op is the method in
// title case ("Get", "Post"). If that ever stops being true this returns "", which
// [idempotent] treats as not-retryable — the failure mode is a request that is not
// repeated, never a POST that is.
func methodOf(err error) string {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return ""
	}
	return strings.ToUpper(urlErr.Op)
}

// retryable reports whether a transport failure is worth another try: the
// connection died, rather than the request being wrong or the credentials being
// refused.
func retryable(err error) bool {
	switch {
	case errors.Is(err, syscall.ECONNRESET),
		errors.Is(err, syscall.EPIPE),
		errors.Is(err, io.EOF),
		errors.Is(err, io.ErrUnexpectedEOF):
		return true
	}

	var netErr net.Error
	return errors.As(err, &netErr) && netErr.Timeout()
}

// backoff is exponential with full jitter: a random point in [0, base·2^n), capped.
// The jitter is the part that matters — without it, every client that failed
// together retries together, and the API's bad second becomes a bad minute.
func (r Retry) backoff(attempt int) time.Duration {
	window := r.Base << min(attempt-1, 16)
	if window > r.Max || window <= 0 {
		window = r.Max
	}
	return rand.N(window)
}

// throttle reads Retry-After, falling back to the backoff when the header is
// absent or unparseable. ok is false when the API asks for longer than [Retry.MaxWait]:
// a CLI that silently sits for five minutes looks broken, so that surfaces as the
// 429 it is.
func (r Retry) throttle(header http.Header, attempt int) (time.Duration, bool) {
	value := strings.TrimSpace(header.Get("Retry-After"))
	if value == "" {
		return r.backoff(attempt), true
	}

	var wait time.Duration
	if seconds, err := strconv.Atoi(value); err == nil {
		wait = time.Duration(seconds) * time.Second
	} else if at, err := http.ParseTime(value); err == nil {
		wait = time.Until(at)
	} else {
		return r.backoff(attempt), true
	}

	wait = max(wait, 0)
	if wait > r.MaxWait {
		return 0, false
	}
	return wait, true
}

func sleep(ctx context.Context, delay time.Duration) error {
	if delay <= 0 {
		return ctx.Err()
	}

	timer := time.NewTimer(delay)
	defer timer.Stop()

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
