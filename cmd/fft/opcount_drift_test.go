package main

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"
	"gopkg.in/yaml.v3"

	"github.com/Joessst-Dev/fft-cli/internal/api"
)

// The size of the API is a selling point, so it is quoted in prose everywhere: the
// README, the docs site, the agent skill, the repo description, and a dozen Go
// comments explaining why a tier exists. The swagger those numbers describe is
// versionless and regenerated without notice, so every one of them goes stale
// silently — which is how the repo came to claim 557 in one place and 559 in
// twenty-five others while the spec had moved on again.
//
// These gates turn that into a build failure. They do not check prose for sense;
// they check that a number the repo states about the API still matches the API.

const repoRoot = "../.."

// specPath is the swagger every count here is derived from.
const specPath = repoRoot + "/api/openapi/fft.api.swagger.yaml"

// codegenPath declares which tags get a typed client, and so decides the split
// between "reachable through a Go method" and "reachable only through opmeta".
const codegenPath = repoRoot + "/api/openapi/oapi-codegen.yaml"

// The repo states three different quantities in the same words — "562
// operations" (the whole API), "467 operations" (the ones with no typed method),
// "278 operations" (the ones taking a body) — so the gate cannot tell them apart
// by phrasing, and trying to would break on the next reworded comment. It checks
// the weaker, sturdier property instead: every operation count the repo states
// must be one the spec still makes true. A number that was true of an older
// swagger stops being in that set, which is exactly the drift to catch.
//
// Only the operation counts are gated. The spec's path and schema totals move on
// almost every sync — 346 to 356 and 2,255 to 2,264 in one — while the operation
// count held at 561 across the same sync. Gating a figure that volatile buys
// accuracy in two incidental "how big is this" comments at the cost of reddening
// every future sync, so those two now say "hundreds" and "thousands" and state no
// integer to go stale. The operation count is the one that is load-bearing: it is
// in the README, the docs site and the GitHub repo description.
//
// \d{3,4} rather than \d{3}: at 562 today a 3-digit pattern is enough, but this
// gate exists to survive the count changing, including past 1,000 — \b\d{3}\b
// cannot match inside a longer digit run, so a 4-digit figure would silently
// stop being checked at all.
var (
	countRE = regexp.MustCompile(`\b(\d{3,4}) operations\b`)
	ofTheRE = regexp.MustCompile(`\b(\d{3,4}) of the \d{3,4} operations\b`)
)

var _ = Describe("the operation counts the repo documents", func() {
	It("states only numbers the spec still makes true", func() {
		// given
		counts := countSpec()
		valid := map[string]string{
			strconv.Itoa(counts.total):                "the whole API",
			strconv.Itoa(counts.total - counts.typed): "operations with no typed method",
			strconv.Itoa(counts.withBody):             "operations taking a request body",
			strconv.Itoa(counts.permissions):          "operations declaring a permission",
		}

		var wrong []string

		// when
		for _, path := range prose() {
			body, err := os.ReadFile(path) // #nosec G304 -- a repo file this gate walks
			Expect(err).NotTo(HaveOccurred())
			for _, pattern := range []*regexp.Regexp{countRE, ofTheRE} {
				wrong = append(wrong, opcountDriftSpecInvalidCounts(path, string(body), pattern, valid)...)
			}
		}

		// then
		// If this fails the swagger moved, and these sentences describe an API
		// that no longer exists. Replace each with whichever quantity it meant.
		// The GitHub repo description states the total too, and no test can
		// reach it — update that by hand in the same pass.
		Expect(wrong).To(BeEmpty(),
			"counts the spec no longer makes true: %v\nvalid now: %v", wrong, valid)
	})

	It("agrees with the generated operation table", func() {
		// when
		total := countSpec().total

		// then
		// countSpec parses the swagger; api.Operations() is generated from it by
		// specgen. If these disagree, one of the two is reading it wrongly.
		Expect(total).To(Equal(len(api.Operations())))
	})
})

