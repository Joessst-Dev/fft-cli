package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/output"
	"github.com/Joessst-Dev/fft-cli/internal/secrets"
	"github.com/Joessst-Dev/fft-cli/internal/template"
)

const templateSaveLong = `Save a request body so you can send it again.

The body comes from --file, --data or --from:

    fft template save rush --file body.json
    fft order get ORDER-1 -o json | fft template save rush --file -
    fft template save rush --from createOrder        seeds from the spec's example

--operation records the operation a --file or --data body is for, the way --from does
for the example it seeds. The id must be one this fft knows and one that takes a body:

    fft template save rush --operation addOrder --file body.json

--param declares a parameter: a short name for a path inside the body, so that
'--set email=…' works instead of '--set order.consumer.email=…'. Give it a default
with a second '=', and mark it required with --require:

    --param qty=order.items.0.quantity=1
    --require email=order.consumer.email

A top-level "version" is dropped on the way in. A version is only true of the entity
at the moment it was read, and replaying a stale one is a guaranteed 409 — a saved
body that still carries one is a trap for whoever finds it next. Put one back at
render time with --set version=N if you really want that.

--local writes ./.fft/templates instead of your own directory. That file is meant to
be committed, so read it first: a body captured from real work carries real facility
ids, order ids and consumer emails, and git history is not something you can quietly
edit later. A body that looks like it carries a credential (a password, secret, API
key, token or Authorization header) is refused outright for --local without --yes.`

