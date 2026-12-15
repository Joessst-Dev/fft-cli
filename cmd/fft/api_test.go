package main

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

var _ = Describe("fft api", func() {
	var harness *cli

	BeforeEach(func() {
		harness = newCLI()
	})

	// Two ways of giving the same body is a bad command line, and a bad command line
	// exits 2 — cobra validates its flag groups after PersistentPreRunE and returns
	// the failure past SetFlagErrorFunc, so without the check in root.go this exits 1
	// and a script cannot tell it from a tenant that fell over.
	It("exits 2 when two mutually exclusive flags are given, and sends nothing", func() {
		// given
		api := harness.fakeTenant(func(http.ResponseWriter, *http.Request, []byte) {})

		// when
		exit := harness.run("api", "addPickJob", "--file", "job.json", "--data", "{}")

		// then
		Expect(exit).To(Equal(exitcode.Usage))
		Expect(api.calls).To(BeEmpty())
	})

	// answers is a tenant that returns body to every request.
	answers := func(body string) *tenant {
		return harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			w.Header().Set("Content-Type", "application/json")
			_, err := w.Write([]byte(body))
			Expect(err).NotTo(HaveOccurred())
		})
	}

	Describe("calling an operation the typed client does not have", func() {
		It("reaches an endpoint that is in no generated method at all", func() {
			// given
			// queryPickJobs is not one of the eight tags oapi-codegen was pointed at, so
			// there is no Go method for it anywhere. This is the whole point of the tier.
			api := answers(`{"pickJobs":[{"id":"pj-1"}],"total":1}`)

			// when
			exit := harness.run("api", "queryPickJobs")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().Method).To(Equal(http.MethodGet))
			Expect(api.only().Path).To(Equal("/api/pickjobs"))
			Expect(harness.out()).To(ContainSubstring("pj-1"))
		})

		It("fills a path parameter from --param", func() {
			// given
			api := answers(`{"id":"pj-1"}`)

			// when
			exit := harness.run("api", "getPickJob", "--param", "pickJobId=pj-1")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().Path).To(Equal("/api/pickjobs/pj-1"))
		})

		It("prints the API's answer as the API sent it", func() {
			// given
			answers(`{"id":"pj-1","combinedId":"a field fft has no model for"}`)

			// when
			exit := harness.run("api", "getPickJob", "--param", "pickJobId=pj-1", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var doc map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &doc)).To(Succeed())
			Expect(doc).To(HaveKeyWithValue("combinedId", "a field fft has no model for"))
		})

		It("says so on stderr when the API answers with no content, and leaves stdout empty", func() {
			// given
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.WriteHeader(http.StatusNoContent)
			})

			// when
			exit := harness.run("api", "deleteCategory", "--param", "categoryId=c-1")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("204"))
		})
	})

	// The bug class the tier is built around: the API answers 200 to either encoding,
	// so the wrong one does not fail — it filters on something else and reports no
	// results, which the user believes.
	//
	// getStowJobs and getServiceJobs are the demonstration: both take a query
	// parameter called `status`, both are arrays of an enum — and the spec says one is
	// comma-joined and the other is repeated. There is no global policy that serves
	// both, and the API accepts either form from either endpoint and answers 200.
	Describe("the explode encoding of an array query parameter", func() {
		It("comma-joins a parameter the spec marks explode:false", func() {
			// given
			api := answers(`{"stowJobs":[]}`)

			// when
			exit := harness.run("api", "getStowJobs",
				"--query", "status=OPEN", "--query", "status=IN_PROGRESS")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().RawQuery).To(Equal("status=OPEN%2CIN_PROGRESS"))
		})

		It("repeats the name of a parameter the spec marks explode:true", func() {
			// given
			api := answers(`{"serviceJobs":[]}`)

			// when
			exit := harness.run("api", "getServiceJobs",
				"--query", "status=OPEN", "--query", "status=IN_PROGRESS")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().RawQuery).To(Equal("status=OPEN&status=IN_PROGRESS"))
		})

		It("reads a comma-separated value as the list it is, under either encoding", func() {
			// given
			// So that --query status=OPEN,IN_PROGRESS means the same two values whichever
			// endpoint it is sent to, and comes out correctly encoded for that one.
			joined := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				w.Header().Set("Content-Type", "application/json")
				_, err := w.Write([]byte(`{"stowJobs":[]}`))
				Expect(err).NotTo(HaveOccurred())
			})

			// when
			stowExit := harness.run("api", "getStowJobs", "--query", "status=OPEN,IN_PROGRESS")
			serviceExit := harness.run("api", "getServiceJobs", "--query", "status=OPEN,IN_PROGRESS")

			// then
			Expect(stowExit).To(Equal(exitcode.OK))
			Expect(serviceExit).To(Equal(exitcode.OK))
			Expect(joined.calls).To(HaveLen(2))
			Expect(joined.calls[0].RawQuery).To(Equal("status=OPEN%2CIN_PROGRESS"))
			Expect(joined.calls[1].RawQuery).To(Equal("status=OPEN&status=IN_PROGRESS"))
		})

		It("refuses an enum value the API does not have, rather than filtering on nothing", func() {
			// given
			api := answers(`{"stowJobs":[]}`)

			// when
			code := harness.run("api", "getStowJobs", "--query", "status=OPNE")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("unknown status"))
			Expect(harness.errOut()).To(ContainSubstring("OPEN"))
			Expect(api.calls).To(BeEmpty(), "a request was sent with a status the API does not have")
		})

		It("forgives the case a human types", func() {
			// given
			api := answers(`{"stowJobs":[]}`)

			// when
			exit := harness.run("api", "getStowJobs", "--query", "status=open")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().RawQuery).To(Equal("status=OPEN"))
		})

		// Regression: an empty value used to be split into no values at all, and a
		// parameter with no values is not sent. The API then answered 200 with EVERY
		// row, and the user read an unfiltered list as a filtered one — the same
		// silent-wrong-filter class as the encoding itself, but in the direction that is
		// harder to notice. `--query status=` is what a script writes when its $STATUS
		// is unset.
		It("refuses an empty list value rather than silently sending no filter", func() {
			// given
			api := answers(`{"stowJobs":[{"id":"everything"}]}`)

			// when
			code := harness.run("api", "getStowJobs", "--query", "status=")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("no value"))
			Expect(api.calls).To(BeEmpty(), "an unfiltered request was sent for an empty filter")
		})

		It("refuses an empty list value given as a flag on a generated command", func() {
			// given
			api := answers(`{"stowJobs":[{"id":"everything"}]}`)

			// when
			code := harness.run("stowing", "get-stow-jobs", "--status", "")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(api.calls).To(BeEmpty())
		})
	})

	Describe("an operationId that does not exist", func() {
		It("exits 2 and suggests the one that was meant", func() {
			// given
			api := answers(`{}`)

			// when
			code := harness.run("api", "getPickjob", "--param", "pickJobId=x")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("there is no operation"))
			Expect(harness.errOut()).To(ContainSubstring("Did you mean"))
			Expect(harness.errOut()).To(ContainSubstring("getPickJob"))
			Expect(api.calls).To(BeEmpty())
		})

		It("points at 'fft api list' when nothing is close enough to suggest", func() {
			// when
			code := harness.run("api", "zzzzqqqqxxxx")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("fft api list"))
		})
	})

	Describe("a missing required parameter", func() {
		It("exits 2 and sends nothing at all", func() {
			// given
			// The check is worth its own spec because it has to happen *before* the
			// client is built: the user should not pay a sign-in and a round trip for a
			// request fft could see was incomplete.
			api := answers(`{}`)

			// when
			code := harness.run("api", "getPickJob")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("pickJobId"))
			Expect(api.calls).To(BeEmpty(), "the tenant was sent a request although a required parameter was missing")
		})

		It("exits 2 when a required body is missing, and names --example", func() {
			// given
			api := answers(`{}`)

			// when
			code := harness.run("api", "addPickJob")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("--example"))
			Expect(api.calls).To(BeEmpty())
		})

		It("refuses a path parameter the operation does not have", func() {
			// given
			api := answers(`{}`)

			// when
			code := harness.run("api", "queryPickJobs", "--param", "pickJobId=x")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("no path parameter"))
			Expect(api.calls).To(BeEmpty())
		})

		It("refuses a body for an operation that takes none", func() {
			// given
			api := answers(`{}`)

			// when
			code := harness.run("api", "getPickJob", "--param", "pickJobId=x", "--data", `{"a":1}`)

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("takes no request body"))
			Expect(api.calls).To(BeEmpty())
		})
	})

	Describe("an undeclared query parameter", func() {
		It("warns on stderr and sends it anyway", func() {
			// given
			// `fft api` is the escape hatch. One that refused a parameter the spec forgot
			// would not be one — but a filter that silently vanishes is the bug this whole
			// milestone is about, so the user is told.
			api := answers(`{"pickJobs":[]}`)

			// when
			exit := harness.run("api", "queryPickJobs", "--query", "statuz=OPEN")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring(`no query parameter "statuz"`))
			Expect(api.only().RawQuery).To(Equal("statuz=OPEN"))
		})

		It("keeps the warning off stdout, so a pipe into jq is not contaminated", func() {
			// given
			answers(`{"pickJobs":[]}`)

			// when
			exit := harness.run("api", "queryPickJobs", "--query", "statuz=OPEN", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(json.Valid([]byte(harness.out()))).To(BeTrue(), "stdout was not valid JSON: %s", harness.out())
		})
	})

	Describe("the request body", func() {
		It("takes it inline from --data", func() {
			// given
			api := answers(`{"id":"pj-1"}`)

			// when
			exit := harness.run("api", "addPickJob", "--data", `{"tenantOrderId":"R1"}`)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().json()).To(HaveKeyWithValue("tenantOrderId", "R1"))
		})

		It("takes it from a file with --data @file", func() {
			// given
			path := filepath.Join(GinkgoT().TempDir(), "body.json")
			Expect(os.WriteFile(path, []byte(`{"tenantOrderId":"R2"}`), 0o600)).To(Succeed())

			api := answers(`{"id":"pj-2"}`)

			// when
			exit := harness.run("api", "addPickJob", "--data", "@"+path)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().json()).To(HaveKeyWithValue("tenantOrderId", "R2"))
		})

		It("takes it from a file with --file", func() {
			// given
			path := filepath.Join(GinkgoT().TempDir(), "body.json")
			Expect(os.WriteFile(path, []byte(`{"tenantOrderId":"R3"}`), 0o600)).To(Succeed())

			api := answers(`{"id":"pj-3"}`)

			// when
			exit := harness.run("api", "addPickJob", "--file", path)

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().json()).To(HaveKeyWithValue("tenantOrderId", "R3"))
		})

		It("reads stdin for --data -", func() {
			// given
			_, err := harness.stdin.WriteString(`{"tenantOrderId":"R4"}`)
			Expect(err).NotTo(HaveOccurred())

			api := answers(`{"id":"pj-4"}`)

			// when
			exit := harness.run("api", "addPickJob", "--data", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().json()).To(HaveKeyWithValue("tenantOrderId", "R4"))
		})

		It("refuses a --data that is neither JSON nor a file", func() {
			// given
			api := answers(`{}`)

			// when
			code := harness.run("api", "addPickJob", "--data", "not json")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(api.calls).To(BeEmpty())
		})
	})

	Describe("--example", func() {
		It("prints a valid JSON body to stdout and exits 0", func() {
			// given
			api := answers(`{}`)

			// when
			exit := harness.run("api", "addPickJob", "--example")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var body map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &body)).To(Succeed())
			Expect(body).NotTo(BeEmpty())
			Expect(api.calls).To(BeEmpty(), "--example sent a request")
		})

		It("needs no project and no credentials", func() {
			// when
			// Nothing is configured in this spec: no FFT_* variables, no config file. A
			// user reaching for --example usually has neither yet, and being asked to
			// sign in first would be absurd.
			exit := harness.run("api", "addPickJob", "--example")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(json.Valid([]byte(harness.out()))).To(BeTrue())
		})

		It("exits 2 when the operation takes no body at all", func() {
			// when
			// Asking a GET for its request body is a usage mistake, not a failure, and a
			// script telling the two apart by exit code has to be told the truth.
			code := harness.run("api", "getPickJob", "--example")

			// then
			Expect(code).To(Equal(exitcode.Usage))
			Expect(harness.errOut()).To(ContainSubstring("takes no request body"))
			Expect(harness.out()).To(BeEmpty())
		})

		It("round-trips: the body it prints is one the API accepts back", func() {
			// given
			Expect(harness.run("api", "addPickJob", "--example")).To(Equal(exitcode.OK))
			printed := harness.out()

			api := answers(`{"id":"pj-9"}`)

			_, err := harness.stdin.WriteString(printed)
			Expect(err).NotTo(HaveOccurred())

			// when
			exit := harness.run("api", "addPickJob", "--data", "-")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().json()).To(HaveKey("pickLineItems"))
		})
	})

	Describe("fft api list", func() {
		It("enumerates the operations of a tag", func() {
			// when
			exit := harness.run("api", "list", "--tag", "Picking")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("getPickJob"))
			Expect(harness.out()).To(ContainSubstring("/api/pickjobs/{pickJobId}"))
		})

		It("matches a tag by substring, so the parentheses need not be retyped", func() {
			// when
			exit := harness.run("api", "list", "--tag", "picking")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("getPickJob"))
		})

		It("keeps the count on stderr, so -o json | jq sees only the array", func() {
			// when
			exit := harness.run("api", "list", "--tag", "picking", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var ops []map[string]any
			Expect(json.Unmarshal([]byte(harness.out()), &ops)).To(Succeed())
			Expect(ops).NotTo(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("operations"))
		})

		It("filters by --search across id, path and summary", func() {
			// when
			exit := harness.run("api", "list", "--search", "handover")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("andover"))
			Expect(harness.out()).NotTo(ContainSubstring("getPickJob\n"))
		})

		It("says so, on stderr, when nothing matches", func() {
			// when
			exit := harness.run("api", "list", "--search", "zzzznothing")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("No operations found"))
		})

		It("prints [] for an empty result under -o json, so jq length answers 0", func() {
			// when
			exit := harness.run("api", "list", "--search", "zzzznothing", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("[]"))
		})

		It("needs no project", func() {
			// when
			exit := harness.run("api", "list", "--search", "pickjob")

			// then
			Expect(exit).To(Equal(exitcode.OK))
		})
	})

	Describe("fft api describe", func() {
		It("shows the endpoint, the parameters and how to call it", func() {
			// when
			exit := harness.run("api", "describe", "getPickJob")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("GET /api/pickjobs/{pickJobId}"))
			Expect(harness.out()).To(ContainSubstring("--pick-job-id"))
			Expect(harness.out()).To(ContainSubstring("required"))
			Expect(harness.out()).To(ContainSubstring("fft api getPickJob --param pickJobId="))
		})

		It("shows the permissions the endpoint needs", func() {
			// when
			exit := harness.run("api", "describe", "getStockSummaries")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("PERMISSIONS"))
			Expect(harness.out()).To(ContainSubstring("STOCK_AVAILABILITIES_READ"))
		})

		It("shows a sample body for an operation that takes one", func() {
			// when
			exit := harness.run("api", "describe", "addPickJob")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("EXAMPLE BODY"))
			Expect(harness.out()).To(ContainSubstring("tenantOrderId"))
		})

		It("says which encoding an array parameter uses, because it cannot be guessed", func() {
			// when / then
			Expect(harness.run("api", "describe", "getStowJobs")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("comma-joined"))

			Expect(harness.run("api", "describe", "getServiceJobs")).To(Equal(exitcode.OK))
			Expect(harness.out()).To(ContainSubstring("repeated"))
		})

		It("gives -o json the whole record, explode flag and all", func() {
			// when
			exit := harness.run("api", "describe", "getStowJobs", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			var operation struct {
				ID     string `json:"id"`
				Params []struct {
					Name    string `json:"name"`
					Explode bool   `json:"explode"`
				} `json:"params"`
			}
			Expect(json.Unmarshal([]byte(harness.out()), &operation)).To(Succeed())
			Expect(operation.ID).To(Equal("getStowJobs"))

			var status struct {
				found   bool
				explode bool
			}
			for _, param := range operation.Params {
				if param.Name == "status" {
					status.found, status.explode = true, param.Explode
				}
			}
			Expect(status.found).To(BeTrue())
			Expect(status.explode).To(BeFalse(), "the stowjob status is comma-joined")
		})

		It("exits 2 on an operationId that does not exist", func() {
			// when
			exit := harness.run("api", "describe", "nope")

			// then
			Expect(exit).To(Equal(exitcode.Usage))
		})
	})
})
