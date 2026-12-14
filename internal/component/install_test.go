package component_test

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/component"
)

// A stand-in GitHub: one release, whatever assets a spec put in it.
type fakeGitHub struct {
	tag    string
	assets map[string][]byte
	server *httptest.Server
}

func newFakeGitHub(tag string) *fakeGitHub {
	github := &fakeGitHub{tag: tag, assets: map[string][]byte{}}

	mux := http.NewServeMux()
	mux.HandleFunc("/assets/", func(w http.ResponseWriter, r *http.Request) {
		body, ok := github.assets[filepath.Base(r.URL.Path)]
		if !ok {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(body)
	})
	mux.HandleFunc("/repos/", func(w http.ResponseWriter, r *http.Request) {
		type asset struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		}

		payload := struct {
			TagName string  `json:"tag_name"`
			Assets  []asset `json:"assets"`
		}{TagName: github.tag}

		for name := range github.assets {
			payload.Assets = append(payload.Assets, asset{
				Name: name,
				URL:  github.server.URL + "/assets/" + name,
			})
		}
		Expect(json.NewEncoder(w).Encode(payload)).To(Succeed())
	})

	github.server = httptest.NewServer(mux)
	DeferCleanup(github.server.Close)

	return github
}

// publish adds an asset and lists it in checksums.txt with its real digest.
func (g *fakeGitHub) publish(name string, body []byte) {
	g.assets[name] = body

	sum := sha256.Sum256(body)
	g.checksum(name, hex.EncodeToString(sum[:]))
}

// checksum records a digest for an asset, right or wrong — a spec proving that a
// mismatch is caught needs to be able to record a wrong one.
func (g *fakeGitHub) checksum(name, digest string) {
	line := fmt.Appendf(nil, "%s  %s\n", digest, name)
	g.assets["checksums.txt"] = append(g.assets["checksums.txt"], line...)
}

// assetName is what this platform's archive of a component is called.
func assetName(name, version string) string {
	if runtime.GOOS == "windows" {
		return fmt.Sprintf("fft-component-%s_%s_%s_%s.zip", name, version, runtime.GOOS, runtime.GOARCH)
	}
	return fmt.Sprintf("fft-component-%s_%s_%s_%s.tar.gz", name, version, runtime.GOOS, runtime.GOARCH)
}

// archiveOf builds the archive this platform's release would carry, so that the
// bytes always match what [assetName] calls them.
//
// Both formats, rather than tar.gz everywhere, because the format is chosen by the
// asset's *name* and Windows releases are zips. A suite that only ever built
// tarballs would pass on two platforms and fail on the third for a reason that has
// nothing to do with what it is testing.
func archiveOf(files map[string]string) []byte {
	if runtime.GOOS == "windows" {
		return zipOf(files)
	}
	return tarGz(files)
}

// zipOf builds a zip from a name → contents map, marking bin/ entries executable.
func zipOf(files map[string]string) []byte {
	var buffer bytes.Buffer
	zipWriter := zip.NewWriter(&buffer)

	for name, body := range files {
		header := &zip.FileHeader{Name: name, Method: zip.Deflate}
		if filepath.Dir(name) == "bin" {
			header.SetMode(0o755)
		} else {
			header.SetMode(0o644)
		}

		entryWriter, err := zipWriter.CreateHeader(header)
		Expect(err).NotTo(HaveOccurred())
		_, err = entryWriter.Write([]byte(body))
		Expect(err).NotTo(HaveOccurred())
	}

	Expect(zipWriter.Close()).To(Succeed())
	return buffer.Bytes()
}

// tarGz builds a gzipped tarball from a name → contents map. Any file whose name
// starts with bin/ is marked executable.
func tarGz(files map[string]string) []byte {
	var buffer bytes.Buffer

	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)

	for name, body := range files {
		mode := int64(0o644)
		if filepath.Dir(name) == "bin" {
			mode = 0o755
		}

		Expect(tarWriter.WriteHeader(&tar.Header{
			Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg,
		})).To(Succeed())
		_, err := tarWriter.Write([]byte(body))
		Expect(err).NotTo(HaveOccurred())
	}

	Expect(tarWriter.Close()).To(Succeed())
	Expect(gzipWriter.Close()).To(Succeed())

	return buffer.Bytes()
}

