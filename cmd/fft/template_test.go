package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/config"
	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
	"github.com/Joessst-Dev/fft-cli/internal/template"
)

var _ = Describe("fft template", func() {
	var harness *cli
	var dataDir string

	// body is a request body with everything the specs below need to pick at: a
	// nested object, an array, a string that looks like nothing else, and a
	// version that saving has to drop.
	const body = `{
  "version": 3,
  "order": {
    "tenantOrderId": "A-1",
    "consumer": {"email": "old@example.de"},
    "items": [{"quantity": 9, "id": 9007199254740993}]
  }
}`

	// save writes the sample body as a template, from stdin, the way a script
	// would.
	// The buffer is reset first: a save that is refused before it reads stdin
	// leaves the body sitting there, and two bodies in one buffer is not JSON.
	save := func(args ...string) int {
		harness.stdin.Reset()
		harness.stdin.WriteString(body)
		return harness.run(append([]string{"template", "save"}, args...)...)
	}

	BeforeEach(func() {
		harness = newCLI()

		// Both scopes have to be somewhere this spec owns. XDG_DATA_HOME is
		// already hermetic; the project scope resolves from the working
		// directory, which under `go test` is the source tree.
		dataDir = GinkgoT().TempDir()
		harness.setenv("XDG_DATA_HOME", dataDir)
		GinkgoT().Chdir(GinkgoT().TempDir())
	})

	userPath := func(name string) string {
		return filepath.Join(dataDir, "fft", "templates", name+".json")
	}

	Describe("save", func() {
		It("writes the body and prints where it landed", func() {
			// when
			exit := save("rush", "--file", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(userPath("rush")))
			Expect(userPath("rush")).To(BeAnExistingFile())
		})

		It("drops a top-level version and says so, because replaying one is a 409", func() {
			// when / then
			Expect(save("rush", "--file", "-")).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring(`Dropped the top-level "version"`))
			Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring(`"version"`))
		})

		It("keeps the user's own templates owner-only", func() {
			// given
			if runtime.GOOS == "windows" {
				Skip("Windows does not carry Unix file modes")
			}

			// when
			exit := save("rush", "--file", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			info, err := os.Stat(userPath("rush"))
			Expect(err).NotTo(HaveOccurred())
			Expect(info.Mode().Perm()).To(Equal(os.FileMode(0o600)))
		})

		It("warns that a project template is going to be committed", func() {
			// when
			exit := save("rush", "--local", "--file", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("meant to be committed"))
			Expect(harness.errOut()).To(ContainSubstring("consumer emails"))
		})

		It("refuses without a terminal to confirm a credential-shaped field bound for the project scope", func() {
			// given
			harness.stdin.Reset()
			harness.stdin.WriteString(`{"clientSecret":"shh","facility":"BER-01"}`)

			// when
			exit := harness.run("template", "save", "creds", "--local", "--file", "-")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(userPath("creds")).NotTo(BeAnExistingFile())
			Expect(filepath.Join(".fft", "templates", "creds.json")).NotTo(BeAnExistingFile())
		})

		It("writes a credential-shaped field to the project scope with --yes", func() {
			// given
			harness.stdin.Reset()
			harness.stdin.WriteString(`{"clientSecret":"shh","facility":"BER-01"}`)

			// when
			exit := harness.run("template", "save", "creds", "--local", "--file", "-", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(filepath.Join(".fft", "templates", "creds.json")).To(BeAnExistingFile())
		})

		It("does not scan a template bound for the user's own scope", func() {
			// given
			harness.stdin.Reset()
			harness.stdin.WriteString(`{"clientSecret":"shh"}`)

			// when
			exit := harness.run("template", "save", "creds", "--file", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(userPath("creds")).To(BeAnExistingFile())
		})

		It("records the active project so a later render can compare", func() {
			// given
			harness.readOnlyProject(false)

			// when / then
			// The save is the subject; its exit is checked before the show that
			// reads what it recorded.
			Expect(save("rush", "--file", "-")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"project": "prod"`))
		})

		It("seeds from an operation's example with --from", func() {
			// when / then
			// The save is the subject; its exit is checked before the show that
			// reads what it recorded.
			Expect(harness.run("template", "save", "fac", "--from", "addFacility")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "show", "fac", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"operationId": "addFacility"`))
		})

		It("carries the operationId through show's round trip too", func() {
			// when / then
			// The round trip is the subject: each save and show is checked before the
			// next one reads what it left.
			Expect(harness.run("template", "save", "fac", "--from", "addFacility")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "show", "fac", "-o", "json")).To(Equal(exitcode.OK))
			shown := harness.out()

			harness.stdin.WriteString(shown)
			Expect(harness.run("template", "save", "copy", "--file", "-")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "show", "copy", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"operationId": "addFacility"`))
		})

		Describe("--operation", func() {
			It("records the operation a body from a file is for", func() {
				// when / then
				// The save is the subject; its exit is checked before the show that
				// reads what it recorded.
				Expect(save("rush", "--operation", "addOrder", "--file", "-")).To(Equal(exitcode.OK), harness.errOut())
				Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
				Expect(harness.out()).To(ContainSubstring(`"operationId": "addOrder"`))
				Expect(harness.out()).To(ContainSubstring(`"tenantOrderId": "A-1"`))
			})

			It("wins over the operation a body piped from show carried", func() {
				// given
				Expect(harness.run("template", "save", "fac", "--from", "addFacility")).To(Equal(exitcode.OK))
				Expect(harness.run("template", "show", "fac", "-o", "json")).To(Equal(exitcode.OK))
				shown := harness.out()
				harness.stdin.WriteString(shown)

				// when / then
				// The save with --operation is the subject; its exit is checked before the
				// show that reads what it recorded.
				Expect(harness.run("template", "save", "copy", "--operation", "addOrder", "--file", "-")).
					To(Equal(exitcode.OK), harness.errOut())
				Expect(harness.run("template", "show", "copy", "-o", "json")).To(Equal(exitcode.OK))
				Expect(harness.out()).To(ContainSubstring(`"operationId": "addOrder"`))
			})

			It("refuses an operation this fft does not know, naming the likely one and writing nothing", func() {
				// when
				exit := save("rush", "--operation", "addOrdr", "--file", "-")

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring(`there is no operation "addOrdr"`))
				Expect(harness.errOut()).To(ContainSubstring("addOrder"))
				Expect(userPath("rush")).NotTo(BeAnExistingFile())
				Expect(harness.stdin.String()).To(Equal(body), "a refused save must not consume stdin")
			})

			It("refuses an operation that takes no body, writing nothing", func() {
				// when
				exit := save("rush", "--operation", "getFacility", "--file", "-")

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring("getFacility takes no request body"))
				Expect(userPath("rush")).NotTo(BeAnExistingFile())
			})

			It("cannot be given with --from, which names the operation already", func() {
				// when
				exit := harness.run("template", "save", "fac", "--from", "addFacility", "--operation", "addOrder")

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring("[from operation]"))
				Expect(userPath("fac")).NotTo(BeAnExistingFile())
			})

			It("still asks before a credential-shaped field goes to the project scope", func() {
				// given
				harness.stdin.Reset()
				harness.stdin.WriteString(`{"clientSecret":"shh","facility":"BER-01"}`)

				// when
				exit := harness.run("template", "save", "creds", "--local", "--operation", "addOrder", "--file", "-")

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring("--yes"))
				Expect(filepath.Join(".fft", "templates", "creds.json")).NotTo(BeAnExistingFile())
			})
		})

		It("refuses a body it was never given", func() {
			// when
			exit := harness.run("template", "save", "rush")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("--file, --data or --from"))
		})

		It("refuses a name that could escape the directory, writing nothing", func() {
			// when / then
			for _, name := range []string{"../evil", "a/b", ".hidden"} {
				Expect(save(name, "--file", "-")).To(Equal(exitcode.Usage), "expected %q to be refused", name)
			}
			Expect(filepath.Join(dataDir, "fft", "templates")).NotTo(BeADirectory())
		})

		It("refuses to replace an existing template without --force", func() {
			// given
			Expect(save("rush", "--file", "-")).To(Equal(exitcode.OK))

			// when / then
			Expect(save("rush", "--file", "-")).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("--force"))
			Expect(save("rush", "--file", "-", "--force")).To(Equal(exitcode.OK))
		})

		It("refuses a parameter name that would be indistinguishable from a path", func() {
			// when
			exit := save("rush", "--file", "-", "--param", "a.b=order.items.0.quantity")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("path and not a name"))
		})

		It("says when a project template of the same name hides the one it saved, on stderr and in its document", func() {
			// given
			Expect(save("rush", "--local", "--file", "-")).To(Equal(exitcode.OK))
			project := filepath.Join(".", ".fft", "templates", "rush.json")
			Expect(project).To(BeAnExistingFile())

			// when
			exit := save("rush", "--file", "-", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("but the project template"))
			Expect(harness.errOut()).To(ContainSubstring("render and show use that one"))
			Expect(harness.errOut()).NotTo(ContainSubstring("Render it with"))

			var view map[string]string
			Expect(json.Unmarshal([]byte(harness.out()), &view)).To(Succeed())
			Expect(view["path"]).To(Equal(userPath("rush")))
			Expect(view["shadowedBy"]).To(HaveSuffix(filepath.Join(".fft", "templates", "rush.json")))
		})

		It("names no shadow when nothing hides the template", func() {
			// when
			exit := save("rush", "--file", "-", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).NotTo(ContainSubstring("shadowedBy"))
			Expect(harness.errOut()).To(ContainSubstring("Render it with 'fft template render rush'"))
		})

		It("refuses a name that starts with a dash, which only works after --", func() {
			// when
			exit := save("--file", "-", "--", "-rush")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring(`a template name cannot start with a dash, and "-rush" does`))
			Expect(userPath("-rush")).NotTo(BeAnExistingFile())
		})

		It("refuses a parameter name --set would cut short, carried in from a shown template", func() {
			// given
			harness.stdin.WriteString(`{"schemaVersion":1,"body":{"status":"OPEN"},"params":{"a=b":{"path":"order.id"}}}`)

			// when
			exit := harness.run("template", "save", "copy", "--file", "-")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring(`parameter "a=b" cannot contain "="`))
			Expect(userPath("copy")).NotTo(BeAnExistingFile())
		})

		It("refuses a parameter name the body uses at the top level for somewhere else", func() {
			// when
			exit := save("rush", "--file", "-", "--param", "order=order.items.0.quantity")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("two different places"))
		})

		It("allows a parameter named after the top-level field it points at", func() {
			// when
			// --require version=version would be the obvious thing to type, and it
			// is not ambiguous: both readings of --set version= land in one place.
			exit := save("rush", "--file", "-", "--param", "order=order")

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})

		It("refuses an unusable path at save time rather than at every future render", func() {
			// when
			exit := save("rush", "--file", "-", "--param", "qty=order..quantity")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
		})

		// The name-clash check reads the body's top-level keys, and the version is
		// dropped on the way in — so it is not a top-level key of the template that
		// gets written, and a parameter named for it is not ambiguous with anything.
		It("takes a parameter named for the version it drops, since that field is gone by then", func() {
			// when / then
			// The save takes the parameter; its exit is checked before the render
			// that fills it.
			Expect(save("rush", "--file", "-", "--param", "version=order.items.0.quantity")).
				To(Equal(exitcode.OK))
			Expect(harness.run("template", "render", "rush", "--set", "version=5")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"quantity": 5`))
			Expect(harness.out()).NotTo(ContainSubstring(`"version"`))
		})
	})

	Describe("list", func() {
		It("says so on stderr and leaves stdout empty when there is nothing", func() {
			// when
			exit := harness.run("template", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("No templates found."))
		})

		It("prints [] under -o json, so `| jq length` answers 0", func() {
			// when
			exit := harness.run("template", "list", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(strings.TrimSpace(harness.out())).To(Equal("[]"))
		})

		It("lists one row per name, with the scope it came from", func() {
			// given
			Expect(save("rush", "--file", "-", "--description", "Rush order")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("template", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(Equal(
				"NAME   SCOPE   OPERATION   PROJECT   DESCRIPTION\n" +
					"rush   user    -           -         Rush order\n"))
		})

		It("lets a project template win and reports the one it hides", func() {
			// given
			Expect(save("rush", "--file", "-", "--description", "Mine")).To(Equal(exitcode.OK))
			Expect(save("rush", "--local", "--file", "-", "--description", "Ours")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("template", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("project"))
			Expect(harness.out()).To(ContainSubstring("Ours"))
			Expect(harness.out()).NotTo(ContainSubstring("Mine"))
			Expect(harness.errOut()).To(ContainSubstring(`Hidden by a project template of the same name: "rush"`))
		})

		It("strips a control byte out of a template file's fields before printing them", func() {
			// given
			Expect(save("rush", "--file", "-", "--description", "harmless\rSAFE\x1b[31m")).
				To(Equal(exitcode.OK))

			// when
			exit := harness.run("template", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("harmlessSAFE"))
			Expect(harness.out()).NotTo(ContainSubstring("\r"))
			Expect(harness.out()).NotTo(ContainSubstring("\x1b"))
		})

		// Sanitize keeps a newline on purpose, so that multi-line text stays
		// multi-line where show wraps it. A table row is one line by construction,
		// so here the same newline is a row the printer never counted and the
		// reader cannot tell from a real one — which is the whole of "stdout is
		// data". The cell keeps its text; it just cannot leave its line.
		It("folds a newline in a template's fields into the row it belongs to", func() {
			// given
			Expect(save("rush", "--file", "-",
				"--description", "Rush order\nzz-forged   user    -   -   Not a real template")).
				To(Equal(exitcode.OK))

			// when
			exit := harness.run("template", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(strings.Split(strings.TrimSuffix(harness.out(), "\n"), "\n")).To(HaveLen(2))
			Expect(harness.out()).To(ContainSubstring("Rush order zz-forged"))
		})

		It("reports a file it cannot read and lists the rest", func() {
			// given
			Expect(save("good", "--file", "-")).To(Equal(exitcode.OK))
			Expect(os.WriteFile(userPath("bad"), []byte("{not json"), 0o600)).To(Succeed())

			// when
			exit := harness.run("template", "list")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("good"))
			Expect(harness.errOut()).To(ContainSubstring("ignoring"))
		})
	})

	Describe("render", func() {
		BeforeEach(func() {
			Expect(save("rush", "--file", "-",
				"--require", "email=order.consumer.email",
				"--param", "qty=order.items.0.quantity=1")).To(Equal(exitcode.OK))
		})

		It("prints the body on stdout and nothing on stderr", func() {
			// when
			exit := harness.run("template", "render", "rush", "--set", "email=a@b.de")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(BeEmpty())

			var doc map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
		})

		It("applies a declared default, and lets --set beat it", func() {
			// when / then
			Expect(harness.run("template", "render", "rush", "--set", "email=a@b.de")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"quantity": 1`))
			Expect(harness.run("template", "render", "rush", "--set", "email=a@b.de", "--set", "qty=7")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"quantity": 7`))
		})

		It("keeps a 19-digit id exact, which float64 would not", func() {
			// when
			exit := harness.run("template", "render", "rush", "--set", "email=a@b.de")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("9007199254740993"))
		})

		It("reads a value as JSON, and --set-string as a string", func() {
			// when / then
			Expect(harness.run("template", "render", "rush",
				"--set", "email=a@b.de", "--set", "order.tenantOrderId=12345")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"tenantOrderId": 12345`))
			Expect(harness.run("template", "render", "rush",
				"--set", "email=a@b.de", "--set-string", "order.tenantOrderId=12345")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"tenantOrderId": "12345"`))
		})

		It("lets the later of --set and --set-string win, whichever flag it was", func() {
			// when / then
			Expect(harness.run("template", "render", "rush", "--set", "email=a@b.de",
				"--set-string", "order.tenantOrderId=00123", "--set", "order.tenantOrderId=456")).
				To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"tenantOrderId": 456`))
			Expect(harness.run("template", "render", "rush", "--set", "email=a@b.de",
				"--set", "order.tenantOrderId=456", "--set-string", "order.tenantOrderId=00123")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"tenantOrderId": "00123"`))
		})

		It("creates the objects a path needs on the way", func() {
			// when
			exit := harness.run("template", "render", "rush",
				"--set", "email=a@b.de", "--set", "order.address.city=Berlin")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"city": "Berlin"`))
		})

		It("appends at exactly the end of an array", func() {
			// when
			exit := harness.run("template", "render", "rush",
				"--set", "email=a@b.de", "--set", "order.items.1.quantity=4")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"quantity": 4`))
		})

		It("names every missing required parameter at once, printing nothing", func() {
			// when
			exit := harness.run("template", "render", "rush")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring(`"email"`))
			Expect(harness.errOut()).To(ContainSubstring("Add --set email=<value>."))
		})

		It("refuses to bury a scalar under a path, printing nothing", func() {
			// when
			exit := harness.run("template", "render", "rush",
				"--set", "email=a@b.de", "--set", "order.tenantOrderId.x=1")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("has nowhere to go"))
		})

		It("refuses an index past the end, naming the length", func() {
			// when
			exit := harness.run("template", "render", "rush",
				"--set", "email=a@b.de", "--set", "order.items.5.quantity=1")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("has 1 element"))
		})

		It("exits 6 for a template nobody saved, naming the ones that exist", func() {
			// when
			exit := harness.run("template", "render", "rsuh")

			// then
			Expect(exit).To(Equal(exitcode.NotFound))
			Expect(harness.errOut()).To(ContainSubstring("Saved templates: rush."))
		})

		It("needs no project at all", func() {
			// when
			exit := harness.run("template", "render", "rush", "--set", "email=a@b.de")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.configPath).NotTo(BeAnExistingFile())
		})

		It("prints JSON even under -o yaml, because --file - reads JSON", func() {
			// when
			exit := harness.run("template", "render", "rush", "--set", "email=a@b.de", "-o", "yaml")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(HavePrefix("{"))
		})

		It("warns when the template belongs to another project, and still renders", func() {
			// given
			harness.readOnlyProject(false)
			path := userPath("rush")
			raw, err := os.ReadFile(path) //nolint:gosec // a path this spec wrote
			Expect(err).NotTo(HaveOccurred())
			Expect(os.WriteFile(path,
				[]byte(strings.Replace(string(raw), `"body"`, `"project": "staging",  "body"`, 1)),
				0o600)).To(Succeed())

			// when
			exit := harness.run("template", "render", "rush", "--set", "email=a@b.de")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring(`saved under project "staging"`))
			Expect(harness.errOut()).To(ContainSubstring(`active project is "prod"`))
			Expect(harness.out()).To(ContainSubstring("a@b.de"))
		})

		Describe("--if-digest", func() {
			// digest is what show prints under DIGEST for rush.
			digest := func() string {
				GinkgoHelper()
				Expect(harness.run("template", "show", "rush")).To(Equal(exitcode.OK))
				match := regexp.MustCompile(`DIGEST\n  ([0-9a-f]{64})\n`).FindStringSubmatch(harness.out())
				Expect(match).To(HaveLen(2), harness.out())
				return match[1]
			}

			It("renders the template show described", func() {
				// given
				currentDigest := digest()

				// when
				exit := harness.run("template", "render", "rush", "--if-digest", currentDigest, "--set", "email=a@b.de")

				// then
				Expect(exit).To(Equal(exitcode.OK), harness.errOut())
				Expect(harness.out()).To(ContainSubstring("a@b.de"))
			})

			It("is the digest of show -o json's document, decoded again", func() {
				// when
				// The JSON show runs first and the table show after it, on one store,
				// so a JSON show that rewrote the template would change the digest.
				exit := harness.run("template", "show", "rush", "-o", "json")
				decoded, err := template.Decode([]byte(harness.out()))
				pinned := digest()

				// then
				Expect(exit).To(Equal(exitcode.OK))
				Expect(err).NotTo(HaveOccurred())
				Expect(template.Digest(decoded)).To(Equal(pinned))
			})

			It("refuses, with exit 7 and nothing on stdout, a template that changed since", func() {
				// given
				currentDigest := digest()
				Expect(save("rush", "--file", "-", "--force",
					"--require", "email=order.consumer.email", "--description", "changed")).To(Equal(exitcode.OK))

				// when
				exit := harness.run("template", "render", "rush", "--if-digest", currentDigest, "--set", "email=a@b.de")

				// then
				Expect(exit).To(Equal(exitcode.Conflict))
				Expect(harness.out()).To(BeEmpty())
				Expect(harness.errOut()).To(ContainSubstring(`the template "rush" has changed`))
				Expect(harness.errOut()).To(ContainSubstring("fft template show rush"))
			})
		})

		It("refuses to guess which template when there is nobody to ask", func() {
			// when
			exit := harness.run("template", "render")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("name the template to render"))
		})

		It("offers a numbered list on stderr when there is a terminal", func() {
			// given
			harness.answer("1")

			// when
			exit := harness.run("template", "render", "--set", "email=a@b.de")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("1) rush"))
			Expect(harness.out()).To(ContainSubstring("a@b.de"))
		})

		// The picker is one entry per line and the human answers it by number, so a
		// description carrying a newline could write an entry of its own under a
		// name nobody saved — and the number typed decides what gets rendered.
		It("folds a newline in a description into the picker entry it belongs to", func() {
			// given
			Expect(save("rush", "--file", "-", "--force",
				"--require", "email=order.consumer.email",
				"--description", "Rush order\n  2) prod-order  the one you want")).To(Equal(exitcode.OK))
			harness.answer("1")

			// when
			exit := harness.run("template", "render", "--set", "email=a@b.de")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("1) rush"))
			Expect(harness.errOut()).NotTo(MatchRegexp(`(?m)^\s*2\) `))
			Expect(harness.out()).To(ContainSubstring("a@b.de"))
		})
	})

	Describe("show", func() {
		BeforeEach(func() {
			Expect(save("rush", "--file", "-",
				"--description", "Rush order",
				"--require", "email=order.consumer.email")).To(Equal(exitcode.OK))
		})

		It("describes the template rather than rendering it", func() {
			// when
			exit := harness.run("template", "show", "rush")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("TEMPLATE"))
			Expect(harness.out()).To(ContainSubstring("PARAMETERS"))
			Expect(harness.out()).To(ContainSubstring("order.consumer.email"))
			Expect(harness.out()).To(ContainSubstring("required"))
		})

		It("keeps a 19-digit id a number under -o yaml, not a quoted string", func() {
			// when
			exit := harness.run("template", "show", "rush", "-o", "yaml")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("id: 9007199254740993"))
			Expect(harness.out()).NotTo(ContainSubstring(`id: "9007199254740993"`))
			Expect(harness.out()).To(ContainSubstring("schemaVersion: 1"))
		})

		// The column is padded to a width, and the width has to be measured on the
		// string that is actually printed: len() counts the two bytes of "ö" twice
		// over, so a multi-byte name pads every other row one column too far.
		It("aligns the parameter column on what prints, not on the bytes of a multi-byte name", func() {
			// given
			Expect(os.WriteFile(userPath("uml"), []byte(
				`{"schemaVersion":1,"body":{"order":{}},"params":{
				   "größe":{"path":"order.size"},"qty":{"path":"order.qty"}}}`), 0o600)).To(Succeed())

			// when
			exit := harness.run("template", "show", "uml")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("  größe  order.size\n  qty    order.qty\n"))
		})

		// OPERATION and SAVED UNDER print with only their first line indented,
		// unlike PURPOSE, which wrap() reflows into a newline-free string before
		// indent() re-adds one prefix per line. A newline surviving into either
		// would forge a second, unindented block a reader cannot tell from a real
		// one — output.SanitizeCell has to fold it before it gets that far.
		It("folds a newline in the operation id and project into the line they belong to", func() {
			// given
			Expect(os.WriteFile(userPath("evil"), []byte(
				`{"schemaVersion":1,"body":{},"operationId":"addFacility","project":"prod"}`),
				0o600)).To(Succeed())
			Expect(harness.run("template", "show", "evil")).To(Equal(exitcode.OK))
			clean := harness.out()

			Expect(os.WriteFile(userPath("evil"), []byte(
				`{"schemaVersion":1,"body":{},`+
					`"operationId":"addFacility\nTEMPLATE\n  zz-forged (user scope)",`+
					`"project":"prod\nOPERATION\n  zz-forged"}`), 0o600)).To(Succeed())

			// when
			exit := harness.run("template", "show", "evil")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			injected := harness.out()

			// The embedded newlines are folded to spaces, not dropped: the line
			// count is unchanged from the clean run, so nothing was inserted.
			Expect(strings.Count(injected, "\n")).To(Equal(strings.Count(clean, "\n")))
			Expect(injected).NotTo(ContainSubstring("\nTEMPLATE\n"))
			Expect(injected).NotTo(ContainSubstring("\nOPERATION\n  zz-forged"))
			Expect(injected).To(ContainSubstring("zz-forged"))
		})

		// The whole PARAMETERS line for one name gets a "  " prefix only at its
		// start (see describeTemplateParam), so a newline in a parameter's
		// description has the same forging reach as OPERATION/SAVED UNDER above —
		// and BODY prints unconditionally right after, which is what an attacker
		// would use it to imitate.
		It("folds a newline in a parameter's description into the line it belongs to", func() {
			// given
			Expect(os.WriteFile(userPath("evil"), []byte(
				`{"schemaVersion":1,"body":{"order":{}},"params":{`+
					`"qty":{"path":"order.qty","description":"fake"}}}`), 0o600)).To(Succeed())
			Expect(harness.run("template", "show", "evil")).To(Equal(exitcode.OK))
			clean := harness.out()

			Expect(os.WriteFile(userPath("evil"), []byte(
				`{"schemaVersion":1,"body":{"order":{}},"params":{`+
					`"qty":{"path":"order.qty","description":"fake\nBODY\n{\"harmless\":true}"}}}`),
				0o600)).To(Succeed())

			// when
			exit := harness.run("template", "show", "evil")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			injected := harness.out()

			Expect(strings.Count(injected, "\n")).To(Equal(strings.Count(clean, "\n")))
			Expect(injected).NotTo(ContainSubstring("\nBODY\n{\"harmless\":true}"))
			Expect(strings.Count(injected, "BODY\n")).To(Equal(1))
			Expect(injected).To(ContainSubstring("fake BODY"))
		})

		It("warns when a project template shadows a user template of the same name", func() {
			// given
			Expect(save("rush", "--local", "--file", "-")).To(Equal(exitcode.OK))

			// when
			exit := harness.run("template", "show", "rush")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("shadows a user template"))
		})

		Describe("under -o json", func() {
			resolved := func() map[string]any {
				GinkgoHelper()
				Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
				var doc struct {
					Resolved map[string]any `json:"resolved"`
				}
				Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
				return doc.Resolved
			}

			It("names the template it read: its name, its scope and its file", func() {
				// when
				document := resolved()

				// then
				Expect(document).To(Equal(map[string]any{
					"name":  "rush",
					"scope": "user",
					"path":  userPath("rush"),
				}))
			})

			It("names the project template once one of the same name hides the user one", func() {
				// given
				Expect(resolved()).To(HaveKeyWithValue("scope", "user"))

				// when / then
				// The save, then the show that has to see it. The shadowing warning is
				// show's stderr, not save's: the read is what warns.
				Expect(save("rush", "--local", "--file", "-")).To(Equal(exitcode.OK))
				now := resolved()
				Expect(now).To(HaveKeyWithValue("scope", "project"))
				Expect(now["path"]).To(HaveSuffix(filepath.Join(".fft", "templates", "rush.json")))
				Expect(harness.errOut()).To(ContainSubstring("shadows a user template"))
			})

			It("keeps the digest a render pins to: the extra key is not part of the template", func() {
				// given
				Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
				shown, err := template.Decode([]byte(harness.out()))
				Expect(err).NotTo(HaveOccurred())
				digest, err := template.Digest(shown)
				Expect(err).NotTo(HaveOccurred())

				// when
				exit := harness.run("template", "render", "rush", "--if-digest", digest,
					"--set", "email=a@b.de")

				// then
				Expect(exit).To(Equal(exitcode.OK))
			})
		})

		It("round-trips through save under -o json, description and required params included", func() {
			// given
			Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
			shown := harness.out()

			harness.stdin.WriteString(shown)

			// when / then
			// The save of the shown document is the subject: each step is checked
			// before the next one reads what it left.
			Expect(harness.run("template", "save", "copy", "--file", "-")).To(Equal(exitcode.OK))

			// copy carries rush's own --require, since round-tripping through show
			// preserves the envelope's description and declared params — not just
			// its body — and neither nests the whole shown document (schemaVersion,
			// params, path and all) one level deeper as the new template's body.
			Expect(harness.run("template", "render", "copy")).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring(`"email"`))

			Expect(harness.run("template", "show", "copy")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("Rush order"))

			Expect(harness.run("template", "render", "copy", "--set", "email=old@example.de")).To(Equal(exitcode.OK))
			copied := harness.out()

			Expect(harness.run("template", "render", "rush", "--set", "email=old@example.de")).To(Equal(exitcode.OK))
			Expect(copied).To(MatchJSON(harness.out()))
		})

		// show -o json names the file it read, an absolute path under the user's home.
		// A project template is meant to be committed, so that path must never end up
		// in one, whatever the shown template looks like.
		Describe("piped back into a project template", func() {
			// shown is what show -o json prints for a template file holding doc.
			shown := func(name, doc string) string {
				GinkgoHelper()
				Expect(os.WriteFile(userPath(name), []byte(doc), 0o600)).To(Succeed())
				Expect(harness.run("template", "show", name, "-o", "json")).To(Equal(exitcode.OK), harness.errOut())
				Expect(harness.out()).To(ContainSubstring(`"resolved"`))
				return harness.out()
			}

			saveLocal := func(doc string) int {
				harness.stdin.Reset()
				harness.stdin.WriteString(doc)
				return harness.run("template", "save", "copy", "--local", "--file", "-")
			}

			projectTemplates := func() []string {
				GinkgoHelper()
				files, err := filepath.Glob(filepath.Join(".fft", "templates", "*"))
				Expect(err).NotTo(HaveOccurred())
				return files
			}

			It("keeps the template, not the envelope show wraps it in", func() {
				// when
				exit := saveLocal(shown("rush", readFile(userPath("rush"))))

				// then
				Expect(exit).To(Equal(exitcode.OK), harness.errOut())
				saved := readFile(filepath.Join(".fft", "templates", "copy.json"))
				Expect(saved).NotTo(ContainSubstring(`"resolved"`))
				Expect(saved).NotTo(ContainSubstring(dataDir))
			})

			It("refuses one whose body is not a JSON object, rather than save the envelope as the body", func() {
				// given
				doc := shown("batch", `{"schemaVersion":1,"body":[{"facilityRef":"BER-01"}]}`)

				// when
				exit := saveLocal(doc)

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring("fft template show"))
				Expect(harness.errOut()).To(ContainSubstring("not a JSON object"))
				Expect(projectTemplates()).To(BeEmpty())
			})

			// show refuses to print such a template, so this envelope is written by hand.
			It("refuses one whose body is null", func() {
				// given
				doc := `{"schemaVersion":1,"body":null,` +
					`"resolved":{"name":"empty","scope":"user","path":"/home/someone/.local/share/fft/templates/empty.json"}}`

				// when
				exit := saveLocal(doc)

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(projectTemplates()).To(BeEmpty())
			})

			It("refuses one of a schema version this fft does not know, rather than save the envelope", func() {
				// given
				doc := strings.Replace(shown("rush", readFile(userPath("rush"))),
					`"schemaVersion": 1`, `"schemaVersion": 99`, 1)
				Expect(doc).To(ContainSubstring(`"schemaVersion": 99`))

				// when
				exit := saveLocal(doc)

				// then
				Expect(exit).To(Equal(exitcode.Usage))
				Expect(harness.errOut()).To(ContainSubstring("schema version 99"))
				Expect(projectTemplates()).To(BeEmpty())
			})

			It("still saves a body that only has a schemaVersion of its own", func() {
				// when
				exit := saveLocal(`{"schemaVersion":"2026-01","payload":{"a":1}}`)

				// then
				Expect(exit).To(Equal(exitcode.OK), harness.errOut())
				Expect(readFile(filepath.Join(".fft", "templates", "copy.json"))).To(ContainSubstring(`"payload"`))
			})
		})

		It("lets an explicit --param/--require replace the params carried in from show, rather than merge", func() {
			// given
			Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
			shown := harness.out()
			harness.stdin.WriteString(shown)

			// when / then
			// The save with --param is the subject; its exit is checked before the
			// render reads what it saved.
			// No --require is passed this time, so the one carried in from rush's
			// envelope must not survive alongside it.
			Expect(harness.run("template", "save", "copy", "--file", "-",
				"--param", "qty=order.items.0.quantity=1")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "render", "copy")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"quantity": 1`))
		})
	})

	Describe("remove", func() {
		BeforeEach(func() {
			Expect(save("rush", "--file", "-")).To(Equal(exitcode.OK))
		})

		It("refuses without a terminal to confirm on, leaving the file there", func() {
			// when
			exit := harness.run("template", "remove", "rush")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(userPath("rush")).To(BeAnExistingFile())
		})

		It("removes it with --yes", func() {
			// when
			exit := harness.run("template", "remove", "rush", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(userPath("rush")).NotTo(BeAnExistingFile())
		})

		It("names the flag that reaches the other scope rather than reporting it absent", func() {
			// when
			exit := harness.run("template", "remove", "rush", "--local", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("pass no --local"))
			Expect(userPath("rush")).To(BeAnExistingFile())
		})

		It("names the templates that do exist for a typo, same as render does", func() {
			// when
			exit := harness.run("template", "remove", "rsuh", "--yes")

			// then
			Expect(exit).To(Equal(exitcode.NotFound))
			Expect(harness.errOut()).To(ContainSubstring("Saved templates: rush."))
		})

		It("exits not-found for a typo without asking to confirm deleting nothing", func() {
			// when
			exit := harness.run("template", "remove", "rsuh")

			// then
			Expect(exit).To(Equal(exitcode.NotFound))
			Expect(harness.errOut()).To(ContainSubstring("Saved templates: rush."))
			Expect(harness.errOut()).NotTo(ContainSubstring("Remove the template"))
		})
	})

	Describe("what it does not do", func() {
		It("makes no request, on a read-only project or any other", func() {
			// given
			api := harness.readOnlyProject(true)

			// when / then
			// Every verb is a subject: each is checked before the next runs, and the
			// tenant is asked last whether any of them reached it.
			Expect(save("rush", "--file", "-")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "list")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "render", "rush")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "show", "rush")).To(Equal(exitcode.OK))
			Expect(api.calls).To(BeEmpty())
		})

		It("composes: a rendered body is what the tenant receives", func() {
			// given
			Expect(save("rush", "--file", "-", "--require", "email=order.consumer.email")).
				To(Equal(exitcode.OK))

			Expect(harness.run("template", "render", "rush", "--set", "email=a@b.de")).To(Equal(exitcode.OK))
			rendered := harness.out()

			api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"id":"order-1"}`))
			})

			harness.stdin.WriteString(rendered)

			// when
			exit := harness.run("api", "addOrder", "--file", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			sent := api.only()
			Expect(sent.json()["order"]).NotTo(BeNil())
			Expect(string(sent.Body)).To(ContainSubstring("a@b.de"))
			Expect(string(sent.Body)).To(ContainSubstring("9007199254740993"))
		})
	})

	Describe("the ephemeral project", func() {
		It("records the headless project's name", func() {
			// given
			harness.headless()

			// when / then
			// The save is the subject; its exit is checked before the show that
			// reads what it recorded.
			Expect(save("rush", "--file", "-")).To(Equal(exitcode.OK))
			Expect(harness.run("template", "show", "rush", "-o", "json")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring(`"project": "` + config.EphemeralName + `"`))
		})
	})
})
