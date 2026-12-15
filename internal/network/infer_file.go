package network

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"gopkg.in/yaml.v3"
)

// InferFile writes a starter config file: every value a check would infer from
// the network, each with the reason it was chosen, as a comment above it.
//
// The point is to turn guesses into decisions. A value left in the file is
// pinned — a check follows it, and reports config-drift when the network moves
// away from it — and a value deleted is inferred again on every run, as it is
// without a file.
func (n *Network) InferFile(now time.Time) []byte {
	config := DefaultConfig()
	report := n.Check(Config{HubRatio: config.HubRatio, PeerBy: config.PeerBy, PeerMinSize: config.PeerMinSize,
		PeerShare: config.PeerShare, Rules: []string{RulePeerCoverage}})
	snapshot := n.Snapshot()

	out := &configWriter{}
	out.comment(0, "fft-network.yaml, written by 'fft network infer' on %s\n"+
		"from the snapshot of %s taken %s.\n"+
		"\n"+
		"Every value below is one the check inferred, with the reason above it. A value\n"+
		"left in is pinned: the check follows it, and reports config-drift when the\n"+
		"network moves away from it. A value deleted is inferred again on every run.\n"+
		"'fft network config schema' prints the whole format.",
		now.Format(time.DateOnly), snapshot.Source.Project, snapshot.CreatedAt.Format(time.DateOnly))
	out.line(0, "version: %d", ConfigVersion)
	out.text.WriteString("\n")

	n.writeRoles(out, report, config)
	writePeers(out, report, config)
	writeProfiles(out, report)
	writeExpectations(out, report, config)

	out.comment(0, "To tell an offline facility that closed from one that is only offline for a\n"+
		"while, name the facility field holding the day it closed, and offline-ref\n"+
		"findings say which they are (state: closed, temporary or unknown):\n"+
		"offline:\n"+
		"  closedSince: customAttributes.closingDate")
	out.text.WriteString("\n")
	out.comment(0, "A finding the team accepts for now: rule (or expectation name), the\n"+
		"finding's subject, why, and until when. An expired one suppresses nothing.\n"+
		"The subject is a facility (facility: BER-11), every facility a selector\n"+
		"picks (where: {customAttributes.kind: technical}) or, for the connection-*\n"+
		"rules, the connections a description fits (connection: {to: {facilities: [XD-01]}}).\n"+
		"Only people add these; an agent may propose one, never add it to go green.")
	out.line(0, "suppress: []")
	return []byte(out.text.String())
}

// configWriter writes the lines of a config file, and its comments line by
// line, each made safe for a comment.
type configWriter struct{ text strings.Builder }

func (out *configWriter) line(indent int, format string, args ...any) {
	out.text.WriteString(strings.Repeat("  ", indent))
	fmt.Fprintf(&out.text, format, args...)
	out.text.WriteByte('\n')
}

func (out *configWriter) comment(indent int, format string, args ...any) {
	for commentLine := range strings.SplitSeq(commentSafe(fmt.Sprintf(format, args...)), "\n") {
		out.line(indent, "# %s", commentLine)
	}
}

