package config_test

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/testsupport"
)

var _ = Describe("Store", func() {
	var (
		dir   string
		path  string
		store *config.Store
	)

	BeforeEach(func() {
		dir = GinkgoT().TempDir()
		path = filepath.Join(dir, "fft", "config.yaml")
		store = config.NewStore(path)
	})

	sampleConfig := func() *config.Config {
		fftConfig := config.New()
		fftConfig.ActiveProject = "staging"
		fftConfig.Upsert(config.Project{
			Name:           "staging",
			BaseURL:        "https://acme.api.fulfillmenttools.com",
			FirebaseAPIKey: "AIzaSyExample",
			Email:          "bot@ocff-acme-staging.com",
			Username:       "bot",
			ProjectID:      "acme",
			Environment:    "staging",
		})
		return fftConfig
	}

	Describe("loading a config that does not exist yet", func() {
		It("returns the defaults rather than an error, because a first run has no config", func() {
			// when
			loaded, err := store.Load()

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Version).To(Equal(config.Version))
			Expect(loaded.Projects).To(BeEmpty())
			Expect(loaded.Settings.Output).To(Equal(config.OutputTable))
			Expect(loaded.Settings.UpdateCheck).To(BeTrue())
		})
	})

	Describe("saving", func() {
		BeforeEach(func() {
			Expect(store.Save(sampleConfig())).To(Succeed())
		})

		It("writes the file with mode 0600, so no other user can read the project's email", func() {
			// when / then
			testsupport.ExpectOwnerOnlyFile(path)
		})

		It("creates the parent directory with mode 0700", func() {
			// when / then
			testsupport.ExpectOwnerOnlyDir(filepath.Dir(path))
		})

		It("leaves no temporary file behind, having renamed it into place", func() {
			// when
			entries, err := os.ReadDir(filepath.Dir(path))

			// then
			Expect(err).NotTo(HaveOccurred())
			names := make([]string, 0, len(entries))
			for _, entry := range entries {
				names = append(names, entry.Name())
			}
			Expect(names).To(ConsistOf("config.yaml"))
		})

		It("replaces the previous file wholesale rather than truncating it in place", func() {
			// given
			// A shorter config must not leave a tail of the longer one behind.
			smaller := config.New()

			// when
			saveErr := store.Save(smaller)

			// then
			Expect(saveErr).NotTo(HaveOccurred())
			data, err := os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("staging"))
			var raw map[string]any
			Expect(yaml.Unmarshal(data, &raw)).To(Succeed())
		})

		It("keeps the previous config intact when the write cannot complete", func() {
			// given
			// Nothing may be created in the directory, so atomicfile's temporary file
			// cannot be either. The rename never happens, and the old file survives
			// untouched. Both halves are asserted: that the save failed, and that it
			// failed at the temporary file rather than somewhere that would have left
			// the target already truncated.
			testsupport.MakeUnwritableDir(filepath.Dir(path))

			// when
			err := store.Save(config.New())

			// then
			Expect(err).To(MatchError(fs.ErrPermission))
			Expect(err).To(MatchError(ContainSubstring("create a temporary file")))
			reloaded, err := config.NewStore(path).Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(reloaded.ActiveProject).To(Equal("staging"))
		})
	})

	Describe("the YAML round trip", func() {
		// This is the viper trap. Viper lower-cases every key it touches, so a
		// config persisted through it comes back as `activeproject` and `baseurl`
		// and a load-then-save cycle silently rewrites the user's file into keys
		// nothing reads. These specs prove fft persists with yaml.v3 instead.
		BeforeEach(func() {
			Expect(store.Save(sampleConfig())).To(Succeed())
		})

		It("writes camelCase keys, not the lower-cased ones viper would produce", func() {
			// when
			data, err := os.ReadFile(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).To(ContainSubstring("activeProject:"))
			Expect(string(data)).To(ContainSubstring("baseUrl:"))
			Expect(string(data)).To(ContainSubstring("updateCheck:"))
			Expect(string(data)).NotTo(ContainSubstring("activeproject:"))
			Expect(string(data)).NotTo(ContainSubstring("baseurl:"))
		})

		It("reads back every field it wrote, minus the API key it never persists", func() {
			// when
			loaded, err := store.Load()

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.ActiveProject).To(Equal("staging"))
			Expect(loaded.Projects).To(HaveLen(1))
			// FirebaseAPIKey is yaml:"-": it is a secret now, so it does not survive
			// the trip through the file. It comes back zero, not "AIzaSyExample".
			Expect(loaded.Projects[0]).To(Equal(config.Project{
				Name:        "staging",
				BaseURL:     "https://acme.api.fulfillmenttools.com",
				Email:       "bot@ocff-acme-staging.com",
				Username:    "bot",
				ProjectID:   "acme",
				Environment: "staging",
			}))
		})

		It("survives a load-and-save cycle without dropping the active project", func() {
			// given
			loaded, err := store.Load()
			Expect(err).NotTo(HaveOccurred())

			// when
			saveErr := store.Save(loaded)
			reloaded, err := store.Load()

			// then
			Expect(saveErr).To(Succeed())
			Expect(err).NotTo(HaveOccurred())
			Expect(reloaded.ActiveProject).To(Equal("staging"))
		})

		It("never writes a secret to the config file", func() {
			// when
			data, err := os.ReadFile(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("password"))
			Expect(string(data)).NotTo(ContainSubstring("Token"))
			// The API key is sensitive too: sampleConfig sets it, and it must not
			// reach the file — neither the yaml key nor the value.
			Expect(string(data)).NotTo(ContainSubstring("firebaseApiKey"))
			Expect(string(data)).NotTo(ContainSubstring("AIzaSyExample"))
		})

		// The read-only flag is a safety property, so it has to survive the trip to
		// disk and back — and it has to cost nothing when it is off, or every user's
		// config file would grow a `readOnly: false` line on their next `project use`.
		It("writes no readOnly key for a writable project", func() {
			// when
			data, err := os.ReadFile(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("readOnly"))
		})

		// Likewise for the credential-store setting: adding it must not make every
		// existing config file grow a `noKeyring: false` line on the next save.
		It("writes no noKeyring key for a machine that has a keychain", func() {
			// when
			data, err := os.ReadFile(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("noKeyring"))
		})

		It("writes no noHistory key while history is on", func() {
			// when
			data, err := os.ReadFile(path)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).NotTo(ContainSubstring("noHistory"))
		})

		It("round-trips the history setting", func() {
			// given
			fftConfig := sampleConfig()
			fftConfig.Settings.NoHistory = true

			// when
			saveErr := store.Save(fftConfig)

			// then
			Expect(saveErr).NotTo(HaveOccurred())
			data, err := os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).To(ContainSubstring("noHistory: true"))
			reloaded, err := store.Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(reloaded.Settings.NoHistory).To(BeTrue())
		})

		It("round-trips the credential-store setting", func() {
			// given
			fftConfig := sampleConfig()
			fftConfig.Settings.NoKeyring = true

			// when
			saveErr := store.Save(fftConfig)
			reloaded, err := store.Load()

			// then
			Expect(saveErr).To(Succeed())
			Expect(err).NotTo(HaveOccurred())
			Expect(reloaded.Settings.NoKeyring).To(BeTrue())
		})

		It("round-trips a read-only project", func() {
			// given
			fftConfig := sampleConfig()
			fftConfig.Projects[0].ReadOnly = true

			// when
			saveErr := store.Save(fftConfig)

			// then
			Expect(saveErr).NotTo(HaveOccurred())
			data, err := os.ReadFile(path)
			Expect(err).NotTo(HaveOccurred())
			Expect(string(data)).To(ContainSubstring("readOnly: true"))
			reloaded, err := store.Load()
			Expect(err).NotTo(HaveOccurred())
			Expect(reloaded.Projects[0].ReadOnly).To(BeTrue())
		})

		It("loads a config written before the feature existed as writable", func() {
			// when
			loaded, err := store.Load()

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Projects[0].ReadOnly).To(BeFalse())
		})
	})

	Describe("loading a corrupt config", func() {
		It("fails with exit code 3 and a hint about how to recover", func() {
			// given
			Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
			Expect(os.WriteFile(path, []byte("projects: [oops"), 0o600)).To(Succeed())

			// when
			_, err := store.Load()

			// then
			Expect(err).To(HaveOccurred())
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Config))
			var configErr *config.Error
			Expect(errors.As(err, &configErr)).To(BeTrue())
			Expect(configErr.Hint()).To(ContainSubstring("fft project add"))
		})
	})

	Describe("loading a config from a newer fft", func() {
		It("refuses rather than misreading it", func() {
			// given
			Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
			Expect(os.WriteFile(path, []byte("version: 99\n"), 0o600)).To(Succeed())

			// when
			_, err := store.Load()

			// then
			Expect(err).To(MatchError(ContainSubstring("newer fft")))
			Expect(exitcode.FromError(err)).To(Equal(exitcode.Config))
		})
	})

	Describe("loading a pre-v2 config that stored the API key in cleartext", func() {
		// The cleartext firebaseApiKey lands in the legacy field, not the live one:
		// the startup migration reads it from there, moves it to the secret store and
		// clears it. The live FirebaseAPIKey stays zero until something hydrates it.
		It("reads the key into the legacy field, ready for migration", func() {
			// given
			Expect(os.MkdirAll(filepath.Dir(path), 0o700)).To(Succeed())
			Expect(os.WriteFile(path, []byte(`version: 1
projects:
    - name: legacy
      baseUrl: https://legacy.api.fulfillmenttools.com
      firebaseApiKey: AIzaSyLegacy
`), 0o600)).To(Succeed())

			// when
			loaded, err := store.Load()

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(loaded.Projects[0].LegacyFirebaseAPIKey).To(Equal("AIzaSyLegacy"))
			Expect(loaded.Projects[0].FirebaseAPIKey).To(BeEmpty())
		})
	})
})

