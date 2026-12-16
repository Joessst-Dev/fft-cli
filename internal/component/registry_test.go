package component_test

import (
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/component"
)

var _ = Describe("the registry", func() {
	var root string

	BeforeEach(func() { root = GinkgoT().TempDir() })

	// install writes a component directory: the manifest, and an empty file where the
	// executable goes unless the spec asks for it to be missing.
	install := func(manifest component.Manifest, withBinary bool) {
		GinkgoHelper()

		dir := filepath.Join(root, manifest.Name)
		Expect(os.MkdirAll(dir, 0o755)).To(Succeed())

		data, err := yaml.Marshal(manifest)
		Expect(err).NotTo(HaveOccurred())
		Expect(os.WriteFile(filepath.Join(dir, component.ManifestName), data, 0o600)).To(Succeed())

		if !withBinary {
			return
		}
		exec := filepath.Join(dir, filepath.FromSlash(manifest.Exec))
		Expect(os.MkdirAll(filepath.Dir(exec), 0o755)).To(Succeed())
		Expect(os.WriteFile(exec, []byte("binary"), 0o755)).To(Succeed()) //nolint:gosec // a fake executable in a temp dir
	}

	manifest := func(name string) component.Manifest {
		return component.Manifest{
			APIVersion: component.APIVersion,
			Name:       name,
			Version:    "1.0.0",
			Kind:       component.KindCommand,
			Exec:       "bin/" + name,
			Commands:   []component.Command{{Name: name, Short: "s", Session: component.SessionNone}},
		}
	}

	// The specs about discovery pass an empty table, so that what they assert is what
	// was found on the disk and not what fft happens to ship. The specs about the
	// compiled-in table are further down, and pass their own.
	discovered := func(root string, options ...component.Option) *component.Registry {
		return component.Open(root, append([]component.Option{component.WithFirstParty(nil)}, options...)...)
	}

	Describe("discovery", func() {
		It("finds an installed component", func() {
			// given
			install(manifest("weather"), true)
			registry := component.Open(root)

			// when
			found, ok := registry.Lookup("weather")

			// then
			Expect(ok).To(BeTrue())
			Expect(found.Installed).To(BeTrue())
			Expect(found.FirstParty).To(BeFalse())
			Expect(found.ExecPath()).To(BeAnExistingFile())
		})

		It("reports a component whose binary is missing rather than pretending it works", func() {
			// given
			install(manifest("weather"), false)

			// when
			found, ok := component.Open(root).Lookup("weather")

			// then
			Expect(ok).To(BeTrue())
			Expect(found.Installed).To(BeFalse())
		})

		// A machine with no components is not an error condition, and creating the
		// directory to find it empty would put something in the user's home for a
		// feature they have not used.
		It("is empty, and fine, when the root does not exist", func() {
			// when
			registry := discovered(filepath.Join(root, "nope"))

			// then
			Expect(registry.All()).To(BeEmpty())
			Expect(registry.Problems()).To(BeEmpty())
		})

		It("discovers nothing when components are disabled", func() {
			// given
			install(manifest("weather"), true)

			// when
			registry := discovered("")

			// then
			Expect(registry.All()).To(BeEmpty())
			Expect(registry.Root()).To(BeEmpty())
		})

		It("ignores a directory that is not a component", func() {
			// given
			Expect(os.MkdirAll(filepath.Join(root, "somebody-elses"), 0o755)).To(Succeed())

			// when
			registry := discovered(root)

			// then
			Expect(registry.All()).To(BeEmpty())

			// Not a problem, either: a directory with no manifest is not a broken
			// component, it is not a component.
			Expect(registry.Problems()).To(BeEmpty())
		})

		It("records a manifest it cannot read, and carries on", func() {
			// given
			dir := filepath.Join(root, "broken")
			Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
			Expect(os.WriteFile(filepath.Join(dir, component.ManifestName), []byte("kind: ???\n"), 0o600)).To(Succeed())

			install(manifest("weather"), true)

			// when
			registry := discovered(root)

			// then
			Expect(registry.Problems()).To(HaveLen(1))
			// The broken one must not take the working one down with it.
			_, ok := registry.Lookup("weather")
			Expect(ok).To(BeTrue())
		})

		// The directory name is how a component is addressed for removal and upgrade,
		// so one that disagrees with its own manifest is ambiguous rather than merely
		// untidy.
		It("refuses a component installed under a name that is not its own", func() {
			// given
			weather := manifest("weather")
			weather.Name = "forecast"

			dir := filepath.Join(root, "weather")
			Expect(os.MkdirAll(dir, 0o755)).To(Succeed())
			data, err := yaml.Marshal(weather)
			Expect(err).NotTo(HaveOccurred())
			Expect(os.WriteFile(filepath.Join(dir, component.ManifestName), data, 0o600)).To(Succeed())

			// when
			registry := discovered(root)

			// then
			Expect(registry.Problems()).To(HaveLen(1))
			Expect(registry.Problems()[0].Err).To(MatchError(ContainSubstring("installed as")))
		})

		It("lists only installed transports", func() {
			// given
			transport := component.Manifest{
				APIVersion: component.APIVersion,
				Name:       "pubsub",
				Kind:       component.KindTransport,
				Exec:       "bin/pubsub",
				Targets:    []string{"GOOGLE_CLOUD_PUB_SUB"},
			}
			install(transport, true)
			install(manifest("weather"), true)

			// when
			registry := discovered(root)

			// then
			Expect(registry.Transports()).To(HaveLen(1))
			Expect(registry.Transports()[0].Delivers("GOOGLE_CLOUD_PUB_SUB")).To(BeTrue())
		})
	})

	Describe("a first-party component", func() {
		table := []component.Manifest{{
			APIVersion:  component.APIVersion,
			Name:        "emulator",
			Kind:        component.KindCommand,
			Exec:        "bin/fft-emulator",
			Description: "the compiled-in description",
			Commands: []component.Command{{
				Name: "emulator", Short: "Run a local emulator", Session: component.SessionNone,
			}},
		}}

		It("is registered whether or not it is installed", func() {
			// given
			registry := component.Open(root, component.WithFirstParty(table))

			// when
			found, ok := registry.Lookup("emulator")

			// then
			Expect(ok).To(BeTrue())
			Expect(found.FirstParty).To(BeTrue())
			Expect(found.Installed).To(BeFalse())

			// This is what lets `fft emulator` explain how to get itself rather than not
			// existing, and what keeps `fft --help` and the generated reference the same
			// on every machine.
			Expect(found.Commands).To(HaveLen(1))
		})

		// Disabled means "discover nothing from the disk", not "fft has no emulator".
		// `fft gen-docs` runs with the root disabled precisely so the reference does not
		// depend on what is installed — and the reference still has to document the
		// commands fft ships.
		It("survives components being disabled", func() {
			// given
			registry := component.Open("", component.WithFirstParty(table))

			// when
			found, ok := registry.Lookup("emulator")

			// then
			Expect(ok).To(BeTrue())
			Expect(found.Installed).To(BeFalse())
		})

		It("takes its version and binary from the installed copy", func() {
			// given
			installed := manifest("emulator")
			installed.Version = "9.9.9"
			install(installed, true)

			// when
			found, ok := component.Open(root, component.WithFirstParty(table)).Lookup("emulator")

			// then
			Expect(ok).To(BeTrue())
			Expect(found.Installed).To(BeTrue())
			Expect(found.Version).To(Equal("9.9.9"))
		})

		It("keeps the compiled-in command tree whatever the installed manifest says", func() {
			// given
			// An old, or a tampered-with, installed manifest: it declares a different
			// command, asking for a session the compiled-in table never granted.
			installed := manifest("emulator")
			installed.Description = "something else"
			installed.Commands = []component.Command{{
				Name: "emulator", Short: "s", Session: component.SessionWrite, Mutates: true,
			}}
			install(installed, true)

			// when
			found, ok := component.Open(root, component.WithFirstParty(table)).Lookup("emulator")

			// then
			Expect(ok).To(BeTrue())

			// fft ships this component, so what it may do is fft's answer and not the
			// disk's. An installed copy cannot widen its own session by shipping a
			// manifest that asks for more.
			Expect(found.Commands[0].Session).To(Equal(component.SessionNone))
			Expect(found.Commands[0].Mutates).To(BeFalse())
			Expect(found.Description).To(Equal("the compiled-in description"))
		})
	})
})