// writeRoles writes the roles section: the hubs the check found, or the rule
// it finds them by, and the facilities it set aside.
func (n *Network) writeRoles(out *configWriter, report Report, config Config) {
	out.line(0, "roles:")
	if hubs := report.Roles.Hubs.Count(); hubs > 0 {
		out.comment(1, "%d facilities' connections each reach %d or more online facilities,\n"+
			"%.1f× the next one down. Pinned, a hub that stops being one is config-drift.",
			hubs, report.Roles.HubCut, report.Roles.HubJump)
		out.line(1, "hub:")
		out.line(2, "facilities:")
		report.Roles.Hubs.Each(func(i int) { out.line(3, "- %s", quote(n.Facility(i).Label())) })
		if len(report.Roles.HubsSetAside) == 0 {
			out.comment(2, "A facility that reaches many others through one wide connection, and\n"+
				"that you reviewed as not a hub, is not pinned. List it under notHubs\n"+
				"instead: it is then never reported as an unpinned hub, nor counted as one.\n"+
				"notHubs: [SHIP-07]")
		}
	} else {
		out.comment(1, "No facility's connections reach %g× more facilities than the next one's,\n"+
			"so the network has no hub tier. Chosen by reach until you pin some.", config.HubRatio)
		out.line(1, "hub:")
		out.line(2, "outDegree: %s", OutDegreeRelative)
	}
	if aside := report.Roles.HubsSetAside; len(aside) > 0 {
		// Written out rather than left to the next run, which would set them aside
		// again anyway: the reviewer sees each one and its reason in one place, and
		// a pinned hub list is held to a ranking without them.
		out.comment(2, "%s as far as a hub, all of it through one connection much\n"+
			"slower than the hubs': fallbacks, not supply hubs. Delete an entry that is\n"+
			"a hub after all, and pin it above.", reachCount(len(aside)))
		out.line(2, "notHubs:")
		for _, setAside := range aside {
			out.comment(3, "%s", setAside.Reason)
			out.line(3, "- %s", quote(n.Facility(setAside.Index).Label()))
		}
	}
	out.comment(1, "Other kinds of facility can be named here too, and then used in expect, as in\n"+
		"  webshop: {type: MANAGED_FACILITY, where: {customAttributes.kind: online}}\n"+
		"The rules that look for gaps themselves know only hub, store and supplier.")
	out.text.WriteString("\n")
}

// writePeers writes the peers section: how stores are grouped for comparison.
func writePeers(out *configWriter, report Report, config Config) {
	groups := make([]string, 0, len(report.Peers))
	for _, group := range report.Peers {
		groups = append(groups, fmt.Sprintf("%s %d", group.Key, group.Size))
	}
	out.comment(0, "Stores are compared with the others in their country: %s.\n"+
		"Groups smaller than minSize are not compared; share is how many of a group\n"+
		"must have a kind of source before one without it is reported.", strings.Join(groups, ", "))
	out.line(0, "peers:")
	out.line(1, "by: %s", config.PeerBy)
	out.line(1, "minSize: %d", config.PeerMinSize)
	out.line(1, "share: %g", config.PeerShare)
	out.text.WriteString("\n")
}

// writeProfiles writes the profiles section: where the kinds of order come
// from.
func writeProfiles(out *configWriter, report Report) {
	orders := 0
	names := make([]string, 0, len(report.Profiles))
	for _, profileCount := range report.Profiles {
		orders += profileCount.Orders
		names = append(names, profileCount.Profile.String())
	}
	if orders > 0 {
		out.comment(0, "The kinds of order are taken from what was routed: %d profiles from %d\n"+
			"recent orders (%s). Declare them instead to check orders that have not\n"+
			"arrived yet; a declared list that misses a routed profile is config-drift.\n"+
			"A declared profile can also say which categories its items are in and where\n"+
			"its recipient lives, so that CATEGORY and TARGET_COUNTRY entries are\n"+
			"evaluated instead of left conditional, and give itself a name for the report\n"+
			"to show (see 'fft network config schema').",
			len(report.Profiles), orders, strings.Join(names, "; "))
	} else {
		out.comment(0, "The snapshot has no routed orders, so each tag value a connection asks for\n"+
			"is one kind of order. Declare the real ones if you know them.")
	}
	out.line(0, "profiles:")
	out.line(1, "from: %s", ProfilesFromDecisionLogs)
	out.text.WriteString("\n")
}

