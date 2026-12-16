package component_test

import (
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/component"
	"github.com/Joessst-Dev/fft-cli/internal/config"
)

var _ = Describe("the environment a component is given", func() {
	// The caller's environment: a developer with a full headless session exported in
	// their shell, plus the ordinary machine variables.
	caller := []string{
		"PATH=/usr/bin",
		"HOME=/home/dev",
		"PUBSUB_EMULATOR_HOST=localhost:8085",
		config.EnvBaseURL + "=https://real.tenant",
		config.EnvPassword + "=the-real-password",
		config.EnvFirebaseAPIKey + "=AIzaSyREAL",
		config.EnvIDToken + "=a-real-token",
		config.EnvReadOnly + "=",
	}

	session := &component.SessionInfo{
		BaseURL:   "https://tenant.example",
		Email:     "dev@example.com",
		Token:     "minted-token",
		Tenant:    "acme-tenant",
		ProjectID: "ocff-acme-dev",
	}

	// env renders what Environ produced into a map, so a spec can ask about one name.
	env := func(target component.Component, command component.Command, options component.EnvOptions) map[string]string {
		GinkgoHelper()

		out, err := component.Environ(caller, target, command, options)
		Expect(err).NotTo(HaveOccurred())

		got := map[string]string{}
		for _, entry := range out {
			name, value, _ := strings.Cut(entry, "=")
			got[name] = value
		}
		return got
	}

	// valueOf is the value Environ gave one name, the last one when it gave several.
	valueOf := func(entries []string, name string) string {
		found := ""
		for _, entry := range entries {
			if key, value, _ := strings.Cut(entry, "="); key == name {
				found = value
			}
		}
		return found
	}

	weather := component.Component{Manifest: component.Manifest{Name: "weather"}}

	Describe("session: none", func() {
		command := component.Command{Name: "weather", Session: component.SessionNone}

		It("passes on nothing from the FFT_ namespace but what it builds itself", func() {
			// when
			got := env(weather, command, component.EnvOptions{Root: "/root", Version: "1.2.3"})

			// then
			// The whole boundary in four assertions: the caller's own session does not
			// leak, in any of the forms it can take.
			Expect(got).NotTo(HaveKey(config.EnvPassword))
			Expect(got).NotTo(HaveKey(config.EnvIDToken))
			Expect(got).NotTo(HaveKey(config.EnvFirebaseAPIKey))
			Expect(got).NotTo(HaveKey(config.EnvBaseURL))
		})

		It("strips the FFT_ namespace whatever its case", func() {
			// when
			// Windows environment lookups are case-insensitive, so a lowercase
			// fft_password left behind by a case-sensitive strip is one a child reads as
			// FFT_PASSWORD. The strip must not depend on the case a variable was written in.
			got, err := component.Environ(
				[]string{"fft_password=leaked", "Fft_Id_Token=leaked", "PATH=/usr/bin"},
				weather, command, component.EnvOptions{},
			)

			// then
			Expect(err).NotTo(HaveOccurred())
			// No entry carries the leaked value, whatever case its name was written in —
			// while PATH and fft's own FFT_COMPONENT_* additions are untouched.
			for _, entry := range got {
				Expect(entry).NotTo(ContainSubstring("=leaked"), "a mixed-case FFT_ variable survived: %s", entry)
			}
			Expect(got).To(ContainElement("PATH=/usr/bin"))
		})

		It("keeps everything outside the FFT_ namespace", func() {
			// when
			got := env(weather, command, component.EnvOptions{})

			// then
			// PATH and HOME belong to the machine, not to fft. So does the variable a
			// Pub/Sub client reads: stripping those would leave a component unable to find
			// anything at all.
			Expect(got).To(HaveKeyWithValue("PATH", "/usr/bin"))
			Expect(got).To(HaveKeyWithValue("HOME", "/home/dev"))
			Expect(got).To(HaveKeyWithValue("PUBSUB_EMULATOR_HOST", "localhost:8085"))
		})

		It("says which contract and which component this is", func() {
			// when
			got := env(weather, command, component.EnvOptions{Root: "/root", Version: "1.2.3"})

			// then
			Expect(got).To(HaveKeyWithValue(component.EnvAPI, "1"))
			Expect(got).To(HaveKeyWithValue(component.EnvName, "weather"))
			Expect(got).To(HaveKeyWithValue(component.EnvVersion, "1.2.3"))
			Expect(got).To(HaveKeyWithValue(component.EnvRoot, "/root"))
		})

		It("forwards the caller's output preferences", func() {
			// when
			got := env(weather, command, component.EnvOptions{
				Output: "json", NoColor: true, Timeout: 45 * time.Second,
			})

			// then
			Expect(got).To(HaveKeyWithValue("FFT_OUTPUT", "json"))
			Expect(got).To(HaveKeyWithValue("FFT_NO_COLOR", "1"))
			Expect(got).To(HaveKeyWithValue("FFT_TIMEOUT", "45s"))
		})
	})

	Describe("session: read", func() {
		command := component.Command{Name: "weather", Session: component.SessionRead}

		It("hands over a token, and a placeholder where the API key would be", func() {
			// when
			got := env(weather, command, component.EnvOptions{Session: session})

			// then
			Expect(got).To(HaveKeyWithValue(config.EnvBaseURL, "https://tenant.example"))
			Expect(got).To(HaveKeyWithValue(config.EnvIDToken, "minted-token"))
			Expect(got).To(HaveKeyWithValue(config.EnvEmail, "dev@example.com"))

			// The key that mints fresh tokens is never handed over — not the caller's, and
			// not any other. What is there is enough for config.FromEnv to synthesize a
			// project and nothing more.
			Expect(got[config.EnvFirebaseAPIKey]).NotTo(Equal("AIzaSyREAL"))
			Expect(got[config.EnvFirebaseAPIKey]).NotTo(BeEmpty())
		})

		It("forces read-only", func() {
			// when
			got := env(weather, command, component.EnvOptions{Session: session})

			// then
			Expect(got).To(HaveKeyWithValue(config.EnvReadOnly, "1"))
		})

		It("refuses to run without a resolved session", func() {
			// when
			_, err := component.Environ(caller, weather, command, component.EnvOptions{})

			// then
			Expect(err).To(MatchError(ContainSubstring("needs a read session")))
		})
	})

	Describe("session: write", func() {
		command := component.Command{Name: "weather", Session: component.SessionWrite, Mutates: true}

		It("does not force read-only", func() {
			// when
			got := env(weather, command, component.EnvOptions{Session: session})

			// then
			Expect(got).To(HaveKeyWithValue(config.EnvIDToken, "minted-token"))
			Expect(got).NotTo(HaveKey(config.EnvReadOnly))
		})

		It("propagates the caller's own read-only state", func() {
			// given
			readOnly := *session
			readOnly.ReadOnly = true

			// when
			// The gate has already refused a mutating command by the time this is built.
			// This is the belt to its braces: a component holding a write session under a
			// read-only project still refuses its own writes.
			got := env(weather, command, component.EnvOptions{Session: &readOnly})

			// then
			Expect(got).To(HaveKeyWithValue(config.EnvReadOnly, "1"))
		})
	})

	Describe("the variables a manifest declares", func() {
		command := component.Command{Name: "weather", Session: component.SessionNone}
		declared := component.Component{Manifest: component.Manifest{
			Name: "weather",
			Env:  []string{"WEATHER_API_HOST"},
		}}

		It("sets a declared variable from the host's configuration", func() {
			// when
			got := env(declared, command, component.EnvOptions{
				Extra: map[string]string{"WEATHER_API_HOST": "localhost:9000"},
			})

			// then
			Expect(got).To(HaveKeyWithValue("WEATHER_API_HOST", "localhost:9000"))
		})

		It("forwards FFT_BASE_URL when the manifest asks for it", func() {
			// given
			asks := component.Component{Manifest: component.Manifest{
				Name: "emulator",
				Env:  []string{config.EnvBaseURL},
			}}

			// when
			// The one FFT_ variable a component may ask for, and the reason it can: the
			// emulator's emit command talks to a running emulator at the address the
			// emulator's own recipe exported. It says where, never who.
			got := env(asks, command, component.EnvOptions{})

			// then
			Expect(got).To(HaveKeyWithValue(config.EnvBaseURL, "https://real.tenant"))

			// Asking for it does not smuggle the rest of the session along with it.
			Expect(got).NotTo(HaveKey(config.EnvIDToken))
			Expect(got).NotTo(HaveKey(config.EnvPassword))
			Expect(got).NotTo(HaveKey(config.EnvFirebaseAPIKey))
		})

		It("does not forward FFT_BASE_URL to a component that did not ask", func() {
			// when
			got := env(declared, command, component.EnvOptions{})

			// then
			Expect(got).NotTo(HaveKey(config.EnvBaseURL))
		})

		It("strips userinfo from a forwarded FFT_BASE_URL", func() {
			// given
			// The base URL is allowed through because it says where, never who. A URL can
			// carry credentials in its userinfo, though, and forwarding those verbatim would
			// hand a session:none component exactly the who the boundary refuses.
			asks := component.Component{Manifest: component.Manifest{
				Name: "emulator",
				Env:  []string{config.EnvBaseURL},
			}}

			// when
			out, err := component.Environ(
				[]string{config.EnvBaseURL + "=http://user:secret@localhost:8080"},
				asks, command, component.EnvOptions{},
			)

			// then
			Expect(err).NotTo(HaveOccurred())
			Expect(valueOf(out, config.EnvBaseURL)).To(Equal("http://localhost:8080"))
			Expect(valueOf(out, config.EnvBaseURL)).NotTo(ContainSubstring("secret"))
		})

		It("ignores configuration the manifest did not declare", func() {
			// when
			// What a component consumes stays something it declared and `fft component
			// info` can print, rather than whatever the host felt like pushing at it.
			got := env(declared, command, component.EnvOptions{
				Extra: map[string]string{"SOMETHING_ELSE": "surprise"},
			})

			// then
			Expect(got).NotTo(HaveKey("SOMETHING_ELSE"))
		})
	})
})

var _ = Describe("an environment without fft's variables", func() {
	It("drops every FFT_ variable, whatever its case, and keeps the rest in order", func() {
		// when
		got := component.WithoutFFT([]string{
			"PATH=/usr/bin",
			config.EnvPassword + "=the-real-password",
			"fft_api_key=AIzaSyREAL",
			"Fft_Id_Token=a-real-token",
			"HOME=/home/dev",
			"NOT_FFT_X=kept",
			"=C:=C:\\",
		})

		// then
		Expect(got).To(Equal([]string{"PATH=/usr/bin", "HOME=/home/dev", "NOT_FFT_X=kept", "=C:=C:\\"}))
	})

	It("is empty rather than nil, which a process would read as everything", func() {
		// when
		got := component.WithoutFFT([]string{config.EnvPassword + "=x"})

		// then
		Expect(got).NotTo(BeNil())
		Expect(got).To(BeEmpty())
	})
})
