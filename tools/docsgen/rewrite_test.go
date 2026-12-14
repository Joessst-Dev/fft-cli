package main

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("rewriteLinks", func() {
	It("resolves an intra-skill file link to its guide page", func() {
		// when
		rewritten := rewriteLinks("see [r](references/recipes.md)")

		// then
		Expect(rewritten).To(Equal("see [r](./recipes.md)"))
	})

	It("carries a fragment across to the guide page", func() {
		// when
		rewritten := rewriteLinks("see [r](references/emulator.md#eventing)")

		// then
		Expect(rewritten).To(Equal("see [r](./emulator.md#eventing)"))
	})

	// A skill file links to its own headings. Resolving those against anything
	// but the page itself is how they used to end up pointing at README anchors
	// that never existed.
	It("leaves a fragment-only link alone", func() {
		// when
		rewritten := rewriteLinks("see [x](#ids-are-not-numbers)")

		// then
		Expect(rewritten).To(Equal("see [x](#ids-are-not-numbers)"))
	})

	It("leaves an external link untouched", func() {
		// when
		rewritten := rewriteLinks("see [c](https://sigstore.dev)")

		// then
		Expect(rewritten).To(Equal("see [c](https://sigstore.dev)"))
	})

	It("leaves a link to a file that is not a skill page untouched", func() {
		// when
		rewritten := rewriteLinks("see [l](LICENSE)")

		// then
		Expect(rewritten).To(Equal("see [l](LICENSE)"))
	})

	It("does not rewrite a literal '](...)' inside a fenced code block", func() {
		// given
		body := "see [r](references/recipes.md)\n```\n[not a link](references/recipes.md)\n```\nsee [r](references/recipes.md)"

		// when
		rewritten := rewriteLinks(body)

		// then
		Expect(rewritten).To(Equal(
			"see [r](./recipes.md)\n```\n[not a link](references/recipes.md)\n```\nsee [r](./recipes.md)",
		))
	})
})

var _ = Describe("sweep", func() {
	var dir string

	// A page carrying a source key is docsgen's; one without it is hand-written.
	write := func(name, frontMatter string) string {
		file := filepath.Join(dir, name)
		Expect(os.WriteFile(file, []byte(frontMatter), 0o600)).To(Succeed())
		return file
	}

	BeforeEach(func() { dir = GinkgoT().TempDir() })

	It("deletes a generated page this run did not write", func() {
		// given
		orphan := write("retired.md", "---\ntitle: Retired\nsource: internal/skill/assets/references/retired.md\n---\n\nbody\n")

		// when
		sweepErr := sweep(dir, map[string]bool{})

		// then
		Expect(sweepErr).To(Succeed())
		Expect(orphan).NotTo(BeAnExistingFile())
	})

	It("keeps a generated page this run wrote", func() {
		// given
		kept := write("recipes.md", "---\ntitle: Recipes\nsource: internal/skill/assets/references/recipes.md\n---\n\nbody\n")

		// when
		sweepErr := sweep(dir, map[string]bool{"recipes.md": true})

		// then
		Expect(sweepErr).To(Succeed())
		Expect(kept).To(BeARegularFile())
	})

	It("keeps a hand-written page, which has no source key", func() {
		// given
		kept := write("auth.md", "---\ntitle: Authentication\n---\n\nbody\n")

		// when
		sweepErr := sweep(dir, map[string]bool{})

		// then
		Expect(sweepErr).To(Succeed())
		Expect(kept).To(BeARegularFile())
	})

	It("does not read a 'source:' line in the body as ownership", func() {
		// given
		kept := write("install.md", "---\ntitle: Install\n---\n\nsource: not front matter\n")

		// when
		sweepErr := sweep(dir, map[string]bool{})

		// then
		Expect(sweepErr).To(Succeed())
		Expect(kept).To(BeARegularFile())
	})
})
