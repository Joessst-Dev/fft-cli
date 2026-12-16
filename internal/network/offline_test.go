package network_test

import (
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/Joessst-Dev/fft-cli/internal/network"
)

// withAttrs adds a facility carrying custom attributes, given as a JSON object.
func (w *world) withAttrs(label, status, attrs string) *world {
	w.s.Facilities = append(w.s.Facilities, network.Facility{
		ID: id(label), TenantFacilityID: label, Type: network.TypeManaged, Status: status, Country: "DE",
		CustomAttributes: []byte(attrs)})
	return w
}

// closures is a network with three offline facilities that connections still
// lead to: one that closed before today (2026-11-27), one that closes after it,
// and one with no closing date.
func closures() *world {
	return germany().
		withAttrs("OLD-01", "OFFLINE", `{"closingDate":"2025-03-31","kind":"store"}`).
		withAttrs("LATER-01", "OFFLINE", `{"closingDate":"2027-01-15","kind":"store"}`).
		withAttrs("NODATE-01", "OFFLINE", `{"kind":"technical"}`).
		edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
		edge("o2", "HUB-02", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")}).
		edge("l1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("LATER-01")}).
		edge("n1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("NODATE-01")})
}

const closedSinceConfig = "version: 1\noffline:\n  closedSince: customAttributes.closingDate\n"

var _ = Describe("offline-ref states", func() {
	settings := func(text string) network.Config {
		GinkgoHelper()
		loaded, err := parse(text)
		Expect(err).NotTo(HaveOccurred())
		return loaded.Settings(today)
	}
	check := func(fixture *world, text string) network.Report {
		return network.New(&fixture.s).Check(settings(text))
	}

	Context("with offline.closedSince", func() {
		var report network.Report

		BeforeEach(func() {
			report = check(closures(), closedSinceConfig)
		})

		It("tells a facility that closed from one that closes later and one without a date", func() {
			// when / then
			Expect(finding(report, network.RuleOfflineRef, "OLD-01").State).To(Equal(network.StateClosed))
			Expect(finding(report, network.RuleOfflineRef, "LATER-01").State).To(Equal(network.StateTemporary))
			Expect(finding(report, network.RuleOfflineRef, "NODATE-01").State).To(Equal(network.StateUnknown))
		})

		It("says since when a facility is closed and how many connections still lead to it", func() {
			// when
			issue := finding(report, network.RuleOfflineRef, "OLD-01")

			// then
			Expect(issue.Detail).To(Equal("closed since 2025-03-31, 2 connections still lead to it"))
			Expect(issue.Next).To(ContainSubstring("dead weight"))
		})

		It("says a facility that closes later needs nothing yet", func() {
			// when
			issue := finding(report, network.RuleOfflineRef, "LATER-01")

			// then
			Expect(issue.Detail).To(Equal("offline until it closes on 2027-01-15, and 1 connection still leads to it"))
			Expect(issue.Next).To(ContainSubstring("nothing needs doing"))
		})

		It("suggests setting the field on a facility without a date, and keeps today's detail", func() {
			// when
			issue := finding(report, network.RuleOfflineRef, "NODATE-01")

			// then
			Expect(issue.Detail).To(Equal("it is offline, and 1 connection still lead to it"), "as without closedSince")
			Expect(issue.Next).To(ContainSubstring("customAttributes.closingDate"))
		})

		It("carries the state in the evidence as well", func() {
			// when / then
			Expect(finding(report, network.RuleOfflineRef, "OLD-01").Evidence).To(HaveKeyWithValue("state", "closed"))
			Expect(finding(report, network.RuleOfflineRef, "OLD-01").Evidence).To(HaveKeyWithValue("closedSince", "2025-03-31"))
			Expect(finding(report, network.RuleOfflineRef, "NODATE-01").Evidence).To(HaveKeyWithValue("state", "unknown"))
		})
	})

	DescribeTable("reads the closing date",
		func(attr, state string) {
			// given
			fixture := germany().withAttrs("OLD-01", "OFFLINE", `{"closingDate":`+attr+`}`).
				edge("o1", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("OLD-01")})

			// when
			report := check(fixture, closedSinceConfig)

			// then
			Expect(finding(report, network.RuleOfflineRef, "OLD-01").State).To(Equal(state))
		},
		Entry("as a day that has passed", `"2026-11-26"`, network.StateClosed),
		Entry("as today, which counts as closed", `"2026-11-27"`, network.StateClosed),
		Entry("as tomorrow", `"2026-11-28"`, network.StateTemporary),
		Entry("as an RFC 3339 timestamp that has passed", `"2025-03-31T22:00:00Z"`, network.StateClosed),
		Entry("as an RFC 3339 timestamp ahead, by its own calendar day", `"2027-01-15T00:30:00+02:00"`, network.StateTemporary),
		// UTC would call this 2026-11-27, which is today and so closed.
		Entry("as an RFC 3339 timestamp, by its own calendar day and not UTC's", `"2026-11-28T00:30:00+02:00"`, network.StateTemporary),
		Entry("as something that is no date", `"soon"`, network.StateUnknown),
		Entry("as a number", `20250331`, network.StateUnknown),
		Entry("as an empty string", `""`, network.StateUnknown),
	)

	Context("without offline.closedSince", func() {
		It("reports every offline facility as before, with no state", func() {
			// when
			report := check(closures(), "version: 1\n")

			// then
			Expect(subjects(report, network.RuleOfflineRef)).To(Equal([]string{"LATER-01", "NODATE-01", "OLD-01"}))
			for _, issue := range report.Findings {
				if issue.Rule != network.RuleOfflineRef {
					continue
				}
				Expect(issue.State).To(BeEmpty())
				Expect(issue.Evidence).NotTo(HaveKey("state"))
				Expect(issue.Detail).To(MatchRegexp(`^it is offline, and \d connections? still leads? to it$`))
			}
		})

		It("does the same with no config at all", func() {
			// when
			report := closures().check(network.RuleOfflineRef)

			// then
			Expect(finding(report, network.RuleOfflineRef, "OLD-01").State).To(BeEmpty())
		})
	})
})

var _ = Describe("offline.closedSince in the config file", func() {
	DescribeTable("is refused when it cannot hold a date",
		func(field, want string) {
			// when
			_, err := parse("version: 1\noffline:\n  closedSince: " + field + "\n")

			// then
			Expect(err).To(HaveOccurred())
			reported := problems(err)
			Expect(reported).To(HaveLen(1))
			Expect(reported[0].Path).To(Equal("offline.closedSince"))
			Expect(reported[0].Line).To(Equal(3))
			Expect(reported[0].Message).To(ContainSubstring(want))
		},
		Entry("the group", "group", "holds no date"),
		Entry("the country", "address.country", "holds no date"),
		Entry("the postal code", "address.postalCode", "holds no date"),
		Entry("a field that is none", "closingDate", "customAttributes.<key>"),
		Entry("a custom attribute with no key", "customAttributes.", "customAttributes.<key>"),
	)

	It("accepts a custom attribute", func() {
		// when
		loaded, err := parse(closedSinceConfig)

		// then
		Expect(err).NotTo(HaveOccurred())
		Expect(loaded.Settings(today).OfflineClosedSince).To(Equal("customAttributes.closingDate"))
		Expect(loaded.Settings(today).Now).To(Equal(today))
	})

	It("is reported, given a snapshot, when no facility carries the field", func() {
		// given
		loaded, err := parse("version: 1\noffline:\n  closedSince: customAttributes.closedOn\n")
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&closures().s))

		// then
		Expect(got).To(HaveLen(1))
		Expect(got[0].Path).To(Equal("offline.closedSince"))
		Expect(got[0].Line).To(Equal(3))
		Expect(got[0].Message).To(ContainSubstring("no facility in the snapshot carries customAttributes.closedOn"))
	})

	It("is not reported when some facility carries the field", func() {
		// given
		loaded, err := parse(closedSinceConfig)
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&closures().s))

		// then
		Expect(got).To(BeEmpty())
	})

	It("is accepted by the JSON Schema, which refuses a field that holds no date", func() {
		// when / then
		Expect(schemaValidates(closedSinceConfig)).To(Succeed())
		Expect(schemaValidates("version: 1\noffline:\n  closedSince: group\n")).NotTo(Succeed())
		Expect(schemaValidates("version: 1\noffline:\n  unknown: x\n")).NotTo(Succeed())
	})
})

