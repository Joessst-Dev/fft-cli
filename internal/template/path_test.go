package template_test

import (
	"encoding/json"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/template"
)

// apply parses a path and applies a value, returning the document as JSON so a
// spec can assert on exactly what would be sent.
func apply(doc any, path, value string) (string, error) {
	parsed, err := template.ParsePath(path)
	if err != nil {
		return "", err
	}
	out, err := template.Apply(doc, parsed, template.ParseValue(value))
	if err != nil {
		return "", err
	}
	data, err := json.Marshal(out)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// decode reads a JSON document the way fft does, so that numbers stay numbers.
func decode(raw string) any {
	var decoded any
	dec := json.NewDecoder(strings.NewReader(raw))
	dec.UseNumber()
	Expect(dec.Decode(&decoded)).To(Succeed())
	return decoded
}

var _ = Describe("the --set path grammar", func() {
	Describe("parsing", func() {
		It("splits on dots", func() {
			// when
			path, err := template.ParsePath("order.consumer.email")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect([]string(path)).To(Equal([]string{"order", "consumer", "email"}))
		})

		It("takes an escaped dot as part of the key", func() {
			// when
			path, err := template.ParsePath(`customAttributes.order\.source`)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect([]string(path)).To(Equal([]string{"customAttributes", "order.source"}))
		})

		It("takes an escaped backslash as a backslash", func() {
			// when
			path, err := template.ParsePath(`a\\b`)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect([]string(path)).To(Equal([]string{`a\b`}))
		})

		It("refuses an unknown escape rather than swallowing it", func() {
			// when
			_, err := template.ParsePath(`a\b`)

			// then
			Expect(err).To(MatchError(ContainSubstring("is not an escape")))
		})

		It("refuses a trailing backslash", func() {
			// when
			_, err := template.ParsePath(`a\`)

			// then
			Expect(err).To(MatchError(ContainSubstring("lone backslash")))
		})

		It("refuses an empty segment", func() {
			// when / then
			for _, bad := range []string{"", ".", "a.", ".a", "a..b"} {
				_, err := template.ParsePath(bad)
				Expect(err).To(HaveOccurred(), "expected %q to be refused", bad)
			}
		})

		It("round-trips through String with the escapes intact", func() {
			// when
			path, err := template.ParsePath(`customAttributes.order\.source`)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(path.String()).To(Equal(`customAttributes.order\.source`))
		})

		It("refuses a path with an implausible number of segments", func() {
			// given
			raw := strings.Repeat("a.", 100) + "a"

			// when
			_, err := template.ParsePath(raw)

			// then
			Expect(err).To(MatchError(ContainSubstring("more than")))
		})

		It("refuses an implausibly long path outright", func() {
			// when
			_, err := template.ParsePath(strings.Repeat("a", 5000))

			// then
			Expect(err).To(MatchError(ContainSubstring("characters")))
		})
	})

	Describe("applying", func() {
		It("sets a nested value", func() {
			// when
			body, err := apply(decode(`{"order":{"consumer":{"email":"old@x.de"}}}`), "order.consumer.email", "new@x.de")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"order":{"consumer":{"email":"new@x.de"}}}`))
		})

		It("creates a missing object on the way", func() {
			// when
			body, err := apply(decode(`{"order":{}}`), "order.consumer.email", "a@b.de")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"order":{"consumer":{"email":"a@b.de"}}}`))
		})

		It("creates an array when the next segment is an index", func() {
			// when
			body, err := apply(decode(`{}`), "items.0.qty", "2")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"items":[{"qty":2}]}`))
		})

		It("replaces an explicit null with the container it needs", func() {
			// when
			body, err := apply(decode(`{"address":null}`), "address.city", "Berlin")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"address":{"city":"Berlin"}}`))
		})

		It("indexes an existing array", func() {
			// when
			body, err := apply(decode(`{"items":[{"qty":1},{"qty":1}]}`), "items.1.qty", "5")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"items":[{"qty":1},{"qty":5}]}`))
		})

		It("appends at exactly the end", func() {
			// when
			body, err := apply(decode(`{"items":[{"qty":1}]}`), "items.1.qty", "5")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"items":[{"qty":1},{"qty":5}]}`))
		})

		It("refuses an index past the end, naming the length", func() {
			// when
			_, err := apply(decode(`{"items":[{"qty":1}]}`), "items.5", "x")

			// then
			Expect(err).To(MatchError(ContainSubstring("has 1 element")))
		})

		It("treats a numeric segment as a key when the container is an object", func() {
			// when
			body, err := apply(decode(`{"counts":{}}`), "counts.7", "3")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"counts":{"7":3}}`))
		})

		It("refuses a non-numeric segment into an array", func() {
			// when
			_, err := apply(decode(`{"items":[]}`), "items.first", "x")

			// then
			Expect(err).To(MatchError(ContainSubstring("is not an index")))
		})

		It("refuses to traverse into a scalar rather than deleting it", func() {
			// when
			_, err := apply(decode(`{"name":"BER-01"}`), "name.first", "x")

			// then
			Expect(err).To(MatchError(ContainSubstring("name is a string")))
		})

		// Nothing has been walked at the root, so the traversed prefix is the empty
		// path — which as a subject reads as a rendering bug ("  has 2 elements")
		// rather than as a report about the body. Matched exactly, so that the
		// missing word and the double space it leaves behind both fail.
		Describe("when the failure is at the root of the document", func() {
			It("names the body as the array that is too short", func() {
				// when
				_, err := apply(decode(`["a","b"]`), "9", "x")

				// then
				Expect(err).To(MatchError("the body has 2 elements, so index 9 is past its end"))
			})

			It("names the body as the array a key cannot index", func() {
				// when
				_, err := apply(decode(`[]`), "first", "x")

				// then
				Expect(err).To(MatchError(`the body is an array, and "first" is not an index into one`))
			})

			It("names the body as the scalar the path has nowhere to go inside", func() {
				// when
				_, err := apply(decode(`"BER-01"`), "a", "x")

				// then
				Expect(err).To(MatchError("the body is a string, so a has nowhere to go"))
			})
		})
	})

	Describe("parsing a value", func() {
		DescribeTable("reads a JSON literal as itself and anything else as a string",
			func(raw string, want any) {
				// when
				value := template.ParseValue(raw)

				// then
				Expect(value).To(Equal(want))
			},
			Entry("a number", "3", json.Number("3")),
			Entry("a decimal", "1.50", json.Number("1.50")),
			Entry("true", "true", true),
			Entry("an object", `{"a":1}`, map[string]any{"a": json.Number("1")}),
			Entry("an array", `[1,2]`, []any{json.Number("1"), json.Number("2")}),
			Entry("a quoted number, the escape hatch", `"3"`, "3"),
			Entry("a bare word", "BER-01", "BER-01"),
			Entry("a date", "2024-01-01", "2024-01-01"),
			Entry("the empty string", "", ""),
			Entry("two values", "3 4", "3 4"),
			Entry("broken JSON", "{not json", "{not json"),
		)

		It("reads null as a null", func() {
			// when
			value := template.ParseValue("null")

			// then
			Expect(value).To(BeNil())
		})

		It("keeps a 19-digit id exact, which float64 would not", func() {
			// when
			body, err := apply(decode(`{}`), "id", "9007199254740993")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(body).To(Equal(`{"id":9007199254740993}`))
		})
	})
})

