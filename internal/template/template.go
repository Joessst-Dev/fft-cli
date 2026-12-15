// Package template stores request bodies a user sends often, and the parameters
// that vary between sends.
//
// A template is a file, not a row in a database. That is the whole design: the
// bodies people want to keep are the ones they want to review, diff and commit
// next to the code that provokes them, and a store you cannot read with `cat` is
// a store nobody trusts with a payload that changes stock levels.
//
// Nothing here reaches the tenant. A template is rendered to bytes and handed to
// an existing command's --file, so every validation, every read-only refusal and
// every exit code stays exactly where it already was.
package template

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// Version is the schema version written into every template file.
//
// It exists for the same reason [config.Version] does: a file written by a newer
// fft must be refused with an explanation rather than read as though the fields
// it does not recognise were absent.
const Version = 1

// Param is one parameter a template declares: a name for a path inside the body,
// so that the common edit is `--set email=…` rather than
// `--set order.consumer.email=…`.
//
// Declaring a parameter is optional. --set always accepts a bare path, so a
// template with no params block is fully usable; what a declaration buys is a
// short name, a default, and a required check that fires before the body is ever
// sent anywhere.
type Param struct {
	// Path is where in the body the value goes, in the --set path grammar.
	Path string `json:"path"`

	// Required refuses to render the template until the parameter is given.
	Required bool `json:"required,omitempty"`

	// Default is applied before any --set, so a --set for the same parameter
	// overrides it.
	Default any `json:"default,omitempty"`

	// Description is what `fft template show` prints next to the name.
	Description string `json:"description,omitempty"`
}

// Template is one saved request body and everything fft knows about it.
//
// The name is deliberately not a field: it is the filename, and two places to
// look up one fact is one place too many.
type Template struct {
	SchemaVersion int `json:"schemaVersion"`

	Description string `json:"description,omitempty"`

	// OperationID is the operation the body was written for. It is advisory —
	// rendering never requires the operation to still exist, because a
	// regenerated spec must not strand every template a user saved.
	OperationID string `json:"operationId,omitempty"`

	// Project is the project the template was saved under, so that rendering it
	// against a different tenant can say so. Ids in a body rarely survive the
	// move, and sending them silently is the outcome worth preventing.
	Project string `json:"project,omitempty"`

	Params map[string]Param `json:"params,omitempty"`

	// Body is the request body, decoded with UseNumber so that a 64-bit id or a
	// version survives the round trip as the digits the API sent.
	Body any `json:"body"`
}

// Decode reads a template file.
func Decode(data []byte) (*Template, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var decoded Template
	if err := dec.Decode(&decoded); err != nil {
		return nil, fmt.Errorf("read the template: %w", err)
	}

	if decoded.SchemaVersion > Version {
		return nil, fmt.Errorf(
			"the template is schema version %d and this fft understands %d: upgrade fft to read it",
			decoded.SchemaVersion, Version)
	}
	if decoded.Body == nil {
		return nil, fmt.Errorf("the template has no %q", "body")
	}
	if err := decoded.validateParams(); err != nil {
		return nil, fmt.Errorf("read the template: %w", &ParamError{Err: err})
	}
	return &decoded, nil
}

// ParamError is a template file whose declared parameters [Decode] refuses. The
// body is fine; editing the "params" object in the file is the fix, and a caller
// that knows where the file is says so.
//
// A file an earlier fft saved can be one: its parameter names were checked for
// less than they are now.
type ParamError struct {
	Err error
}

func (e *ParamError) Error() string { return e.Err.Error() }

func (e *ParamError) Unwrap() error { return e.Err }

// validateParams keeps the one namespace resolve reads unambiguous.
//
// A project-scope template arrives via `git clone` — i.e. as untrusted input
// relative to whoever later runs `fft template render` — so this cannot rely on
// the save-time checks in cmd/fft's declaredParams: a hand-written file never
// goes through them. Same rule, enforced again at the actual trust boundary.
func (t *Template) validateParams() error {
	body, _ := t.Body.(map[string]any)
	for name, param := range t.Params {
		if err := ValidateParamName(name); err != nil {
			return err
		}
		if _, clash := body[name]; clash && name != param.Path {
			return fmt.Errorf(
				"parameter %q is already a top-level field of the body, so it cannot also point at %q "+
					"without making --set %s= ambiguous",
				name, param.Path, name)
		}
		// The contradiction --require already refuses at save time. [Missing]
		// treats a defaulted parameter as satisfied, so a hand-written file
		// declaring both gets a parameter that is required of nobody: the default
		// is sent, and the "required" the reader of that file is relying on never
		// fires. The condition is [Missing]'s own, so what is refused here is
		// exactly what would otherwise pass silently.
		if param.Required && param.Default != nil {
			return fmt.Errorf(
				"parameter %q is required and also carries a default, so nothing would ever ask for it: "+
					"drop one of the two",
				name)
		}
	}
	return nil
}