var _ = Describe("suppressing by selector", func() {
	const technical = "version: 1\nsuppress:\n" +
		"  - rule: offline-ref\n    where: {customAttributes.kind: technical}\n    reason: technical facilities are offline by design\n    until: %s\n"

	withUntil := func(until string) string { return strings.Replace(technical, "%s", until, 1) }

	// technicalWorld has two technical facilities, and one that is not.
	technicalWorld := func() *world {
		return closures().
			withAttrs("TECH-02", "OFFLINE", `{"kind":"technical"}`).
			edge("t2", "HUB-01", network.Target{Type: network.TypeManaged, FacilityRef: id("TECH-02")})
	}
	check := func(fixture *world, text string) network.Report {
		loaded, err := parse(text)
		Expect(err).NotTo(HaveOccurred())
		return network.New(&fixture.s).Check(loaded.Settings(today))
	}

	It("silences every facility the selector picks, and keeps the others", func() {
		// when
		report := check(technicalWorld(), withUntil("2027-06-30"))

		// then
		Expect(subjects(report, network.RuleOfflineRef)).To(Equal([]string{"LATER-01", "OLD-01"}))
		Expect(report.Suppressed).To(HaveLen(2))
		Expect(report.Suppressed[0].Subject).To(Or(Equal("NODATE-01"), Equal("TECH-02")))
	})

	It("matches only the rule it names", func() {
		// given
		fixture := technicalWorld()

		// when
		report := check(fixture, strings.Replace(withUntil("2027-06-30"), "rule: offline-ref", "rule: duplicate-edge", 1))

		// then
		Expect(subjects(report, network.RuleOfflineRef)).To(HaveLen(4))
		Expect(report.Suppressed).To(BeEmpty())
	})

	It("needs every field of the selector to match", func() {
		// when
		report := check(technicalWorld(), strings.Replace(withUntil("2027-06-30"),
			"{customAttributes.kind: technical}", "{customAttributes.kind: technical, address.country: FR}", 1))

		// then
		Expect(report.Suppressed).To(BeEmpty())
	})

	It("stops suppressing once it has expired", func() {
		// when
		report := check(technicalWorld(), withUntil("2026-11-01"))

		// then
		Expect(subjects(report, network.RuleOfflineRef)).To(HaveLen(4))
		Expect(report.Suppressed).To(BeEmpty())
	})

	It("still suppresses through its last day", func() {
		// when
		report := check(technicalWorld(), withUntil(today.Format(time.DateOnly)))

		// then
		Expect(report.Suppressed).To(HaveLen(2))
	})

	It("is reported as expired by validate, like one for a single facility", func() {
		// given
		loaded, err := parse(withUntil("2026-11-01"))
		Expect(err).NotTo(HaveOccurred())

		// when
		expired := loaded.Expired(today)

		// then
		Expect(expired).To(HaveLen(1))
	})

	It("is reported, given a snapshot, when it selects no facility", func() {
		// given
		loaded, err := parse(strings.Replace(withUntil("2027-06-30"), "technical", "robotic", 1))
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&technicalWorld().s))

		// then
		Expect(got).To(HaveLen(1))
		Expect(got[0].Path).To(Equal("suppress[0].where"))
		Expect(got[0].Message).To(Equal("selects no facility in the snapshot"))
	})

	It("is not reported when it selects a facility", func() {
		// given
		loaded, err := parse(withUntil("2027-06-30"))
		Expect(err).NotTo(HaveOccurred())

		// when
		got := loaded.Unmatched(network.New(&technicalWorld().s))

		// then
		Expect(got).To(BeEmpty())
	})

	It("works for an expectation's findings, which are about facilities", func() {
		// given
		fixture := germany().withAttrs("NEW-01", network.StatusOnline, `{"kind":"pop-up"}`)
		text := "version: 1\nexpect:\n  - name: two-hubs\n    for: {role: store}\n    reachableFrom: {role: hub, atLeast: 3}\n" +
			"suppress:\n  - {rule: two-hubs, where: {customAttributes.kind: pop-up}, reason: r, until: 2027-06-30}\n"

		// when
		report := check(fixture, text)

		// then
		Expect(subjects(report, network.RuleExpect)).To(ContainElement("BER-01"))
		Expect(subjects(report, network.RuleExpect)).NotTo(ContainElement("NEW-01"))
		Expect(report.Suppressed).To(HaveLen(1))
		Expect(report.Suppressed[0].Subject).To(Equal("NEW-01"))
	})

	Describe("validation", func() {
		DescribeTable("refuses",
			func(entry, path, want string) {
				// when
				_, err := parse("version: 1\nsuppress:\n  - " + entry + "\n")

				// then
				Expect(err).To(HaveOccurred())
				reported := problems(err)
				Expect(reported).To(HaveLen(1))
				Expect(reported[0].Path).To(Equal(path))
				Expect(reported[0].Message).To(ContainSubstring(want))
			},
			Entry("a facility and a selector together",
				"{rule: offline-ref, facility: OLD-01, where: {customAttributes.kind: technical}, reason: r, until: 2027-01-01}",
				"suppress[0]", "not several"),
			Entry("neither a facility nor a selector",
				"{rule: offline-ref, reason: r, until: 2027-01-01}",
				"suppress[0].facility", "or select facilities with where"),
			Entry("an empty selector",
				"{rule: offline-ref, where: {}, reason: r, until: 2027-01-01}",
				"suppress[0].facility", "or select facilities with where"),
			Entry("a selector field that is none",
				"{rule: offline-ref, where: {colour: red}, reason: r, until: 2027-01-01}",
				"suppress[0].where.colour", "unknown field"),
			Entry("a selector on dangling-ref, whose subject is a reference",
				"{rule: dangling-ref, where: {customAttributes.kind: technical}, reason: r, until: 2027-01-01}",
				"suppress[0].where", "dangling-ref findings are not about a facility"),
			Entry("a selector on config-drift, whose subject is a profile",
				"{rule: config-drift, where: {customAttributes.kind: technical}, reason: r, until: 2027-01-01}",
				"suppress[0].where", "config-drift findings are not about a facility"),
			Entry("a selector on a strategy rule",
				"{rule: strategy-expired, where: {customAttributes.kind: technical}, reason: r, until: 2027-01-01}",
				"suppress[0].where", "strategy-expired findings are not about a facility"),
			Entry("a selector on a toolkit rule",
				"{rule: toolkit-hardcoded-id, where: {customAttributes.kind: technical}, reason: r, until: 2027-01-01}",
				"suppress[0].where", "toolkit-hardcoded-id findings are not about a facility"),
		)

		It("still needs a reason and a date", func() {
			// when
			_, err := parse("version: 1\nsuppress:\n  - {rule: offline-ref, where: {customAttributes.kind: technical}}\n")

			// then
			Expect(problems(err)).To(HaveLen(2))
		})

		It("accepts a selector on each rule about a facility", func() {
			// when / then
			for _, rule := range []string{"no-source", "peer-coverage", "facility-ungrouped", "expect", "offline-ref", "duplicate-edge"} {
				_, err := parse("version: 1\nsuppress:\n  - {rule: " + rule +
					", where: {address.country: DE}, reason: r, until: 2027-01-01}\n")
				Expect(err).NotTo(HaveOccurred(), rule)
			}
		})
	})

	Describe("its JSON Schema", func() {
		It("accepts a selector, and a facility", func() {
			// when / then
			Expect(schemaValidates(withUntil("2027-06-30"))).To(Succeed())
			Expect(schemaValidates(exampleConfig)).To(Succeed())
		})

		DescribeTable("refuses what the decoder refuses",
			func(entry string) {
				// given
				text := "version: 1\nsuppress:\n  - " + entry + "\n"
				_, decodeErr := parse(text)

				// when
				schemaErr := schemaValidates(text)

				// then
				Expect(decodeErr).To(HaveOccurred())
				Expect(schemaErr).NotTo(Succeed())
			},
			Entry("a facility and a selector together",
				"{rule: offline-ref, facility: OLD-01, where: {address.country: DE}, reason: r, until: 2027-01-01}"),
			Entry("neither", "{rule: offline-ref, reason: r, until: 2027-01-01}"),
			Entry("an empty selector", "{rule: offline-ref, where: {}, reason: r, until: 2027-01-01}"),
			Entry("a selector field that is none",
				"{rule: offline-ref, where: {colour: red}, reason: r, until: 2027-01-01}"),
		)
	})
})
