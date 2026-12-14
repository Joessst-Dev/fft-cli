package prompt_test

import (
	"bytes"
	"context"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/prompt"
)

var _ = Describe("a Prompter", func() {
	var out *bytes.Buffer

	BeforeEach(func() {
		out = &bytes.Buffer{}
	})

	When("its questions go to a Confirmer", func() {
		var asked []string

		confirmer := func(yes bool, err error) prompt.Confirmer {
			return func(question string) (bool, error) {
				asked = append(asked, question)
				return yes, err
			}
		}

		BeforeEach(func() {
			asked = nil
		})

		It("can confirm without a terminal, and still cannot ask anything else", func() {
			// given
			prompter := prompt.New(strings.NewReader(""), out, prompt.WithConfirmer(confirmer(true, nil)))

			// when
			canConfirm := prompter.CanConfirm()
			interactive := prompter.Interactive()

			// then
			Expect(canConfirm).To(BeTrue())
			Expect(interactive).To(BeFalse())
		})

		It("asks it the question rather than reading an answer from its input", func() {
			// given
			prompter := prompt.New(strings.NewReader("n\n"), out, prompt.WithConfirmer(confirmer(true, nil)))

			// when
			yes, err := prompter.Confirm("Delete facility BER-01?")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(yes).To(BeTrue())
			Expect(asked).To(Equal([]string{"Delete facility BER-01?"}))
			Expect(out.String()).To(Equal("Delete facility BER-01? [y/N]: y\n"))
		})

		It("records a no as a no", func() {
			// given
			prompter := prompt.New(strings.NewReader(""), out, prompt.WithConfirmer(confirmer(false, nil)))

			// when
			yes, err := prompter.Confirm("Delete facility BER-01?")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(yes).To(BeFalse())
			Expect(out.String()).To(Equal("Delete facility BER-01? [y/N]: n\n"))
		})

		It("never turns a failure into a yes", func() {
			// given
			prompter := prompt.New(strings.NewReader(""), out, prompt.WithConfirmer(confirmer(true, context.Canceled)))

			// when
			yes, err := prompter.Confirm("Delete facility BER-01?")

			// then
			Expect(err).To(MatchError(context.Canceled))
			Expect(yes).To(BeFalse())
			Expect(out.String()).To(BeEmpty())
		})
	})

	It("cannot confirm without a terminal or a Confirmer", func() {
		// given
		prompter := prompt.New(strings.NewReader("y\n"), out)

		// when
		canConfirm := prompter.CanConfirm()

		// then
		Expect(canConfirm).To(BeFalse())
	})

	It("can confirm on what it is told is a terminal, and reads the answer there", func() {
		// given
		prompter := prompt.New(strings.NewReader("yes\n"), out, prompt.WithInteractive(true))

		// when
		canConfirm := prompter.CanConfirm()
		yes, err := prompter.Confirm("Go?")

		// then
		Expect(canConfirm).To(BeTrue())
		Expect(err).NotTo(HaveOccurred())
		Expect(yes).To(BeTrue())
		Expect(out.String()).To(Equal("Go? [y/N]: "))
	})
})
