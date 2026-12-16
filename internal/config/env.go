package config

import (
	"fmt"
	"os"
	"strings"
)

// EphemeralName is the name given to the project synthesized from the
// environment. It shows up in `fft project list` so that a confused CI log is
// still readable.
const EphemeralName = "env"

// Environment variables that describe a headless project.
const (
	EnvBaseURL        = "FFT_BASE_URL"
	EnvFirebaseAPIKey = "FFT_FIREBASE_API_KEY"
	EnvEmail          = "FFT_EMAIL"
	EnvPassword       = "FFT_PASSWORD"
	EnvIDToken        = "FFT_ID_TOKEN"
	EnvUsername       = "FFT_USERNAME"
	EnvProjectID      = "FFT_PROJECT_ID"
	EnvEnvironment    = "FFT_ENVIRONMENT"
	EnvTenant         = "FFT_TENANT"

	// EnvEnv is an alias for EnvEnvironment, matching the --env flag of
	// `fft project add`. A user who wrote --env and then exported the same value
	// should not have to discover that the variable is spelled differently.
	EnvEnv = "FFT_ENV"

	// EnvReadOnly refuses every request that would change the tenant, whatever the
	// project's own configuration says. See [ReadOnlyFromEnv].
	EnvReadOnly = "FFT_READ_ONLY"

	// EnvHistory switches the local request history on or off, whatever the config
	// file says. See [HistoryFromEnv].
	EnvHistory = "FFT_HISTORY"
)

// affirmations are the only ways to say yes to [EnvHistory].
var affirmations = map[string]bool{"1": true, "t": true, "true": true, "yes": true, "on": true}

// denials are the only ways to say no to [EnvReadOnly].
var denials = map[string]bool{"": true, "0": true, "f": true, "false": true, "no": true, "off": true}

// ReadOnlyDenied reports whether value is one of the values that turns read-only off —
// the same short list [EnvReadOnly] recognises. It is exported for the one other
// place that parses a read-only value fft did not get through a bound flag: a
// --read-only passed to a flag-parsing-disabled component command, read as a raw
// string. Case and surrounding space are forgiven, as they are for the variable.
func ReadOnlyDenied(value string) bool {
	return denials[strings.ToLower(strings.TrimSpace(value))]
}

// ReadOnlyFromEnv reports whether FFT_READ_ONLY forbids writes.
//
// It is deliberately not part of [FromEnv]'s all-or-nothing set. That set is what
// it takes to *synthesize* a project — a base URL, a key, an address and a
// credential — and a policy is none of those things. FFT_READ_ONLY alone must not
// conjure a project out of nothing; it tightens whichever project fft was going to
// use anyway, configured or synthesized.
//
// The parse fails closed. The values above are the only ways to say no; anything
// else is yes, including a typo. A guardrail that a misspelling silently disarms is
// not a guardrail — and the cost of being wrong in this direction is a refused write,
// which the user can see and undo.
//
// The empty string is one of the denials, so FFT_READ_ONLY= (set, but to nothing)
// reads as no. It is the one place where "set" and "yes" come apart, and it is
// deliberate: `FFT_READ_ONLY=$SOMETHING_UNSET fft …` should behave as though the
// variable had not been mentioned, not lock the tenant on the strength of a typo in
// someone else's variable name.
//
// lookup may be nil, in which case os.LookupEnv is used.
func ReadOnlyFromEnv(lookup func(string) (string, bool)) bool {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	value, _ := lookup(EnvReadOnly)
	return !ReadOnlyDenied(value)
}

// HistoryFromEnv reads FFT_HISTORY: whether it records, and whether it was set at
// all. An unset or empty variable leaves the decision to the config file and to
// headless mode.
//
// The parse fails closed in the opposite direction to [ReadOnlyFromEnv], because
// what is being guarded is the opposite: history is a record kept on disk, so a
// typo must not start one. Only an affirmation switches it on, and any other value
// switches it off.
//
// lookup may be nil, in which case os.LookupEnv is used.
func HistoryFromEnv(lookup func(string) (string, bool)) (enabled, set bool) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	value, _ := lookup(EnvHistory)
	value = strings.ToLower(strings.TrimSpace(value))
	if value == "" {
		return false, false
	}
	return affirmations[value], true
}