var _ = Describe("Root", func() {
	It("prefers FFT_COMPONENT_DIR", func() {
		// given
		// An already-absolute path, so Root's filepath.Abs is a no-op and returns it
		// unchanged — and absolute in the platform's own spelling, since a hardcoded
		// POSIX "/tmp/mine" becomes "C:\tmp\mine" under filepath.Abs on Windows.
		want := GinkgoT().TempDir()

		// when
		root, err := component.Root(lookup(map[string]string{component.EnvRoot: want}))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(root.Enabled).To(BeTrue())
		Expect(root.Path).To(Equal(want))
	})

	// Set-but-empty is a different answer from unset, and it is the one `fft gen-docs`
	// and the specs rely on: components off, deterministically.
	It("reports components disabled when it is set to nothing", func() {
		// when
		root, err := component.Root(lookup(map[string]string{component.EnvRoot: ""}))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(root.Enabled).To(BeFalse())
	})

	It("falls back to XDG_DATA_HOME", func() {
		// when
		root, err := component.Root(lookup(map[string]string{"XDG_DATA_HOME": "/data"}))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(root.Enabled).To(BeTrue())
		Expect(root.Path).To(Equal(filepath.Join("/data", "fft", "components")))
	})
})

// lookup builds an os.LookupEnv stand-in from a map.
func lookup(env map[string]string) func(string) (string, bool) {
	return func(name string) (string, bool) {
		value, ok := env[name]
		return value, ok
	}
}
