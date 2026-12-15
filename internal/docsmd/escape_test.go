package docsmd_test

import (
	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/docsmd"
)

var _ = Describe("EscapeAngles", func() {
	It("escapes a bare '<' in prose so VitePress does not read it as a tag", func() {
		// when
		escaped := docsmd.EscapeAngles("there is no fft stock actions <id>")

		// then
		Expect(escaped).To(Equal("there is no fft stock actions &lt;id>"))
	})

	It("leaves '>' alone — it opens no tag, and touching it would break a blockquote", func() {
		// when
		escaped := docsmd.EscapeAngles("> a quote with <x> in it")

		// then
		Expect(escaped).To(Equal("> a quote with &lt;x> in it"))
	})

	It("does not touch an inline code span, where Markdown already escapes the brackets", func() {
		// when
		escaped := docsmd.EscapeAngles("the `<id>` placeholder")

		// then
		Expect(escaped).To(Equal("the `<id>` placeholder"))
	})

	It("escapes outside a code span while sparing the span on the same line", func() {
		// when
		escaped := docsmd.EscapeAngles("pass <id>, not the `<urn>` form")

		// then
		Expect(escaped).To(Equal("pass &lt;id>, not the `<urn>` form"))
	})

	It("leaves a fenced code block untouched", func() {
		// given
		in := "before <a>\n```\ncode <b> line\n```\nafter <c>"

		// when
		escaped := docsmd.EscapeAngles(in)

		// then
		Expect(escaped).To(Equal("before &lt;a>\n```\ncode <b> line\n```\nafter &lt;c>"))
	})

	It("treats an indented closing fence as a fence boundary", func() {
		// given
		in := "```sh\n<kept>\n```\n<escaped>"

		// when
		escaped := docsmd.EscapeAngles(in)

		// then
		Expect(escaped).To(Equal("```sh\n<kept>\n```\n&lt;escaped>"))
	})

	It("is a no-op on text with no angle brackets", func() {
		// when
		escaped := docsmd.EscapeAngles("plain text, nothing to do")

		// then
		Expect(escaped).To(Equal("plain text, nothing to do"))
	})

	It("spares a double-backtick code span, which may itself contain a single backtick", func() {
		// when
		escaped := docsmd.EscapeAngles("the ``<id>`` placeholder, or `` a`b `` with a literal backtick")

		// then
		Expect(escaped).To(Equal("the ``<id>`` placeholder, or `` a`b `` with a literal backtick"))
	})
})
