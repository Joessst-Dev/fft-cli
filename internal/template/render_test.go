package template_test

import (
	"errors"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/template"
)

var _ = Describe("rendering a template", func() {
	// order is a template with one required parameter and one defaulted one, so
	// that every spec below exercises the interaction rather than one rule.
	order := func() *template.Template {
		return &template.Template{
			SchemaVersion: template.Version,
			OperationID:   "createOrder",
			Params: map[string]template.Param{
				"email": {Path: "order.consumer.email", Required: true},
				"qty":   {Path: "order.items.0.quantity", Default: 1},
			},
			Body: decode(`{"order":{"consumer":{},"items":[{"quantity":9}]}}`),
		}
	}

	It("applies a declared default when nobody set it", func() {
		// when
		rendered, err := template.Render(order(), []template.Set{{Key: "email", Value: "a@b.de"}})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(ContainSubstring(`"quantity": 1`))
	})

	It("lets a --set beat the default", func() {
		// when
		rendered, err := template.Render(order(), []template.Set{
			{Key: "email", Value: "a@b.de"},
			{Key: "qty", Value: template.ParseValue("7")},
		})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(ContainSubstring(`"quantity": 7`))
	})

	It("resolves a declared name to its path", func() {
		// when
		rendered, err := template.Render(order(), []template.Set{{Key: "email", Value: "a@b.de"}})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(ContainSubstring(`"email": "a@b.de"`))
	})

	It("accepts the full path for a declared parameter too", func() {
		// when
		rendered, err := template.Render(order(), []template.Set{
			{Key: "order.consumer.email", Value: "a@b.de"},
		})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(ContainSubstring(`"email": "a@b.de"`))
	})

	It("lets the last --set for one path win", func() {
		// when
		rendered, err := template.Render(order(), []template.Set{
			{Key: "email", Value: "first@b.de"},
			{Key: "email", Value: "last@b.de"},
		})

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(ContainSubstring(`"email": "last@b.de"`))
		Expect(string(rendered)).NotTo(ContainSubstring("first@b.de"))
	})

	It("names every missing required parameter at once", func() {
		// given
		needy := order()
		needy.Params["reference"] = template.Param{Path: "order.tenantOrderId", Required: true}

		// when
		_, err := template.Render(needy, nil)

		// then
		Expect(err).To(MatchError(ContainSubstring(`"email"`)))
		Expect(err).To(MatchError(ContainSubstring(`"reference"`)))

		missing := &template.MissingParamsError{}
		Expect(errors.As(err, &missing)).To(BeTrue())
		Expect(missing.Hint()).To(Equal("Add --set email=<value> --set reference=<value>."))
	})

	It("refuses before it writes anything, so a failed render half-applies nothing", func() {
		// given
		loaded := order()

		// when / then
		// A sequence: the second render reads the template the failed one was handed.
		_, err := template.Render(loaded, []template.Set{
			{Key: "email", Value: "a@b.de"},
			{Key: "order.consumer.email.first", Value: "x"},
		})
		Expect(err).To(HaveOccurred())

		// The template it was rendered from is untouched, so the next render is
		// not working from a body the failed one already edited.
		rendered, err := template.Render(loaded, []template.Set{{Key: "email", Value: "a@b.de"}})
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(ContainSubstring(`"email": "a@b.de"`))
	})

	It("renders a template with no parameters at all", func() {
		// when
		rendered, err := template.Render(&template.Template{Body: decode(`{"a":1}`)}, nil)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(Equal("{\n  \"a\": 1\n}\n"))
	})

	It("does not require a parameter that carries a default", func() {
		// given
		defaulted := &template.Template{
			Params: map[string]template.Param{
				"qty": {Path: "quantity", Required: true, Default: 2},
			},
			Body: decode(`{}`),
		}

		// when
		rendered, err := template.Render(defaulted, nil)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(string(rendered)).To(ContainSubstring(`"quantity": 2`))
	})
})
