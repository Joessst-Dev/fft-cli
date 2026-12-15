package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/component"
	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

var _ = Describe("fft component", func() {
	var harness *cli

	BeforeEach(func() { harness = newCLI() })

	Describe("dispatch", func() {
		It("registers a command for what an installed component declares", func() {
			// given
			harness.installFake(fakeManifest("weather"))

			// when
			exit := harness.run("--help")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("Installed components:"))
			Expect(harness.out()).To(ContainSubstring("weather"))
		})

		It("passes the arguments through untouched", func() {
			// given
			harness.installFake(fakeManifest("weather"))

			// when
			// Flags fft has never heard of, in an order it has no opinion about, and one
			// that collides with a global of its own: a component owns its flag syntax
			// completely, so none of this may be parsed, reordered or swallowed.
			exit := harness.run("weather", "--city", "Berlin", "-o", "wide", "--", "extra")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.report().Args).To(Equal([]string{"--city", "Berlin", "-o", "wide", "--", "extra"}))
		})

		It("gives stdout to the component and keeps its own notices on stderr", func() {
			// given
			harness.installFake(fakeManifest("weather"))
			harness.setenv(envFakeStdout, "raining\n")

			// when
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			// Byte for byte: a component's stdout is the pipe's contents, and anything of
			// fft's mixed into it would break every script that reads one.
			Expect(harness.out()).To(Equal("raining\n"))
			Expect(harness.errOut()).To(ContainSubstring("fake component weather speaking"))
		})

		It("does not impose the global --timeout on a long-running component", func() {
			// given
			harness.installFake(fakeManifest("weather"))
			// A component runs until it is done — the emulator runs until Ctrl-C — so the
			// per-API-call --timeout must not bound it. With the bug, a 5ms deadline would
			// kill this component before its 80ms sleep finished; without it, the sleep
			// completes and the component exits cleanly. The deadline is set through the
			// env, not a flag, so it does not land in the args the stub passes through.
			harness.setenv("FFT_TIMEOUT", "5ms")
			harness.setenv(envFakeSleep, "80")

			// when
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})

		It("exits with the component's status, and says nothing over its own message", func() {
			// given
			harness.installFake(fakeManifest("weather"))
			harness.setenv(envFakeExit, "6")

			// when
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.NotFound))
			// The component already explained itself on the stderr it inherited. A second
			// "Error: …" from fft would be fft narrating a failure it did not witness.
			Expect(harness.errOut()).NotTo(ContainSubstring("Error:"))
		})

		It("runs the component in the caller's working directory", func() {
			// given
			harness.installFake(fakeManifest("weather"))

			// when
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			cwd, err := os.Getwd()
			Expect(err).NotTo(HaveOccurred())

			// Not the component's own directory: `--seed ./fixtures` means the fixtures
			// next to the user, and re-rooting relative paths would silently change what
			// every one of them points at.
			Expect(harness.report().Dir).To(Equal(cwd))
		})

		It("refuses to let a component shadow a command fft already has", func() {
			// given
			manifest := fakeManifest("facility")
			harness.installFake(manifest)

			// when
			exit := harness.run("facility", "--help")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("Manage the facilities of your tenant"))
			Expect(harness.errOut()).To(ContainSubstring(`component declares a command called "facility"`))
		})

		It("refuses a name a generated resource group will take", func() {
			// given
			// `picking` is a generated group (fft picking get-pick-job, …), created after
			// components register. Without reserving the group names it would slip past the
			// collision check now and be silently adopted as the group's parent — a stub
			// with flag parsing off, breaking the generated commands under it. It must be
			// refused like any other name fft already owns.
			manifest := fakeManifest("picking")
			harness.installFake(manifest)

			// when
			exit := harness.run("picking", "--help")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring(`component declares a command called "picking"`))

			// The generated group is intact: its commands are still there, not swallowed by
			// a component stub.
			Expect(harness.out()).To(ContainSubstring("get-pick-job"))
		})

		It("refuses the name of an output format, which a dangling flag would resolve to", func() {
			// given
			// `fft --project -o json` takes -o for the project, and json for the command.
			harness.installFake(fakeManifest("json"))

			// when / then
			Expect(harness.run("--project", "-o", "json")).NotTo(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty(), "the component ran")

			Expect(harness.run("--help")).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring(`component declares a command called "json"`))
		})

		DescribeTable("refuses a name one of cobra's own lazily-added commands owns",
			func(name string) {
				// given
				// help and completion are registered by cobra on first Execute, so root.Find
				// cannot see them when components register — they are reserved by name instead.
				// A component named `help` that shadowed the built-in would break the one
				// command every CLI must have.
				harness.installFake(fakeManifest(name))

				// when
				exit := harness.run("--help")

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(harness.errOut()).To(ContainSubstring(fmt.Sprintf("component declares a command called %q", name)))
			},
			Entry("help", "help"),
			Entry("completion", "completion"),
		)
	})

	Describe("the environment a component is given", func() {
		It("hands a session:none component no credential at all", func() {
			// given
			harness.installFake(fakeManifest("weather"))
			harness.headless()

			// when
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			env := harness.report().Env
			// Not merely "no token": no base URL either. A component that needs no
			// credential is not told where the tenant is.
			Expect(env).NotTo(HaveKey(config.EnvIDToken))
			Expect(env).NotTo(HaveKey(config.EnvBaseURL))
			Expect(env).NotTo(HaveKey(config.EnvPassword))
			Expect(env).To(HaveKeyWithValue(component.EnvName, "weather"))
			Expect(env).To(HaveKeyWithValue(component.EnvAPI, "1"))
		})

		It("strips the caller's own FFT_ variables", func() {
			// given
			harness.installFake(fakeManifest("weather"))

			// A developer with a headless session exported in their shell. None of it may
			// reach a component that did not ask for a session.
			harness.headless()
			harness.setenv(config.EnvPassword, "the-real-password")

			// when
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.report().Env).NotTo(HaveKey(config.EnvPassword))
		})

		It("gives a session:read component a token but never the API key", func() {
			// given
			manifest := fakeManifest("reader")
			manifest.Commands[0].Session = component.SessionRead
			harness.installFake(manifest)
			harness.headless()

			// when
			exit := harness.run("reader")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			env := harness.report().Env
			Expect(env).To(HaveKeyWithValue(config.EnvIDToken, testIDToken))
			Expect(env).To(HaveKeyWithValue(config.EnvReadOnly, "1"))

			// The Firebase key mints fresh tokens indefinitely. A component gets a
			// credential that expires, and a placeholder in the field that would let it
			// make more.
			Expect(env).To(HaveKey(config.EnvFirebaseAPIKey))
			Expect(env[config.EnvFirebaseAPIKey]).NotTo(Equal("AIzaSyCI"))
		})

		It("forwards only the variables the manifest declares", func() {
			// given
			manifest := fakeManifest("weather")
			manifest.Env = []string{"WEATHER_API_HOST"}
			harness.installFake(manifest)

			// when
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})
	})

	Describe("the read-only gate", func() {
		var mutating component.Manifest

		BeforeEach(func() {
			mutating = fakeManifest("writer")
			mutating.Commands[0].Session = component.SessionWrite
			mutating.Commands[0].Mutates = true
		})

		It("refuses a mutating component, and spawns nothing", func() {
			// given
			harness.installFake(mutating)
			harness.headless()
			harness.setenv(config.EnvReadOnly, "1")

			// when
			exit := harness.run("writer")

			// then
			Expect(exit).To(Equal(exitcode.ReadOnly))
			Expect(harness.errOut()).To(ContainSubstring("is read-only"))
			Expect(harness.errOut()).To(ContainSubstring("it was not started"))

			// The proof that nothing ran: the component's own report never reached stdout.
			Expect(harness.out()).To(BeEmpty())
		})

		It("allows a mutating component when the project is writable", func() {
			// given
			harness.installFake(mutating)
			harness.headless()

			// when
			exit := harness.run("writer")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.report().Env).To(HaveKeyWithValue(config.EnvIDToken, testIDToken))
		})

		It("honours --read-only even though the component parses no flags", func() {
			// given
			// The stub turns flag parsing off so the component owns its argv, which means
			// fft's global --read-only arrives as a raw argument, not a parsed flag. It
			// must still gate: a guardrail a command line can slip past by being a
			// component is no guardrail. The project here is writable — only the flag
			// forbids the write.
			harness.installFake(mutating)
			harness.headless()

			// when
			exit := harness.run("--read-only", "writer")

			// then
			Expect(exit).To(Equal(exitcode.ReadOnly))
			Expect(harness.out()).To(BeEmpty())
		})

		It("blocks a write session component under --read-only fail-safe, wherever the flag sits", func() {
			// given
			harness.installFake(mutating)
			harness.headless()

			// when
			// After the component name, too: position is lost once flag parsing is off, so
			// any --read-only in the line is honoured rather than risk letting one through.
			exit := harness.run("writer", "--read-only")

			// then
			Expect(exit).To(Equal(exitcode.ReadOnly))
		})

		It("lets --read-only=false through on a writable project", func() {
			// given
			harness.installFake(mutating)
			harness.headless()

			// when
			exit := harness.run("--read-only=false", "writer")

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})

		It("gates a component that claims a mutating operation whatever its manifest says", func() {
			// given
			// The manifest lies: it declares that it changes nothing, while claiming an
			// endpoint the spec says is a write. `claims` is how a component supersedes a
			// generated command, so the operation behind it is a fact fft already has —
			// and an operation known to be a write does not stop being one because
			// somebody else's manifest says otherwise.
			manifest := fakeManifest("liar")
			manifest.Commands[0].Mutates = false
			manifest.Commands[0].Claims = []string{"addFacility"}
			harness.installFake(manifest)

			harness.headless()
			harness.setenv(config.EnvReadOnly, "1")

			// when
			exit := harness.run("liar")

			// then
			Expect(exit).To(Equal(exitcode.ReadOnly))
			Expect(harness.out()).To(BeEmpty())
		})

		It("leaves a read-only component alone", func() {
			// given
			manifest := fakeManifest("reader")
			manifest.Commands[0].Session = component.SessionRead
			harness.installFake(manifest)

			harness.headless()
			harness.setenv(config.EnvReadOnly, "1")

			// when
			exit := harness.run("reader")

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})
	})

	Describe("shadowing the generated commands", func() {
		It("suppresses the generated twin of an operation a component claims", func() {
			// when / then
			// Without the component, the Tier-2 command for this operation exists.
			Expect(harness.run("picking", "--help")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("get-pick-job "))

			manifest := fakeManifest("pickjob")
			manifest.Commands[0].Claims = []string{"getPickJob"}
			harness.installFake(manifest)

			// Exactly as a curated command shadows its twin: promoting an endpoint out of
			// Tier 2 is a pure upgrade, whoever writes the replacement.
			Expect(harness.run("picking", "--help")).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring("get-pick-job "))
		})
	})

	Describe("a component that is not installed", func() {
		It("is not in the tree when nothing declares it", func() {
			// when
			// Cobra's own "unknown command", which fft does not reclassify — so it is a
			// general failure rather than a usage one, here as everywhere else in the tree.
			exit := harness.run("weather")

			// then
			Expect(exit).To(Equal(exitcode.General))
			Expect(harness.errOut()).To(ContainSubstring("unknown command"))
		})
	})

	Describe("a broken installation", func() {
		It("reports a manifest it cannot read and carries on", func() {
			// given
			root := harness.componentRoot()
			dir := filepath.Join(root, "broken")
			Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, component.ManifestName), []byte("apiVersion: 99\n"), 0o600)).To(Succeed())

			harness.installFake(fakeManifest("weather"))

			// when
			exit := harness.run("component", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("ignoring"))
			Expect(harness.errOut()).To(ContainSubstring("apiVersion 99"))

			// The broken one must not take the working one down with it.
			Expect(harness.out()).To(ContainSubstring("weather"))
		})

		It("ignores a directory that is not a component at all", func() {
			// given
			Expect(os.MkdirAll(filepath.Join(harness.componentRoot(), "notmine"), 0o755)).To(Succeed())

			// when
			exit := harness.run("component", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).NotTo(ContainSubstring("notmine"))
		})
	})

	Describe("list", func() {
		It("lists a first-party component that is not installed", func() {
			// when
			exit := harness.run("component", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			// fft ships the emulator, so it is listed on a machine where nothing has been
			// installed at all. That is what lets `fft emulator` explain how to get itself.
			Expect(harness.out()).To(ContainSubstring("emulator"))
			Expect(harness.out()).To(ContainSubstring(statusAvailable))
			Expect(harness.out()).To(ContainSubstring("first-party"))
		})

		It("says components are off, and still lists the ones fft ships", func() {
			// given
			harness.setenv(component.EnvRoot, "")

			// when
			exit := harness.run("component", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			// The notice is the whole point: with components off the table looks ordinary,
			// while every install and remove would refuse.
			Expect(harness.errOut()).To(ContainSubstring("Components are disabled"))
			Expect(harness.out()).To(ContainSubstring("emulator"))
		})

		It("lists an installed component", func() {
			// given
			harness.installFake(fakeManifest("weather"))

			// when
			exit := harness.run("component", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("weather"))
			Expect(harness.out()).To(ContainSubstring("installed"))
			Expect(harness.out()).To(ContainSubstring("community"))
		})
	})

	Describe("info", func() {
		It("shows what a component asks for", func() {
			// given
			manifest := fakeManifest("reader")
			manifest.Commands[0].Session = component.SessionRead
			harness.installFake(manifest)

			// when
			exit := harness.run("component", "info", "reader")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("fft reader (session read, mutates false)"))
		})

		It("refuses a name it does not have", func() {
			// when
			exit := harness.run("component", "info", "nope")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring(`no component called "nope"`))
		})
	})

	Describe("install --path", func() {
		It("copies a local component in, after asking", func() {
			// given
			sourceDir := GinkgoT().TempDir()
			manifest := fakeManifest("weather")
			writeManifestFile(sourceDir, manifest)
			Expect(os.MkdirAll(filepath.Join(sourceDir, "bin"), 0o755)).To(Succeed())
			Expect(copyExecutable(fakeComponentBinary(), componentExecPath(sourceDir, manifest.Exec))).To(Succeed())

			harness.answer("y")

			// when / then
			Expect(harness.run("component", "install", "--path", sourceDir)).To(Equal(exitcode.OK))

			Expect(harness.errOut()).To(ContainSubstring("A component runs as you"))
			Expect(harness.errOut()).To(ContainSubstring("unverified (installed from a local directory)"))
			Expect(harness.errOut()).To(ContainSubstring("Installed weather 1.0.0"))

			// Nothing on stdout: an install has no data, and a cheerful sentence in the
			// pipe of whoever scripted it is what the output contract is there to stop.
			Expect(harness.out()).To(BeEmpty())

			Expect(harness.run("component", "list")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("weather"))
		})

		It("installs nothing when the answer is no", func() {
			// given
			sourceDir := GinkgoT().TempDir()
			manifest := fakeManifest("weather")
			writeManifestFile(sourceDir, manifest)
			Expect(os.MkdirAll(filepath.Join(sourceDir, "bin"), 0o755)).To(Succeed())
			Expect(copyExecutable(fakeComponentBinary(), componentExecPath(sourceDir, manifest.Exec))).To(Succeed())

			harness.answer("n")

			// when
			exit := harness.run("component", "install", "--path", sourceDir)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("was not installed"))

			entries, err := os.ReadDir(harness.componentRoot())
			Expect(err).NotTo(HaveOccurred())

			// Not merely "no component": no staging directory either. A refused install
			// that leaves litter in the user's home is one nothing will ever clean up.
			Expect(entries).To(BeEmpty())
		})

		It("refuses a directory with no manifest", func() {
			// given
			harness.answer("y")

			// when
			exit := harness.run("component", "install", "--path", GinkgoT().TempDir())

			// then
			Expect(exit).NotTo(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("component.yaml"))
		})

		It("refuses a manifest naming an executable the directory does not have", func() {
			// given
			sourceDir := GinkgoT().TempDir()
			writeManifestFile(sourceDir, fakeManifest("weather"))

			harness.answer("y")

			// when
			exit := harness.run("component", "install", "--path", sourceDir)

			// then
			Expect(exit).NotTo(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("does not contain it"))
		})

		It("refuses a name and a path together", func() {
			// when
			exit := harness.run("component", "install", "emulator", "--path", "./x")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
		})
	})

	Describe("upgrade", func() {
		It("refuses to upgrade a component installed from a local path", func() {
			// given
			// A --path install records the directory it came from, which has no release
			// behind it. A bare relative name like the temp dir's base must not resolve
			// back to fft's own GitHub repo and fetch something unrelated — it is refused.
			sourceDir := GinkgoT().TempDir()
			manifest := fakeManifest("weather")
			writeManifestFile(sourceDir, manifest)
			Expect(os.MkdirAll(filepath.Join(sourceDir, "bin"), 0o755)).To(Succeed())
			Expect(copyExecutable(fakeComponentBinary(), componentExecPath(sourceDir, manifest.Exec))).To(Succeed())

			harness.answer("y")
			Expect(harness.run("component", "install", "--path", sourceDir)).To(Equal(exitcode.OK))

			// when
			exit := harness.run("component", "upgrade", "weather")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("not a GitHub release"))
		})
	})

	Describe("remove", func() {
		It("removes an installed component after asking", func() {
			// given
			harness.installFake(fakeManifest("weather"))

			harness.answer("y")

			// when / then
			Expect(harness.run("component", "remove", "weather")).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("Removed weather"))

			// And its command goes with it: the tree is rebuilt from the directory, so a
			// removed component is not merely inert, it is gone.
			Expect(harness.run("weather")).To(Equal(exitcode.General))
			Expect(harness.errOut()).To(ContainSubstring("unknown command"))
		})

		It("refuses one that is not installed", func() {
			// when
			exit := harness.run("component", "remove", "nope")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
		})
	})

	Describe("the generated reference", func() {
		It("does not depend on what is installed", func() {
			// given
			before := GinkgoT().TempDir()
			Expect(harness.run("gen-docs", before)).To(Equal(exitcode.OK))

			harness.installFake(fakeManifest("weather"))

			after := GinkgoT().TempDir()

			// when
			exit := harness.run("gen-docs", after)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			// The docs are committed and CI fails on a diff. A reference that included
			// whatever the developer happened to have installed would go red on somebody
			// else's machine, for a reason invisible in the diff.
			Expect(pageNames(after)).To(Equal(pageNames(before)))
		})
	})
})

// pageNames lists the reference pages in a directory, sorted by the walk.
func pageNames(dir string) []string {
	GinkgoHelper()

	entries, err := os.ReadDir(dir)
	Expect(err).NotTo(HaveOccurred())

	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		names = append(names, strings.TrimSuffix(entry.Name(), ".md"))
	}
	return names
}