// tarGzWithPaxHeader is tarGz with a pax global-header record prepended, the way
// git-archive writes one.
func tarGzWithPaxHeader(files map[string]string) []byte {
	var buffer bytes.Buffer

	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)

	Expect(tarWriter.WriteHeader(&tar.Header{
		Name:     "pax_global_header",
		Typeflag: tar.TypeXGlobalHeader,
		PAXRecords: map[string]string{
			"comment": "0000000000000000000000000000000000000000",
		},
	})).To(Succeed())

	for name, body := range files {
		mode := int64(0o644)
		if filepath.Dir(name) == "bin" {
			mode = 0o755
		}
		Expect(tarWriter.WriteHeader(&tar.Header{
			Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg,
		})).To(Succeed())
		_, err := tarWriter.Write([]byte(body))
		Expect(err).NotTo(HaveOccurred())
	}

	Expect(tarWriter.Close()).To(Succeed())
	Expect(gzipWriter.Close()).To(Succeed())

	return buffer.Bytes()
}

// tarGzWithSymlink builds a tarball whose one non-manifest entry is a symlink, to
// prove the extractor refuses the class.
func tarGzWithSymlink() []byte {
	var buffer bytes.Buffer

	gzipWriter := gzip.NewWriter(&buffer)
	tarWriter := tar.NewWriter(gzipWriter)

	body := []byte(weatherManifest)
	Expect(tarWriter.WriteHeader(&tar.Header{
		Name: "component.yaml", Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg,
	})).To(Succeed())
	_, err := tarWriter.Write(body)
	Expect(err).NotTo(HaveOccurred())

	Expect(tarWriter.WriteHeader(&tar.Header{
		Name: "bin/fft-weather", Typeflag: tar.TypeSymlink, Linkname: "/bin/sh", Mode: 0o777,
	})).To(Succeed())

	Expect(tarWriter.Close()).To(Succeed())
	Expect(gzipWriter.Close()).To(Succeed())

	return buffer.Bytes()
}

const weatherManifest = `apiVersion: 1
name: weather
version: 1.0.0
kind: command
exec: bin/fft-weather
commands:
  - name: weather
    short: Show the forecast
    session: none
`

