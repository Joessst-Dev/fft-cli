package secrets

import (
	"os"
	"strings"
)

// envVars maps a secret kind to the environment variable that carries it in
// headless mode. The project part of the key is ignored: a CI job has exactly
// one project — the ephemeral one synthesized from these same variables.
var envVars = map[string]string{
	KindPassword:     "FFT_PASSWORD",
	KindRefreshToken: "FFT_REFRESH_TOKEN",
	KindIDToken:      "FFT_ID_TOKEN",
	KindIDTokenExp:   "FFT_ID_TOKEN_EXPIRES_AT",
}

// envStore reads secrets from the environment. It is read-only: a CI runner has
// nowhere durable to put a refreshed token, and pretending otherwise would hide
// the fact that the token is discarded when the process exits.
type envStore struct {
	lookup func(string) (string, bool)
}

// NewEnv returns a read-only Store backed by the FFT_* environment variables.
// lookup may be nil, in which case os.LookupEnv is used.
func NewEnv(lookup func(string) (string, bool)) Store {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	return envStore{lookup: lookup}
}

func (envStore) Kind() string { return "env" }

func (s envStore) Get(key string) (string, error) {
	parts, ok := ParseKey(key)
	if !ok {
		return "", ErrNotFound
	}
	name, ok := envVars[parts.Kind]
	if !ok {
		return "", ErrNotFound
	}
	value, ok := s.lookup(name)
	// A whitespace-only value is absent, as config.FromEnv already reads it: the two
	// must agree on whether a password is set, or a {base URL, token} set synthesized
	// as token-only would still be signed in with a password nobody meant to give.
	if !ok || strings.TrimSpace(value) == "" {
		return "", ErrNotFound
	}
	return value, nil
}

// Exists implements [Checker].
func (s envStore) Exists(key string) (bool, error) {
	_, err := s.Get(key)
	return err == nil, nil
}

func (envStore) Set(string, string) error { return ErrReadOnly }

// Delete is a no-op rather than an error: tearing down a project that was never
// persisted should not fail.
func (envStore) Delete(string) error { return nil }