// HeadlessProject is what [FromEnv] found in the environment.
type HeadlessProject struct {
	// Project is the zero value unless Found: an incomplete set synthesizes nothing.
	Project Project
	// Found reports whether the environment held a complete headless set.
	Found bool
}

// FromEnv synthesizes an ephemeral project from the environment.
//
// This is how fft works in CI, and it is not a convenience. A GitHub Linux
// runner has no Secret Service, so the OS keychain is simply unavailable there;
// a headless project therefore touches neither the keychain nor the config file
// — everything it needs comes from the environment and dies with the process.
//
// A project is synthesized only from a complete set: either the base URL, the
// Firebase Web API key, an email and a password to sign in with, or — with no
// password set — just the base URL and an id token to use directly (the key and
// the email are never needed there, so they are optional and the email stays empty
// unless given as FFT_EMAIL or derived from FFT_USERNAME, FFT_PROJECT_ID and
// FFT_ENV). A partial set is ignored rather than half-honoured: silently
// falling back to the config file when one variable is missing is how a CI job ends up
// running against the wrong tenant.
//
// FFT_EMAIL may be left out when FFT_USERNAME, FFT_PROJECT_ID and
// FFT_ENV/FFT_ENVIRONMENT are given: the synthetic address is then built from
// them exactly as `fft project add --username` does. It is only a candidate — the
// sign-in is what settles it — but it means a CI job configures the same four
// values a human types, rather than having to know how the address is spelled.
//
// The base URL is put through [NormalizeBaseURL], the same guard `fft project add`
// applies: a headless FFT_BASE_URL of http://a-real-tenant would otherwise send
// the bearer token in the clear, since this path never touched the check. A bad
// base URL is a hard error — never a silent fall-back to the config file, which is
// how a CI job ends up running against the wrong tenant — but only once the rest of
// the set is present, so an unrelated stray FFT_BASE_URL does not fail a run that
// was never going to be headless.
//
// lookup may be nil, in which case os.LookupEnv is used.
func FromEnv(lookup func(string) (string, bool)) (HeadlessProject, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	get := func(name string) string {
		value, _ := lookup(name)
		return strings.TrimSpace(value)
	}
	// The longer, explicit name wins when both are set.
	environment := get(EnvEnvironment)
	if environment == "" {
		environment = get(EnvEnv)
	}

	project := Project{
		Name:           EphemeralName,
		BaseURL:        get(EnvBaseURL),
		FirebaseAPIKey: get(EnvFirebaseAPIKey),
		Email:          get(EnvEmail),
		Username:       get(EnvUsername),
		Tenant:         get(EnvTenant),
		ProjectID:      get(EnvProjectID),
		Environment:    environment,
		Ephemeral:      true,

		// Stamped before the all-or-nothing check below, and never part of it: a
		// headless project that fft refuses to write to must also *say* it is
		// read-only in `fft project list`, rather than looking writable right up
		// until the write is refused.
		ReadOnly: ReadOnlyFromEnv(lookup),
	}
	if project.Email == "" {
		project.Email = CandidateEmail(project.Username, project.ProjectID, project.Environment)
	}

	// The password is signed in with the Firebase key and an address, so that path
	// needs both. A token on its own is used as it is: it cannot be refreshed, so the
	// key is never read, and the address is only a label. {base URL, id token} is a
	// complete set — but only while no password is set, because a password beside a
	// token still signs in and a half-given sign-in must not be quietly downgraded
	// to the static token (or to the config file).
	hasPassword := get(EnvPassword) != ""
	tokenOnly := !hasPassword && get(EnvIDToken) != ""
	complete := project.BaseURL != "" && (tokenOnly ||
		(hasPassword && project.FirebaseAPIKey != "" && project.Email != ""))
	if !complete {
		return HeadlessProject{}, nil
	}

	normalized, err := NormalizeBaseURL(project.BaseURL)
	if err != nil {
		return HeadlessProject{}, fmt.Errorf("%s: %w", EnvBaseURL, err)
	}
	project.BaseURL = normalized

	return HeadlessProject{Project: project, Found: true}, nil
}
