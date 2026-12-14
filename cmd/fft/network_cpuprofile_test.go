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
		harness     *cli
		dir         string
		path        string
		profilePath string
	)

	BeforeEach(func() {
		harness = newCLI()
		dir = GinkgoT().TempDir()
		path = filepath.Join(dir, "s.json.gz")
		profilePath = filepath.Join(dir, "cpu.out")
		Expect(network.Save(path, gappySnapshot())).To(Succeed())
	})

	// A pprof profile is gzipped, which is all a spec needs to know of its bytes.
	expectProfile := func() {
		GinkgoHelper()
		testsupport.ExpectOwnerOnlyFile(profilePath)
		profile, err := os.ReadFile(profilePath)
		Expect(err).NotTo(HaveOccurred())
		Expect(profile).To(HavePrefix("\x1f\x8b"))
	}

	DescribeTable("writes a CPU profile of the run to the file and tells stderr, never stdout",
		func(verb string) {
			// given
			want := newCLI()
			wantCode := want.run("network", verb, "--snapshot", path)

			// when
			exit := harness.run("network", verb, "--snapshot", path, "--cpuprofile", profilePath)

			// then
			Expect(exit).To(Equal(wantCode))
			expectProfile()
			Expect(harness.out()).To(Equal(want.out()))
			Expect(harness.errOut()).To(ContainSubstring("CPU profile written to " + profilePath))
		},
		Entry("on report", "report"),
		Entry("on check", "check"),
	)

	DescribeTable("is not part of the documented surface",
		func(verb string) {
			// when
			exit := harness.run("network", verb, "--help")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out() + harness.errOut()).NotTo(ContainSubstring("cpuprofile"))
		},
		Entry("on report", "report"),
		Entry("on check", "check"),
	)

	It("writes no profile unless asked", func() {
		// when
		exit := harness.run("network", "report", "--snapshot", path)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.errOut()).NotTo(ContainSubstring("CPU profile"))
		Expect(profilePath).NotTo(BeAnExistingFile())
	})

	It("refuses a file it cannot create before doing any work", func() {
		// given
		bad := filepath.Join(dir, "no-such-dir", "cpu.out")

		// when
		exit := harness.run("network", "report", "--snapshot", path, "--cpuprofile", bad)

		// then
		Expect(exit).NotTo(Equal(exitcode.OK))
		Expect(harness.out()).To(BeEmpty())
		Expect(filepath.Join(dir, "s.report.html")).NotTo(BeAnExistingFile())
	})
})
