package component

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
)

var _ = Describe("allowedURL", func() {
	installer := &Installer{api: "https://api.github.com"}

	DescribeTable("accepts a GitHub host over https",
		func(address string) {
			// when
			err := installer.allowedURL(address)

			// then
			Expect(err).To(Succeed())
		},
		Entry("the API host", "https://api.github.com/repos/o/r/releases/latest"),
		Entry("a release download", "https://github.com/o/r/releases/download/v1/asset.tar.gz"),
		Entry("codeload", "https://codeload.github.com/o/r/tar.gz/v1"),
		Entry("objects.githubusercontent.com", "https://objects.githubusercontent.com/x"),
		Entry("release-assets.githubusercontent.com", "https://release-assets.githubusercontent.com/x"),
	)

	DescribeTable("refuses anything else",
		func(address string) {
			// when
			err := installer.allowedURL(address)

			// then
			Expect(err).NotTo(Succeed())
		},
		Entry("http to a GitHub host", "http://github.com/o/r/asset.tar.gz"),
		Entry("a non-GitHub host", "https://evil.example/asset.tar.gz"),
		Entry("a suffix spoof", "https://githubusercontent.com.evil.com/x"),
		Entry("a lookalike host", "https://notgithub.com/o/r/asset"),
		// The configured endpoint is api.github.com over *https*; http to that same
		// host must not be waved through by the endpoint exemption.
		Entry("http to the configured https endpoint", "http://api.github.com/repos/o/r/releases/latest"),
		Entry("http to the configured endpoint, differently cased", "http://API.GitHub.com/x"),
	)

	It("allows the WithAPI endpoint on its own scheme and host, and nothing else", func() {
		// given
		// A spec's loopback httptest server serves both the release JSON and the
		// assets over http; the allowlist must let that host through without pinning
		// it to GitHub — but only that host.
		loop := &Installer{api: "http://127.0.0.1:54321"}

		// when
		own := loop.allowedURL("http://127.0.0.1:54321/assets/weather.tar.gz")
		other := loop.allowedURL("http://127.0.0.1:9999/assets/x")

		// then
		Expect(own).To(Succeed())
		Expect(other).NotTo(Succeed())
	})

	It("refuses a followed redirect off the allowed host", func() {
		// given
		// The redirect target is a *second* loopback server — resolvable, so a DNS
		// failure cannot masquerade as the refusal — that is not the configured
		// endpoint, so allowedURL denies it. Reverting CheckRedirect would let the
		// client follow it: the target would be reached and get() would succeed.
		var reached atomic.Int64
		blocked := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			reached.Add(1)
		}))
		DeferCleanup(blocked.Close)

		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, blocked.URL+"/payload", http.StatusFound)
		}))
		DeferCleanup(server.Close)

		redirected := NewInstaller(GinkgoT().TempDir(), WithAPI(server.URL))

		// when
		_, err := redirected.get(context.Background(), server.URL+"/asset", maxArchive, "")

		// then
		Expect(err).To(HaveOccurred())
		Expect(reached.Load()).To(BeZero(), "the redirect target must never be reached")
	})

	It("stops a redirect loop after 10 hops, even among allowed hosts", func() {
		// given
		// A server that always redirects to itself: allowedURL passes each hop (the
		// same configured host), so only the restored len(via) >= 10 cap can stop it.
		// A custom CheckRedirect replaces that stdlib default, so it must re-add it.
		var server *httptest.Server
		server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, server.URL+"/again", http.StatusFound)
		}))
		DeferCleanup(server.Close)

		looping := NewInstaller(GinkgoT().TempDir(), WithAPI(server.URL))

		// when
		_, err := looping.get(context.Background(), server.URL+"/asset", maxArchive, "")

		// then
		Expect(err).To(MatchError(ContainSubstring("stopped after 10 redirects")))
	})
})

var _ = Describe("isRegularFile", func() {
	It("accepts a real file but refuses a symlink standing in for the executable", func() {
		// given
		dir := GinkgoT().TempDir()
		real := filepath.Join(dir, "real")
		Expect(os.WriteFile(real, []byte("#!/bin/sh\n"), 0o755)).To(Succeed())

		// when / then
		// The real file is checked before the link is tried, so a host that cannot
		// make symlinks still proves the half it can.
		Expect(isRegularFile(real)).To(BeTrue())

		link := filepath.Join(dir, "link")
		if err := os.Symlink(real, link); err != nil {
			Skip("symlinks unsupported here: " + err.Error())
		}
		Expect(isRegularFile(link)).To(BeFalse())
	})
})
