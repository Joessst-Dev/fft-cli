package secrets_test

import (
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"github.com/zalando/go-keyring"

	"github.com/Joessst-Dev/fft-cli/internal/secrets"
	"github.com/Joessst-Dev/fft-cli/internal/testsupport"
)

var _ = Describe("Key", func() {
	It("namespaces a secret by project and kind", func() {
		// when
		key := secrets.Key("staging", secrets.KindRefreshToken)

		// then
		Expect(key).To(Equal("fft:staging:refreshToken"))
	})

	It("round-trips through ParseKey", func() {
		// when
		parts, ok := secrets.ParseKey(secrets.Key("staging", secrets.KindIDToken))

		// then
		Expect(ok).To(BeTrue())
		Expect(parts.Project).To(Equal("staging"))
		Expect(parts.Kind).To(Equal(secrets.KindIDToken))
	})

	DescribeTable("rejecting a key it did not produce",
		func(key string) {
			// when
			_, ok := secrets.ParseKey(key)

			// then
			Expect(ok).To(BeFalse())
		},
		Entry("without the fft prefix", "staging:password"),
		Entry("without a kind", "fft:staging"),
		Entry("with an empty project", "fft::password"),
		Entry("empty", ""),
	)
})

var _ = Describe("ValidateProjectName", func() {
	DescribeTable("accepts an ordinary name",
		func(name string) {
			// when
			err := secrets.ValidateProjectName(name)

			// then
			Expect(err).To(Succeed())
		},
		Entry("simple", "staging"),
		Entry("with a dash and dot", "acme-prod.eu"),
		Entry("with underscores", "acme_prod_1"),
		Entry("in another script", "склад-берлин"),
	)

	DescribeTable("rejects a name that would break the storage key",
		func(name string) {
			// when
			err := secrets.ValidateProjectName(name)

			// then
			Expect(err).To(HaveOccurred())
		},
		// A colon is Key's separator, so it would break the Key/ParseKey round-trip.
		Entry("with a colon", "a:b"),
		Entry("empty", ""),
		Entry("blank", "   "),
		Entry("with a control character", "acme\x00prod"),
		Entry("with a newline", "acme\nprod"),
		Entry("with a delete", "acme\x7fprod"),
		Entry("with a C1 control, which some terminals read as an escape", "acme\u009bprod"),
		Entry("with a right-to-left override", "acme\u202eprod"),
		Entry("with a bidi isolate", "acme\u2067prod"),
	)
})

// storeContract is the behaviour every implementation owes its callers. Running
// it against each of them is what stops the keychain and the file store from
// quietly disagreeing about what a missing secret looks like.
func storeContract(name string, newStore func() secrets.Store) {
	Describe(name, func() {
		var store secrets.Store

		BeforeEach(func() {
			store = newStore()
		})

		It("returns what it was given", func() {
			// given
			Expect(store.Set("fft:staging:password", "s3cret")).To(Succeed())

			// when
			secret, err := store.Get("fft:staging:password")

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(secret).To(Equal("s3cret"))
		})

		It("reports a key it holds nothing for as ErrNotFound", func() {
			// when
			_, err := store.Get("fft:staging:password")

			// then
			Expect(err).To(MatchError(secrets.ErrNotFound))
		})

		It("replaces a secret rather than appending to it", func() {
			// given
			Expect(store.Set("fft:staging:password", "old")).To(Succeed())

			// when
			setErr := store.Set("fft:staging:password", "new")

			// then
			Expect(setErr).To(Succeed())
			Expect(store.Get("fft:staging:password")).To(Equal("new"))
		})

		It("forgets a deleted secret", func() {
			// given
			Expect(store.Set("fft:staging:password", "s3cret")).To(Succeed())

			// when
			deleteErr := store.Delete("fft:staging:password")

			// then
			Expect(deleteErr).To(Succeed())
			_, err := store.Get("fft:staging:password")
			Expect(err).To(MatchError(secrets.ErrNotFound))
		})

		It("treats deleting a secret it never had as a no-op, not a failure", func() {
			// when
			deleteErr := store.Delete("fft:staging:password")

			// then
			Expect(deleteErr).To(Succeed())
		})

		It("says whether a key holds a secret, and counts an empty one as none", func() {
			// given
			Expect(secrets.Exists(store, "fft:staging:password")).To(BeFalse())
			Expect(store.Set("fft:staging:password", "s3cret")).To(Succeed())
			Expect(store.Set("fft:staging:idToken", "")).To(Succeed())

			// when / then
			Expect(secrets.Exists(store, "fft:staging:password")).To(BeTrue())
			Expect(secrets.Exists(store, "fft:staging:idToken")).To(BeFalse())
			Expect(secrets.Exists(store, "fft:prod:password")).To(BeFalse())
		})

		It("keeps one project's secrets separate from another's", func() {
			// given
			Expect(store.Set("fft:staging:password", "staging-secret")).To(Succeed())
			Expect(store.Set("fft:prod:password", "prod-secret")).To(Succeed())

			// when
			stagingSecret, stagingErr := store.Get("fft:staging:password")
			prodSecret, prodErr := store.Get("fft:prod:password")

			// then
			Expect(stagingErr).NotTo(HaveOccurred())
			Expect(stagingSecret).To(Equal("staging-secret"))
			Expect(prodErr).NotTo(HaveOccurred())
			Expect(prodSecret).To(Equal("prod-secret"))
		})
	})
}

