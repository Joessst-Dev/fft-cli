package emulator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// handlers is the set of request handlers, all reading and writing the one store.
type handlers struct {
	store  *Store
	events *eventEmitter
}

// list answers GET /api/{coll} with the startAfterId envelope: the entities under
// their inferred items-key, and a total that is always present and accurate — the
// client's ListAll cross-checks a short page against it to know when to stop.
func (h *handlers) list(collection string) fiber.Handler {
	return func(request *fiber.Ctx) error {
		all := h.store.List(collection)
		size := clampSize(atoiOr(request.Query("size"), 0), defaultListSize)
		page := paginateAfterID(all, request.Query("startAfterId"), size)

		return writeJSON(request, fiber.StatusOK, map[string]any{
			h.store.meta(collection).itemsKey: toAnySlice(page),
			"total":                           len(all),
		})
	}
}

// search answers POST /api/{coll}/search with the cursor envelope. It omits the
// total unless the request asked for it, because the client tells an absent total
// apart from a count of zero.
func (h *handlers) search(collection string) fiber.Handler {
	return func(request *fiber.Ctx) error {
		query, err := decodeSearch(request.Body())
		if err != nil {
			return writeError(request, fiber.StatusBadRequest, err.Error())
		}

		all := h.store.List(collection)
		size := clampSize(query.size, defaultSearchSize)
		page, err := paginateCursor(all, query.after, size, query.withTotal)
		if err != nil {
			return writeError(request, fiber.StatusBadRequest, err.Error())
		}

		body := map[string]any{
			h.store.meta(collection).itemsKey: toAnySlice(page.items),
			"pageInfo": map[string]any{
				"hasNextPage":     page.hasNext,
				"endCursor":       page.endCursor,
				"hasPreviousPage": false,
				"startCursor":     "",
			},
		}
		if page.total != nil {
			body["total"] = *page.total
		}
		return writeJSON(request, fiber.StatusOK, body)
	}
}

// create answers POST /api/{coll}, storing the body and returning it with its new id
// and version. Unlike seed(), which calls Store.Create directly to preserve a
// fixture's captured id/version, a live create strips both first — the real API
// assigns them server-side and does not let a caller dictate them.
func (h *handlers) create(collection string) fiber.Handler {
	return func(request *fiber.Ctx) error {
		doc, err := decodeBody(request.Body())
		if err != nil {
			return writeError(request, fiber.StatusBadRequest, err.Error())
		}
		delete(doc, defaultIDField)
		delete(doc, "version")
		created, ok := h.store.Create(collection, doc)
		if !ok {
			return writeError(request, fiber.StatusInsufficientStorage,
				fmt.Sprintf("collection %q is full (%d entities); the emulator caps growth so a runaway loop cannot exhaust memory", collection, maxEntitiesPerCollection))
		}
		h.events.onCreate(collection, created)
		return writeJSON(request, fiber.StatusCreated, created)
	}
}

// get answers GET /api/{coll}/{id}, 404-ing an id the store does not hold so that a
// delete-then-get and a get-before-create both behave like the real API. It re-checks
// existence on its own Get rather than trusting resolve's — a concurrent delete
// between the two would otherwise surface as a 200 with a null body instead of 404.
func (h *handlers) get(collection, idParam string) fiber.Handler {
	return func(request *fiber.Ctx) error {
		raw := request.Params(idParam)
		id, ok := h.resolve(collection, raw)
		if !ok {
			return notFound(request, collection, raw)
		}
		doc, ok := h.store.Get(collection, id)
		if !ok {
			return notFound(request, collection, raw)
		}
		return writeJSON(request, fiber.StatusOK, doc)
	}
}

// update answers PUT/PATCH /api/{coll}/{id}, enforcing the body-carried optimistic
// lock and bumping the version.
func (h *handlers) update(collection, idParam string, patch bool) fiber.Handler {
	return func(request *fiber.Ctx) error {
		raw := request.Params(idParam)
		doc, err := decodeBody(request.Body())
		if err != nil {
			return writeError(request, fiber.StatusBadRequest, err.Error())
		}

		id, ok := h.resolve(collection, raw)
		if !ok {
			return notFound(request, collection, raw)
		}

		updated, err := h.store.Update(collection, id, doc, patch)
		if err != nil {
			var conflict *conflictError
			if errors.As(err, &conflict) {
				return writeConflict(request, conflict.requestVersion, conflict.version)
			}
			var missing *notFoundError
			if errors.As(err, &missing) {
				return writeError(request, fiber.StatusNotFound, err.Error())
			}
			return writeError(request, fiber.StatusInternalServerError, err.Error())
		}
		h.events.onUpdate(collection, updated)
		return writeJSON(request, fiber.StatusOK, updated)
	}
}