var _ = Describe("the installer", func() {
	var (
		root      string
		hub       *fakeGitHub
		installer *component.Installer
	)

	BeforeEach(func() {
		root = filepath.Join(GinkgoT().TempDir(), "components")
		hub = newFakeGitHub("v1.0.0")
		installer = component.NewInstaller(root, component.WithAPI(hub.server.URL))
	})

	// archive is the well-formed component every spec starts from.
	archive := func() []byte {
		return archiveOf(map[string]string{
			"component.yaml":   weatherManifest,
			"bin/fft-weather":  "#!/bin/sh\n",
			"README.md":        "hello\n",
			"bin/.placeholder": "",
		})
	}

	Describe("a release it can verify", func() {
		BeforeEach(func() {
			hub.publish(assetName("weather", "1.0.0"), archive())
		})

		It("stages without touching the installed tree", func() {
			// when
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather", Name: "weather"})

			// then
			Expect(err).NotTo(HaveOccurred())
			defer installer.Discard(plan)
			Expect(plan.Manifest.Name).To(Equal("weather"))
			Expect(plan.Digest).NotTo(BeEmpty())
			Expect(plan.Verification()).To(HavePrefix("sha256:"))

			// Staged, not installed: the confirmation has not been asked yet, and this is
			// the whole point of the two-step.
			Expect(filepath.Join(root, "weather")).NotTo(BeADirectory())
		})

		It("installs on commit, and records where it came from", func() {
			// given
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather", Name: "weather"})
			Expect(err).NotTo(HaveOccurred())

			// when
			installed, err := installer.Commit(plan)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(installed.Installed).To(BeTrue())
			Expect(installed.Source).To(Equal("github.com/acme/weather@v1.0.0"))

			// The staging directory is gone, not merely unused.
			entries, err := os.ReadDir(root)
			Expect(err).NotTo(HaveOccurred())
			Expect(entries).To(HaveLen(1))
			Expect(entries[0].Name()).To(Equal("weather"))
		})

		It("leaves nothing behind when the plan is discarded", func() {
			// given
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})
			Expect(err).NotTo(HaveOccurred())

			// when
			installer.Discard(plan)

			// then
			entries, err := os.ReadDir(root)
			Expect(err).NotTo(HaveOccurred())
			Expect(entries).To(BeEmpty())
		})

		It("refuses an archive that is not the component asked for", func() {
			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather", Name: "emulator"})

			// then
			Expect(err).To(MatchError(ContainSubstring(`asked for the "emulator" component`)))
		})
	})

	Describe("verification", func() {
		It("refuses an archive whose checksum does not match", func() {
			// given
			body := archive()
			hub.assets[assetName("weather", "1.0.0")] = body
			hub.checksum(assetName("weather", "1.0.0"), "00000000000000000000000000000000000000000000000000000000000000ff")

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("does not match its checksum")))
			Expect(filepath.Join(root, "weather")).NotTo(BeADirectory())
		})

		// Not installed with a shrug: the checksum is the only thing between "the
		// release you asked for" and "whatever answered", and skipping it when it is
		// inconvenient provides no assurance at all.
		It("refuses a release that publishes no checksums at all", func() {
			// given
			hub.assets[assetName("weather", "1.0.0")] = archive()

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("publishes no checksums.txt")))
		})

		It("refuses an archive the checksums file does not list", func() {
			// given
			hub.assets[assetName("weather", "1.0.0")] = archive()
			hub.checksum("something-else.tar.gz", "abc")

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("does not list")))
		})

		// git-archive and some tar tools prepend a pax global-header record. It is not a
		// file and carries no path to unpack, so it must be skipped, not rejected as
		// "not a regular file" — which would fail an install of an ordinary tarball.
		//
		// A tar-only concern: a pax header cannot appear in a zip, and Windows release
		// archives are zips (assetName picks the suffix), so the scenario does not exist
		// there — publishing a tarball under a .zip name would only prove unpackZip
		// rejects non-zip bytes, which is a different test.
		It("tolerates a pax global header at the front of the tarball", func() {
			// given
			if runtime.GOOS == "windows" {
				Skip("pax global headers are a tar feature; Windows components ship as zip")
			}

			hub.publish(assetName("weather", "1.0.0"), tarGzWithPaxHeader(map[string]string{
				"component.yaml":  weatherManifest,
				"bin/fft-weather": "#!/bin/sh\n",
			}))

			// when
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).NotTo(HaveOccurred())
			defer installer.Discard(plan)
			Expect(plan.Manifest.Name).To(Equal("weather"))
		})

		It("reports a release that signs its checksums, without claiming fft verified it", func() {
			// given
			// GoReleaser signs checksums.txt, not each archive — that is the signature
			// a real release carries.
			hub.publish(assetName("weather", "1.0.0"), archive())
			hub.assets["checksums.txt.sig"] = []byte("signature")

			// when
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).NotTo(HaveOccurred())
			defer installer.Discard(plan)
			Expect(plan.Signed).To(BeTrue())
			// The wording must offer the manual check, not imply fft ran it.
			Expect(plan.Verification()).To(ContainSubstring("does not verify"))
			Expect(plan.Verification()).To(ContainSubstring("cosign verify-blob"))
		})

		It("recognises the cosign bundle a v0.6.0+ release signs its checksums with", func() {
			// given
			// cosign v3 emits one checksums.txt.bundle instead of the split .sig/.pem.
			// Keying only on the old names would report every real release from v0.6.0
			// on as unsigned.
			hub.publish(assetName("weather", "1.0.0"), archive())
			hub.assets["checksums.txt.bundle"] = []byte("bundle")

			// when
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).NotTo(HaveOccurred())
			defer installer.Discard(plan)
			Expect(plan.Signed).To(BeTrue())
			Expect(plan.Verification()).To(ContainSubstring("cosign verify-blob"))
		})

		It("does not call a release signed on the strength of a per-archive .sig alone", func() {
			// given
			// The old check keyed on <archive>.sig, which no real release produces —
			// so it reported "signed" only for a hand-crafted release and "unsigned"
			// for every genuine one. A stray per-archive sig must not resurrect that.
			name := assetName("weather", "1.0.0")
			hub.publish(name, archive())
			hub.assets[name+".sig"] = []byte("signature")

			// when
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).NotTo(HaveOccurred())
			defer installer.Discard(plan)
			Expect(plan.Signed).To(BeFalse())
			Expect(plan.Verification()).NotTo(ContainSubstring("cosign"))
		})
	})

	Describe("what it will not unpack", func() {
		// An archive is bytes off the internet. The checksum proves it is the one the
		// release names; it proves nothing at all about what is inside it.
		It("refuses an entry that would escape the component directory", func() {
			// given
			hub.publish(assetName("weather", "1.0.0"), archiveOf(map[string]string{
				"component.yaml":         weatherManifest,
				"bin/fft-weather":        "#!/bin/sh\n",
				"../../../../etc/passwd": "root::0:0\n",
			}))

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("would be written outside the component")))
		})

		It("refuses an entry with an absolute path", func() {
			// given
			hub.publish(assetName("weather", "1.0.0"), archiveOf(map[string]string{
				"component.yaml":  weatherManifest,
				"bin/fft-weather": "#!/bin/sh\n",
				"/etc/passwd":     "root::0:0\n",
			}))

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("not a relative path")))
		})

		// A symlink is a second way to name a file: everything safeJoin argues about
		// paths would have to be argued again about where the link points. A component
		// has no need of one, so the extractor refuses the whole class. Tar-only — zip's
		// stored modes do not carry a symlink the same way, and Windows ships zips.
		It("refuses a symlink entry", func() {
			// given
			if runtime.GOOS == "windows" {
				Skip("symlink tar entries are a tar/Unix concern; Windows components ship as zip")
			}

			hub.publish(assetName("weather", "1.0.0"), tarGzWithSymlink())

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("not a regular file or a directory")))
		})

		It("refuses an archive with no manifest", func() {
			// given
			hub.publish(assetName("weather", "1.0.0"), archiveOf(map[string]string{"bin/fft-weather": "x"}))

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("so it is not a component")))
		})

		It("refuses a manifest naming an executable the archive does not carry", func() {
			// given
			hub.publish(assetName("weather", "1.0.0"), archiveOf(map[string]string{"component.yaml": weatherManifest}))

			// when
			_, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})

			// then
			Expect(err).To(MatchError(ContainSubstring("does not contain it")))
		})
	})

	Describe("upgrading", func() {
		It("replaces the installed version", func() {
			// given
			hub.publish(assetName("weather", "1.0.0"), archive())

			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})
			Expect(err).NotTo(HaveOccurred())
			_, err = installer.Commit(plan)
			Expect(err).NotTo(HaveOccurred())

			next := newFakeGitHub("v2.0.0")
			next.publish(assetName("weather", "2.0.0"), archiveOf(map[string]string{
				"component.yaml":  weatherManifest + "\n",
				"bin/fft-weather": "#!/bin/sh\n# v2\n",
			}))

			upgrade := component.NewInstaller(root, component.WithAPI(next.server.URL))
			plan, err = upgrade.Prepare(context.Background(), component.Source{Repo: "acme/weather"})
			Expect(err).NotTo(HaveOccurred())
			Expect(plan.Replaces).To(Equal("1.0.0"))

			// when
			_, err = upgrade.Commit(plan)

			// then
			Expect(err).NotTo(HaveOccurred())
			body, err := os.ReadFile(filepath.Join(root, "weather", "bin", "fft-weather"))
			Expect(err).NotTo(HaveOccurred())
			Expect(string(body)).To(ContainSubstring("# v2"))
		})
	})

	Describe("removing", func() {
		It("removes an installed component", func() {
			// given
			hub.publish(assetName("weather", "1.0.0"), archive())
			plan, err := installer.Prepare(context.Background(), component.Source{Repo: "acme/weather"})
			Expect(err).NotTo(HaveOccurred())
			_, err = installer.Commit(plan)
			Expect(err).NotTo(HaveOccurred())

			// when
			err = installer.Remove("weather")

			// then
			Expect(err).To(Succeed())
			Expect(filepath.Join(root, "weather")).NotTo(BeADirectory())
		})

		// The name comes from a shell, where a typo is one keystroke. fft will not
		// recursively delete a directory it cannot prove it created.
		It("refuses a directory that is not a component", func() {
			// given
			Expect(os.MkdirAll(filepath.Join(root, "important"), 0o755)).To(Succeed())

			// when
			err := installer.Remove("important")

			// then
			Expect(err).To(MatchError(ContainSubstring("is not an installed component")))
			Expect(filepath.Join(root, "important")).To(BeADirectory())
		})

		It("refuses a name that is not one", func() {
			// when
			err := installer.Remove("../../etc")

			// then
			Expect(err).To(MatchError(ContainSubstring("is not a component name")))
		})
	})
})