func newTemplateSaveCmd(deps *Deps) *cobra.Command {
	var (
		scope       scopeFlag
		file        string
		data        string
		from        string
		description string
		params      []string
		required    []string
		operation   string
		force       bool
	)

	cmd := &cobra.Command{
		Use: "save <name>",
		Annotations: map[string]string{
			annotationExclusive: exclusiveTemplates,
			annotationConfirms:  confirmsYes,
		},
		Short: "Save a request body as a template",
		Long:  templateSaveLong,
		Args:  usageArgs(cobra.ExactArgs(1)),
		RunE: func(_ *cobra.Command, args []string) error {
			name := args[0]
			if err := template.ValidateName(name); err != nil {
				return err
			}

			// Checked before anything is read or written: a template recorded against
			// an operation that does not exist, or that sends no body, is one no
			// render can ever deliver anywhere.
			declaredOp, err := templateOperation(operation)
			if err != nil {
				return err
			}

			store, err := templateStore()
			if err != nil {
				return err
			}

			// Before the body is read, so that refusing an existing name does not
			// first consume stdin and report what it would have changed.
			if !force {
				exists, err := store.Exists(name, scope.scope())
				if err != nil {
					return err
				}
				if exists {
					return exitcode.UsageError{Err: fmt.Errorf(
						"there is already a %s template named %q: pass --force to replace it",
						scope.scope(), name)}
				}
			}

			raw, operationID, err := templateSource(deps, file, data, from)
			if err != nil {
				return err
			}

			body, err := decodeDoc(raw, "the request body")
			if err != nil {
				return err
			}
			body, envelope, err := unwrapShownTemplate(body)
			if err != nil {
				return err
			}
			if description == "" {
				description = envelope.Description
			}
			if declaredOp != "" {
				operationID = declaredOp
			}
			if operationID == "" {
				operationID = envelope.OperationID
			}

			// Before declaredParams, not after: the name-clash check reads the
			// body's top-level keys, and "version" is not one of them by the time
			// this template is written. Checking first would refuse
			// `--param version=order.version` over a field that no longer exists.
			if _, carried := body["version"]; carried {
				delete(body, "version")
				deps.Printer.Notef(
					"Dropped the top-level \"version\": replaying a saved version is a guaranteed 409. " +
						"A handful of fulfillmenttools schemas require it instead; re-supply it with " +
						"--set version=N at render time if this template fails to send with a missing-field error.")
			}

			declared, err := declaredParams(body, params, required)
			if err != nil {
				return err
			}
			if len(declared) == 0 && len(envelope.Params) > 0 {
				for name, param := range envelope.Params {
					if err := validateParamName(name, param.Path, body); err != nil {
						return err
					}
				}
				declared = envelope.Params
			}

			if scope.scope() == template.ScopeProject {
				if paths := credentialLikePaths(body); len(paths) > 0 {
					ok, err := confirmDestructive(deps, fmt.Sprintf(
						"%s looks like it may carry a credential in %s. Save it to the committed project scope anyway?",
						name, quotedNames(paths)))
					if err != nil {
						return err
					}
					if !ok {
						return exitcode.UsageError{Err: fmt.Errorf("cancelled")}
					}
				}
			}

			path, err := store.Write(name, scope.scope(), &template.Template{
				SchemaVersion: template.Version,
				Description:   description,
				OperationID:   operationID,
				Project:       activeProjectName(deps),
				Params:        declared,
				Body:          body,
			})
			if err != nil {
				return err
			}

			if scope.scope() == template.ScopeProject {
				deps.Printer.Warnf("%s is meant to be committed. Read it before you do: "+
					"facility ids, order ids and consumer emails in git history cannot be quietly taken back.",
					path)
			}
			view := templatePathView{Template: name, Path: path}
			shadow, err := projectShadow(store, name, scope.scope())
			if err != nil {
				return err
			}
			if shadow != "" {
				view.ShadowedBy = shadow
				deps.Printer.Warnf("Saved %s, but the project template %s has the same name, and render and show "+
					"use that one. Rename one of them to render this one.", name, shadow)
			} else {
				deps.Printer.Notef("Saved %s. Render it with 'fft template render %s'.", name, name)
			}

			return deps.Printer.Render(output.Rows{
				Headers: []string{"TEMPLATE", "PATH"},
				Rows:    [][]string{{view.Template, view.Path}},
			}, view)
		},
	}

	flags := cmd.Flags()
	scope.register(cmd, "Write to")
	flags.StringVar(&file, "file", "", "JSON file holding the request body ('-' for stdin)")
	flags.StringVar(&data, "data", "", "Request body: inline JSON, @file, or '-' for stdin")
	flags.StringVar(&from, "from", "", "Seed the body from this operation's example")
	flags.StringVar(&operation, "operation", "", "Record the operation (an operationId) the body is sent with")
	flags.StringVar(&description, "description", "", "What this template is for")
	flags.StringArrayVar(&params, "param", nil,
		"Declare a parameter: --param name=path[=default] (repeatable)")
	flags.StringArrayVar(&required, "require", nil,
		"Declare a required parameter: --require name=path (repeatable)")
	flags.BoolVar(&force, "force", false, "Replace a template of the same name")

	cmd.MarkFlagsMutuallyExclusive("file", "data")
	cmd.MarkFlagsMutuallyExclusive("file", "from")
	cmd.MarkFlagsMutuallyExclusive("data", "from")
	// --from already names the operation, and two names for it could disagree.
	cmd.MarkFlagsMutuallyExclusive("operation", "from")

	return cmd
}

// templatePathView is what save prints. Where the file landed is the answer to
// the command, so it goes on stdout rather than into a sentence on stderr — the
// same argument `fft skill install` makes about its directory.
type templatePathView struct {
	Template string `json:"template" yaml:"template"`
	Path     string `json:"path" yaml:"path"`

	// ShadowedBy is the project template that render and show resolve the name
	// to instead, for a user template saved under a name the project uses.
	ShadowedBy string `json:"shadowedBy,omitempty" yaml:"shadowedBy,omitempty"`
}

// projectShadow is the project template a user template of that name is hidden
// by, "" when there is none.
func projectShadow(store *template.Store, name string, scope template.Scope) (string, error) {
	if scope != template.ScopeUser {
		return "", nil
	}
	exists, err := store.Exists(name, template.ScopeProject)
	if err != nil || !exists {
		return "", err
	}
	return store.Path(name, template.ScopeProject)
}

