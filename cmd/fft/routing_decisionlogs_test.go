package main

import (
	"fmt"
	"net/http"
	"strings"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/exitcode"
)

func decisionLog(id, tenantOrderID, orderRef string) string {
	return fmt.Sprintf(
		`{"id":%q,"created":"2026-02-03T08:45:51.525Z","relatedRefs":{"tenantOrderId":%q,"orderRef":%q,"processRef":"p1"}}`,
		id, tenantOrderID, orderRef)
}

func decisionLogPage(items []string, total int) string {
	return fmt.Sprintf(`{"decisionLogs":[%s],"total":%d}`, strings.Join(items, ","), total)
}

var _ = Describe("fft routing decision-logs", func() {
	var harness *cli

	BeforeEach(func() { harness = newCLI() })

	It("renders the logs, keyed by the refs a run belonged to", func() {
		// given
		harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusOK, decisionLogPage([]string{
				decisionLog("l1", "R456", "o-uuid"),
			}, 1))
		})

		// when
		exit := harness.run("routing", "decision-logs")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(ContainSubstring("R456"))
		Expect(harness.out()).To(ContainSubstring("o-uuid"))
		Expect(harness.out()).To(ContainSubstring("p1"))
	})

	It("reads the logs out of the decisionLogs envelope", func() {
		// given
		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusOK, decisionLogPage(nil, 0))
		})

		// when
		exit := harness.run("routing", "decision-logs")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(api.only().Path).To(Equal("/api/routing/decisionlogs"))
	})

	It("passes the filters through as exact-match query params", func() {
		// given
		api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusOK, decisionLogPage(nil, 0))
		})

		// when
		exit := harness.run("routing", "decision-logs",
			"--order", "o-1", "--routing-plan", "rp-1", "--process", "pr-1",
			"--tenant-order-id", "R9", "--sourcing-option", "so-1", "--sourcing-options", "sos-1",
		)

		// then
		Expect(exit).To(Equal(exitcode.OK))
		query := api.only().Query
		Expect(query.Get("orderRef")).To(Equal("o-1"))
		Expect(query.Get("routingPlanRef")).To(Equal("rp-1"))
		Expect(query.Get("processRef")).To(Equal("pr-1"))
		Expect(query.Get("tenantOrderId")).To(Equal("R9"))
		Expect(query.Get("sourcingOptionRef")).To(Equal("so-1"))
		Expect(query.Get("sourcingOptionsRef")).To(Equal("sos-1"))
	})

	It("leaves stdout empty and says so on stderr when there are no logs", func() {
		// given
		harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
			writeJSON(w, http.StatusOK, decisionLogPage(nil, 0))
		})

		// when
		exit := harness.run("routing", "decision-logs")

		// then
		Expect(exit).To(Equal(exitcode.OK))
		Expect(harness.out()).To(BeEmpty())
		Expect(harness.errOut()).To(ContainSubstring("No decision logs"))
	})

	Context("when there is more than one page", func() {
		// The API answers a startAfterId taken from its own response with a 404, so
		// the second page must never be requested.
		It("reads one page, warns on stderr and never asks for page 2", func() {
			// given
			api := harness.fakeTenant(func(w http.ResponseWriter, r *http.Request, _ []byte) {
				if r.URL.Query().Get("startAfterId") != "" {
					writeJSON(w, http.StatusNotFound, `{"message":"Invalid ObjectId string: l1"}`)
					return
				}
				writeJSON(w, http.StatusOK, decisionLogPage([]string{decisionLog("l1", "R456", "o-uuid")}, 5))
			})

			// when
			exit := harness.run("routing", "decision-logs", "--all", "-o", "json")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().Query.Get("startAfterId")).To(BeEmpty())
			Expect(api.only().Query.Get("size")).To(Equal("250"))
			Expect(harness.out()).To(ContainSubstring("l1"))
			Expect(harness.errOut()).To(ContainSubstring("1 of 5"))
			Expect(harness.errOut()).To(ContainSubstring("filter"))
		})

		// Same total as the single-page path prints: the API counted, so a script
		// keyed on the "Total:" line must not break only under --all.
		It("reports the API's own total under --all --total", func() {
			// given
			harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				writeJSON(w, http.StatusOK, decisionLogPage([]string{decisionLog("l1", "R456", "o-uuid")}, 5))
			})

			// when
			exit := harness.run("routing", "decision-logs", "--all", "--total")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(harness.errOut()).To(ContainSubstring("Total: 5"))
		})

		// A plain run reads the API's default page, but --all reads MaxSize at once, so
		// when the total fits in that, --all is the one flag that gets everything.
		It("tells a plain run to pass --all when everything would fit in one page", func() {
			// given
			api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				writeJSON(w, http.StatusOK, decisionLogPage([]string{decisionLog("l1", "R456", "o-uuid")}, 80))
			})

			// when
			exit := harness.run("routing", "decision-logs")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().Query.Get("startAfterId")).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("--all"))
			Expect(harness.errOut()).To(ContainSubstring("cannot page past the first page"))
			Expect(harness.out()).To(ContainSubstring("l1"))
		})

		// Past that bound --all would return the same truncated page, so the notice
		// must not send the user to it.
		It("tells a plain run to narrow with a filter when the total exceeds one page", func() {
			// given
			api := harness.fakeTenant(func(w http.ResponseWriter, _ *http.Request, _ []byte) {
				writeJSON(w, http.StatusOK, decisionLogPage([]string{decisionLog("l1", "R456", "o-uuid")}, 900))
			})

			// when
			exit := harness.run("routing", "decision-logs")

			// then
			Expect(exit).To(Equal(exitcode.OK))
			Expect(api.only().Query.Get("startAfterId")).To(BeEmpty())
			Expect(harness.errOut()).To(ContainSubstring("Narrow with a filter"))
			Expect(harness.errOut()).NotTo(ContainSubstring("--all"))
			Expect(harness.out()).To(ContainSubstring("l1"))
		})
	})
})
