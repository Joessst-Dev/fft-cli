package main

import (
	"context"
	"fmt"
	"io"
	"maps"
	"net/http"
	"strings"

	"github.com/spf13/cobra"

	"github.com/Joessst-Dev/fft-cli/internal/client"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

const facilityPatchLong = `Change some fields of a facility, leaving the rest alone.

Unlike 'fft facility update', this never deletes a field you did not mention.

fft reads the facility, applies your changes, and writes it back with the version
it just read — the API's optimistic locking lives in the body, not in an
If-Match header, so a mutation is always a read-then-write. If someone else wrote
in between, the API answers 409 and fft reads again and retries, once. A second
409 is not retried: at that point something is writing faster than fft can read,
and saying so is more useful than trying again.

  fft facility patch BER-01 --name "Berlin Mitte"
  fft facility patch BER-01 --status SUSPENDED

--if-version skips the read. Because the PATCH body is discriminated on the
facility's type and the read is where fft would have learned it, --type must then
be given too.`

func newFacilityPatchCmd(deps *Deps) *cobra.Command {
	var opts facilityPatchOptions

	cmd := &cobra.Command{
		Use:   "patch <id>",
		Short: "Change some fields of a facility",
		Long:  facilityPatchLong,
		Args:  usageArgs(cobra.ExactArgs(1)),

		Annotations: map[string]string{annotationOperationID: "patchFacility"},

		RunE: func(cmd *cobra.Command, args []string) error {
			return runFacilityPatch(cmd, deps, &opts, args[0])
		},
	}

	flags := cmd.Flags()
	flags.StringVar(&opts.name, "name", "", "New name")
	flags.StringVar(&opts.status, "status", "", "New state: "+strings.Join(facilityStatuses(), ", "))
	flags.StringVar(&opts.tenantID, "tenant-facility-id", "", "New tenantFacilityId")
	flags.StringVar(&opts.typ, "type", "",
		"The facility's type, required only with --if-version: "+strings.Join(facilityTypes(), " or "))
	opts.version.register(flags)

	registerEnumCompletion(cmd, "status", facilityStatuses())
	registerEnumCompletion(cmd, "type", facilityTypes())

	return cmd
}

// facilityPatchOptions holds the flags of fft facility patch.
type facilityPatchOptions struct {
	name     string
	status   string
	typ      string
	tenantID string
	version  versionFlag
}

// runFacilityPatch is fft facility patch once its flags are parsed.
func runFacilityPatch(cmd *cobra.Command, deps *Deps, opts *facilityPatchOptions, id string) error {
	if err := opts.version.check(); err != nil {
		return err
	}

	changes, err := facilityChanges(cmd, opts.name, opts.status, opts.tenantID)
	if err != nil {
		return err
	}

	// Without a read there is nothing to learn the discriminator from, and a
	// PATCH body without a type is a 400 that does not say why.
	if opts.version.value() != nil && opts.typ == "" {
		return exitcode.UsageError{Err: fmt.Errorf(
			"--if-version needs --type as well: it skips the read, and the PATCH body has to name the facility's type (%s)",
			strings.Join(facilityTypes(), " or "))}
	}

	wantType := ""
	if opts.typ != "" {
		if wantType, err = enumValue("type", opts.typ, facilityTypes()); err != nil {
			return err
		}
	}

	// --type supplies the discriminator only when there is no read to learn it
	// from. On the read path the API has already told fft what the facility is,
	// and letting the flag overwrite that would send a body whose discriminator
	// contradicts the entity it addresses.
	if opts.version.value() != nil {
		changes["type"] = wantType
	}

	apiClient, err := tenantClient(deps)
	if err != nil {
		return err
	}

	ctx, cancel := deps.Context(cmd)
	defer cancel()

	ref := client.FacilityRef(id)

	// The read fetches the whole facility, but only the discriminator survives
	// into the request: a PATCH body carries the type, the version and the
	// fields being changed, and nothing else. Sending the fields fft did not
	// touch back again would turn a patch into a replace.
	get := facilityTypeReader(apiClient, ref, wantType)

	// Re-applied to the *fresh* facility after a 409, which is the whole point
	// of expressing the change as a function rather than as a prebuilt body.
	apply := func(doc *entityDoc) error {
		if *doc == nil {
			*doc = entityDoc{}
		}
		maps.Copy(*doc, changes)
		return nil
	}

	raw, err := putVersioned(ctx, apiClient, "patch facility "+ref, get, apply, opts.version.value(),
		func(ctx context.Context, body io.Reader) (*http.Response, error) {
			return apiClient.API().PatchFacilityWithBody(ctx, ref, contentTypeJSON, body)
		})
	if err != nil {
		return err
	}

	deps.Printer.Notef("Patched facility %s.", ref)
	return renderFacility(deps, raw)
}

// facilityTypeReader is the read of a facility patch: the facility's type, which a
// PATCH body has to name, and its version.
func facilityTypeReader(apiClient *client.Client, ref, wantType string) func(context.Context) (versionedDoc, error) {
	return func(ctx context.Context) (versionedDoc, error) {
		current, err := getFacilityDoc(ctx, apiClient, ref)
		if err != nil {
			return versionedDoc{}, err
		}

		// A --type that disagrees with the facility is a mistake, not an
		// instruction: the type is fixed at creation, so the user is either
		// patching something other than what they think, or expecting a
		// conversion the API does not offer. Either way, say so.
		actual := docString(current.Entity, "type")
		if wantType != "" && wantType != actual {
			return versionedDoc{}, exitcode.UsageError{Err: fmt.Errorf(
				"facility %s is a %s, not a %s — and a facility's type cannot be changed",
				ref, actual, wantType)}
		}

		return versionedDoc{Entity: entityDoc{"type": actual}, Version: current.Version}, nil
	}
}

// facilityChanges collects the fields the user asked to change.
//
// A patch with nothing in it is refused rather than sent: the API would answer
// 200 and change nothing, which looks exactly like success and is how a broken
// script goes unnoticed for a week.
func facilityChanges(cmd *cobra.Command, name, status, tenantID string) (entityDoc, error) {
	changes := entityDoc{}

	if cmd.Flags().Changed("name") {
		changes["name"] = name
	}
	if cmd.Flags().Changed("tenant-facility-id") {
		changes["tenantFacilityId"] = tenantID
	}
	if cmd.Flags().Changed("status") {
		validStatus, err := enumValue("status", status, facilityStatuses())
		if err != nil {
			return nil, err
		}
		changes["status"] = validStatus
	}

	if len(changes) == 0 {
		return nil, exitcode.UsageError{Err: fmt.Errorf(
			"there is nothing to patch: pass --name, --status or --tenant-facility-id")}
	}
	return changes, nil
}
