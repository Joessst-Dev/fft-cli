package main

import (
	"net/http"
	"net/http/httptest"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

var _ = Describe("a request that never gets an answer", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	// Scripts back off on 9 and give up on 1. A tenant that cannot be reached is the
	// case 9 exists for, and it used to exit 1.
	When("nothing is listening at the tenant's address", func() {
		BeforeEach(func() {
			harness.headless()
			// A server that has been closed leaves a port that refuses connections.
			gone := httptest.NewServer(http.NotFoundHandler())
			harness.setenv(config.EnvBaseURL, gone.URL)
			gone.Close()
		})

		It("exits 9 and still names the URL that could not be reached", func() {
			// when
			exit := harness.run("facility", "list")

			// then
			Expect(exit).To(Equal(exitcode.Unavailable))
			Expect(harness.errOut()).To(ContainSubstring("/api/facilities"))
			Expect(harness.out()).To(BeEmpty())
		})
	})

	When("the tenant does not answer within --timeout", func() {
		BeforeEach(func() {
			harness.fakeTenant(func(_ http.ResponseWriter, r *http.Request, _ []byte) {
				<-r.Context().Done()
			})
		})

		It("exits 9, because a slower answer may well come on the next try", func() {
			// when
			exit := harness.run("facility", "list", "--timeout", "50ms")

			// then
			Expect(exit).To(Equal(exitcode.Unavailable))
			Expect(harness.out()).To(BeEmpty())
		})
	})
})
