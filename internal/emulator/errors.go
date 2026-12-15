package emulator

import (
	"encoding/json"
	"fmt"

	"github.com/gofiber/fiber/v2"

	"github.com/Joessst-Dev/fft-cli/internal/api"
)

// The API's error envelope is a JSON *array* of {summary, ...}, not an object —
// decoding it into a struct silently yields {}, which is how the real API turns a
// 404 into a blank line. The emulator has to speak the same shape or the client
// prints nothing.

// writeError answers with a single-summary error envelope at the given status.
func writeError(request *fiber.Ctx, status int, summary string) error {
	return writeErrors(request, status, []api.ErrorInner{{Summary: summary}})
}

// notFound answers the 404 for an id, as the caller spelled it, that collection does
// not hold.
func notFound(request *fiber.Ctx, collection, id string) error {
	return writeError(request, fiber.StatusNotFound, fmt.Sprintf("no %s with id %q", collection, id))
}

// writeConflict answers with the 409 the client's optimistic locking reads: an
// envelope carrying both the version the request sent and the one the store holds,
// so the CLI can tell the user exactly how stale they were.
func writeConflict(request *fiber.Ctx, requestVersion, version int) error {
	sent, stored := int64(requestVersion), int64(version)
	return writeErrors(request, fiber.StatusConflict, []api.ErrorInner{{
		Summary:        "version conflict",
		RequestVersion: &sent,
		Version:        &stored,
	}})
}

func writeErrors(request *fiber.Ctx, status int, envelope []api.ErrorInner) error {
	request.Status(status).Type("json")
	body, err := json.Marshal(envelope)
	if err != nil {
		return err
	}
	return request.Send(body)
}

// writeJSON marshals value — a map holding decoded entities — and sends it as JSON. The
// entities carry json.Number values from the store, which encoding/json renders as
// the bare number, so ids and versions survive without being floated.
func writeJSON(request *fiber.Ctx, status int, value any) error {
	body, err := json.Marshal(value)
	if err != nil {
		return writeError(request, fiber.StatusInternalServerError, err.Error())
	}
	request.Status(status).Type("json")
	return request.Send(body)
}
