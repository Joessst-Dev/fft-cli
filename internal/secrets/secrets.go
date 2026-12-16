// Package secrets stores the per-project credentials that must never land in
// the config file: passwords, refresh tokens and cached id tokens.
//
// The OS keychain is the default backing store, but it cannot be the only one.
// A GitHub Linux runner has no Secret Service, so go-keyring fails there
// outright; a headless Linux desktop may have none either. Store is therefore
// an interface with four implementations, selected at startup.
package secrets

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
)

// ErrNotFound is returned by Get when the key holds no secret. Every
// implementation normalises its backend's "missing" error to this one so that
// callers can branch on it without knowing which store they got.
var ErrNotFound = errors.New("secret not found")

// ErrReadOnly is returned by Set and Delete on a store that cannot be written,
// such as the environment-backed store used in CI.
var ErrReadOnly = errors.New("secret store is read-only")

// Store keeps a secret per key. Keys are built with [Key]; a store must never
// interpret them.
type Store interface {
	// Get returns the secret at key, or ErrNotFound if there is none.
	Get(key string) (string, error)
	// Set writes value to key, replacing any previous value.
	Set(key, value string) error
	// Delete removes key. Deleting a key that holds no secret is not an error.
	Delete(key string) error
	// Kind names the backing store for display: "keyring", "env", "file" or
	// "memory".
	Kind() string
}

// Kinds of secret held per project. Each one is stored under its own key.
//
// They are deliberately not bundled into a single JSON blob: the Windows
// Credential Manager caps one credential at roughly 2.5 KB and a Firebase id
// token alone is about 1 KB, so a combined blob would silently fail to save on
// Windows.
const (
	KindPassword     = "password"
	KindRefreshToken = "refreshToken"
	KindIDToken      = "idToken"
	KindIDTokenExp   = "idTokenExp"
	// KindAPIKey is the Firebase Web API key. It confers no authorization by
	// itself and only ever travels to Google's identity endpoints, but it is kept
	// out of the plaintext config file and held here alongside the credentials all
	// the same.
	KindAPIKey = "apiKey"
)

// AllKinds lists every secret kind a project may have. `fft project remove`
// walks it to make sure nothing is left behind in the keychain.
func AllKinds() []string {
	return []string{KindPassword, KindRefreshToken, KindIDToken, KindIDTokenExp, KindAPIKey}
}

// Key builds the storage key for one secret of one project, for example
// "fft:staging:refreshToken".
//
// The key format reserves the colon as its separator, so a project name that
// itself contains a colon would not round-trip: [ParseKey] cuts on the first colon
// after the prefix and would read the tail back as part of the kind.
// [ValidateProjectName] holds that invariant at the one door names enter through.
func Key(project, kind string) string {
	return "fft:" + project + ":" + kind
}

// ValidateProjectName rejects a name that would not round-trip through [ParseKey],
// or that a keychain backend would mangle.
//
// The key format reserves the colon as its separator (fft:<project>:<kind>), so a
// colon in the name breaks the round-trip — [ParseKey], which the env-backed store
// uses to recover a secret's kind, would mis-split it. A control character, C0 or
// C1, has no place in a keychain item name and a keyring backend may refuse it.
// A bidirectional override or isolate would make the name display as something
// else wherever it is printed. The check lives at the one door names enter
// through — `fft project add` — so [Key] can stay a pure join. A name written into
// the config file by hand is not refused on load, since that would lock the user
// out of the `fft project remove` that fixes it; every place fft prints a name
// sanitizes it instead.
func ValidateProjectName(name string) error {
	if strings.TrimSpace(name) == "" {
		return errors.New("the project name is empty")
	}
	if strings.ContainsRune(name, ':') {
		return fmt.Errorf("the project name %q contains a colon, which fft uses to separate the parts of a stored secret key", name)
	}
	for _, char := range name {
		switch {
		case unicode.IsControl(char):
			return fmt.Errorf("the project name %q contains a control character", name)
		case isBidiControl(char):
			return fmt.Errorf("the project name %q contains a character that reorders how text is displayed", name)
		}
	}
	return nil
}

// isBidiControl reports whether char is an explicit bidirectional embedding,
// override or isolate. It matches output.IsBidiControl, which this package does
// not import: a credential store has no business depending on the renderer.
func isBidiControl(char rune) bool {
	return (char >= 0x202a && char <= 0x202e) || (char >= 0x2066 && char <= 0x2069)
}

// KeyParts are the two halves [Key] joins.
type KeyParts struct {
	Project string
	Kind    string
}

// ParseKey splits a key produced by [Key] back into its parts, reporting whether
// key is one.
func ParseKey(key string) (KeyParts, bool) {
	rest, ok := strings.CutPrefix(key, "fft:")
	if !ok {
		return KeyParts{}, false
	}
	project, kind, ok := strings.Cut(rest, ":")
	if !ok || project == "" || kind == "" {
		return KeyParts{}, false
	}
	return KeyParts{Project: project, Kind: kind}, true
}

// DeleteAll removes every secret belonging to project. It keeps going after a
// failure so that one unreadable entry cannot strand the rest, and reports all
// the failures together.
func DeleteAll(store Store, project string) error {
	var errs []error
	for _, kind := range AllKinds() {
		if err := store.Delete(Key(project, kind)); err != nil && !errors.Is(err, ErrNotFound) {
			errs = append(errs, fmt.Errorf("delete %s: %w", kind, err))
		}
	}
	return errors.Join(errs...)
}

// Checker is implemented by a store that can say whether a key holds a secret
// without handing the secret over.
type Checker interface {
	// Exists reports whether key holds a non-empty secret.
	Exists(key string) (bool, error)
}

// Exists reports whether key holds a non-empty secret in store, which is how fft
// decides that a credential is there. A store that implements [Checker] answers
// without returning the secret. The OS keychain cannot: its API has no such
// question, so it is asked for the secret, which is dropped at once — a keychain
// prompt, if the system raises one, is the same either way.
func Exists(store Store, key string) (bool, error) {
	if checker, ok := store.(Checker); ok {
		return checker.Exists(key)
	}
	secret, err := store.Get(key)
	switch {
	case errors.Is(err, ErrNotFound):
		return false, nil
	case err != nil:
		return false, err
	}
	return secret != "", nil
}

// Has reports whether the project has any credential at all in the store — a
// password to sign in with, or an id token to use directly.
func Has(store Store, project string) bool {
	for _, kind := range []string{KindPassword, KindIDToken} {
		if ok, err := Exists(store, Key(project, kind)); err == nil && ok {
			return true
		}
	}
	return false
}