// templateSource reads the body and works out which operation it belongs to.
//
// --from is both a body and an operationId; --file and --data are a body alone,
// and leave the operation unrecorded unless the user is saving something they
// already know the shape of.
func templateSource(deps *Deps, file, data, from string) ([]byte, string, error) {
	if from != "" {
		operation, err := findOperation(from)
		if err != nil {
			return nil, "", err
		}
		if operation.SampleBody == "" {
			return nil, "", exitcode.UsageError{Err: fmt.Errorf(
				"the spec has no example body for %s: save one with --file instead", operation.ID)}
		}
		return []byte(operation.SampleBody), operation.ID, nil
	}

	raw, err := requestBody(deps, file, data)
	if err != nil {
		return nil, "", err
	}
	if len(raw) == 0 {
		return nil, "", exitcode.UsageError{Err: fmt.Errorf(
			"a template needs a body: pass --file, --data or --from")}
	}
	return raw, "", nil
}

// templateOperation resolves --operation to the operationId it names, "" when the
// flag was not given.
func templateOperation(id string) (string, error) {
	if id == "" {
		return "", nil
	}
	operation, err := findOperation(id)
	if err != nil {
		return "", err
	}
	if !operation.HasBody {
		return "", exitcode.UsageError{Err: fmt.Errorf(
			"%s takes no request body, so a template has nothing to send it", operation.ID)}
	}
	return operation.ID, nil
}