// ValidateParamName refuses a parameter name that --set could not address as
// itself.
//
// --set splits its argument at the first '=' and trims the name, so a name
// holding an '=' or starting or ending in white space is never the key a --set
// arrives with: `--set a=b=x` would set a parameter "a" to "b=x", or a top-level
// field "a" that the template author never meant. A dot or a backslash makes a
// name a path. A leading dash reads as a flag wherever the name is typed on its
// own. Each of these is a name that works in the file and misroutes the value
// the moment somebody uses it.
func ValidateParamName(name string) error {
	if name == "" {
		return fmt.Errorf("a parameter needs a name")
	}
	if strings.TrimSpace(name) != name {
		return fmt.Errorf("parameter %q cannot start or end with white space, which --set trims away", name)
	}
	if strings.HasPrefix(name, "-") {
		return fmt.Errorf("parameter %q cannot start with a dash, which reads as a flag", name)
	}
	for _, char := range name {
		switch char {
		case '.', '\\':
			return fmt.Errorf(
				"parameter %q cannot contain %q, because that is what makes it a path and not a name",
				name, string(char))
		case '=':
			return fmt.Errorf(
				"parameter %q cannot contain %q, because --set name=value ends the name at the first one",
				name, string(char))
		}
	}
	return nil
}

// Encode renders a template for the disk: indented, key-sorted and newline
// terminated, so that two saves of the same body produce the same file and a
// project-local template diffs like the source it sits next to.
func Encode(template *Template) ([]byte, error) {
	data, err := json.MarshalIndent(template, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("write the template: %w", err)
	}
	return append(data, '\n'), nil
}

