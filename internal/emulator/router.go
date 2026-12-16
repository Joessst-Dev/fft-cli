package emulator

import (
	"github.com/gofiber/fiber/v2"

	"github.com/Joessst-Dev/fft-cli/internal/api"
)

// registerRoutes wires every operation in the spec onto the Fiber app.
//
// Item routes (/api/{coll}/:id) are registered last, after every other route, so a
// literal sibling at the same depth — GET /api/{coll}/search, or any action endpoint
// the spec spells out — is matched before the parameter route swallows it. Fiber
// resolves routes in registration order, so order is the whole mechanism.
//
// A (method, path) already claimed is skipped rather than doubly registered: the
// versionless upstream spec can grow two operationIds on one method+path, and the
// first one registered is the one that answers.
func registerRoutes(app *fiber.App, operations []api.Operation, endpoints *handlers) {
	// The emulator's own admin route, outside /api so it cannot shadow or be shadowed
	// by any spec operation. It triggers an event that no CRUD mutation would.
	app.Post("/_emulator/emit", endpoints.emit)

	seen := map[string]bool{}
	add := func(method, path string, handler fiber.Handler) {
		key := method + " " + path
		if seen[key] {
			return
		}
		seen[key] = true
		app.Add(method, path, handler)
	}

	var items []api.Operation

	for _, operation := range operations {
		route := classify(operation)
		path := fiberPath(operation.Path)

		switch route.kind {
		case kindList:
			add(operation.Method, path, endpoints.list(route.collection))
		case kindCreate:
			add(operation.Method, path, endpoints.create(route.collection))
		case kindSearch:
			add(operation.Method, path, endpoints.search(route.collection))
		case kindGet, kindUpdate, kindDelete:
			items = append(items, operation) // deferred to the second pass
		default:
			add(operation.Method, path, stateless([]byte(operation.SampleResponse)))
		}
	}

	for _, operation := range items {
		route := classify(operation)
		path := fiberPath(operation.Path)

		switch route.kind {
		case kindGet:
			add(operation.Method, path, endpoints.get(route.collection, route.idParam))
		case kindUpdate:
			add(operation.Method, path, endpoints.update(route.collection, route.idParam, operation.Method == "PATCH"))
		case kindDelete:
			add(operation.Method, path, endpoints.remove(route.collection, route.idParam))
		}
	}
}