// declaredParams builds the params block from --param and --require.
//
// Every path is parsed here rather than at render time: a path that will never
// resolve is a mistake worth catching once, now, instead of on every future
// render by somebody who did not write it.
func declaredParams(body entityDoc, params, required []string) (map[string]template.Param, error) {
	out := make(map[string]template.Param)

	// A path never contains '=', so the first one after the name separates the
	// path from a default. --require takes no default: a parameter that is both
	// required and defaulted is a contradiction the user should not be able to
	// express by accident.
	add := func(flag, arg string, isRequired bool) error {
		name, rest, err := pair(flag, arg)
		if err != nil {
			return err
		}
		path, def, hasDefault := strings.Cut(rest, "=")
		if err := validateParamName(name, path, body); err != nil {
			return err
		}
		if isRequired && hasDefault {
			return exitcode.UsageError{Err: fmt.Errorf(
				"--require takes name=path and no default, but %q carries one", arg)}
		}

		param := template.Param{Path: path, Required: isRequired}
		if hasDefault {
			param.Default = template.ParseValue(def)
		}
		if _, err := template.ParsePath(param.Path); err != nil {
			return exitcode.UsageError{Err: fmt.Errorf("--%s %s: %w", flag, arg, err)}
		}
		if _, clash := out[name]; clash {
			return exitcode.UsageError{Err: fmt.Errorf("parameter %q is declared twice", name)}
		}

		out[name] = param
		return nil
	}

	for _, arg := range params {
		if err := add("param", arg, false); err != nil {
			return nil, err
		}
	}
	for _, arg := range required {
		if err := add("require", arg, true); err != nil {
			return nil, err
		}
	}

	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// unwrapShownTemplate recognises the envelope `fft template show -o json`
// prints and takes the original template's fields back out of it, not just
// its body.
//
// templateShowLong promises that `show -o json` round-trips through
// `save --file -`. Without this, that pipe would nest the whole shown
// document — schemaVersion, params, the original body and all — one level
// deeper as the new template's body, which is not a round trip at all; and
// even unwrapping only the body would silently drop the description,
// operationId and every declared parameter (including a --require), which is
// not a round trip either. The identity check is name-shaped rather than a
// flag, because a template file carries nothing that says "I was printed by
// show": schemaVersion plus a body is what any template file looks like, on
// disk or piped from show alike, and a real fulfillmenttools request body has
// no plausible reason to declare both top-level keys of its own.
//
// It is an envelope whatever the two keys hold. One this fft cannot unwrap — a
// schema version it does not know, a body that is not an object — is refused
// rather than saved whole: the whole of show's document includes "resolved",
// the absolute path of the file it read, which has no business in a template
// meant to be committed.
//
// The caller decides what to do with the returned envelope: an explicit flag
// (--description, --param, --require) still wins over what was carried in.
func unwrapShownTemplate(body entityDoc) (entityDoc, template.Template, error) {
	value, hasVersion := body["schemaVersion"]
	rawInner, hasBody := body["body"]
	if !hasVersion || !hasBody {
		return body, template.Template{}, nil
	}

	version, isNumber := value.(json.Number)
	number, err := version.Int64()
	if !isNumber || err != nil || number <= 0 || number > template.Version {
		return nil, template.Template{}, exitcode.UsageError{Err: fmt.Errorf(
			"the input is a template of schema version %v, as 'fft template show' prints it, "+
				"and this fft reads versions 1 to %d: a newer fft may save it", value, template.Version)}
	}
	inner, ok := rawInner.(map[string]any)
	if !ok {
		return nil, template.Template{}, exitcode.UsageError{Err: errors.New(
			"the input is a template as 'fft template show' prints it, and its body is not a JSON object: " +
				"fft template save only saves an object body")}
	}

	// Re-decoded with UseNumber, the same way template.Decode reads a template
	// off disk: a plain json.Unmarshal would turn a numeric --param default
	// into a float64 and lose precision on a 64-bit one, same as it would for
	// the body itself.
	var envelope template.Template
	if raw, err := json.Marshal(body); err == nil {
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		_ = dec.Decode(&envelope) // best effort: inner is authoritative for the body regardless
	}
	return inner, envelope, nil
}

// credentialLikePaths lists the dotted paths in body whose key looks like it
// might hold a credential, so save --local can ask before writing one into a
// file whose whole purpose is `git add`.
//
// It is a name-shaped heuristic, not a value-shaped one: fft cannot tell a real
// secret from a placeholder, and the point is to put the file in front of the
// person about to commit it, not to block them.
func credentialLikePaths(body entityDoc) []string {
	var out []string

	var walk func(node any, path string)
	walk = func(node any, path string) {
		switch typed := node.(type) {
		case map[string]any:
			for key, value := range typed {
				sub := key
				if path != "" {
					sub = path + "." + key
				}
				if secrets.LooksLikeCredential(key) {
					out = append(out, sub)
				}
				walk(value, sub)
			}
		case []any:
			for i, value := range typed {
				walk(value, fmt.Sprintf("%s.%d", path, i))
			}
		}
	}
	walk(map[string]any(body), "")

	slices.Sort(out)
	return out
}

// validateParamName keeps the one namespace --set reads unambiguous.
//
// A name --set could not address as itself — a dot makes it a path, an '='
// ends it early — is refused outright, by the same rule a loaded file meets. A name that is also a top-level key of the body is refused
// only when it points somewhere *else* — `--require name=name` is the obvious
// thing to type for a top-level field, and it is not ambiguous at all, because
// both readings of `--set name=x` land in the same place. What is ambiguous is a
// parameter called "name" whose path is "order.consumer.name", next to a body
// that also has a top-level "name": there `--set name=x` would silently mean the
// one the user was not looking at.
//
// Both checks run at save time, so that --set never needs a precedence rule for
// a user to remember at the point of use.
func validateParamName(name, path string, body entityDoc) error {
	if err := template.ValidateParamName(name); err != nil {
		return exitcode.UsageError{Err: err}
	}
	if _, clash := body[name]; clash && name != path {
		return exitcode.UsageError{Err: fmt.Errorf(
			"%q is already a top-level field of the body, so a parameter of that name pointing at %q "+
				"would make --set %s= mean two different places",
			name, path, name)}
	}
	return nil
}
