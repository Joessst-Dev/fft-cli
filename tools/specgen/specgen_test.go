package main

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

const miniSpec = "testdata/mini.yaml"

var _ = Describe("specgen", func() {
	var ops []operation

	BeforeEach(func() {
		var err error
		ops, err = load(miniSpec)
		Expect(err).NotTo(HaveOccurred())
	})

	Describe("reading a paged list", func() {
		It("carries the envelope key of an items-and-total response", func() {
			// when / then
			widgets := find(ops, "getWidgets")
			Expect(widgets.Paged).To(BeTrue())
			Expect(widgets.ItemsKey).To(Equal("widgets"))
		})

		It("treats a bare array as paged with no envelope key", func() {
			// when / then
			gadgets := find(ops, "getGadgets")
			Expect(gadgets.Paged).To(BeTrue())
			Expect(gadgets.ItemsKey).To(BeEmpty())
		})

		It("does not offer paging for an envelope it would have to guess at", func() {
			// when / then
			Expect(find(ops, "getDoodads").Paged).To(BeFalse())
		})

		It("does not offer paging for an operation without the startAfterId pair", func() {
			// when / then
			Expect(find(ops, "queryThings").Paged).To(BeFalse())
		})

		It("carries a parameter's declared minimum and maximum", func() {
			// when / then
			size := paramOf(find(ops, "getWidgets"), "query", "size")
			Expect(size.Min).To(Equal(1))
			Expect(size.Max).To(Equal(100))
			Expect(paramOf(find(ops, "getGadgets"), "query", "size").Max).To(BeZero())
		})
	})

	Describe("reading an operation", func() {
		It("carries the method, the path template and the tags", func() {
			// when / then
			thing := find(ops, "getThing")
			Expect(thing.Method).To(Equal("GET"))
			Expect(thing.Path).To(Equal("/api/things/{thingId}"))
			Expect(thing.Tags).To(Equal([]string{"Things (Core)"}))
			Expect(thing.Summary).To(Equal("Get thing"))
		})

		It("carries x-fft-permissions, which 370 of the 576 operations declare", func() {
			// when / then
			Expect(find(ops, "getThing").Permissions).To(Equal([]string{"AUDIT_READ", "THING_READ"}))
		})

		It("leaves the permissions empty for an operation that declares none", func() {
			// when / then
			Expect(find(ops, "queryThings").Permissions).To(BeEmpty())
		})

		It("strips the HTML out of a description, because a terminal is not a browser", func() {
			// when / then
			description := find(ops, "getThing").Description
			Expect(description).To(Equal("Fetch a thing. By id."))
			Expect(description).NotTo(ContainSubstring("<a href"))
			Expect(description).NotTo(ContainSubstring("<br"))
		})

		It("records that an operation is deprecated", func() {
			// when / then
			Expect(find(ops, "queryThings").Deprecated).To(BeTrue())
			Expect(find(ops, "getThing").Deprecated).To(BeFalse())
		})

		It("marks a path parameter required even when the spec does not bother to say so", func() {
			// when / then
			Expect(paramOf(find(ops, "getThing"), "path", "thingId").Required).To(BeTrue())
		})

		It("inherits a path-level parameter into every operation on the path", func() {
			// when / then
			// The spec declares `tenant` once, on the path, and it applies to the GET and
			// the POST alike (OpenAPI 3.0 §4.7.9.1). An operation that lost it would
			// silently query the wrong tenant.
			Expect(paramOf(find(ops, "queryThings"), "query", "tenant").Type).To(Equal("string"))
		})

		It("sorts operations by id, so the generated file does not churn", func() {
			// when / then
			ids := make([]string, 0, len(ops))
			for _, loaded := range ops {
				ids = append(ids, loaded.ID)
			}
			Expect(ids).To(Equal([]string{"addNode", "addShape", "addThing", "getDoodads", "getGadgets", "getThing", "getWidgets", "queryThings"}))
		})
	})

	// This is the silent-bug class the whole table exists to prevent: the API accepts
	// either encoding and answers 200, so a wrong one is not an error, it is a filter
	// that matches the wrong rows.
	Describe("the explode flag", func() {
		var queryThings operation

		BeforeEach(func() { queryThings = find(ops, "queryThings") })

		It("is false for a parameter the spec explicitly says is not exploded", func() {
			// when / then
			status := paramOf(queryThings, "query", "status")
			Expect(status.Type).To(Equal("array"))
			Expect(status.Explode).To(BeFalse(), "status must be comma-joined")
		})

		It("is true for a parameter the spec explicitly says is exploded", func() {
			// when / then
			Expect(paramOf(queryThings, "query", "label").Explode).To(BeTrue())
		})

		It("defaults to true for an array query parameter that says nothing", func() {
			// when / then
			// `form` is the default style for a query parameter and it defaults explode to
			// true. Defaulting it to false instead would comma-join 60 of the real spec's
			// 77 array parameters.
			Expect(paramOf(queryThings, "query", "tag").Explode).To(BeTrue())
		})

		It("lifts the enum off an array's items, so the values can be checked", func() {
			// when / then
			Expect(paramOf(queryThings, "query", "status").Enum).To(Equal([]string{"OPEN", "CLOSED"}))
		})
	})

	Describe("synthesizing a request body", func() {
		var body map[string]any

		decode := func(id string) map[string]any {
			GinkgoHelper()

			found := find(ops, id)
			Expect(found.HasBody).To(BeTrue())
			Expect(found.BodyRequired).To(BeTrue())

			var out map[string]any
			Expect(json.Unmarshal([]byte(found.SampleBody), &out)).
				To(Succeed(), "the sample body is not valid JSON: %s", found.SampleBody)
			return out
		}

		When("the schema is an allOf with sibling properties", func() {
			BeforeEach(func() { body = decode("addThing") })

			It("keeps the inherited required field", func() {
				// when / then
				// `name` comes from the $ref'd parent. A generator that collapses the allOf
				// to a bare alias of its parent loses the siblings; one that keeps only the
				// siblings loses this.
				Expect(body).To(HaveKeyWithValue("name", "Hamburg NW2"))
			})

			It("keeps the sibling required field", func() {
				// when / then
				Expect(body).To(HaveKey("mode"))
			})

			It("falls back to the first enum value when there is no example and no default", func() {
				// when / then
				Expect(body).To(HaveKeyWithValue("mode", "FAST"))
			})

			It("coerces an example that contradicts its own declared type", func() {
				// when / then
				// type: integer, example: '240' — a *quoted* 240. Copied verbatim it is a
				// JSON string, and the API rejects the body with a 400. A sample body the
				// user cannot send is worse than none, because they will believe it.
				Expect(body).To(HaveKeyWithValue("buffer", BeNumerically("==", 240)))
			})

			It("emits an optional field that carries a default", func() {
				// when / then
				// The default is the spec saying what to send. It is also how the facility
				// `type` discriminator gets into a create body at all.
				Expect(body).To(HaveKeyWithValue("colour", "RED"))
			})

			It("omits an optional field the spec says nothing concrete about", func() {
				// when / then
				// A null for the user to delete is not help.
				Expect(body).NotTo(HaveKey("note"))
			})

			It("caps an array at one element", func() {
				// when / then
				Expect(body).To(HaveKeyWithValue("tags", ConsistOf("alpha")))
			})

			It("resolves a $ref to a nested object", func() {
				// when / then
				Expect(body).To(HaveKeyWithValue("child", HaveKeyWithValue("name", "Hamburg NW2")))
			})
		})

		When("the schema is a oneOf routed by a discriminator", func() {
			BeforeEach(func() { body = decode("addShape") })

			It("picks the mapping's first branch by key, not the file's first branch", func() {
				// when / then
				// CIRCLE sorts before SQUARE. The choice has to come from a sorted walk:
				// Go randomises map order, and CI fails the build on a diff.
				Expect(body).To(HaveKey("radius"))
				Expect(body).NotTo(HaveKey("side"))
			})

			It("sets the discriminator property to the key that chose the branch", func() {
				// when / then
				// A oneOf body that omits its discriminator is unroutable however
				// well-formed the rest of it is.
				Expect(body).To(HaveKeyWithValue("kind", "CIRCLE"))
			})

			It("chooses the same branch every time", func() {
				// when / then
				for range 20 {
					again, err := load(miniSpec)
					Expect(err).NotTo(HaveOccurred())
					Expect(find(again, "addShape").SampleBody).To(Equal(find(ops, "addShape").SampleBody))
				}
			})
		})

		When("the schema references itself", func() {
			It("terminates rather than recursing forever", func() {
				// when
				// Node.next is a Node. This spec passing at all is the assertion; if the
				// guard were gone, load() would not return.
				body = decode("addNode")

				// then
				Expect(body).To(HaveKeyWithValue("id", "n1"))
				Expect(body).To(HaveKeyWithValue("next", BeNil()))
			})
		})

		It("gives an operation that takes no body no sample body", func() {
			// when / then
			thing := find(ops, "getThing")
			Expect(thing.HasBody).To(BeFalse())
			Expect(thing.SampleBody).To(BeEmpty())
		})
	})

	// The emulator serves these for every operation it does not answer from live
	// state, and infers a collection's items-key from a list operation's response, so
	// the shape has to be right, not just present.
	Describe("synthesizing a response body", func() {
		decode := func(id string) map[string]any {
			GinkgoHelper()

			found := find(ops, id)
			var out map[string]any
			Expect(json.Unmarshal([]byte(found.SampleResponse), &out)).
				To(Succeed(), "the sample response is not valid JSON: %s", found.SampleResponse)
			return out
		}

		It("builds a body from the success response's JSON schema", func() {
			// when
			// getThing declares a 200 and a 500. The 500 has no body; the 200 does, and
			// it is the one an emulator answers with.
			body := decode("getThing")

			// then
			Expect(body).To(HaveKeyWithValue("name", "Hamburg NW2"))
		})

		It("exposes a list response's array under its real key, for items-key inference", func() {
			// when
			// This is the load-bearing case: the emulator learns that a collection's
			// items live under `things` (not the path segment) from exactly this array.
			body := decode("queryThings")

			// then
			Expect(body).To(HaveKey("things"))
			Expect(body["things"]).To(BeAssignableToTypeOf([]any{}))
		})

		It("gives an operation with no JSON success response an empty sample response", func() {
			// when / then
			// addThing declares only a 201 with no content — there is nothing to build.
			Expect(find(ops, "addThing").SampleResponse).To(BeEmpty())
		})

		It("is a deterministic function of the spec, run after run", func() {
			// when / then
			for range 20 {
				again, err := load(miniSpec)
				Expect(err).NotTo(HaveOccurred())
				Expect(find(again, "queryThings").SampleResponse).
					To(Equal(find(ops, "queryThings").SampleResponse))
			}
		})
	})

	Describe("rendering the Go file", func() {
		It("emits source that parses", func() {
			// given
			source, err := render("api", miniSpec, ops)
			Expect(err).NotTo(HaveOccurred())

			// when
			_, err = parser.ParseFile(token.NewFileSet(), "opmeta.gen.go", source, parser.AllErrors)

			// then
			Expect(err).NotTo(HaveOccurred())
		})

		It("says it is generated, so nobody edits it by hand", func() {
			// when
			source, err := render("api", miniSpec, ops)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(source)).To(HavePrefix("// Code generated by tools/specgen from mini.yaml. DO NOT EDIT."))
		})

		It("renders the explode flag only where it means something", func() {
			// when
			source, err := render("api", miniSpec, ops)

			// then
			Expect(err).NotTo(HaveOccurred())
			// An exploded array carries the flag; a comma-joined one is the zero value and
			// carries nothing; a scalar never carries it, because it has no meaning there.
			Expect(string(source)).To(ContainSubstring(`{Name: "label", In: InQuery, Type: TypeArray, Item: TypeString, Explode: true}`))
			Expect(string(source)).To(ContainSubstring(`{Name: "status", In: InQuery, Type: TypeArray, Item: TypeString, Enum: []string{"OPEN", "CLOSED"}}`))
			Expect(string(source)).NotTo(ContainSubstring(`{Name: "size", In: InQuery, Type: TypeInteger, Explode`))
		})

		It("is a deterministic function of the spec, because CI fails the build on a diff", func() {
			// given
			first, err := render("api", miniSpec, ops)
			Expect(err).NotTo(HaveOccurred())

			// when / then
			for range 10 {
				again, err := load(miniSpec)
				Expect(err).NotTo(HaveOccurred())

				source, err := render("api", miniSpec, again)
				Expect(err).NotTo(HaveOccurred())
				Expect(string(source)).To(Equal(string(first)))
			}
		})
	})

	Describe("prose", func() {
		DescribeTable("strips the spec's HTML down to something a terminal can print",
			func(html, want string) {
				// when
				text := prose(html)

				// then
				Expect(text).To(Equal(want))
			},

			Entry("a link", `See <a href="https://x.example">the docs</a>.`, "See the docs."),
			Entry("a line break", "One.<br />Two.", "One. Two."),
			Entry("an entity", "Stock &amp; listings", "Stock & listings"),
			Entry("collapsed whitespace", "a\n\n   b", "a b"),
			Entry("nothing at all", "", ""),
		)
	})

	Describe("the whole real spec", func() {
		It("loads, and every sample body it produces is valid JSON", func() {
			// The synthesizer is recursive over thousands of schemas. "It terminates" and "what it
			// emits parses" are not things a mini-spec can prove.
			// when
			loaded, err := load("../../api/openapi/fft.api.swagger.yaml")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(len(loaded)).To(BeNumerically(">", 500))

			bodies := 0
			for _, entry := range loaded {
				if entry.SampleBody == "" {
					continue
				}
				bodies++
				Expect(json.Valid([]byte(entry.SampleBody))).
					To(BeTrue(), "%s: the sample body is not valid JSON:\n%s", entry.ID, entry.SampleBody)
			}
			Expect(bodies).To(BeNumerically(">", 200))
		})

		It("synthesizes a response body for most operations, all of it valid JSON", func() {
			// The emulator leans on these. The response schemas are larger and more
			// recursive than the request ones, so "it terminates and parses" is worth
			// asserting against the whole spec, not just the mini one.
			// when
			loaded, err := load("../../api/openapi/fft.api.swagger.yaml")

			// then
			Expect(err).NotTo(HaveOccurred())

			responses := 0
			for _, entry := range loaded {
				if entry.SampleResponse == "" {
					continue
				}
				responses++
				Expect(json.Valid([]byte(entry.SampleResponse))).
					To(BeTrue(), "%s: the sample response is not valid JSON:\n%s", entry.ID, entry.SampleResponse)
			}
			Expect(responses).To(BeNumerically(">", 200))
		})

		It("gives every operation a unique operationId, which is the name fft api takes", func() {
			// when
			loaded, err := load("../../api/openapi/fft.api.swagger.yaml")

			// then
			Expect(err).NotTo(HaveOccurred())
			seen := make(map[string]bool, len(loaded))
			for _, entry := range loaded {
				Expect(seen[entry.ID]).To(BeFalse(), "duplicate operationId %s", entry.ID)
				Expect(strings.TrimSpace(entry.ID)).NotTo(BeEmpty())
				seen[entry.ID] = true
			}
		})
	})
})