var _ = Describe("the store implementations", func() {
	storeContract("MemStore", func() secrets.Store {
		return secrets.NewMem()
	})

	storeContract("the keychain store", func() secrets.Store {
		// zalando ships a mock keychain, which is the only way to exercise this on
		// a machine (or a CI runner) with no Secret Service.
		keyring.MockInit()
		return secrets.NewKeyring()
	})

	storeContract("the file store", func() secrets.Store {
		return secrets.NewFile(filepath.Join(GinkgoT().TempDir(), "fft", "credentials.json"))
	})
})

var _ = Describe("Exists", func() {
	It("asks a store that can answer without the secret, and never reads it", func() {
		// given
		store := &checkingStore{Store: secrets.NewMem(), exists: true}

		// when
		exists, err := secrets.Exists(store, "fft:staging:password")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(exists).To(BeTrue())
		Expect(store.reads).To(BeZero())
	})

	It("passes on a store's failure to answer", func() {
		// given
		store := &checkingStore{Store: secrets.NewMem(), err: secrets.ErrKeyringUnavailable}

		// when
		_, err := secrets.Exists(store, "fft:staging:password")

		// then
		Expect(err).To(MatchError(secrets.ErrKeyringUnavailable))
	})
})

// checkingStore is a Store that answers Exists itself, and counts the reads.
type checkingStore struct {
	secrets.Store
	exists bool
	err    error
	reads  int
}

func (s *checkingStore) Get(key string) (string, error) {
	s.reads++
	return s.Store.Get(key)
}

func (s *checkingStore) Exists(string) (bool, error) { return s.exists, s.err }

var _ = Describe("the file store", func() {
	var path string

	BeforeEach(func() {
		path = filepath.Join(GinkgoT().TempDir(), "fft", "credentials.json")
	})

	It("writes the credentials file with mode 0600 and its directory with 0700", func() {
		// when
		setErr := secrets.NewFile(path).Set("fft:staging:password", "s3cret")

		// then
		Expect(setErr).To(Succeed())
		testsupport.ExpectOwnerOnlyFile(path)
		testsupport.ExpectOwnerOnlyDir(filepath.Dir(path))
	})

	It("survives a new process reading what an old one wrote", func() {
		// given
		Expect(secrets.NewFile(path).Set("fft:staging:password", "s3cret")).To(Succeed())

		// when
		secret, err := secrets.NewFile(path).Get("fft:staging:password")

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(secret).To(Equal("s3cret"))
	})

	It("names itself 'file', which is what the CREDENTIAL column shows", func() {
		// when
		kind := secrets.NewFile(path).Kind()

		// then
		Expect(kind).To(Equal("file"))
	})
})

var _ = Describe("the environment store", func() {
	var env map[string]string

	store := func() secrets.Store {
		return secrets.NewEnv(func(name string) (string, bool) {
			value, ok := env[name]
			return value, ok
		})
	}

	BeforeEach(func() {
		env = map[string]string{
			"FFT_PASSWORD": "s3cret",
			"FFT_ID_TOKEN": "eyJhbGciOi...",
		}
	})

	It("reads the password from FFT_PASSWORD", func() {
		// when
		secret, err := store().Get(secrets.Key("env", secrets.KindPassword))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(secret).To(Equal("s3cret"))
	})

	It("reads the id token from FFT_ID_TOKEN", func() {
		// when
		secret, err := store().Get(secrets.Key("env", secrets.KindIDToken))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(secret).To(Equal("eyJhbGciOi..."))
	})

	It("ignores the project part of the key, because a CI job has exactly one project", func() {
		// when
		secret, err := store().Get(secrets.Key("anything-at-all", secrets.KindPassword))

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(secret).To(Equal("s3cret"))
	})

	It("reports an unset variable as ErrNotFound", func() {
		// when
		_, err := store().Get(secrets.Key("env", secrets.KindRefreshToken))

		// then
		Expect(err).To(MatchError(secrets.ErrNotFound))
	})

	It("counts a whitespace-only value as unset, as config.FromEnv does", func() {
		// given
		// FromEnv decides "no password, so token-only" from the trimmed value; if the
		// store disagreed, a token-only project would be signed in with a blank password.
		env["FFT_PASSWORD"] = "  \t"

		// when
		_, err := store().Get(secrets.Key("env", secrets.KindPassword))

		// then
		Expect(err).To(MatchError(secrets.ErrNotFound))
	})

	It("says which secrets the environment holds without handing them over", func() {
		// given
		checker, ok := store().(secrets.Checker)
		Expect(ok).To(BeTrue())

		// when / then
		Expect(checker.Exists(secrets.Key("env", secrets.KindPassword))).To(BeTrue())
		Expect(checker.Exists(secrets.Key("env", secrets.KindRefreshToken))).To(BeFalse())
	})

	It("refuses to be written to, because a CI runner has nowhere durable to put a token", func() {
		// when
		err := store().Set(secrets.Key("env", secrets.KindIDToken), "new")

		// then
		Expect(err).To(MatchError(secrets.ErrReadOnly))
	})

	It("names itself 'env', which is what the CREDENTIAL column shows", func() {
		// when
		kind := store().Kind()

		// then
		Expect(kind).To(Equal("env"))
	})
})