var _ = Describe("looking a path up", func() {
	doc := func() any {
		return decode(`{"order":{"ref":"00042","items":[{"qty":3}],"none":null},"a.b":1}`)
	}

	DescribeTable("finds what Apply would replace",
		func(path string, want any) {
			// given
			parsed, err := template.ParsePath(path)
			Expect(err).NotTo(HaveOccurred())

			// when
			got, found := template.Lookup(doc(), parsed)

			// then
			Expect(found).To(BeTrue())
			if want == nil {
				Expect(got).To(BeNil())
				return
			}
			Expect(got).To(Equal(want))
		},
		Entry("a string", "order.ref", "00042"),
		Entry("an array element", "order.items.0.qty", json.Number("3")),
		Entry("an explicit null", "order.none", nil),
		Entry("an escaped dot", `a\.b`, json.Number("1")),
	)

	DescribeTable("finds nothing where nothing is",
		func(path string) {
			// given
			parsed, err := template.ParsePath(path)
			Expect(err).NotTo(HaveOccurred())

			// when
			_, found := template.Lookup(doc(), parsed)

			// then
			Expect(found).To(BeFalse())
		},
		Entry("a missing key", "order.missing"),
		Entry("past the end of an array", "order.items.1"),
		Entry("a key into an array", "order.items.first"),
		Entry("inside a string", "order.ref.x"),
	)
})