var _ = Describe("Config", func() {
	var fftConfig *config.Config

	BeforeEach(func() {
		fftConfig = config.New()
		fftConfig.Upsert(config.Project{Name: "staging", BaseURL: "https://a.example.com"})
		fftConfig.Upsert(config.Project{Name: "prod", BaseURL: "https://b.example.com"})
		fftConfig.ActiveProject = "staging"
	})

	Describe("Upsert", func() {
		It("replaces a project of the same name rather than adding a duplicate", func() {
			// when
			fftConfig.Upsert(config.Project{Name: "staging", BaseURL: "https://changed.example.com"})

			// then
			Expect(fftConfig.Projects).To(HaveLen(2))
			project, ok := fftConfig.Find("staging")
			Expect(ok).To(BeTrue())
			Expect(project.BaseURL).To(Equal("https://changed.example.com"))
		})
	})

	Describe("Remove", func() {
		It("clears the active selection when the active project is the one removed", func() {
			// when
			removed := fftConfig.Remove("staging")

			// then
			Expect(removed).To(BeTrue())
			Expect(fftConfig.ActiveProject).To(BeEmpty())
			Expect(fftConfig.Projects).To(HaveLen(1))
		})

		It("leaves the active selection alone when another project is removed", func() {
			// when
			removed := fftConfig.Remove("prod")

			// then
			Expect(removed).To(BeTrue())
			Expect(fftConfig.ActiveProject).To(Equal("staging"))
		})

		It("reports that a project it does not know about was not removed", func() {
			// when
			removed := fftConfig.Remove("nope")

			// then
			Expect(removed).To(BeFalse())
		})
	})

	Describe("Resolve", func() {
		When("a project is named explicitly", func() {
			It("returns it, in preference to the active one", func() {
				// when
				project, err := fftConfig.Resolve("prod")

				// then
				Expect(err).NotTo(HaveOccurred())
				Expect(project.Name).To(Equal("prod"))
			})
		})

		When("no project is named", func() {
			It("falls back to the active project", func() {
				// when
				project, err := fftConfig.Resolve("")

				// then
				Expect(err).NotTo(HaveOccurred())
				Expect(project.Name).To(Equal("staging"))
			})
		})

		When("the named project is not configured", func() {
			It("exits 3 and lists the projects that do exist", func() {
				// when
				_, err := fftConfig.Resolve("nope")

				// then
				Expect(err).To(MatchError(config.ErrProjectNotFound))
				Expect(exitcode.FromError(err)).To(Equal(exitcode.Config))
				var configErr *config.Error
				Expect(errors.As(err, &configErr)).To(BeTrue())
				Expect(configErr.Hint()).To(ContainSubstring("staging"))
				Expect(configErr.Hint()).To(ContainSubstring("prod"))
			})
		})

		When("there is no active project and none was named", func() {
			It("exits 3 and tells the user to run 'fft project add'", func() {
				// given
				fftConfig.ActiveProject = ""

				// when
				_, err := fftConfig.Resolve("")

				// then
				Expect(err).To(MatchError(config.ErrNoActiveProject))
				Expect(exitcode.FromError(err)).To(Equal(exitcode.Config))
				var configErr *config.Error
				Expect(errors.As(err, &configErr)).To(BeTrue())
				Expect(configErr.Hint()).To(ContainSubstring("fft project add"))
			})
		})
	})
})

var _ = Describe("CandidateEmail", func() {
	DescribeTable("building the synthetic fulfillmenttools address",
		func(username, projectID, environment, want string) {
			// when
			email := config.CandidateEmail(username, projectID, environment)

			// then
			Expect(email).To(Equal(want))
		},
		Entry("joins the three parts in the documented shape",
			"bot", "acme", "staging", "bot@ocff-acme-staging.com"),
		Entry("passes a value that is already an email through untouched",
			"someone@acme.com", "acme", "staging", "someone@acme.com"),
		Entry("returns nothing rather than a plausible wrong answer when the project id is missing",
			"bot", "", "staging", ""),
		Entry("returns nothing rather than a plausible wrong answer when the environment is missing",
			"bot", "acme", "", ""),
		Entry("returns nothing when there is no username",
			"", "acme", "staging", ""),
	)
})