// Digest identifies what a template says: the SHA-256, in hex, of what [Encode]
// writes for it.
//
// It is taken over the encoding rather than the file's bytes so that anything
// holding the decoded template — `fft template show -o json` decoded again, say —
// arrives at the same digest as the command that read the file: Encode sorts the
// keys and keeps every number's digits, so a template and its re-decoded copy
// encode alike.
func Digest(template *Template) (string, error) {
	data, err := Encode(template)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ChangedError is a template that is no longer the one a caller read: its
// digest is not the one the caller expected. It exits 7, as a stale version
// does, and for the same reason: what the caller decided on has moved under it.
type ChangedError struct {
	Name     string
	Expected string
	Actual   string
}

func (e *ChangedError) Error() string {
	return fmt.Sprintf("the template %q has changed: its digest is %s, not %s", e.Name, e.Actual, e.Expected)
}

// ExitCode implements the interface exitcode.FromError looks for.
func (e *ChangedError) ExitCode() int { return exitcode.Conflict }

// Hint says how to see what it says now.
func (e *ChangedError) Hint() string {
	return fmt.Sprintf("Read it again with 'fft template show %s' before you render it.", e.Name)
}

// Render applies the declared defaults and then the given overrides, and returns
// the finished body as JSON.
//
// What can be checked up front is: a mistyped key or a missing required
// parameter fails before anything is written. A path that fails only as it is
// written (through a scalar, by a non-index into an array, or past an array's
// end) fails on a copy, so the caller's template is never touched and no
// half-applied body is ever returned.
func Render(template *Template, sets []Set) ([]byte, error) {
	type override struct {
		path  Path
		value any
	}

	applied := make([]override, 0, len(sets))
	given := make(map[string]bool, len(sets))
	for _, assignment := range sets {
		path, err := template.resolve(assignment.Key)
		if err != nil {
			return nil, err
		}
		applied = append(applied, override{path: path, value: assignment.Value})
		given[path.String()] = true
	}

	missing, err := Missing(template, given)
	if err != nil {
		return nil, err
	}
	if len(missing) > 0 {
		return nil, &MissingParamsError{Names: missing}
	}

	body, err := clone(template.Body)
	if err != nil {
		return nil, err
	}

	// Defaults first, and only where the user said nothing: a default is what the
	// parameter is when nobody chose, so anything chosen wins.
	for _, name := range sortedParams(template) {
		param := template.Params[name]
		if param.Default == nil {
			continue
		}
		path, err := paramPath(name, param)
		if err != nil {
			return nil, err
		}
		if given[path.String()] {
			continue
		}
		if body, err = Apply(body, path, param.Default); err != nil {
			return nil, fmt.Errorf("apply the default for %q: %w", name, err)
		}
	}

	// Then the overrides, in the order they were typed. The last --set for one
	// path wins, which is what a caller assembling a command line in a loop means.
	for _, entry := range applied {
		if body, err = Apply(body, entry.path, entry.value); err != nil {
			return nil, err
		}
	}

	data, err := json.MarshalIndent(body, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("render the body: %w", err)
	}
	return append(data, '\n'), nil
}

// resolve turns a --set key into a path: a declared parameter's name means that
// parameter's path, and anything else is a path already.
//
// A declared name can never contain a dot and can never collide with a top-level
// key of the body — both refused when the template is saved — so this lookup has
// exactly one answer and needs no precedence rule at the point of use.
func (t *Template) resolve(key string) (Path, error) {
	if param, ok := t.Params[key]; ok {
		return paramPath(key, param)
	}
	return ParsePath(key)
}

// paramPath is the path parameter name writes to. A path that does not parse is a
// fault in the template file, so the error names the parameter to look for there.
func paramPath(name string, param Param) (Path, error) {
	path, err := ParsePath(param.Path)
	if err != nil {
		return nil, fmt.Errorf("parameter %q declares an unusable path: %w", name, err)
	}
	return path, nil
}

// Missing lists the required parameters nobody supplied.
//
// given is keyed by canonical path, not by the word the user typed, so setting a
// required parameter by its full path satisfies it exactly as its short name
// would — the two are the same place in the document.
//
// It reports all of them at once. Failing on the first turns filling in a
// four-parameter template into four runs, each telling the user one more thing
// they could already have been told.
func Missing(template *Template, given map[string]bool) ([]string, error) {
	var out []string
	for _, name := range sortedParams(template) {
		param := template.Params[name]
		if !param.Required || param.Default != nil {
			continue
		}
		path, err := paramPath(name, param)
		if err != nil {
			return nil, err
		}
		if !given[path.String()] {
			out = append(out, name)
		}
	}
	return out, nil
}

// sortedParams names the declared parameters in a stable order, so that two runs
// of the same command produce the same output and the same error message.
func sortedParams(template *Template) []string {
	return slices.Sorted(maps.Keys(template.Params))
}

// MissingParamsError is a template that cannot be rendered until the user says
// more. It is a usage problem, and its hint is the command line to type.
type MissingParamsError struct {
	Names []string
}

// ExitCode is the usage code, declared here rather than by wrapping the error in
// an exitcode.UsageError: that wrapper wins over the hint when fft renders the
// failure, and the hint — the --set line to type — is the whole of the answer.
func (e *MissingParamsError) ExitCode() int { return exitcode.Usage }

func (e *MissingParamsError) Error() string {
	noun := "parameter"
	if len(e.Names) > 1 {
		noun = "parameters"
	}
	return fmt.Sprintf("the template needs %s %s", noun, quoteList(e.Names))
}

// Hint is the --set line that satisfies the error.
func (e *MissingParamsError) Hint() string {
	var hint strings.Builder
	hint.WriteString("Add")
	for _, name := range e.Names {
		fmt.Fprintf(&hint, " --set %s=<value>", name)
	}
	return hint.String() + "."
}

func quoteList(names []string) string {
	quoted := make([]string, len(names))
	for i, name := range names {
		quoted[i] = fmt.Sprintf("%q", name)
	}
	switch len(quoted) {
	case 1:
		return quoted[0]
	case 2:
		return quoted[0] + " and " + quoted[1]
	default:
		return strings.Join(quoted[:len(quoted)-1], ", ") + " and " + quoted[len(quoted)-1]
	}
}

// clone deep-copies the body so that rendering twice from one loaded template
// cannot have the first render's --set leak into the second.
func clone(value any) (any, error) {
	data, err := json.Marshal(value)
	if err != nil {
		return nil, fmt.Errorf("copy the body: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()

	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, fmt.Errorf("copy the body: %w", err)
	}
	return out, nil
}