// remove answers DELETE /api/{coll}/{id}.
func (h *handlers) remove(collection, idParam string) fiber.Handler {
	return func(request *fiber.Ctx) error {
		raw := request.Params(idParam)
		id, ok := h.resolve(collection, raw)
		if !ok {
			return notFound(request, collection, raw)
		}
		// Read the entity before removing it: the deleted event carries the entity that
		// was deleted, which the store no longer holds once Delete returns.
		doc, _ := h.store.Get(collection, id)
		if !h.store.Delete(collection, id) {
			return notFound(request, collection, raw)
		}
		h.events.onRemove(collection, doc)
		return request.SendStatus(fiber.StatusNoContent)
	}
}

// emit answers POST /_emulator/emit, publishing a named event with a supplied
// payload to every matching subscription. It is the manual counterpart to the
// lifecycle events the CRUD handlers emit — the state-transition events that do not
// map to a plain create/update/delete are reached only through here. The route lives
// outside /api so it can never collide with a real operation.
func (h *handlers) emit(request *fiber.Ctx) error {
	body, err := decodeBody(request.Body())
	if err != nil {
		return writeError(request, fiber.StatusBadRequest, err.Error())
	}

	event := mapString(body, "event")
	if event == "" {
		return writeError(request, fiber.StatusBadRequest, "event is required")
	}

	payload := map[string]any{}
	if raw, present := body["payload"]; present {
		object, ok := raw.(map[string]any)
		if !ok {
			return writeError(request, fiber.StatusBadRequest, "payload must be a JSON object")
		}
		payload = object
	}
	return writeJSON(request, fiber.StatusOK, h.events.emit(event, payload))
}

// resolve turns a path id parameter into the id the store keeps. A value the store
// holds directly is used as is — a platform id. Otherwise a URN selector of the form
// urn:fft:<type>:<field>:<value> (the shape client.FacilityRef builds) is resolved by
// matching that field, exactly as the real API resolves it.
func (h *handlers) resolve(collection, param string) (string, bool) {
	if _, ok := h.store.Get(collection, param); ok {
		return param, true
	}
	if selector, ok := parseURN(param); ok {
		return h.store.FindBy(collection, selector.field, selector.value)
	}
	return "", false
}

// urnSelector is the <field>:<value> tail of a urn:fft:<type>:<field>:<value> id:
// the field of the entity to match, and the value it must hold.
type urnSelector struct {
	field string
	value string
}

// parseURN pulls the selector out of a urn:fft:<type>:<field>:<value> path id. ok
// is false for anything that is not such a URN.
func parseURN(urn string) (urnSelector, bool) {
	if !strings.HasPrefix(strings.ToLower(urn), "urn:") {
		return urnSelector{}, false
	}
	parts := strings.Split(urn, ":")
	if len(parts) < 5 {
		return urnSelector{}, false
	}
	return urnSelector{field: parts[3], value: strings.Join(parts[4:], ":")}, true
}

// stateless answers with the operation's synthesized response — the long tail the
// emulator does not keep state for. An operation with no JSON response (a 204, or a
// non-JSON one) gets an empty 204.
func stateless(sample []byte) fiber.Handler {
	body := bytes.TrimSpace(sample)
	return func(request *fiber.Ctx) error {
		if len(body) == 0 {
			return request.SendStatus(fiber.StatusNoContent)
		}
		request.Status(fiber.StatusOK).Type("json")
		return request.Send(body)
	}
}

// searchRequest is the part of the client's search body the emulator acts on.
type searchRequest struct {
	after     string
	size      int
	withTotal bool
}

func decodeSearch(body []byte) (searchRequest, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return searchRequest{}, nil
	}

	var raw struct {
		After   *string `json:"after"`
		Size    *int    `json:"size"`
		Options *struct {
			WithTotal *bool `json:"withTotal"`
		} `json:"options"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return searchRequest{}, fmt.Errorf("invalid search body: %w", err)
	}

	parsed := searchRequest{}
	if raw.After != nil {
		parsed.after = *raw.After
	}
	if raw.Size != nil {
		parsed.size = *raw.Size
	}
	if raw.Options != nil && raw.Options.WithTotal != nil {
		parsed.withTotal = *raw.Options.WithTotal
	}
	return parsed, nil
}

// decodeBody reads a request body into a document, decoding numbers as json.Number
// so 64-bit ids and versions round-trip — the same choice decodeDoc makes elsewhere
// in fft. An empty body is an empty document, not an error.
func decodeBody(body []byte) (entityDoc, error) {
	if len(bytes.TrimSpace(body)) == 0 {
		return entityDoc{}, nil
	}

	var doc entityDoc
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.UseNumber()
	if err := decoder.Decode(&doc); err != nil {
		return nil, fmt.Errorf("invalid JSON body: %w", err)
	}
	return doc, nil
}

// toAnySlice is a non-nil []any, so an empty page marshals to [] rather than null —
// the difference between "no results" and a decode error on the client.
func toAnySlice(docs []entityDoc) []any {
	out := make([]any, 0, len(docs))
	for _, doc := range docs {
		out = append(out, doc)
	}
	return out
}

func atoiOr(text string, fallback int) int {
	if number, err := strconv.Atoi(text); err == nil {
		return number
	}
	return fallback
}
