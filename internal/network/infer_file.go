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
	cfg := DefaultConfig()
	r := n.Check(Config{HubRatio: cfg.HubRatio, PeerBy: cfg.PeerBy, PeerMinSize: cfg.PeerMinSize,
		PeerShare: cfg.PeerShare, Rules: []string{RulePeerCoverage}})
	s := n.Snapshot()

	var b strings.Builder
	line := func(indent int, format string, args ...any) {
		b.WriteString(strings.Repeat("  ", indent))
		fmt.Fprintf(&b, format, args...)
		b.WriteByte('\n')
	}
	comment := func(indent int, format string, args ...any) {
		for l := range strings.SplitSeq(commentSafe(fmt.Sprintf(format, args...)), "\n") {
			line(indent, "# %s", l)
		}
	}

	comment(0, "fft-network.yaml, written by 'fft network infer' on %s\n"+
		"from the snapshot of %s taken %s.\n"+
		"\n"+
		"Every value below is one the check inferred, with the reason above it. A value\n"+
		"left in is pinned: the check follows it, and reports config-drift when the\n"+
		"network moves away from it. A value deleted is inferred again on every run.\n"+
		"'fft network config schema' prints the whole format.",
		now.Format(time.DateOnly), s.Source.Project, s.CreatedAt.Format(time.DateOnly))
	line(0, "version: %d", ConfigVersion)
	b.WriteString("\n")

	line(0, "roles:")
	if hubs := r.Roles.Hubs.Count(); hubs > 0 {
		comment(1, "%d facilities' connections each reach %d or more online facilities,\n"+
			"%.1f× the next one down. Pinned, a hub that stops being one is config-drift.",
			hubs, r.Roles.HubCut, r.Roles.HubJump)
		line(1, "hub:")
		line(2, "facilities:")
		r.Roles.Hubs.Each(func(i int) { line(3, "- %s", quote(n.Facility(i).Label())) })
		if len(r.Roles.HubsSetAside) == 0 {
			comment(2, "A facility that reaches many others through one wide connection, and\n"+
				"that you reviewed as not a hub, is not pinned. List it under notHubs\n"+
				"instead: it is then never reported as an unpinned hub, nor counted as one.\n"+
				"notHubs: [SHIP-07]")
		}
	} else {
		comment(1, "No facility's connections reach %g× more facilities than the next one's,\n"+
			"so the network has no hub tier. Chosen by reach until you pin some.", cfg.HubRatio)
		line(1, "hub:")
		line(2, "outDegree: %s", OutDegreeRelative)
	}
	if aside := r.Roles.HubsSetAside; len(aside) > 0 {
		// Written out rather than left to the next run, which would set them aside
		// again anyway: the reviewer sees each one and its reason in one place, and
		// a pinned hub list is held to a ranking without them.
		comment(2, "%s as far as a hub, all of it through one connection much\n"+
			"slower than the hubs': fallbacks, not supply hubs. Delete an entry that is\n"+
			"a hub after all, and pin it above.", reachCount(len(aside)))
		line(2, "notHubs:")
		for _, a := range aside {
			comment(3, "%s", a.Reason)
			line(3, "- %s", quote(n.Facility(a.Index).Label()))
		}
	}
	comment(1, "Other kinds of facility can be named here too, and then used in expect, as in\n"+
		"  webshop: {type: MANAGED_FACILITY, where: {customAttributes.kind: online}}\n"+
		"The rules that look for gaps themselves know only hub, store and supplier.")
	b.WriteString("\n")

	groups := make([]string, 0, len(r.Peers))
	for _, g := range r.Peers {
		groups = append(groups, fmt.Sprintf("%s %d", g.Key, g.Size))
	}
	comment(0, "Stores are compared with the others in their country: %s.\n"+
		"Groups smaller than minSize are not compared; share is how many of a group\n"+
		"must have a kind of source before one without it is reported.", strings.Join(groups, ", "))
	line(0, "peers:")
	line(1, "by: %s", cfg.PeerBy)
	line(1, "minSize: %d", cfg.PeerMinSize)
	line(1, "share: %g", cfg.PeerShare)
	b.WriteString("\n")

	orders := 0
	names := make([]string, 0, len(r.Profiles))
	for _, p := range r.Profiles {
		orders += p.Orders
		names = append(names, p.Profile.String())
	}
	if orders > 0 {
		comment(0, "The kinds of order are taken from what was routed: %d profiles from %d\n"+
			"recent orders (%s). Declare them instead to check orders that have not\n"+
			"arrived yet; a declared list that misses a routed profile is config-drift.\n"+
			"A declared profile can also say which categories its items are in and where\n"+
			"its recipient lives, so that CATEGORY and TARGET_COUNTRY entries are\n"+
			"evaluated instead of left conditional, and give itself a name for the report\n"+
			"to show (see 'fft network config schema').",
			len(r.Profiles), orders, strings.Join(names, "; "))
	} else {
		comment(0, "The snapshot has no routed orders, so each tag value a connection asks for\n"+
			"is one kind of order. Declare the real ones if you know them.")
	}
	line(0, "profiles:")
	line(1, "from: %s", ProfilesFromDecisionLogs)
	b.WriteString("\n")

	var expects []Coverage
	for _, c := range r.Coverage {
		// A group of stores with no value for the peer field cannot be selected by
		// it: a where on the placeholder would match no facility.
		if c.Group == noValue {
			continue
		}
		if c.Kind == KindHub && c.Size >= cfg.PeerMinSize && float64(c.Have)/float64(c.Size) >= cfg.PeerShare {
			expects = append(expects, c)
		}
	}
	if len(expects) > 0 {
		comment(0, "One expectation per country where a hub already reaches nearly every store.\n"+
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
		line(0, "expect:")
		for _, c := range expects {
			comment(1, "Today a hub reaches %d of the %d stores in %s.", c.Have, c.Size, c.Group)
			line(1, "- name: %s", quote("hub-coverage-"+slug(c.Group)))
			line(2, "for:")
			line(3, "role: store")
			line(3, "where:")
			line(4, "%s: %s", cfg.PeerBy, quote(c.Group))
			line(2, "reachableFrom:")
			line(3, "role: hub")
			line(3, "atLeast: 1")
		}
		b.WriteString("\n")
	}

	comment(0, "To tell an offline facility that closed from one that is only offline for a\n"+
		"while, name the facility field holding the day it closed, and offline-ref\n"+
		"findings say which they are (state: closed, temporary or unknown):\n"+
		"offline:\n"+
		"  closedSince: customAttributes.closingDate")
	b.WriteString("\n")
	comment(0, "A finding the team accepts for now: rule (or expectation name), the\n"+
		"finding's subject, why, and until when. An expired one suppresses nothing.\n"+
		"The subject is a facility (facility: BER-11), every facility a selector\n"+
		"picks (where: {customAttributes.kind: technical}) or, for the connection-*\n"+
		"rules, the connections a description fits (connection: {to: {facilities: [XD-01]}}).\n"+
		"Only people add these; an agent may propose one, never add it to go green.")
	line(0, "suppress: []")
	return []byte(b.String())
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
func commentSafe(s string) string {
	s = yamlBreak.Replace(strings.ToValidUTF8(s, "\uFFFD"))
	if !strings.ContainsFunc(s, unprintable) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if unprintable(r) {
			q := strconv.QuoteToASCII(string(r))
			b.WriteString(q[1 : len(q)-1])
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

func unprintable(r rune) bool { return r != '\t' && r != '\n' && !unicode.IsPrint(r) }

var yamlBreak = strings.NewReplacer("\r\n", "\n", "\r", "\n", "\u0085", "\n", "\u2028", "\n", "\u2029", "\n")

var notSlug = regexp.MustCompile(`[^a-z0-9]+`)

func slug(s string) string {
	return strings.Trim(notSlug.ReplaceAllString(strings.ToLower(s), "-"), "-")
}

// reachCount opens the notHubs comment: "1 facility reaches", "3 facilities reach".
func reachCount(n int) string {
	if n == 1 {
		return "1 facility reaches"
	}
	return fmt.Sprintf("%d facilities reach", n)
}

// quote writes s as a YAML scalar, quoted only when it has to be.
//
// A string with a line break is always double-quoted. yaml.Marshal would write
// it as a "|-" block whose body is indented from column 0; pasted after a
// deeper prefix such as "      - " the block body sits less indented than its
// parent, the scalar ends empty, and the rest of the tenant-supplied value is
// parsed as live YAML one level up. A double-quoted scalar escapes the break
// and stays on one line, whatever prefix it follows.
func quote(s string) string {
	var v any = s
	if strings.ContainsAny(s, "\n\r\u0085\u2028\u2029") {
		v = &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s, Style: yaml.DoubleQuotedStyle}
	}
	out, err := yaml.Marshal(v)
	if err != nil {
		return fmt.Sprintf("%q", s)
	}
	return strings.TrimSuffix(string(out), "\n")
}