// opcountDriftSpecInvalidCounts lists the counts pattern finds in text that
// valid does not hold, each prefixed with the file it was found in.
func opcountDriftSpecInvalidCounts(path, text string, pattern *regexp.Regexp, valid map[string]string) []string {
	var wrong []string
	for _, match := range pattern.FindAllStringSubmatch(text, -1) {
		if _, ok := valid[match[1]]; !ok {
			wrong = append(wrong, strings.TrimPrefix(path, repoRoot+"/")+": "+match[0])
		}
	}
	return wrong
}

// prose is every file in the repo that can state a count: documentation, the Go
// comments that justify the three-tier design, and the YAML comments in the
// codegen config that state the spec's path and schema counts. Only trees that
// are not ours are skipped, and internal/skill/testdata: a byte-for-byte copy
// of a released skill, frozen so that upgrading from it stays tested, which
// states what was true of the API then and must not be edited to say otherwise.
// Generated pages are deliberately scanned along with their sources — docs/guide
// holds hand-written pages next to skill-derived ones, and a gate that skipped the
// directory would miss every hand-written page in it. The vendored spec itself (fft.api.swagger.yaml) is scanned too — it is
// large, but a plain regex pass over it costs nothing worth special-casing for.
func prose() []string {
	skip := []string{"node_modules", ".vitepress/dist", ".git", ".claude", "internal/skill/testdata"}

	var out []string
	err := filepath.WalkDir(repoRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel := filepath.ToSlash(strings.TrimPrefix(path, repoRoot+"/"))
		if opcountDriftSpecSkipped(rel, skip) {
			if entry.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if entry.IsDir() {
			return nil
		}
		switch filepath.Ext(path) {
		case ".md", ".go", ".mts", ".yaml", ".yml":
			// This gate states counts itself, in its own doc comment.
			if filepath.Base(path) != "opcount_drift_test.go" {
				out = append(out, path)
			}
		}
		return nil
	})
	Expect(err).NotTo(HaveOccurred())
	return out
}

// opcountDriftSpecSkipped reports whether rel is, or lies under, one of the
// trees in skip.
func opcountDriftSpecSkipped(rel string, skip []string) bool {
	for _, prefix := range skip {
		if strings.HasPrefix(rel, prefix) || strings.Contains(rel, "/"+prefix+"/") {
			return true
		}
	}
	return false
}

// specCounts are the figures the design comments quote, all read from the one
// spec so they can never disagree with each other.
type specCounts struct{ total, typed, permissions, withBody int }

func countSpec() specCounts {
	data, err := os.ReadFile(specPath)
	Expect(err).NotTo(HaveOccurred())
	type operationEntry struct {
		Tags        []string       `yaml:"tags"`
		RequestBody map[string]any `yaml:"requestBody"`
	}
	var spec struct {
		Paths map[string]map[string]operationEntry `yaml:"paths"`
	}
	Expect(yaml.Unmarshal(data, &spec)).To(Succeed())

	codegenConfig, err := os.ReadFile(codegenPath)
	Expect(err).NotTo(HaveOccurred())
	var codegen struct {
		OutputOptions struct {
			IncludeTags []string `yaml:"include-tags"`
		} `yaml:"output-options"`
	}
	Expect(yaml.Unmarshal(codegenConfig, &codegen)).To(Succeed())
	included := map[string]bool{}
	for _, tag := range codegen.OutputOptions.IncludeTags {
		included[tag] = true
	}

	methods := map[string]bool{"get": true, "put": true, "post": true, "delete": true, "patch": true, "head": true, "options": true, "trace": true}

	var counts specCounts
	countOperation := func(method string, operation operationEntry) {
		if !methods[strings.ToLower(method)] {
			return
		}
		counts.total++
		for _, tag := range operation.Tags {
			if included[tag] {
				counts.typed++
				break
			}
		}
		if operation.RequestBody != nil {
			counts.withBody++
		}
	}
	for _, item := range spec.Paths {
		for method, operation := range item {
			countOperation(method, operation)
		}
	}
	for _, operation := range api.Operations() {
		if len(operation.Permissions) > 0 {
			counts.permissions++
		}
	}
	return counts
}