// writeExpectations writes one expectation per country a hub already nearly
// covers, when there is one.
func writeExpectations(out *configWriter, report Report, config Config) {
	var expects []Coverage
	for _, row := range report.Coverage {
		// A group of stores with no value for the peer field cannot be selected by
		// it: a where on the placeholder would match no facility.
		if row.Group == noValue {
			continue
		}
		if row.Kind == KindHub && row.Size >= config.PeerMinSize && float64(row.Have)/float64(row.Size) >= config.PeerShare {
			expects = append(expects, row)
		}
	}
	if len(expects) > 0 {
		out.comment(0, "One expectation per country where a hub already reaches nearly every store.\n"+
			"The stores it misses today are its findings. Raise atLeast where stores\n"+
			"should have a second hub, and add maxTransitDays or maxCost for a delivery\n"+
			"promise or a price ceiling.\n"+
			"To require particular hubs rather than a count of them, replace role: hub\n"+
			"with facilities: [HUB-01, HUB-02] (where and type work too): atLeast and\n"+
			"atMost then count within that set, and a finding names its members.\n"+
			"For an exclusion write atMost instead: atMost: 0 says no source of a role\n"+
			"may reach the facilities it picks, so a dropped NOT becomes a finding.\n"+
			"Add profiles: [{orderType: restock}] to an expectation that only holds for\n"+
			"some kinds of order; without it every order profile must meet it.")
		out.line(0, "expect:")
		for _, row := range expects {
			out.comment(1, "Today a hub reaches %d of the %d stores in %s.", row.Have, row.Size, row.Group)
			out.line(1, "- name: %s", quote("hub-coverage-"+slug(row.Group)))
			out.line(2, "for:")
			out.line(3, "role: store")
			out.line(3, "where:")
			out.line(4, "%s: %s", config.PeerBy, quote(row.Group))
			out.line(2, "reachableFrom:")
			out.line(3, "role: hub")
			out.line(3, "atLeast: 1")
		}
		out.text.WriteString("\n")
	}
}

// commentSafe makes tenant-supplied text (project name, country, profile)
// safe to put in a '#' comment of a file meant to be reviewed and committed.
//
// Two things go wrong otherwise. A comment ends at the first line break YAML
// recognises, which is more than LF (CR, NEL, LS and PS too), so a value
// carrying one would continue as live YAML. And gopkg.in/yaml.v3's reader
// rejects the whole document over one control character or invalid UTF-8 even
// inside a comment, so 'infer' would write a file its own 'validate' and
// 'check' refuse. Line breaks become "\n" and every other rune YAML will not
// take is written as a visible escape, so the reviewer still sees it.
func commentSafe(text string) string {
	text = yamlBreak.Replace(strings.ToValidUTF8(text, "\uFFFD"))
	if !strings.ContainsFunc(text, unprintable) {
		return text
	}
	var escaped strings.Builder
	for _, character := range text {
		if unprintable(character) {
			quoted := strconv.QuoteToASCII(string(character))
			escaped.WriteString(quoted[1 : len(quoted)-1])
			continue
		}
		escaped.WriteRune(character)
	}
	return escaped.String()
}

func unprintable(character rune) bool {
	return character != '\t' && character != '\n' && !unicode.IsPrint(character)
}

var yamlBreak = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(text string) string {
	return strings.Trim(notSlug.ReplaceAllString(strings.ToLower(text), "-"), "-")
}

// reachCount opens the notHubs comment: "1 facility reaches", "3 facilities reach".
func reachCount(count int) string {
	if count == 1 {
		return "1 facility reaches"
	}
	return fmt.Sprintf("%d facilities reach", count)
}

// quote writes text as a YAML scalar, quoted only when it has to be.
//
// A string with a line break is always double-quoted. yaml.Marshal would write
// it as a "|-" block whose body is indented from column 0; pasted after a
// deeper prefix such as "      - " the block body sits less indented than its
// parent, the scalar ends empty, and the rest of the tenant-supplied value is
// parsed as live YAML one level up. A double-quoted scalar escapes the break
// and stays on one line, whatever prefix it follows.
func quote(text string) string {
	var value any = text
	if strings.ContainsAny(text, "\n\r\u0085\u2028\u2029") {
		value = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: text, Style: yaml.DoubleQuotedStyle}
	}
	out, err := yaml.Marshal(value)
	if err != nil {
		return fmt.Sprintf("%q", text)
	}
	return strings.TrimSuffix(string(out), "\n")
}