var _ = Describe("storing a project's secrets", func() {
	var store *secrets.MemStore

	BeforeEach(func() {
		store = secrets.NewMem()
	})

	It("gives every secret its own key, never one bundled blob", func() {
		// The Windows Credential Manager caps one credential at roughly 2.5 KB and
		// a Firebase id token alone is about 1 KB, so a blob holding them all would
		// silently fail to save there.

		// when
		for _, kind := range secrets.AllKinds() {
			Expect(store.Set(secrets.Key("staging", kind), "value-of-"+kind)).To(Succeed())
		}

		// then
		Expect(store.Snapshot()).To(HaveLen(len(secrets.AllKinds())))
		Expect(store.Snapshot()).To(HaveKey("fft:staging:password"))
		Expect(store.Snapshot()).To(HaveKey("fft:staging:refreshToken"))
		Expect(store.Snapshot()).To(HaveKey("fft:staging:idToken"))
		Expect(store.Snapshot()).To(HaveKey("fft:staging:idTokenExp"))
		Expect(store.Snapshot()).To(HaveKey("fft:staging:apiKey"))
	})

	Describe("DeleteAll", func() {
		BeforeEach(func() {
			for _, kind := range secrets.AllKinds() {
				Expect(store.Set(secrets.Key("staging", kind), "value")).To(Succeed())
			}
			Expect(store.Set(secrets.Key("prod", secrets.KindPassword), "other")).To(Succeed())
		})

		It("removes every one of the project's keys, leaving nothing in the keychain", func() {
			// when
			deleteAllErr := secrets.DeleteAll(store, "staging")

			// then
			Expect(deleteAllErr).To(Succeed())
			Expect(store.Snapshot()).To(HaveLen(1))
			Expect(store.Snapshot()).To(HaveKey("fft:prod:password"))
		})

		It("leaves another project's secrets alone", func() {
			// when
			deleteAllErr := secrets.DeleteAll(store, "staging")

			// then
			Expect(deleteAllErr).To(Succeed())
			Expect(store.Get("fft:prod:password")).To(Equal("other"))
		})

		It("succeeds on a project that has no secrets at all", func() {
			// when
			deleteAllErr := secrets.DeleteAll(store, "never-configured")

			// then
			Expect(deleteAllErr).To(Succeed())
		})
	})

	Describe("Has", func() {
		It("is true when a password is stored", func() {
			// given
			Expect(store.Set(secrets.Key("staging", secrets.KindPassword), "s3cret")).To(Succeed())

			// when
			has := secrets.Has(store, "staging")

			// then
			Expect(has).To(BeTrue())
		})

		It("is true when only an id token is stored, which is credential enough", func() {
			// given
			Expect(store.Set(secrets.Key("staging", secrets.KindIDToken), "eyJ...")).To(Succeed())

			// when
			has := secrets.Has(store, "staging")

			// then
			Expect(has).To(BeTrue())
		})

		It("is false when only a refresh token's expiry is stored", func() {
			// given
			Expect(store.Set(secrets.Key("staging", secrets.KindIDTokenExp), "123")).To(Succeed())

			// when
			has := secrets.Has(store, "staging")

			// then
			Expect(has).To(BeFalse())
		})

		It("is false when only the API key is stored, which is not a sign-in credential", func() {
			// given
			Expect(store.Set(secrets.Key("staging", secrets.KindAPIKey), "AIzaSy...")).To(Succeed())

			// when
			has := secrets.Has(store, "staging")

			// then
			Expect(has).To(BeFalse())
		})

		It("is false for a project with nothing stored", func() {
			// when
			has := secrets.Has(store, "staging")

			// then
			Expect(has).To(BeFalse())
		})
	})
})

var _ = Describe("LooksLikeCredential", func() {
	DescribeTable("recognises a name that holds a credential, however it is spelled",
		func(name string, want bool) {
			// when
			looksLike := secrets.LooksLikeCredential(name)

			// then
			Expect(looksLike).To(Equal(want))
		},
		Entry("a JSON key", "clientSecret", true),
		Entry("a camel-cased key", "firebaseWebApiKey", true),
		Entry("a flag", "firebase-api-key", true),
		Entry("a snake-cased name", "ID_TOKEN", true),
		Entry("a header", "Authorization", true),
		Entry("a password field", "newPassword", true),
		Entry("an ordinary field", "tenantFacilityId", false),
		Entry("a key that is not an API key", "keyboard", false),
	)
})
