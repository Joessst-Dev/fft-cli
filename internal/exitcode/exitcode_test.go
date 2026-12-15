package exitcode_test

import (
	"context"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"regexp"
	"strconv"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

// declaredCodes is every exit code constant in exitcode.go, by name, read from
// the source so that a code added there cannot be missed here.
func declaredCodes() map[string]int {
	GinkgoHelper()
	file, err := parser.ParseFile(token.NewFileSet(), "exitcode.go", nil, parser.SkipObjectResolution)
	Expect(err).NotTo(HaveOccurred())

	codes := map[string]int{}
	for _, decl := range file.Decls {
		gen, ok := decl.(*ast.GenDecl)
		if !ok || gen.Tok != token.CONST {
			continue
		}
		for _, spec := range gen.Specs {
			name, code := declaredCode(spec)
			codes[name] = code
		}
	}
	return codes
}

// declaredCode reads the name and integer value of one exit code constant.
func declaredCode(spec ast.Spec) (string, int) {
	GinkgoHelper()
	valueSpec := spec.(*ast.ValueSpec)
	Expect(valueSpec.Names).To(HaveLen(1), "one exit code per line")
	Expect(valueSpec.Values).To(HaveLen(1), "exit code %s has no literal value", valueSpec.Names[0])
	lit, ok := valueSpec.Values[0].(*ast.BasicLit)
	Expect(ok && lit.Kind == token.INT).To(BeTrue(),
		"exit code %s is not an integer literal; this spec reads the values from the source", valueSpec.Names[0])
	code, err := strconv.Atoi(lit.Value)
	Expect(err).NotTo(HaveOccurred())
	return valueSpec.Names[0].Name, code
}

var _ = Describe("Meaning", func() {
	DescribeTable("describes a code in a few words",
		func(code int, meaning string) {
			// when
			described := exitcode.Meaning(code)

			// then
			Expect(described).To(Equal(meaning))
		},
		Entry("ok", exitcode.OK, "success"),
		Entry("auth", exitcode.Auth, "authentication failed"),
		Entry("read-only", exitcode.ReadOnly, "read-only: fft refused a write, nothing was sent"),
		Entry("interrupted", exitcode.Interrupted, "interrupted"),
	)

	It("finds the declared codes", func() {
		// when
		codes := declaredCodes()

		// then
		Expect(codes).To(HaveKeyWithValue("OK", exitcode.OK))
		Expect(codes).To(HaveKeyWithValue("Interrupted", exitcode.Interrupted))
		Expect(len(codes)).To(BeNumerically(">=", 12))
	})

	It("has a description for every code declared", func() {
		// given
		codes := declaredCodes()

		// when
		meanings := make(map[string]string, len(codes))
		for name, code := range codes {
			meanings[name] = exitcode.Meaning(code)
		}

		// then
		for name, code := range codes {
			Expect(meanings[name]).NotTo(Equal("unknown exit code"), "exitcode.%s (%d)", name, code)
		}
	})

	It("has every declared code in the troubleshooting reference's table", func() {
		// given
		table, err := os.ReadFile("../skill/assets/references/troubleshooting.md")
		Expect(err).NotTo(HaveOccurred())

		// when
		codes := declaredCodes()

		// then
		for name, code := range codes {
			row := regexp.MustCompile(`(?m)^\| ` + strconv.Itoa(code) + ` \|`)
			Expect(row.Match(table)).To(BeTrue(), "exitcode.%s (%d) is not documented", name, code)
		}
	})

	It("says so for a code fft never exits with", func() {
		// when
		described := exitcode.Meaning(42)

		// then
		Expect(described).To(Equal("unknown exit code"))
	})
})

type selfCoded struct{ code int }

func (e selfCoded) Error() string { return "coded" }
func (e selfCoded) ExitCode() int { return e.code }

var _ = Describe("FromError", func() {
	It("exits 130 for a cancellation, however deeply it is wrapped", func() {
		// when
		exit := exitcode.FromError(fmt.Errorf("list: %w", context.Canceled))

		// then
		Expect(exit).To(Equal(exitcode.Interrupted))
	})

	// --timeout expiring is the upstream not answering in time, which is what 9 is for.
	It("exits 9 for a deadline, which a retry may get past", func() {
		// when
		exit := exitcode.FromError(fmt.Errorf("list: %w", context.DeadlineExceeded))

		// then
		Expect(exit).To(Equal(exitcode.Unavailable))
	})

	It("lets an error that names its own code win over the deadline inside it", func() {
		// given
		err := fmt.Errorf("sign in: %w", errors.Join(selfCoded{exitcode.Auth}, context.DeadlineExceeded))

		// when
		exit := exitcode.FromError(err)

		// then
		Expect(exit).To(Equal(exitcode.Auth))
	})

	It("exits 1 for an error nobody classified", func() {
		// when
		exit := exitcode.FromError(errors.New("boom"))

		// then
		Expect(exit).To(Equal(exitcode.General))
	})
})
