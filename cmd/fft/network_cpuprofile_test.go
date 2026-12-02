package main

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/network"
	"github.com/Joessst-Dev/fft-cli/internal/testsupport"
)

var _ = Describe("--cpuprofile", func() {
	var (
		c    *cli
		dir  string
		path string
		prof string
	)

	BeforeEach(func() {
		c = newCLI()
		dir = GinkgoT().TempDir()
		path = filepath.Join(dir, "s.json.gz")
		prof = filepath.Join(dir, "cpu.out")
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
	})

	// A pprof profile is gzipped, which is all a spec needs to know of its bytes.
	expectProfile := func() {
		GinkgoHelper()
		testsupport.ExpectOwnerOnlyFile(prof)
		b, err := os.ReadFile(prof)
		Expect(err).NotTo(HaveOccurred())
		Expect(b).To(HavePrefix("\x1f\x8b"))
	}

	DescribeTable("writes a CPU profile of the run to the file and tells stderr, never stdout",
		func(verb string) {
			want := newCLI()
			wantCode := want.run("network", verb, "--snapshot", path)

			Expect(c.run("network", verb, "--snapshot", path, "--cpuprofile", prof)).To(Equal(wantCode))

			expectProfile()
			Expect(c.out()).To(Equal(want.out()))
			Expect(c.errOut()).To(ContainSubstring("CPU profile written to " + prof))
		},
		Entry("on report", "report"),
		Entry("on check", "check"),
	)

	DescribeTable("is not part of the documented surface",
		func(verb string) {
			Expect(c.run("network", verb, "--help")).To(Equal(exitcode.OK))

			Expect(c.out() + c.errOut()).NotTo(ContainSubstring("cpuprofile"))
		},
		Entry("on report", "report"),
		Entry("on check", "check"),
	)

	It("writes no profile unless asked", func() {
		Expect(c.run("network", "report", "--snapshot", path)).To(Equal(exitcode.OK))

		Expect(c.errOut()).NotTo(ContainSubstring("CPU profile"))
		Expect(prof).NotTo(BeAnExistingFile())
	})

	It("refuses a file it cannot create before doing any work", func() {
		bad := filepath.Join(dir, "no-such-dir", "cpu.out")

		Expect(c.run("network", "report", "--snapshot", path, "--cpuprofile", bad)).NotTo(Equal(exitcode.OK))

		Expect(c.out()).To(BeEmpty())
		Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
	})
})
