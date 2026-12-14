package config

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// NormalizeBaseURL validates and canonicalises a project's API root.
//
// A bare host is assumed to be https, and a trailing slash is dropped so that
// joining a path onto the result never produces a double slash. Plain http is
// refused unless the host is a loopback address: a bearer token sent in the
// clear to a real fulfillmenttools tenant is a credential leak, and the only
// legitimate reason to point fft at http is a mock server on localhost.
//
// The host itself is not pinned to a *.fulfillmenttools.com suffix. That is a
// considered risk, not an oversight: fft is pointed at self-hosted and staging
// endpoints that do not share the production suffix, and once https is enforced
// (above) and cross-host redirects are refused (see the tenant client's
// pinRedirect), an https host the user configured is the host they meant.
func NormalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("the base URL is empty")
	}

	// "acme.api.fulfillmenttools.com" parses as a *path*, not a host, so give a
	// scheme-less value the scheme it obviously meant.
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}

	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("parse the base URL %q: %w", raw, err)
	}

	// Userinfo (user:pass@host) has no place in an API root, and it is rejected
	// *first*: a password carried there must not be echoed by the scheme/host/query
	// errors below, none of which redact — and this error itself uses parsed.Redacted(),
	// which masks the password, so the very check that stops the leak does not cause
	// one. This path matters here because FromEnv now routes a CI-supplied
	// FFT_BASE_URL through this function, and config errors reach the terminal
	// unredacted, unlike internal/auth's.
	if parsed.User != nil {
		return "", fmt.Errorf("the base URL %q carries credentials in user:pass@ form: give the API root without them", parsed.Redacted())
	}

	switch parsed.Scheme {
	case "https":
	case "http":
		if !IsLoopbackHost(parsed.Hostname()) {
			return "", fmt.Errorf("the base URL %q uses http: fft would send your bearer token in the clear (http is allowed only for localhost)", raw)
		}
	default:
		return "", fmt.Errorf("the base URL %q uses scheme %q: want https", raw, parsed.Scheme)
	}

	if parsed.Host == "" {
		return "", fmt.Errorf("the base URL %q has no host", raw)
	}

	// Query strings and fragments on an API root are always a paste accident,
	// and silently keeping them would corrupt every request built from it.
	if parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", fmt.Errorf("the base URL %q has a query or fragment: give the API root only, for example https://acme.api.fulfillmenttools.com", raw)
	}

	parsed.Path = strings.TrimSuffix(parsed.Path, "/")
	return parsed.String(), nil
}

// IsLoopbackHost reports whether host is this machine: "localhost" or a loopback
// IP. It is the one host a credential may be sent to over plain http, since the
// traffic never leaves the machine.
func IsLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
