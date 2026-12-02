"use strict";
// fft network report. Everything this draws was worked out by fft from the
// snapshot; nothing here decides what reaches what. Tenant-supplied text only
// ever reaches the page through textContent, never as markup.
(function () {
  var view = JSON.parse(document.getElementById("view").textContent);
  // Go stores each distinct set of bundles once, in bundleSets, and a
  // neighbourhood names its sets by index. Put them back here, once, so that
  // everything below reads n.sets[...] as the view's own document has it. The
  // sets are shared between neighbourhoods; nothing below writes to one.
  (function () {
    var table = view.bundleSets || [];
    Object.values(view.neighbourhoods || {}).forEach(function (n) {
      if (Array.isArray(n.sets)) n.sets = n.sets.map(function (i) { return table[i] || []; });
    });
    delete view.bundleSets;
  })();
  var app = document.getElementById("app");

  function el(tag, attrs, children) {
    var node = document.createElement(tag);
    if (attrs) {
      Object.keys(attrs).forEach(function (k) {
        if (k === "text") node.textContent = attrs[k];
        else if (k === "class") node.className = attrs[k];
        else node.setAttribute(k, attrs[k]);
      });
    }
    (children || []).forEach(function (c) {
      if (c === null || c === undefined) return;
      node.appendChild(typeof c === "string" ? document.createTextNode(c) : c);
    });
    return node;
  }

  var fmt = new Intl.NumberFormat("en");
  function num(n) { return fmt.format(n); }
  function pct(have, size) {
    if (size === 0) return "–";
    var p = (100 * have) / size;
    // Never round a gap away: 99.6% of a group is not everyone.
    if (have < size && p > 99) return ">99%";
    if (have > 0 && p < 1) return "<1%";
    return Math.round(p) + "%";
  }
  // The ramp encodes the share of the group a cell misses.
  function bucket(missing, size) {
    if (size === 0 || missing === 0) return "";
    var f = missing / size;
    if (f <= 0.05) return "g1";
    if (f <= 0.10) return "g2";
    if (f <= 0.25) return "g3";
    if (f <= 0.50) return "g4";
    if (f <= 0.75) return "g5";
    return "g6";
  }
  // breakable is a tag list ("orderType=standard,carrier=DHL") that may wrap
  // after its separators, so a narrow column breaks between tags, not inside one.
  function breakable(s) {
    var out = [];
    s.split(/([=,])/).forEach(function (part) {
      if (part === "") return;
      out.push(part);
      if (part === "=" || part === ",") out.push(el("wbr"));
    });
    return out;
  }
  // profileLabel is what the page calls a kind of order: the name the config
  // gives a declared profile, or else the profile as the config writes it, its
  // categories by tenant id. p.name stays the profile's identity, the string
  // findings and suppressions use, so it stays in the tooltip.
  function profileLabel(p) { return p.alias || p.written || p.name; }
  function profileWritten(p) { return p.written || p.name; }
  // profileTitle is a column's tooltip: what the label leaves out.
  function profileTitle(p) {
    var lines = [];
    if (p.alias) lines.push(profileWritten(p));
    (p.categoryRefs || []).forEach(function (c) { if (c.name) lines.push(c.ref + ": " + c.name); });
    if (profileLabel(p) !== p.name && profileWritten(p) !== p.name) lines.push(p.name);
    return lines.join("\n");
  }
  // categoryNote names each category a profile declares the way the config
  // does, with its name; the platform id, which the check matches on, is the
  // tooltip of a reference that is not it.
  // A folded cell lists several profiles, so who says whose categories these are.
  // tail closes the lead when the note speaks for a group: "(all 6)".
  function categoryNote(p, who, tail) {
    var refs = p.categoryRefs || [];
    if (!refs.length) return null;
    var lead = who ? (refs.length === 1 ? "Category of " : "Categories of ") + who + ": " :
      refs.length === 1 ? "Category: " : "Categories: ";
    var note = el("p", { class: "note" }, [lead]);
    refs.forEach(function (c, k) {
      if (k) note.appendChild(document.createTextNode(", "));
      note.appendChild(el("code", c.ref !== c.id ? { text: c.ref, title: c.id } : { text: c.ref }));
      if (c.name) note.appendChild(document.createTextNode(" (" + c.name + ")"));
    });
    if (tail) note.appendChild(document.createTextNode(" " + tail));
    return note;
  }
  // spellCategories turns a sentence of fft's that names categories into nodes:
  // each known category as the tenant:<id> a config writes, with its name, and
  // its platform id, which the check matches on, as the tooltip. needles pairs
  // a text to find with the category it stands for. Tenant text only ever
  // reaches the page as a text node or textContent.
  var boundary = /[\s,;()]/;
  function spellCategories(text, needles) {
    var out = [], from = 0, at = 0;
    while (at < text.length) {
      var hit = null;
      for (var i = 0; i < needles.length; i++) {
        var w = needles[i].word;
        if (!w || text.substr(at, w.length) !== w) continue;
        if (at > 0 && !boundary.test(text.charAt(at - 1))) continue;
        if (at + w.length < text.length && !boundary.test(text.charAt(at + w.length))) continue;
        if (!hit || w.length > hit.word.length) hit = needles[i];
      }
      if (!hit) { at++; continue; }
      if (at > from) out.push(text.slice(from, at));
      var c = hit.category;
      out.push(el("code", c.ref !== c.id ? { text: c.ref, title: c.id } : { text: c.ref }));
      if (c.name) out.push(" (" + c.name + ")");
      at += hit.word.length;
      from = at;
    }
    if (from < text.length) out.push(text.slice(from));
    return out;
  }
  // idNeedles are the platform ids of the snapshot's categories, for a text
  // fft wrote from the ids the check holds.
  var idNeedles = Object.keys(view.categories || {}).map(function (id) {
    return { word: id, category: { id: id, ref: view.categories[id].ref, name: view.categories[id].name } };
  });
  function spellIds(text) { return idNeedles.length ? spellCategories(text, idNeedles) : [text]; }
  // plainNeedles are idNeedles without the name: the SVG line is cut to
  // data-max, so a long name would push the rest of the reason off the end.
  var plainNeedles = idNeedles.map(function (n) {
    return { word: n.word, category: { id: n.category.id, ref: n.category.ref } };
  });
  // spellIdsPlain is spellIds for the SVG, whose text cannot hold a tooltip:
  // the reference alone. The name is in the bundle table below the graph, and
  // the platform ids stay in the bundle's tooltip, which keeps the raw reason.
  function spellIdsPlain(text) {
    if (!plainNeedles.length) return text;
    return spellCategories(text, plainNeedles).map(function (p) { return typeof p === "string" ? p : p.textContent; }).join("");
  }
  // units keeps a number with its unit: "120 stores" never breaks between them.
  function units(n, unit) { return num(n) + "\u00a0" + unit; }
  // kindColumn names a coverage column inside running text, where a button's
  // capitalised label would read as a stray proper noun.
  var kindColumn = { hub: "hub", supplier: "supplier", any: "any-source" };
  var kindNoun = { hub: "a hub", supplier: "a supplier", any: "some source" };
  // flagNote and flagSplit say what a flag counts: the rules whose findings
  // Go matched to the cell (see Cell.FlaggedBy), so the legend cannot read as
  // if the check had nothing to say about a store it did report.
  var flagNote = "a finding of the check names (no-source, peer-coverage or expect)";
  // A rule and its count stay on one line, as units() keeps a number with its
  // word.
  function flagSplit(c) {
    return Object.keys(c.flaggedBy || {}).sort().map(function (r) { return r + ":\u00a0" + num(c.flaggedBy[r]); }).join(", ");
  }
  // sourceWords is how a sentence names a matrix's source: as reaching a store,
  // and as missing one. A kind's matrix and a set's count "some member reaches".
  function sourceWords(m) {
    switch (m.group) {
      case "hubs": return { reaches: m.label + " reaches", misses: m.label + " does not reach" };
      case "roles": return { reaches: "some member of the role " + m.label + " reaches",
        misses: "no member of the role " + m.label + " reaches" };
      case "expectations": return { reaches: "some source of " + m.label + " reaches",
        misses: "no source of " + m.label + " reaches" };
    }
    return { reaches: kindNoun[m.kind] + " reaches", misses: "no " + (m.kind === "any" ? "source" : m.kind) + " reaches" };
  }
  // The blocks of the source picker after the kinds, in the order Go put the
  // matrices in.
  var sourceGroups = [["hubs", "Each hub"], ["roles", "Roles"], ["expectations", "Expectations"]];

  // --- Header -----------------------------------------------------------------

  app.appendChild(el("header", null, [
    el("h1", { text: "Routing coverage — " + (view.project || "snapshot") }),
    el("div", { class: "sub", text: provenance() +
      ". Every number comes from the same analysis as 'fft network check'." }),
    scopeBanner(),
    el("div", { class: "tiles" }, [
      tile(view.counts.facilities, "facilities", units(view.counts.online, "online")),
      tile(view.counts.connections, "connections"),
      tile(view.counts.hubs, "hubs"),
      tile(view.counts.stores, "stores"),
      tile(view.counts.suppliers, "suppliers"),
      findingsTile()
    ])
  ]));

  // provenance says when the snapshot was taken, by which fft, of what scope,
  // and which fft drew it. The time is spelled in UTC with the zone named, the
  // same for every reader whatever their locale. The age is the one thing on
  // the page fft did not work out: the view holds no wall-clock time, so that
  // two reports of one snapshot diff clean, and the age is measured here, when
  // the page is opened.
  function provenance() {
    var at = view.snapshotAt ? new Date(view.snapshotAt) : null;
    // A snapshot that never recorded its time carries Go's zero time.
    var when = "at an unknown time";
    if (at && !isNaN(at.getTime()) && at.getUTCFullYear() > 1) {
      when = at.getUTCFullYear() + "-" + pad(at.getUTCMonth() + 1) + "-" + pad(at.getUTCDate()) + " " +
        pad(at.getUTCHours()) + ":" + pad(at.getUTCMinutes()) + " UTC";
      var age = ageOf(Date.now() - at.getTime());
      if (age) when += " (" + age + ")";
    }
    return "Snapshot taken " + when +
      (view.snapshotFftVersion ? " by " + nowrap("fft " + view.snapshotFftVersion) : " by an unknown fft version") +
      ", " + nowrap("scope " + (view.scope || "all")) + " · drawn by " + nowrap("fft " + (view.fftVersion || "dev"));
  }
  function pad(n) { return n < 10 ? "0" + n : String(n); }
  // nowrap keeps a phrase on one line: "fft" alone at a line's end, its version on
  // the next, reads as two things.
  function nowrap(s) { return s.replace(/ /g, "\u00a0"); }
  // ageOf is how long ago, in the largest unit that keeps it a whole number
  // worth reading; nothing for a time in the future, which a skewed clock gives.
  function ageOf(ms) {
    if (!(ms >= 0)) return "";
    var min = Math.floor(ms / 60000);
    if (min < 1) return "under a minute ago";
    if (min < 60) return units(min, "min") + " ago";
    var h = Math.floor(min / 60);
    if (h < 48) return units(h, "h") + " ago";
    return units(Math.floor(h / 24), "days") + " ago";
  }

  // scopeBanner marks a scoped snapshot where nobody can miss it: a page that
  // looks complete and is not would be read as the network. It names what the
  // scope left out of each section below.
  function scopeBanner() {
    if (!view.scope) return null;
    var flag = nowrap("--scope " + view.scope);
    if (!view.unread) {
      return el("div", { class: "scope-banner scope-whole", role: "note" }, [
        el("strong", { text: "Scoped snapshot (" + flag + ")" }),
        el("span", { text: ", but it read every facility's connections: nothing below is left out." })]);
    }
    var gaps = el("ul");
    function gap(section, text) { gaps.appendChild(el("li", null, [el("strong", { text: section + ": " }), text])); }
    // The kinds' columns and the single sources' views the scope dropped: the
    // heatmap's own note names the latter one by one.
    var dropped = [];
    if (view.leftOut && view.leftOut.length) {
      dropped.push("no " + view.leftOut.map(function (k) { return kindColumn[k] || k; }).join(" or ") + " column");
    }
    if (view.sourcesUnread && view.sourcesUnread.length) {
      dropped.push("no view of " + units(view.sourcesUnread.length,
        view.sourcesUnread.length === 1 ? "source" : "sources") + " on its own");
    }
    if (dropped.length) {
      gap("Coverage", dropped.join(", and ") + ", since some of those sources' connections are unread");
    }
    if (view.skipped && view.skipped.length) {
      gap("Findings", "the rules under 'Not fully checked' were skipped or ran on part of the network");
    }
    gap("Neighbourhoods", "each facility's neighbourhood leaves out the connections of " + view.unread);
    return el("div", { class: "scope-banner", role: "note" }, [
      el("p", null, [el("strong", { text: "Incomplete: scoped snapshot (" + flag + ")." }),
        " The crawl did not read the connections of " + view.unread + ", so this report leaves out:"]),
      gaps,
      el("p", { text: "A complete snapshot, '" + nowrap("fft network snapshot --scope all") + "', shows all of it." })]);
  }

  function tile(value, label, extra) {
    return el("div", { class: "tile" }, [
      el("div", { class: "value", text: num(value) }),
      el("div", { class: "label", text: label + (extra ? " · " + extra : "") })
    ]);
  }
  // findingsTile's "M suppressed" leads to the Suppressed card, which says by
  // what. It scrolls rather than set the hash: the hash is the neighbourhood's.
  function findingsTile() {
    var t = tile(totalFindings(), "findings");
    var label = t.lastChild;
    // What changed since the baseline, as 'fft network check --baseline'
    // counts it. The baseline file carries no date, so it is named instead.
    if (view.baseline) {
      var b = view.baseline;
      label.appendChild(document.createTextNode(" · " + units(b.counts.new, "new") + ", " +
        units(b.counts.resolved, "resolved") + " since " + b.source));
    }
    if (!view.suppressed) return t;
    label.appendChild(document.createTextNode(" · "));
    if (!hasSuppressions()) {
      label.appendChild(document.createTextNode(units(view.suppressed, "suppressed")));
      return t;
    }
    var a = el("a", { href: "#suppressed", text: units(view.suppressed, "suppressed") });
    a.addEventListener("click", function (e) {
      var card = document.getElementById("suppressed");
      if (!card) return;
      e.preventDefault();
      if (card.scrollIntoView) card.scrollIntoView({ block: "start" });
      card.focus({ preventScroll: true });
    });
    label.appendChild(a);
    return t;
  }
  function hasSuppressions() {
    return !!((view.suppressions && view.suppressions.length) || (view.expiredSuppressions && view.expiredSuppressions.length));
  }
  function totalFindings() {
    return Object.keys(view.findings).reduce(function (s, k) { return s + view.findings[k]; }, 0);
  }

  // configFact names the config file the check followed, and its base, as fft
  // was given them: one config per tenant, so a report says which it used.
  function configFact(d) {
    if (!d.fromFile) return "none; everything was inferred";
    var s = (d.configFile || "a config file") + (d.configBase ? ", extending " + d.configBase : "");
    return s + "; " + units(d.expectations, d.expectations === 1 ? "expectation" : "expectations") + ", " +
      units(d.suppressions, d.suppressions === 1 ? "suppression" : "suppressions") + " in force";
  }
  var decided = el("section", { class: "card" }, [el("h2", { text: "What the check assumed" })]);
  var facts = el("dl", { class: "facts" });
  function fact(term, value) { facts.appendChild(el("dt", { text: term })); facts.appendChild(el("dd", null, [value])); }
  if (view.decided.hubCut) {
    fact("Hubs", units(view.counts.hubs, "facilities") + " whose connections reach " + num(view.decided.hubCut) +
      " or more online facilities, " + view.decided.hubJump.toFixed(1) + "× the next one down");
  } else {
    fact("Hubs", view.counts.hubs ? units(view.counts.hubs, "facilities") + ", as the config file pins them" :
      "none: no facility's connections reach far more facilities than the rest");
  }
  if (view.decided.hubs.length) {
    var details = el("details", null, [el("summary", { text: "Show the hubs" }),
      el("p", { class: "note", text: view.decided.hubs.join(", ") +
        (view.decided.hubs.length < view.counts.hubs ? " …" : "") })]);
    fact("", details);
  }
  fact("Peer groups", "stores grouped by " + view.decided.peerBy + ": " + units(view.peers.length, "groups"));
  // Worded as fft network check words it on stderr, from the source Go decided:
  // declared profiles carry no orders, which is not a snapshot without any.
  var profilesFrom = {
    declared: "as the config declares them",
    orders: "from " + num(view.decided.routedOrders || 0) + " routed orders",
    connections: "one per tag value a connection asks for (the snapshot has no routed orders)"
  };
  fact("Order profiles", units(view.profiles.length, "kinds") + " of order, " +
    (profilesFrom[view.decided.profilesFrom] || profilesFrom.connections));
  fact("Config file", configFact(view.decided));
  if (view.scope) {
    // Branches on view.unread exactly as scopeBanner does: a scope that still
    // read every facility's connections left nothing out, and saying otherwise
    // here would contradict the banner above.
    fact("Snapshot scope", "--scope " + view.scope + (view.unread
      ? ": the crawl read every facility, but not the connections of " + view.unread +
        ", so the rules and columns that need them are left out (the banner above lists them)"
      : ", but every facility's connections were read, so nothing is left out"));
  }
  decided.appendChild(facts);
  app.appendChild(decided);

  // A rule that did not run found nothing, and must not look like one that ran
  // and found nothing: the skipped ones are named, with why.
  if (view.skipped && view.skipped.length) {
    var skippedList = el("ul", { class: "rules" });
    view.skipped.forEach(function (s) {
      skippedList.appendChild(el("li", null, [el("code", { text: s.rule }),
        el("span", { text: " " + (s.partial ? "ran on part of the network only: " : "not checked: ") + s.reason })]));
    });
    app.appendChild(el("section", { class: "card" }, [el("h2", { text: "Not fully checked" }), skippedList]));
  }

  if (view.expectations && view.expectations.length) app.appendChild(expectationsCard());
  if (Object.keys(view.findings).length || (view.baseline && view.baseline.resolved.length)) app.appendChild(findingsByRule());

  // --- Findings by rule -------------------------------------------------------

  // findingsByRule lists every finding of the check under its rule, as fft
  // worked them out: the page groups and filters them, and decides nothing. A
  // rule's rows are built when it is opened, and a long list shows its first
  // FINDINGS_SHOWN until asked for the rest, so a check with thousands of
  // findings does not build thousands of rows up front. Against a baseline,
  // each new finding is marked and each rule lists what it no longer finds,
  // both as 'fft network check --baseline' decided them.
  function findingsByRule() {
    var FINDINGS_SHOWN = 50;
    var list = view.findingList || [];
    var base = view.baseline || null;
    var own = Object.prototype.hasOwnProperty;
    var byRule = {}, order = [], resolvedBy = {};
    list.forEach(function (f, i) {
      if (!own.call(byRule, f.rule)) { byRule[f.rule] = []; order.push(f.rule); }
      byRule[f.rule].push(i);
    });
    Object.keys(view.findings).forEach(function (r) {
      if (!own.call(byRule, r)) { byRule[r] = []; order.push(r); }
    });
    (base ? base.resolved : []).forEach(function (f) {
      if (!own.call(byRule, f.rule)) { byRule[f.rule] = []; order.push(f.rule); }
      if (!own.call(resolvedBy, f.rule)) resolvedBy[f.rule] = [];
      resolvedBy[f.rule].push(f);
    });
    function resolvedOf(r) {
      var cut = base && base.resolvedCut && own.call(base.resolvedCut, r) ? base.resolvedCut[r] : 0;
      return { list: own.call(resolvedBy, r) ? resolvedBy[r] : [], cut: cut };
    }
    function isNew(f) { return f.baseline === "new"; }
    var profileByName = {};
    view.profiles.forEach(function (p, k) { profileByName["=" + p.name] = k; });
    function facilityOf(label) { return own.call(view.facilities, label) ? view.facilities[label] : null; }

    var card = el("section", { class: "card", id: "findings" }, [el("h2", { text: "Findings by rule" })]);
    var filter = el("select", { "aria-label": "Rule" }, [el("option", { value: "", text: "Every rule" })]);
    order.forEach(function (r) { filter.appendChild(el("option", { value: r, text: r + " (" + num(view.findings[r] || 0) + ")" })); });
    var search = el("input", { type: "search", placeholder: "Facility or name", "aria-label": "Search the findings by facility or name" });
    var onlyNew = base ? el("input", { type: "checkbox" }) : null;
    card.appendChild(el("div", { class: "controls" }, [filter, search,
      onlyNew ? el("label", { class: "only-new" }, [onlyNew, "Only new"]) : null]));
    if (base) card.appendChild(baselineNote());
    var status = el("p", { class: "note", "aria-live": "polite" });
    card.appendChild(status);

    var groups = order.map(function (r) {
      var res = resolvedOf(r);
      var g = { rule: r, all: byRule[r], shown: byRule[r], resolved: res.list, resolvedShown: res.list, resolvedCut: res.cut,
        showAll: false, showAllResolved: false, drawn: false };
      g.count = el("span", { class: "count", text: num(view.findings[r] || 0) });
      g.matched = el("span", { class: "note" });
      g.body = el("div", { class: "finding-list" });
      var summary = el("summary", null, [g.count, el("code", { text: r })]);
      if (base) {
        var fresh = g.all.filter(function (i) { return isNew(list[i]); }).length;
        if (fresh) summary.appendChild(el("span", { class: "badge new", text: units(fresh, "new") }));
        if (res.list.length + res.cut) summary.appendChild(el("span", { class: "note", text: units(res.list.length + res.cut, "resolved") }));
      }
      summary.appendChild(document.createTextNode(" "));
      summary.appendChild(g.matched);
      g.node = el("details", { class: "rule-findings" }, [summary, g.body]);
      g.node.addEventListener("toggle", function () { if (g.node.open && !g.drawn) drawGroup(g); });
      card.appendChild(g.node);
      return g;
    });
    card.appendChild(el("p", { class: "note", text: "Open a rule to list its findings, each with its evidence and what to look at first. " +
      "'fft network check' reports the same ones, and is the gate." }));

    // baselineNote says what the page was compared with, and what of the
    // baseline it could not compare, in the words of 'check --baseline'.
    function baselineNote() {
      var c = base.counts;
      var text = "Compared with the baseline " + base.source + ": " + units(c.new, "new") + ", " +
        units(c.unchanged, "unchanged") + ", " + units(c.resolved, "resolved") + ".";
      if (base.notCompared) text += " " + plural(base.notCompared, "finding") + " of the baseline not compared: their rule did not run in full.";
      if (base.nowSuppressed) text += " " + plural(base.nowSuppressed, "finding") + " of the baseline now suppressed by the config.";
      if (base.resolvedCut) text += " Some resolved findings are left out to keep the page small; 'fft network check --baseline' lists them all.";
      return el("p", { class: "note", text: text });
    }

    function matches(f, q) {
      if (!q) return true;
      var labels = [f.subject].concat(f.facilities || []);
      return labels.some(function (label) {
        var vf = facilityOf(label);
        return label.toLowerCase().indexOf(q) >= 0 || (vf && vf.name && vf.name.toLowerCase().indexOf(q) >= 0);
      });
    }
    function apply() {
      var q = search.value.trim().toLowerCase(), only = filter.value, fresh = !!(onlyNew && onlyNew.checked), total = 0, resolved = 0;
      groups.forEach(function (g) {
        g.shown = g.all.filter(function (i) { return matches(list[i], q) && (!fresh || isNew(list[i])); });
        // What is resolved is no news of the kind "only new" asks for.
        g.resolvedShown = fresh ? [] : g.resolved.filter(function (f) { return matches(f, q); });
        // The findings cut to keep the page small are still resolved: when
        // nothing narrows the list they count, as drawResolved counts them, so
        // the status line and the list's own heading agree on the number.
        var rs = g.resolvedShown.length;
        if (!fresh && rs === g.resolved.length) rs += g.resolvedCut;
        var narrowed = q || fresh;
        var visible = (!only || only === g.rule) && (!narrowed || g.shown.length > 0 || g.resolvedShown.length > 0);
        g.node.hidden = !visible;
        // The resolved list is searched too, so what it matches is counted: a
        // search that finds only a resolved finding must not say "0 matching".
        g.matched.textContent = narrowed ? units(g.shown.length, "matching") +
          (g.resolvedShown.length ? ", " + units(rs, "resolved") : "") : "";
        if (visible) { total += g.shown.length; resolved += rs; }
        // A filter or search names what the reader wants to see: show it open.
        if (visible && (only || narrowed)) g.node.open = true;
        g.drawn = false;
        if (g.node.open) drawGroup(g);
      });
      var text = units(total, total === 1 ? "finding" : "findings") + (total === 1 ? " matches." : " match.");
      // Findings the baseline had and the check no longer makes: named apart,
      // as they are not what the check reports now.
      if (resolved) text = (total ? text + " " : "") + units(resolved, resolved === 1 ? "resolved finding" : "resolved findings") +
        (resolved === 1 ? " matches." : " match.");
      status.textContent = q || only || fresh ? text : "";
    }
    filter.addEventListener("change", apply);
    search.addEventListener("input", apply);
    if (onlyNew) onlyNew.addEventListener("change", apply);

    function drawGroup(g) {
      g.drawn = true;
      g.body.textContent = "";
      drawCurrent(g);
      if (g.resolvedShown.length) drawResolved(g);
    }

    function drawCurrent(g) {
      var fs = g.shown.map(function (i) { return list[i]; });
      if (!fs.length) {
        var text = "The findings themselves are not in this report's data; 'fft network check' lists them.";
        if (g.all.length) text = "No " + (onlyNew && onlyNew.checked ? "new " : "") + "finding of this rule matches.";
        else if (!view.findings[g.rule]) text = "The check finds nothing of this rule now.";
        g.body.appendChild(el("p", { class: "note", text: text }));
        return;
      }
      // Most rules give every finding the same next step: say it once.
      var next = fs.every(function (f) { return f.next === fs[0].next; }) ? fs[0].next : null;
      if (next) g.body.appendChild(el("p", { class: "next" }, [el("strong", { text: "Next: " }), next]));
      var heads = ["Subject", "Name", "Detail"];
      var withEvidence = fs.some(function (f) { return evidenceLines(f).length; });
      var withProfiles = fs.some(function (f) { return f.profiles && f.profiles.length; });
      if (withEvidence) heads.push("Evidence");
      if (withProfiles) heads.push("Kinds of order");
      var rows = el("tbody");
      var shown = g.showAll ? fs : fs.slice(0, FINDINGS_SHOWN);
      shown.forEach(function (f) {
        var vf = facilityOf(f.subject);
        // One child per cell, so the phone layout's two-column grid keeps the
        // next step in the value column rather than under the label.
        var text = el("span", null, [el("span", { text: f.detail })]);
        if (!next && f.next) text.appendChild(el("span", { class: "next" }, [el("strong", { text: "Next: " }), f.next]));
        var detail = el("td", { class: "detail" }, [text]);
        var subject = subjectOf(f);
        if (isNew(f)) subject.appendChild(el("span", { class: "badge new", text: "new" }));
        var cells = [el("td", { class: "id" }, [subject]), el("td", { text: vf && vf.name ? vf.name : "" }), detail];
        if (withEvidence) cells.push(el("td", { class: "evidence" }, [evidenceOf(f)]));
        if (withProfiles) cells.push(el("td", null, [profilesOf(f)]));
        rows.appendChild(labelled(heads, cells));
      });
      g.body.appendChild(listTable(heads, rows));
      if (shown.length < fs.length) {
        var more = el("button", { type: "button", class: "show-all", text: "Show all " + num(fs.length) });
        more.addEventListener("click", function () { g.showAll = true; drawGroup(g); });
        g.body.appendChild(el("p", { class: "note" }, ["Showing " + num(shown.length) + " of " + num(fs.length) + ". ", more]));
      }
    }

    // drawResolved is the rule's findings of the baseline that the check no
    // longer makes, folded away: they are what got better, not what to do.
    function drawResolved(g) {
      var fs = g.resolvedShown;
      var narrowed = fs.length < g.resolved.length;
      var total = narrowed ? fs.length : fs.length + g.resolvedCut;
      var box = el("details", { class: "resolved" }, [
        el("summary", { text: "Resolved since the baseline: " + units(total, total === 1 ? "finding" : "findings") })]);
      // A search that matches some opens them, as it opens the rule; and a
      // redraw keeps them as the reader left them.
      box.open = g.resolvedOpen || narrowed;
      box.addEventListener("toggle", function () { g.resolvedOpen = box.open; });
      var heads = ["Subject", "Name", "Detail"];
      var withProfiles = fs.some(function (f) { return f.profiles && f.profiles.length; });
      if (withProfiles) heads.push("Kinds of order");
      var rows = el("tbody");
      var shown = g.showAllResolved ? fs : fs.slice(0, FINDINGS_SHOWN);
      shown.forEach(function (f) {
        var vf = facilityOf(f.subject);
        var cells = [el("td", { class: "id" }, [subjectOf(f)]), el("td", { text: vf && vf.name ? vf.name : "" }),
          el("td", { class: "detail", text: f.detail })];
        if (withProfiles) cells.push(el("td", null, [profilesOf(f)]));
        rows.appendChild(labelled(heads, cells));
      });
      if (shown.length) box.appendChild(listTable(heads, rows));
      if (shown.length < fs.length) {
        var more = el("button", { type: "button", class: "show-all", text: "Show all " + num(fs.length) });
        more.addEventListener("click", function () { g.showAllResolved = true; drawGroup(g); });
        box.appendChild(el("p", { class: "note" }, ["Showing " + num(shown.length) + " of " + num(fs.length) + ". ", more]));
      }
      if (g.resolvedCut && !narrowed) {
        box.appendChild(el("p", { class: "note", text: "… and " + units(g.resolvedCut, "more") +
          ", left out to keep the page small. 'fft network check --baseline' lists them all." }));
      }
      g.body.appendChild(box);
    }

    // subjectOf is the finding's subject: a facility, linked to its
    // connections when the page explains it; a kind of order, by the name the
    // page gives it; or the reference or id the check reported, as it is.
    function subjectOf(f) {
      var box = el("span", { class: "subject" });
      var k = profileByName["=" + f.subject];
      if (k !== undefined && !facilityOf(f.subject)) {
        var p = view.profiles[k];
        box.appendChild(el("span", { text: profileLabel(p) }));
        if (p.alias) box.appendChild(el("code", { text: " " + profileWritten(p), title: p.name }));
        return box;
      }
      box.appendChild(subjectLink(f.subject, firstColumn(f)));
      var others = (f.facilities || []).filter(function (l) { return l !== f.subject; });
      if (others.length) box.appendChild(el("span", { class: "note", text: " with " + others.join(", ") }));
      return box;
    }
    function firstColumn(f) {
      for (var j = 0; f.profiles && j < f.profiles.length; j++) {
        var k = profileByName["=" + f.profiles[j]];
        if (k !== undefined) return k;
      }
      return 0;
    }
    // A link only where the neighbourhood section is on the page to answer
    // it: the page leaves it out when there is no coverage to draw.
    function subjectLink(label, profile) {
      var code = el("code", { text: label });
      if (!own.call(view.neighbourhoods || {}, label) || !document.getElementById("neighbourhood")) return code;
      return el("a", { href: hashFor(label, profile), title: "Show the connections that could lead to " + label }, [code]);
    }
    function profilesOf(f) {
      var box = el("span");
      (f.profiles || []).forEach(function (name, j) {
        var k = profileByName["=" + name];
        if (j) box.appendChild(document.createTextNode("; "));
        box.appendChild(el("span", { text: k !== undefined ? profileLabel(view.profiles[k]) : name }));
      });
      return box;
    }

    function evidenceOf(f) {
      var box = el("span");
      evidenceLines(f).forEach(function (line) {
        box.appendChild(el("span", { class: "ev" }, [el("span", { class: "k", text: line[0] + ": " }), line[1]]));
      });
      return box;
    }
    // evidenceLines picks, for the rules where some evidence is the point, that
    // evidence first and by a readable name; any other key follows as it is.
    var evidenceNames = {
      "offline-ref": [["closedSince", "closed since"], ["state", "state"], ["status", "status"], ["connections", "connections"]],
      "facility-ungrouped": [["peersInGroups", "peersInGroups"], ["peerGroup", "peer group"], ["peerShare", "grouped peers"]],
      "config-drift": [["pinned", "pinned"], ["orders", "routed orders"], ["reach", "reaches"], ["heuristicCut", "hub cut"]]
    };
    function evidenceLines(f) {
      var ev = f.evidence || {}, cut = f.cut || {}, lines = [], seen = {};
      var add = function (key, name) {
        seen[key] = true;
        if (!own.call(ev, key)) return;
        var text = evidenceText(ev[key]);
        if (text === "") return;
        if (own.call(cut, key)) text += " and " + units(cut[key], "more");
        lines.push([name, text]);
      };
      (own.call(evidenceNames, f.rule) ? evidenceNames[f.rule] : []).forEach(function (kn) { add(kn[0], kn[1]); });
      Object.keys(ev).forEach(function (key) { if (!seen[key]) add(key, key); });
      return lines;
    }
    function evidenceText(v) {
      if (v === null || v === undefined) return "";
      if (Array.isArray(v)) return v.map(evidenceText).filter(function (s) { return s !== ""; }).join(", ");
      if (typeof v === "object") {
        return Object.keys(v).map(function (k) {
          var inner = v[k];
          if (typeof inner === "number") return k + " (" + num(inner) + ")";
          return k + " " + evidenceText(inner);
        }).join(", ");
      }
      if (typeof v === "number") return num(v);
      return String(v);
    }

    return card;
  }

  // --- Suppressions -----------------------------------------------------------

  if (hasSuppressions()) app.appendChild(suppressedCard());

  function suppressedCard() {
    var live = view.suppressions || [], expired = view.expiredSuppressions || [];
    var card = el("section", { class: "card", id: "suppressed", tabindex: "-1" }, [el("h2", { text: "Suppressed" })]);
    if (live.length) {
      card.appendChild(el("p", { class: "note", text: plural(view.suppressed, "finding") + " suppressed by " +
        plural(live.length, "suppression") + " in force. A finding counts for the first suppression in the file " +
        "that accepts it. “Ends in” is counted from the day this page is opened." }));
      card.appendChild(suppressionTable(live, true));
    } else {
      card.appendChild(el("p", { class: "note", text: "No suppression is in force." }));
    }
    if (expired.length) {
      card.appendChild(el("details", null, [
        el("summary", { text: plural(expired.length, "expired suppression") + ": they suppress nothing; renew or remove them" }),
        suppressionTable(expired, false)
      ]));
    }
    return card;
  }

  function suppressionTable(list, inForce) {
    var heads = inForce ? ["Rule", "Matches", "Reason", "Until", "Findings"] : ["Rule", "Matches", "Reason", "Until"];
    var body = el("tbody");
    list.forEach(function (s) {
      var ends = inForce ? endsLabel(daysLeft(s.until)) : null;
      // One child per cell, as the phone layout's grid wants.
      var until = el("span", null, [el("span", { class: "date", text: s.until || "–" }),
        ends ? el("span", { class: "ends", text: ends }) : null]);
      var cells = [
        el("td", { class: "id" }, [el("code", { text: s.rule })]),
        el("td", { class: "wrap matches" }, spellCategories(s.matches, (s.categories || []).map(function (c) {
          return { word: c.ref, category: c };
        }))),
        el("td", { class: "wrap", text: s.reason }),
        el("td", { class: "until" }, [until])
      ];
      if (inForce) cells.push(el("td", { class: "num", text: num(s.count) }));
      body.appendChild(labelled(heads, cells));
    });
    return listTable(heads, body);
  }

  // daysLeft is how many days from the day the page is opened to a
  // suppression's last day, on the reader's calendar: the view holds no clock,
  // so "ends soon" is the reader's today, not the day the report was drawn.
  function daysLeft(until) {
    var m = /^(\d{4})-(\d{2})-(\d{2})$/.exec(until || "");
    if (!m) return null;
    var now = new Date();
    var today = Date.UTC(now.getFullYear(), now.getMonth(), now.getDate());
    return Math.round((Date.UTC(+m[1], +m[2] - 1, +m[3]) - today) / 86400000);
  }
  function endsLabel(days) {
    if (days === null || days > 30) return null;
    if (days < 0) return "ended since this report was drawn";
    if (days === 0) return "ends today";
    if (days === 1) return "ends tomorrow";
    return "ends in " + units(days, "days");
  }
  function plural(n, noun) { return units(n, noun + (n === 1 ? "" : "s")); }

  // --- Expectations -----------------------------------------------------------

  // expectationsCard lists every expectation in force with how many of its
  // stores hold and fail it. fft counted both from the check's own expect
  // findings, so they are the numbers 'fft network check' gives; the page only
  // orders the rows, failing ones first, and draws a row's stores when it is
  // opened.
  function expectationsCard() {
    var own = Object.prototype.hasOwnProperty;
    var list = view.findingList || [];
    // The heatmap and the neighbourhood are drawn only where there is coverage.
    var drawsCoverage = view.peers.length > 0 && view.profiles.length > 0 && view.coverage.length > 0;
    var profileByName = {};
    view.profiles.forEach(function (p, k) { profileByName["=" + p.name] = k; });
    var heads = ["Expectation", "Stores", "Holds", "Fails", "Example stores", "Details"];

    var open = [], held = [];
    view.expectations.forEach(function (e) { (e.fails || e.skipped ? open : held).push(e); });
    var card = el("section", { class: "card", id: "expectations" }, [el("h2", { text: "Expectations" })]);
    card.appendChild(el("p", { class: "note", text: plural(view.expectations.length, "expectation") + " in force: " +
      units(open.filter(function (e) { return e.fails; }).length, "failing") +
      (open.some(function (e) { return e.skipped; }) ? ", some not checked" : "") + ". " +
      "Holds and fails count the stores each is about, as the expect findings of 'fft network check' do." +
      (view.baseline ? " New and resolved count those findings against the baseline " + view.baseline.source + "." : "") }));
    if (open.length) card.appendChild(table(open));
    if (held.length) {
      card.appendChild(el("details", { class: "held" }, [
        el("summary", { text: plural(held.length, "expectation") + " " + (held.length === 1 ? "holds" : "hold") +
          " for every store" + (held.some(function (e) { return e.suppressed; }) ? " but suppressed ones" : "") }),
        table(held)
      ]));
    }
    return card;

    function table(es) {
      var body = el("tbody");
      es.forEach(function (e) { row(e, body); });
      return listTable(heads, body);
    }

    function row(e, body) {
      var about = el("span", { class: "expectation" }, [el("code", { text: e.name })]);
      if (e.requires && e.requires.length) about.appendChild(el("span", { class: "line note", text: e.requires.join("; ") }));
      if (e.scoped) {
        about.appendChild(el("span", { class: "line note", text: "Kinds of order: " + (e.profiles && e.profiles.length ?
          e.profiles.map(function (k) { return kindText(view.profiles[k]); }).join("; ") :
          "none of this snapshot's, so it was checked for none") }));
      }
      if (e.skipped) about.appendChild(el("span", { class: "line skipped", text: "Not checked: " + e.skipped }));
      if (e.source && drawsCoverage) about.appendChild(el("span", { class: "line" }, [heatmapLink(e.source)]));

      var fails = el("span", null, [el("span", { text: num(e.fails) })]);
      if (e.suppressed) fails.appendChild(el("span", { class: "line note", text: units(e.suppressed, "suppressed") }));
      if (e.baseline && e.baseline.new) {
        fails.appendChild(el("span", { class: "line" }, [el("span", { class: "badge new", text: plural(e.baseline.new, "new finding") })]));
      }
      if (e.baseline && e.baseline.resolved) {
        fails.appendChild(el("span", { class: "line note", text: plural(e.baseline.resolved, "resolved finding") }));
      }
      var examples = el("span");
      (e.stores || []).filter(function (s) { return s.findings && s.findings.length; }).slice(0, 3).forEach(function (s, k) {
        if (k) examples.appendChild(document.createTextNode(", "));
        examples.appendChild(storeLink(s));
      });

      var stores = el("tr", { class: "expect-stores", hidden: "" });
      var more = el("td", { class: "details" });
      if (e.stores && e.stores.length) {
        var toggle = el("button", { type: "button", class: "show-all", "aria-expanded": "false",
          text: "Details", "aria-label": "Show the stores that fail " + e.name });
        var drawn = false;
        toggle.addEventListener("click", function () {
          var show = stores.hidden;
          if (show && !drawn) { drawn = true; drawStores(e, stores); }
          stores.hidden = !show;
          toggle.setAttribute("aria-expanded", String(show));
          toggle.textContent = show ? "Hide" : "Details";
        });
        more.appendChild(toggle);
      }
      body.appendChild(labelled(heads, [
        el("td", { class: "wrap" }, [about]),
        el("td", { class: "for", text: e.for }),
        el("td", { class: "num", text: e.skipped ? "–" : num(e.holds) }),
        el("td", { class: "num" }, [fails]),
        el("td", null, [examples]),
        more
      ]));
      body.appendChild(stores);
    }

    // drawStores fills a row's store list: each store with the check's own
    // detail, or, when a suppression accepted it, the suppression's reason.
    function drawStores(e, tr) {
      var td = el("td", { colspan: String(heads.length) });
      var sh = ["Store", "Name", "Why", "Kinds of order"];
      var body = el("tbody");
      e.stores.forEach(function (s) {
        var why = el("span");
        var kinds = [];
        (s.findings || []).forEach(function (i) {
          var f = list[i];
          if (!f) return;
          why.appendChild(el("span", { class: "line", text: reason(e, f.detail) }));
          kinds = kinds.concat(f.profiles || []);
        });
        (s.suppressed || []).forEach(function (f) {
          var by = (view.suppressions || [])[f.by];
          why.appendChild(el("span", { class: "line" }, [el("span", { class: "tag", text: "suppressed" }), " " + reason(e, f.detail)]));
          if (by) why.appendChild(el("span", { class: "line note", text: "Accepted until " + (by.until || "–") + ": " + by.reason }));
          kinds = kinds.concat(f.profiles || []);
        });
        var vf = own.call(view.facilities, s.store) ? view.facilities[s.store] : null;
        var id = el("span", null, [storeLink(s)]);
        if ((s.findings || []).some(function (i) { return list[i] && list[i].baseline === "new"; })) {
          id.appendChild(el("span", { class: "badge new", text: "new" }));
        }
        body.appendChild(labelled(sh, [
          el("td", { class: "id" }, [id]),
          el("td", { text: vf && vf.name ? vf.name : "" }),
          el("td", { class: "wrap" }, [why]),
          el("td", { class: "wrap" }, [kindsOf(e, unique(kinds))])
        ]));
      });
      td.appendChild(listTable(sh, body));
      if (e.more) {
        td.appendChild(el("p", { class: "note", text: "… and " + units(e.more, "more") + ". 'fft network check' lists them all." }));
      }
      tr.appendChild(td);
    }

    // kindsOf is the kinds of order a store fails: "all N kinds of order" when
    // they are every kind the expectation covers (a scoped one covers its
    // profiles, any other every profile), else each by its short name with the
    // written form on hover, as the Findings list gives them.
    function kindsOf(e, names) {
      var box = el("span");
      var covered = e.scoped ? (e.profiles || []) : view.profiles.map(function (_, k) { return k; });
      var failed = {};
      names.forEach(function (n) { failed[n] = true; });
      var all = covered.length > 1 && covered.every(function (k) { return failed[view.profiles[k].name]; });
      if (all) {
        box.appendChild(document.createTextNode("all " + num(covered.length) + " kinds of order"));
        return box;
      }
      names.forEach(function (name, j) {
        var k = profileByName["=" + name];
        if (j) box.appendChild(document.createTextNode("; "));
        box.appendChild(el("span", k !== undefined ? { text: profileLabel(view.profiles[k]), title: profileWritten(view.profiles[k]) } : { text: name }));
      });
      return box;
    }

    // reason is a finding's detail without the expectation's name it opens
    // with, which the row already shows: "HUB-02 does not reach it".
    function reason(e, detail) {
      var prefix = e.name + ": ";
      return detail.indexOf(prefix) === 0 ? detail.slice(prefix.length) : detail;
    }
    function unique(xs) { return xs.filter(function (x, k) { return xs.indexOf(x) === k; }); }
    // kindText is a kind of order by the name the page gives it, with the
    // config's own spelling beside an alias, so it reads as profiles: wrote it.
    function kindText(p) {
      return profileLabel(p) + (p.alias && profileWritten(p) !== p.alias ? " (" + profileWritten(p) + ")" : "");
    }
    // storeLink is the store, linked to its connections where the page explains
    // it, at the first kind of order it fails.
    function storeLink(s) {
      var code = el("code", { text: s.store });
      if (!drawsCoverage || !own.call(view.neighbourhoods || {}, s.store)) return code;
      var profile = 0;
      var f = (s.findings || []).length ? list[s.findings[0]] : (s.suppressed || [])[0];
      var first = f && f.profiles && f.profiles.length ? profileByName["=" + f.profiles[0]] : undefined;
      if (first !== undefined) profile = first;
      return el("a", { href: hashFor(s.store, profile), title: "Show the connections that could lead to " + s.store }, [code]);
    }
    // heatmapLink shows the matrix of the expectation's sources. It scrolls
    // rather than set the hash: the hash is the neighbourhood's.
    function heatmapLink(source) {
      var a = el("a", { href: "#", text: "Show its sources on the heatmap" });
      a.addEventListener("click", function (ev) {
        ev.preventDefault();
        chooseSource(source);
        if (heat.scrollIntoView) heat.scrollIntoView({ block: "start" });
      });
      return a;
    }
  }

  // --- Coverage heatmap -------------------------------------------------------

  if (!view.peers.length || !view.profiles.length) {
    app.appendChild(el("section", { class: "card" }, [el("h2", { text: "Coverage" }),
      el("p", { class: "note", text: "The network has no stores or no kinds of order to compare, so there is no coverage to draw." })]));
    return;
  }
  if (!view.coverage.length) {
    app.appendChild(el("section", { class: "card" }, [el("h2", { text: "Coverage" }),
      el("p", { class: "note", text: "The snapshot's scope left out connections every coverage column needs, so there is no coverage to draw." })]));
    return;
  }

  // state is everything the reader chose on the heatmap: the source its
  // matrix is of, by CoverageMatrix.source, and the cell. A cell is [peer,
  // profile], by index, whether its column is folded or not, so it stays the
  // same cell when the reader folds or unfolds the columns. expanded says every
  // kind of order has a column of its own. limit is the transit limit the cells
  // count at, an index into view.transitLimits; -1 is any transit time. It
  // stays when the source changes, as a promise is the reader's question, not
  // the source's.
  var state = { source: view.coverage[0].source, cell: null, expanded: false, limit: -1 };
  var heat = el("section", { class: "card" });
  app.appendChild(heat);
  var detail = el("section", { class: "card", id: "detail" });
  app.appendChild(detail);
  var nb = el("section", { class: "card", id: "neighbourhood" });
  app.appendChild(nb);

  function matrix() {
    for (var i = 0; i < view.coverage.length; i++) if (view.coverage[i].source === state.source) return view.coverage[i];
    return view.coverage[0];
  }
  function chooseSource(source) { state.source = source; state.cell = null; drawHeat(); drawDetail(); }

  // sourcePicker is the kinds as a segmented control, then a list for each
  // other block of sources: there may be dozens of hubs.
  function sourcePicker(m) {
    var seg = el("div", { class: "segmented", role: "group", "aria-label": "Kind of source" });
    var controls = el("div", { class: "controls" }, [seg]);
    view.coverage.forEach(function (c) {
      if (c.group !== "kinds") return;
      var b = el("button", { type: "button", "aria-pressed": String(c.source === m.source), text: c.label });
      b.addEventListener("click", function () { chooseSource(c.source); });
      seg.appendChild(b);
    });
    sourceGroups.forEach(function (g) {
      var members = view.coverage.filter(function (c) { return c.group === g[0]; });
      if (!members.length) return;
      var select = el("select", { "aria-label": g[1] }, [el("option", { value: "", text: "—" })]);
      members.forEach(function (c) {
        var o = el("option", { value: c.source, text: c.label });
        if (c.source === m.source) o.selected = true;
        select.appendChild(o);
      });
      select.addEventListener("change", function () {
        chooseSource(select.value || view.coverage[0].source);
      });
      controls.appendChild(el("label", { class: "picker" + (m.group === g[0] ? " active" : "") },
        [el("span", { text: g[1] }), select]));
    });
    return controls;
  }

  // fromName names a left-out source by its --from argument where it has one: a
  // role's label is a bare name that 'coverage --from' reads as a facility id,
  // and answers with an empty table, not an error.
  function fromName(s, flag) {
    if (s.from) return (flag ? "--from " : "") + s.from;
    return s.label + (flag ? " (" + (s.group === "expectations" ? "the sources its reachableFrom names" :
      "no --from spelling: name its facilities") + ")" : "");
  }
  // leftOut says which sources have no matrix, so one missing from the picker
  // is never taken for one the page forgot.
  function leftOut() {
    var parts = [];
    if (view.sourcesOmitted && view.sourcesOmitted.length) {
      parts.push(units(view.sourcesOmitted.length, "more") + " sources are left out, to keep the page small. " +
        "'fft network coverage --from <source>' measures any of them: " +
        view.sourcesOmitted.map(function (s) { return fromName(s, true); }).join("; ") + ".");
    }
    if (view.sourcesUnread && view.sourcesUnread.length) {
      parts.push("No view of " + view.sourcesUnread.map(function (s) { return fromName(s, false); }).join("; ") +
        ": the snapshot's scope did not read their connections.");
    }
    return parts.length ? el("p", { class: "note", text: parts.join(" ") }) : null;
  }

  // columns are the heatmap's columns, each the kinds of order it stands for,
  // as indices into view.profiles. fft folded the ones whose cells are the same
  // in every group (CoverageMatrix.folds), as 'fft network coverage' prints
  // such rows as one line; expanded, each has its own, as it had before folding.
  function columns(m) {
    var folds = foldsOf(m);
    if (state.expanded || !folds) return view.profiles.map(function (p, k) { return [k]; });
    return folds;
  }
  // foldsOf are the matrix's folds at the chosen limit: a column that misses
  // the same stores at any transit time may not within two days.
  function foldsOf(m) {
    var w = within(m);
    return w ? w.folds : m.folds;
  }
  function columnOf(m, pi) {
    var cols = columns(m);
    for (var k = 0; k < cols.length; k++) if (cols[k].indexOf(pi) >= 0) return cols[k];
    return [pi];
  }
  // foldLabel names a column's kinds of order the way 'fft network coverage'
  // names a folded line (profileCell): every profile, or the first three.
  function foldLabel(fold) {
    if (fold.length > 1 && fold.length === view.profiles.length) return "every profile";
    var names = fold.map(function (k) { return profileLabel(view.profiles[k]); });
    if (names.length <= 3) return names.join(", ");
    return names.slice(0, 3).join(", ") + " +" + num(names.length - 3) + " more";
  }
  function foldNames(fold) {
    return fold.map(function (k) {
      var p = view.profiles[k];
      return p.alias ? p.alias + " (" + profileWritten(p) + ")" : profileWritten(p);
    });
  }
  // foldCategories says the categories of a fold's kinds once per distinct
  // set: kinds of one config mostly share them, and a line per kind would push
  // the stores a cell was opened for below the first screen.
  function foldCategories(fold) {
    var groups = [], bySig = {};
    fold.forEach(function (k) {
      var sig = JSON.stringify((view.profiles[k].categoryRefs || []).map(function (c) { return [c.ref, c.id]; }));
      if (!Object.prototype.hasOwnProperty.call(bySig, sig)) { bySig[sig] = []; groups.push(bySig[sig]); }
      bySig[sig].push(k);
    });
    var notes = [];
    groups.forEach(function (ks) {
      var p = view.profiles[ks[0]];
      var note = groups.length === 1 ?
        categoryNote(p, null, "(all " + num(fold.length) + ")") :
        categoryNote(p, ks.map(function (k) { return profileLabel(view.profiles[k]); }).join("; "));
      if (note) notes.push(note);
    });
    return notes;
  }
  // foldTitle is a folded column's tooltip: each kind of order, then the
  // categories it declares with their names, as a one-profile column's
  // profileTitle gives them.
  function foldTitle(fold) {
    var names = foldNames(fold), lines = [];
    fold.forEach(function (k, i) {
      lines.push(names[i]);
      (view.profiles[k].categoryRefs || []).forEach(function (c) {
        if (c.name) lines.push("  " + c.ref + ": " + c.name);
      });
    });
    return lines.join("\n");
  }
  // foldToggle unfolds the columns, and folds them back; a matrix whose
  // columns all differ has nothing to fold and gets none.
  function foldToggle(m) {
    var folds = foldsOf(m);
    if (!folds || folds.length === view.profiles.length) return null;
    var b = el("button", { type: "button", class: "toggle", "aria-pressed": String(state.expanded),
      text: "Show every profile" });
    b.addEventListener("click", function () { state.expanded = !state.expanded; drawHeat(); drawDetail(); });
    return b;
  }

  // --- Transit limits ---------------------------------------------------------

  // within is the matrix counted at the chosen transit limit
  // (CoverageMatrix.within), or null at any transit time.
  function within(m) { return state.limit >= 0 && m.within ? m.within[state.limit] : null; }
  function limitDays() { return view.transitLimits[state.limit]; }
  // daysText is a transit time as the page writes it; the number in a command
  // is the limit as JavaScript prints it, which round-trips, where num rounds.
  function daysText(d) { return units(d, d === 1 ? "day" : "days"); }
  function limitArg() { return String(limitDays()); }
  // transitText is a cell's transit range, as 'fft network coverage' prints a
  // row's: "1–2 d", never broken across lines.
  function transitText(t) { return t.minTransitDays === t.maxTransitDays ? units(t.minTransitDays, "d") : num(t.minTransitDays) + "–" + units(t.maxTransitDays, "d"); }
  // beyondAt is Cell.BeyondAt: the stores with a transit time a limit drops
  // from the cell, given how many it reaches within the limit. The untimed
  // stores it drops too are counted, not named.
  function beyondAt(c, have) {
    var b = c.beyond || [];
    return b.slice(0, Math.max(0, Math.min(b.length, c.have - have - (c.untimed || 0))));
  }
  function chooseLimit(k) { state.limit = k; drawHeat(); drawDetail(); }
  // limitPicker offers the limits as a segmented control; a network whose
  // connections have no transit time has none, and gets none.
  function limitPicker() {
    if (!view.transitLimits || !view.transitLimits.length) return null;
    var seg = el("div", { class: "segmented", role: "group", "aria-label": "Reached within, in days" });
    [-1].concat(view.transitLimits.map(function (d, k) { return k; })).forEach(function (k) {
      var b = el("button", { type: "button", "aria-pressed": String(state.limit === k),
        text: k < 0 ? "any" : num(view.transitLimits[k]) });
      b.addEventListener("click", function () { chooseLimit(k); });
      seg.appendChild(b);
    });
    return el("div", { class: "picker within" }, [el("span", { text: "Reached within" }), seg, el("span", { text: "days" })]);
  }
  // limitNote says what a limit counts, and which limits the expectations use
  // that the page does not offer.
  function limitNote(m) {
    var parts = [];
    if (state.limit >= 0) {
      parts.push("Within " + daysText(limitDays()) + ": counted as 'fft network coverage --max-transit-days " + limitArg() +
        "' counts them, through connections whose transit is at most " + daysText(limitDays()) +
        "; a connection without a transit time counts at no limit." +
        " A flag still counts only stores not reached at all: a store reached only beyond the limit carries no flag here, even when an expectation with a maxTransitDays reports it (see Expectations and Findings).");
    }
    var out = view.transitLimitsLeftOut || [];
    if (out.length) {
      parts.push("The expectations also use " + out.map(function (d) { return daysText(d); }).join(", ") +
        ", left out to keep the page small; 'fft network coverage --max-transit-days N' counts any limit.");
    }
    return parts.length ? el("p", { class: "note", text: parts.join(" ") }) : null;
  }

  function drawHeat() {
    heat.textContent = "";
    var m = matrix();
    heat.appendChild(el("h2", { text: "Coverage by " + view.decided.peerBy + " and kind of order" }));
    var words = sourceWords(m);
    var note = "Each cell: the share of the group's stores " + words.reaches +
      ", whatever the order's items and recipient. The darker the cell, the more stores it misses. ";
    if (m.group === "kinds") {
      note += "A flag counts the missing stores " + flagNote + ".";
    } else {
      note += "A flag counts the missing stores " + flagNote + " about these sources. ";
      note += "Counted as 'fft network coverage --from' counts them";
      if (m.sources) {
        note += ", over " + m.sources.join(", ") +
          (m.sourceCount > m.sources.length ? " and " + units(m.sourceCount - m.sources.length, "more") : "");
      }
      note += ".";
    }
    var toggle = foldToggle(m);
    if (toggle && !state.expanded) {
      note += " Kinds of order whose cells are the same in every group share a column.";
    }
    heat.appendChild(el("p", { class: "note", text: note }));
    var controls = sourcePicker(m);
    var limits = limitPicker();
    if (limits) controls.appendChild(limits);
    if (toggle) controls.appendChild(toggle);
    heat.appendChild(controls);
    var limitNotes = limitNote(m);
    if (limitNotes) heat.appendChild(limitNotes);
    var omitted = leftOut();
    if (omitted) heat.appendChild(omitted);

    var thead = el("tr", null, [el("th", { scope: "col", text: view.decided.peerBy })]);
    var cols = columns(m);
    cols.forEach(function (fold) {
      if (fold.length > 1) {
        thead.appendChild(el("th", { scope: "col", class: "fold", title: foldTitle(fold) },
          [el("span", { class: "name" }, breakable(foldLabel(fold))),
          el("span", { class: "orders", text: num(fold.length) + " kinds of order" })]));
        return;
      }
      var p = view.profiles[fold[0]];
      thead.appendChild(el("th", profileTitle(p) ? { scope: "col", title: profileTitle(p) } : { scope: "col" },
        [el("span", { class: "name" }, breakable(profileLabel(p))),
        el("span", { class: "orders", text: p.orders ? num(p.orders) + " orders" : "declared" })]));
    });
    var tbody = el("tbody");
    view.peers.forEach(function (peer, gi) {
      var row = el("tr", null, [el("th", { scope: "row" }, [el("span", { class: "name", text: peer.key }),
        el("span", { class: "size", text: num(peer.size) + (peer.size === 1 ? " store" : " stores") })])]);
      cols.forEach(function (fold) {
        var pi = fold[0];
        var c = m.cells[gi][pi];
        var w = within(m);
        var have = w ? w.have[gi][pi] : c.have;
        var missing = peer.size - have;
        var slow = c.have - have;
        var selected = state.cell && state.cell[0] === gi && fold.indexOf(state.cell[1]) >= 0;
        var label = peer.key + ", " + foldLabel(fold) + ": " + words.reaches + " " + num(have) + " of " +
          num(peer.size) + " stores" + (w ? " within " + daysText(limitDays()) : "") +
          (missing ? "; " + num(missing) + " missing" : "") +
          (slow ? ", " + num(slow) + " of them reached only beyond it" : "") +
          (c.conditional ? "; " + num(c.conditional) + " reached only for some items or recipients" : "") +
          (c.flagged ? "; " + units(c.flagged, "reported by the check") + " (" + flagSplit(c) + ")" : "") +
          (!w && c.transit ? "; in " + transitText(c.transit) : "");
        var b = el("button", { type: "button", class: bucket(missing, peer.size), title: label, "aria-label": label,
          "aria-pressed": String(!!selected) }, [
          el("span", { class: "share", text: pct(have, peer.size) }),
          c.flagged ? el("span", { class: "flag", text: "⚑ " + num(c.flagged) }) : null,
          el("span", { class: "of", text: num(have) + "/" + num(peer.size) }),
          !w && c.transit ? el("span", { class: "of", text: transitText(c.transit) }) : null
        ]);
        b.addEventListener("click", function () { state.cell = [gi, pi]; drawHeat(); drawDetail();
          if (detail.scrollIntoView) detail.scrollIntoView({ block: "nearest" }); });
        row.appendChild(el("td", null, [b]));
      });
      tbody.appendChild(row);
    });
    heat.appendChild(el("div", { class: "scroll" }, [el("table", { class: "heat" }, [el("thead", null, [thead]), tbody])]));
    heat.appendChild(legend());
  }

  function legend() {
    var steps = [["", "none"], ["g1", "≤5%"], ["g2", "≤10%"], ["g3", "≤25%"], ["g4", "≤50%"], ["g5", "≤75%"], ["g6", "more"]];
    var ramp = el("span", { class: "ramp" });
    steps.forEach(function (s) {
      ramp.appendChild(el("span", { class: "step" }, [el("span", { class: "swatch " + s[0] }), el("span", { text: s[1] })]));
    });
    var l = el("div", { class: "legend" }, [el("span", { text: "Stores missed:" }), ramp]);
    l.appendChild(el("span", { class: "gap" }, [el("span", { class: "flag", text: "⚑ n" }), " missing stores " + flagNote]));
    return l;
  }

  function drawDetail() {
    detail.textContent = "";
    if (!state.cell) {
      detail.appendChild(el("p", { class: "note", text: "Choose a cell to list the stores it misses." }));
      return;
    }
    var m = matrix();
    var peer = view.peers[state.cell[0]], profile = view.profiles[state.cell[1]];
    var c = m.cells[state.cell[0]][state.cell[1]];
    var missing = peer.size - c.have;
    var fold = columnOf(m, state.cell[1]);
    detail.appendChild(el("h2", { text: peer.key + " · " + (fold.length > 1 ? foldLabel(fold) : profileLabel(profile)) +
      (within(m) ? " · within " + daysText(limitDays()) : "") }));
    if (fold.length > 1) {
      // The aliases name the kinds; their written forms, which can be a line
      // each, wait in a <details> so the table follows the first paragraph.
      var aliased = fold.some(function (k) { return view.profiles[k].alias; });
      var same = el("p", { class: "note", text: "The same for each of these " + num(fold.length) + " kinds of order: " +
        fold.map(function (k) { return profileLabel(view.profiles[k]); }).join("; ") + "." });
      detail.appendChild(same);
      if (aliased) {
        detail.appendChild(el("details", { class: "note" }, [el("summary", { text: "Written forms" }),
          el("p", { class: "note", text: foldNames(fold).join("; ") })]));
      }
      foldCategories(fold).forEach(function (n) { detail.appendChild(n); });
    } else {
      if (profile.alias) detail.appendChild(el("p", { class: "note" }, [el("code", { text: profileWritten(profile), title: profile.name })]));
      var categories = categoryNote(profile);
      if (categories) detail.appendChild(categories);
    }
    var w = within(m);
    var have = w ? w.have[state.cell[0]][state.cell[1]] : c.have;
    var forWhat = fold.length > 1 ? " for any of these kinds of order" : " for this kind of order";
    var notReached = num(missing) + " of " + units(peer.size, "stores") + " " + sourceWords(m).misses + forWhat +
      (c.conditional ? "; " + num(c.conditional) + " of them are reached only for some items or recipients" : "") + "." +
      (c.flagged ? " The check reports " + units(c.flagged, "of them") + " about these sources (" + flagSplit(c) +
      "). Findings lists every rule with a finding about the store, whatever its source." : "");
    var slow = c.have - have;
    if (!w) {
      detail.appendChild(el("p", { class: "note", text: missing ? notReached : "Every store in the group is reached." }));
      if (c.transit || c.untimed) {
        detail.appendChild(el("p", { class: "note", text: "Reached in " + (c.transit ? transitText(c.transit) : "no time a connection states") +
          (c.untimed ? "; " + units(c.untimed, c.untimed === 1 ? "store" : "stores") +
            " only through connections without a transit time" : "") + "." }));
      }
    } else if (!missing && !slow) {
      detail.appendChild(el("p", { class: "note", text: "Every store in the group is reached within " + daysText(limitDays()) + "." }));
    } else {
      var lead = num(missing + slow) + " of " + units(peer.size, "stores");
      detail.appendChild(el("p", { class: "note", text: !missing ?
        lead + " are reached only beyond " + daysText(limitDays()) + forWhat + "." :
        lead + " are not reached within " + daysText(limitDays()) + forWhat + ": " + num(missing) + " not at all" +
          (slow ? ", " + num(slow) + " only beyond it" : "") + "." }));
    }
    if (missing) {
      if (w) {
        detail.appendChild(el("h3", { text: "Not reached" }));
        detail.appendChild(el("p", { class: "note", text: notReached }));
      }
      notReachedTable(m, c, fold, profile);
    }
    if (w && slow) beyondTable(m, c, have, fold);
  }

  // notReachedTable lists the stores a cell misses at any transit time, and
  // why its sources miss each.
  function notReachedTable(m, c, fold, profile) {
    var heads = ["Store", "Name", "Findings", "Why it is not reached"];
    var rows = el("tbody");
    (c.missing || []).forEach(function (label) {
      var f = view.facilities[label] || {};
      // One child, so the phone layout's two-column cell grid gives the value
      // column a single item: each <code> as a direct child would become its
      // own grid item and the second rule would land in the label column.
      var rules = el("span");
      (f.rules || []).forEach(function (r) { rules.appendChild(el("code", { text: r })); rules.appendChild(document.createTextNode(" ")); });
      var rulesCell = el("td", { class: "rules-cell" }, [rules]);
      rows.appendChild(labelled(heads, [el("td", { class: "id" }, [facilityLink(label, state.cell[1])]), el("td", { text: f.name || "" }),
        rulesCell, whyCell(label, f, profile, m, state.cell[1])]));
    });
    detail.appendChild(listTable(heads, rows));
    // The folded kinds of order miss the same stores, but why is per profile (a
    // connection can be excluded from each for another reason), so the reasons
    // and commands are the first profile's and the note says so.
    if (fold.length > 1) {
      detail.appendChild(el("p", { class: "note", text: "The reasons and commands are for " + profileLabel(profile) +
        "; the other " + num(fold.length - 1) + " kinds of order of this column miss the same stores, but a connection may be excluded from them for another reason: run 'reach' with their flags to see it." }));
    }
    if (c.more) {
      detail.appendChild(el("p", { class: "note", text: "… and " + units(c.more, "more") + ". " + (m.group === "kinds" ?
        "'fft network check -o json' lists them all." : m.from ?
        "'fft network coverage --from " + m.from + " --missing' lists them all." :
        "'fft network coverage --from <source> --missing' lists them all, naming the sources " +
        "(" + (m.sources || []).join(", ") + (m.sourceCount > (m.sources || []).length ? ", …" : "") + ") as its facilities.") }));
    }
  }

  // beyondTable lists the stores a cell reaches, but only beyond the chosen
  // limit, each with its fastest transit: Go listed the slowest, and the limit
  // drops the first of them. The ones only an untimed connection reaches it
  // counts.
  function beyondTable(m, c, have, fold) {
    var d = limitDays();
    detail.appendChild(el("h3", { text: "Reached only beyond " + daysText(d) }));
    var listed = beyondAt(c, have);
    var heads = ["Store", "Name", "Fastest transit"];
    var rows = el("tbody");
    listed.forEach(function (b) {
      var f = view.facilities[b.store] || {};
      rows.appendChild(labelled(heads, [el("td", { class: "id" }, [facilityLink(b.store, state.cell[1])]),
        el("td", { text: f.name || "" }), el("td", { class: "nowrap", text: daysText(b.days) })]));
    });
    if (listed.length) detail.appendChild(listTable(heads, rows));
    var notes = [];
    var timed = c.have - have - (c.untimed || 0);
    if (timed > listed.length) notes.push("… and " + units(timed - listed.length, "more") + ", slower than " + daysText(d) + ".");
    if (c.untimed) {
      notes.push(units(c.untimed, c.untimed === 1 ? "store is" : "stores are") +
        " reached only through connections without a transit time, which no limit counts.");
    }
    if (timed > listed.length || c.untimed) {
      notes.push(m.from ? "'fft network coverage --from " + m.from + " --max-transit-days " + limitArg() +
        " --missing' lists every store not reached within " + daysText(d) + "." :
        "'fft network coverage --from <source> --max-transit-days " + limitArg() + " --missing' lists them per source.");
    }
    if (fold.length > 1) notes.push("The same stores, in the same days, for each kind of order of this column.");
    if (notes.length) detail.appendChild(el("p", { class: "note", text: notes.join(" ") }));
  }

  // whyCell says why the matrix's sources miss a store: a line per source, or
  // on a large matrix per bundle of sources. Go sorted the sources into the
  // bundles 'fft network reach --to' lists for them; this only words the lines.
  // The command stays behind them, for each connection with its id.
  function whyCell(label, f, profile, m, pi) {
    var box = el("div", { class: "why" });
    var n = neighbourhoodOf(label);
    var by = n && n.missed && hasOwn.call(n.missed, m.source) ? n.missed[m.source] : null;
    var set = n ? n.profiles[pi] : -1;
    var lines = by ? missedLines(label, by, n, set, m) : null;
    if (!lines) {
      box.appendChild(el("p", { class: "note", text: n ? "Run this to see why:" :
        "Not explained on this page: --max-facilities left it out of the " + num(neighbourhoods.length) +
        " facilities it explains. Run this to see why:" }));
      box.appendChild(command(f, profile));
      return el("td", null, [box]);
    }
    var list = el("ul", { class: "why-lines" });
    lines.forEach(function (l) { list.appendChild(el("li", l.note ? { class: "note" } : null, l.parts)); });
    box.appendChild(list);
    box.appendChild(el("details", null, [el("summary", { text: "Each connection, with its id" }), command(f, profile)]));
    return el("td", null, [box]);
  }
  var missedNoun = { hub: ["hub", "hubs"], supplier: ["supplier", "suppliers"] };
  var missedResult = { applies: "applies", conditional: "only for some items or recipients", excluded: "excluded" };
  // missedLines words a MissedBy for one set of bundles, or is null when Go
  // left that set unexplained.
  function missedLines(label, by, n, set, m) {
    var bundles = n.sets[set] || [];
    var why = function (ks) {
      if (!ks.length) return ["no connection could lead here: none names it, and none is a wildcard of its type"];
      var out = [];
      ks.forEach(function (k, i) {
        var b = bundles[k];
        out.push((i ? "; " : "") + resultIcon[b.result] + " " + missedResult[b.result] + ": ");
        out.push.apply(out, spellIds(b.reason));
      });
      return out;
    };
    var out = [];
    if (by.itself) out.push({ parts: [el("code", { text: label }), ": the store itself, which is never its own source"] });
    if (by.sources || by.itself) {
      var named = by.sources || [];
      for (var i = 0; i < named.length; i++) {
        var s = named[i];
        var ks = n.bySource && hasOwn.call(n.bySource, s) ? n.bySource[s][set] : null;
        if (!ks) return null;
        out.push({ parts: [el("code", { text: s }), ": "].concat(why(ks)) });
      }
      return out;
    }
    var b = by.bundled && by.bundled[set];
    if (!b) return null;
    var noun = missedNoun[m.kind] || ["source", "sources"];
    b.lines.forEach(function (l) {
      var who = l.count === 1 ? el("code", { text: l.sources[0] }) :
        el("span", { text: units(l.count, noun[1]) + " (" + l.sources.join(", ") +
          (l.count > l.sources.length ? ", …" : "") + ")" });
      out.push({ parts: [who, ": "].concat(why(l.bundles)) });
    });
    if (b.more) {
      out.push({ note: true, parts: ["… and " + units(b.more, "more " + noun[b.more === 1 ? 0 : 1]) + " for other reasons."] });
    }
    return out;
  }

  // listTable and labelled build a table whose cells carry their column's name,
  // so that on a phone, where six columns cannot fit, each row stacks into a
  // card of "name: value" lines instead of squeezing a word onto every line.
  function listTable(heads, body) {
    return el("table", { class: "list" }, [el("thead", null, [el("tr", null, heads.map(function (h) {
      return el("th", { scope: "col", text: h });
    }))]), body]);
  }
  function labelled(heads, cells) {
    cells.forEach(function (td, k) { td.setAttribute("data-label", heads[k]); });
    return el("tr", null, cells);
  }

  // command shows a shell line with a button that copies it. Each word is kept
  // whole when the line wraps: a break inside "--to" reads as two flags.
  function command(facility, profile) {
    return commandBox(reachCommandLine(facility, profile), facility.unportable || profile.unportable);
  }
  function commandBox(line, unportable) {
    var code = el("code", { class: "cmd" });
    line.split(" ").forEach(function (word, k) {
      if (k) code.appendChild(document.createTextNode(" "));
      code.appendChild(el("span", { text: word }));
    });
    var box = el("span", { class: "command" }, [code]);
    if (unportable) {
      box.appendChild(el("span", { class: "note", text: "cannot be copied safely" }));
      return box;
    }
    var copy = el("button", { type: "button", class: "copy", text: "Copy", "aria-label": "Copy the command" });
    copy.addEventListener("click", function () {
      var done = function () { copy.textContent = "Copied"; setTimeout(function () { copy.textContent = "Copy"; }, 1500); };
      var select = function () {
        var range = document.createRange();
        range.selectNodeContents(code);
        var sel = window.getSelection();
        sel.removeAllRanges();
        sel.addRange(range);
        copy.textContent = "Selected";
      };
      if (navigator.clipboard && navigator.clipboard.writeText) navigator.clipboard.writeText(line).then(done, select);
      else select();
    });
    box.appendChild(copy);
    return box;
  }

  // Go quoted every argument (a facility id and a tag value are tenant text, and
  // this line is one a user pastes into a shell); the page only joins them.
  function reachCommandLine(facility, profile) {
    return "fft network reach --to " + facility.reachArg + profile.reachFlags;
  }

  // shellQuote is internal/shellquote.Quote, rule for rule, for the one value
  // the page has to quote itself: an id typed into the search box, which Go
  // never saw. It returns what Go would: the spelling, and whether every shell
  // reads it back intact. A spec in internal/network runs it against the Go
  // function, so change the two together.
  // BEGIN shellQuote
  function shellQuote(s) {
    var chars = Array.from(s);
    // Go walks runes; a lone UTF-16 surrogate is not one, so it fails closed.
    function unquotable(c) {
      return "'\\\u2018\u2019\u201a\u201b".indexOf(c) >= 0 || /[\p{Cc}\p{Cf}\p{Cs}]/u.test(c);
    }
    function numberLike(t) {
      t = t.replace(/^[+-]+/, "");
      if (t.charAt(0) === ".") t = t.slice(1);
      return /^[0-9]/.test(t);
    }
    // output.SanitizeCell: what a terminal would act on goes, tab and newline
    // fold to a space.
    function sanitizeCell(cs) {
      return cs.map(function (c) {
        var r = c.codePointAt(0);
        if (c === "\t" || c === "\n") return " ";
        if (r < 0x20 || r === 0x7f || (r >= 0x80 && r <= 0x9f)) return "";
        if ((r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069)) return "";
        return c;
      }).join("");
    }
    if (s === "") return { quoted: "''", portable: true };
    var needsQuoting = !/^[A-Za-z0-9\-_.\/:+=]*$/.test(s) || (numberLike(s) && !/^(0|[1-9][0-9]*)$/.test(s));
    if (!needsQuoting) return { quoted: s, portable: true };
    if (chars.some(unquotable)) return { quoted: "'" + sanitizeCell(chars).split("'").join("'\\''") + "'", portable: false };
    return { quoted: "'" + s + "'", portable: true };
  }
  // END shellQuote

  // --- Neighbourhood ----------------------------------------------------------

  var SVG = "http://www.w3.org/2000/svg";
  function svg(tag, attrs, children) {
    var node = document.createElementNS(SVG, tag);
    Object.keys(attrs || {}).forEach(function (k) {
      if (k === "text") node.textContent = attrs[k];
      else node.setAttribute(k, attrs[k]);
    });
    (children || []).forEach(function (c) { if (c) node.appendChild(c); });
    return node;
  }

  var resultIcon = { applies: "✓", conditional: "≈", excluded: "✗" };
  var kindPlural = { hub: "hub", supplier: "supplier", store: "store" };
  var neighbourhoods = Object.keys(view.neighbourhoods || {}).sort();

  // explained is own-property, never a plain lookup: the label comes from the URL
  // and the search box, and 'constructor' or '__proto__' would otherwise pass for
  // a facility the page explains.
  var hasOwn = Object.prototype.hasOwnProperty;
  function explained(label) {
    return label != null && hasOwn.call(view.neighbourhoods || {}, label);
  }
  function neighbourhoodOf(label) { return explained(label) ? view.neighbourhoods[label] : null; }
  function hashFor(label, profile) {
    return "#facility=" + encodeURIComponent(label) + "&profile=" + profile;
  }
  function facilityLink(label, profile) {
    var code = el("code", { text: label });
    if (!explained(label)) return code;
    return el("a", { href: hashFor(label, profile), title: "Show the connections that could lead to " + label }, [code]);
  }
  function parseHash() {
    var params = new URLSearchParams(location.hash.slice(1));
    var label = params.get("facility");
    var profile = parseInt(params.get("profile") || "0", 10);
    if (!(profile >= 0 && profile < view.profiles.length)) profile = 0;
    return { label: explained(label) ? label : null, asked: label || null, profile: profile };
  }

  function drawNeighbourhood() {
    nb.textContent = "";
    graph = null;
    var at = parseHash();
    nb.appendChild(el("h2", { text: "Connections into one facility" }));
    if (!neighbourhoods.length) {
      nb.appendChild(el("p", { class: "note", text: "No facility needed explaining. 'fft network reach --to <facility>' explains any of them." }));
      return;
    }

    var search = el("input", { type: "search", list: "nb-facilities", placeholder: "Facility", "aria-label": "Facility",
      value: at.asked || "" });
    var options = el("datalist", { id: "nb-facilities" });
    neighbourhoods.forEach(function (l) { options.appendChild(el("option", { value: l })); });
    completeFromIndex(search, options);
    // Any id goes into the hash, explained or not: one the page does not
    // explain gets a message saying so, from a link as from the box.
    search.addEventListener("change", function () {
      var label = explained(search.value) ? search.value : search.value.trim();
      location.hash = label ? hashFor(label, at.profile) : "";
    });
    var select = el("select", { "aria-label": "Kind of order" });
    view.profiles.forEach(function (p, k) {
      var o = el("option", { value: String(k), text: profileLabel(p) });
      if (k === at.profile) o.selected = true;
      select.appendChild(o);
    });
    select.addEventListener("change", function () {
      if (at.asked) location.hash = hashFor(at.asked, select.value);
      else at.profile = parseInt(select.value, 10);
    });
    nb.appendChild(el("div", { class: "controls" }, [search, options, select]));
    var omitted = view.omitted ? " " + units(view.omitted, "more") + " were left out; 'fft network reach' explains them." : "";
    if (!at.label) {
      if (at.asked) nb.appendChild(unlisted(at.asked, view.profiles[at.profile]));
      nb.appendChild(el("p", { class: "note" }, ["Choose a facility: " + num(neighbourhoods.length) +
        " are explained here"].concat(explainedBy(), ["." + omitted])));
      return;
    }

    var f = view.facilities[at.label] || {};
    var n = neighbourhoodOf(at.label);
    var profile = view.profiles[at.profile];
    var bundles = n.sets[n.profiles[at.profile]] || [];
    var count = { applies: 0, conditional: 0, excluded: 0 };
    bundles.forEach(function (b) { count[b.result] += b.count; });

    nb.appendChild(el("p", null, [el("strong", { text: at.label }), (f.name ? " — " + f.name : "") + ", " +
      [n.role || "no source role", f.status ? f.status.toLowerCase() : "", f.country || ""].filter(Boolean).join(", ") +
      ". Connections for " + (profile.alias ? profile.alias + " (" + profileWritten(profile) + ")" : "an order with " + profileWritten(profile)) + ": " +
      units(count.applies, "apply") + ", " + units(count.conditional, "apply") + " only for some items or recipients, " +
      units(count.excluded, "excluded") + "."]));
    var categories = categoryNote(profile);
    if (categories) nb.appendChild(categories);
    if (f.rules && f.rules.length) {
      var r = el("p", { class: "note" }, ["Findings: "]);
      f.rules.forEach(function (rule) { r.appendChild(el("code", { text: rule })); r.appendChild(document.createTextNode(" ")); });
      nb.appendChild(r);
    }
    if (!bundles.length) {
      nb.appendChild(el("p", { class: "note", text: "No connection from an online source could lead here: none names it, and none is a wildcard of its type." }));
      return;
    }
    var host = el("div", { class: "nb-graph" });
    nb.appendChild(host);
    graph = { host: host, label: at.label, bundles: bundles, width: 0 };
    drawGraph();
    nb.appendChild(bundleTable(bundles));
    nb.appendChild(el("p", { class: "note" }, ["Each connection, with its id: ", command(f, profile)]));
  }

  // snapshotFacility is the facility of the snapshot with this id, as the index
  // describes it, or null. The index is a Map built on first use: a label is
  // tenant text, and on a plain object 'constructor' would find a facility.
  var indexAt = null;
  function snapshotFacility(label) {
    var x = view.index;
    if (!x) return null;
    if (!indexAt) {
      indexAt = new Map();
      // The first of two facilities with one id, as the index lists them.
      x.labels.forEach(function (l, k) { if (!indexAt.has(l)) indexAt.set(l, k); });
    }
    var k = indexAt.get(label);
    if (k === undefined) return null;
    return { name: x.names[k], type: x.typeNames[x.types[k]], peer: x.peers[k] >= 0 ? view.peers[x.peers[k]].key : "" };
  }

  // completeFromIndex offers every facility of the snapshot in the search box,
  // not only the explained ones, which the box already lists. A datalist of tens
  // of thousands of options makes a browser sluggish to type into, so the rest
  // are added only once two characters narrow the field, and then at most
  // maxCompletions of those that start with them.
  var maxCompletions = 200;
  function completeFromIndex(search, options) {
    var x = view.index;
    if (!x || !x.labels.length) return;
    var shown = "";
    search.addEventListener("input", function () {
      var typed = search.value.trim().toLowerCase();
      if (typed.length < 2) typed = "";
      if (typed === shown) return;
      shown = typed;
      options.textContent = "";
      neighbourhoods.forEach(function (l) { options.appendChild(el("option", { value: l })); });
      if (!typed) return;
      var added = 0;
      for (var k = 0; k < x.labels.length && added < maxCompletions; k++) {
        var l = x.labels[k];
        if (explained(l) || l.toLowerCase().indexOf(typed) !== 0) continue;
        options.appendChild(el("option", { value: l, label: x.names[k] || "" }));
        added++;
      }
    });
  }

  // explainedBy says why the page explains the facilities it does, as counts:
  // what the search box can find. It is a list of nodes for a note to hold.
  function explainedBy() {
    var e = view.explained;
    if (!e) return [];
    var parts = [];
    if (e.asked) parts.push([units(e.asked, "asked") + " for with ", flag("--facility"), " or ", flag("--explain")]);
    if (e.findings) parts.push([num(e.findings) + (e.findings === 1 ? " that a finding names" : " that findings name")]);
    if (e.cells) parts.push([num(e.cells) + (e.cells === 1 ? " store a coverage cell lists" : " stores the coverage cells list")]);
    var out = [];
    parts.forEach(function (p, k) {
      out.push(k === 0 ? ": " : k === parts.length - 1 ? " and " : ", ");
      out.push.apply(out, p);
    });
    return out;
  }
  // flag is a flag's name in prose, kept whole: a break after "--" reads as two.
  function flag(name) { return el("span", { class: "nowrap", text: name }); }

  // unlisted is the answer to an id the page does not explain. It tells an id
  // that is a facility of the snapshot, which it names, from one that is none;
  // for the first it gives the two lines that would explain it. The id is the
  // reader's own text, quoted here as Go quotes tenant text, since a user pastes
  // these lines.
  function unlisted(label, profile) {
    // Own property only: 'constructor' is no facility.
    var f = snapshotFacility(label) || (hasOwn.call(view.facilities, label) ? view.facilities[label] : null);
    if (!f) return notAFacility(label);
    var q = shellQuote(label);
    var what = [f.name, f.type, f.peer ? "peer group " + f.peer : ""].filter(Boolean).join(", ");
    return el("div", { class: "unlisted", role: "status" }, [
      el("p", null, [el("strong", { text: label }), what ? " (" + what + ")" : "",
        " is a facility of this snapshot, but this report does not explain its connections: it explains only ",
        "the facilities asked for with ", flag("--facility"), " or ", flag("--explain"),
        ", the ones a finding names and the stores the coverage cells list",
        view.omitted ? ", up to " : null, view.omitted ? flag("--max-facilities") : null, "."]),
      el("p", null, ["This explains it, for " + (profile.alias || "an order with " + profileWritten(profile)) + ":"]),
      commandBox(reachCommandLine({ reachArg: q.quoted }, profile), !q.portable || !!profile.unportable),
      el("p", null, ["Or draw the report again with it:"]),
      commandBox("fft network report --facility " + q.quoted, !q.portable)
    ]);
  }

  // notAFacility is the answer to an id that names nothing the page knows. It
  // gives no command: with a mistyped id 'fft network report --facility' would
  // run for minutes and explain nothing. The page knows a facility by its
  // tenant id (its platform id where it has none), and the commands also take
  // a platform id or a URN, so it does not claim more than that.
  function notAFacility(label) {
    return el("div", { class: "unlisted", role: "status" }, [
      el("p", null, ["No facility of this snapshot has the tenant facility id ", el("strong", { text: label }),
        ". The report looks facilities up by their tenant facility id: check the spelling."]),
      el("p", { class: "note" }, ["This check covers tenant facility ids only. A facility known by its platform id or a URN is found by ",
        flag("fft network reach --to"), " or added with ", flag("fft network report --facility"), "."])
    ]);
  }

  function bundleText(b) {
    return resultIcon[b.result] + " " + num(b.count) + " " + kindPlural[b.kind] +
      (b.count === 1 ? " connection " : " connections ") + b.result;
  }

  // The graph is drawn in pixels at the width it is shown at, and again when
  // that width changes. Scaling one fixed drawing instead shrinks its text
  // below reading size on a phone and blows it up on a wide screen.
  var graph = null;
  function drawGraph() {
    if (!graph) return;
    var width = Math.floor(graph.host.clientWidth) || 980;
    if (width === graph.width) return;
    graph.width = width;
    graph.host.textContent = "";
    graph.host.appendChild(drawBundles(graph.label, graph.bundles, width));
    fitText(graph.host);
  }
  var resizing = false;
  window.addEventListener("resize", function () {
    if (resizing) return;
    resizing = true;
    requestAnimationFrame(function () { resizing = false; drawGraph(); });
  });

  function drawBundles(label, bundles, width) {
    // Wide: the facility's name sits right of its node. Narrow: in the top
    // corner above the links, so the bundles keep the width.
    var wide = width >= 640;
    var rowH = 38, top = wide ? 10 : 26;
    var nodeX = wide ? width - Math.min(200, 14 + 8 * label.length) - 12 : width - 12;
    var dotX = nodeX - (wide ? Math.min(320, width * 0.3) : Math.max(64, width * 0.22));
    var height = Math.max(top + 10 + bundles.length * rowH, 80);
    var mid = top + (height - top) / 2;
    var root = svg("svg", { viewBox: "0 0 " + width + " " + height, width: width, height: height, role: "img",
      "aria-label": "Connections into " + label + ", in bundles; the table below lists them" });
    var maxCount = bundles.reduce(function (m, b) { return Math.max(m, b.count); }, 1);
    var textMax = dotX - 14;
    bundles.forEach(function (b, k) {
      var y = top + k * rowH + rowH / 2;
      var w = 1.5 + 4.5 * Math.log(1 + b.count) / Math.log(1 + maxCount);
      var tip = bundleText(b) + "\n" + b.reason + "\nFrom: " + b.sources.join(", ") +
        (b.sourceCount > b.sources.length ? " and " + num(b.sourceCount - b.sources.length) + " more" : "");
      var bend = Math.min(150, (nodeX - dotX) / 2);
      root.appendChild(svg("g", { class: "bundle r-" + b.result }, [
        svg("title", { text: tip }),
        svg("path", { class: "link", d: "M" + dotX + "," + y + " C" + (dotX + bend) + "," + y + " " +
          (nodeX - bend) + "," + mid + " " + (nodeX - 8) + "," + mid, "stroke-width": w.toFixed(2), fill: "none" }),
        svg("circle", { class: "dot", cx: dotX, cy: y, r: 4 }),
        svg("text", { class: "head", x: 0, y: y - 3, "data-max": textMax, text: bundleText(b) }),
        svg("text", { class: "reason", x: 0, y: y + 12, "data-max": textMax, text: spellIdsPlain(b.reason) })
      ]));
    });
    root.appendChild(svg("circle", { class: "target", cx: nodeX, cy: mid, r: 8 }));
    root.appendChild(wide ?
      svg("text", { class: "head", x: nodeX + 14, y: mid + 4, "data-max": width - nodeX - 14, text: label }) :
      svg("text", { class: "head", x: width, y: 14, "text-anchor": "end", "data-max": width, text: label }));
    return root;
  }

  // fitText shortens each label to the room the layout gave it, measured in
  // the browser's own font. The full text stays in the tooltip and the table.
  function fitText(host) {
    host.querySelectorAll("text[data-max]").forEach(function (t) {
      var max = parseFloat(t.getAttribute("data-max"));
      var full = t.textContent;
      if (!t.getComputedTextLength) {
        t.textContent = shortText(full, Math.max(8, Math.floor(max / 7)));
        return;
      }
      if (t.getComputedTextLength() <= max) return;
      var lo = 1, hi = full.length;
      while (lo < hi) {
        var m = Math.ceil((lo + hi) / 2);
        t.textContent = full.slice(0, m - 1) + "…";
        if (t.getComputedTextLength() <= max) lo = m; else hi = m - 1;
      }
      t.textContent = full.slice(0, lo - 1) + "…";
    });
  }

  function shortText(s, n) { return s.length <= n ? s : s.slice(0, n - 1) + "…"; }

  function bundleTable(bundles) {
    var heads = ["Result", "Source kind", "Connections", "Reason", "Sources", "Transit"];
    var body = el("tbody");
    bundles.forEach(function (b) {
      var transit = b.transit ? b.transit.minTransitDays + "–" + b.transit.maxTransitDays + " d" : "–";
      var more = b.sourceCount > b.sources.length ? " and " + units(b.sourceCount - b.sources.length, "more") : "";
      body.appendChild(labelled(heads, [
        el("td", { class: "result", text: resultIcon[b.result] + " " + b.result }),
        el("td", { text: b.kind }),
        el("td", { class: "num", text: num(b.count) }),
        el("td", null, spellIds(b.reason)),
        el("td", { text: b.sources.join(", ") + more }),
        el("td", { class: "nowrap", text: transit })
      ]));
    });
    return listTable(heads, body);
  }

  window.addEventListener("hashchange", function () {
    drawNeighbourhood();
    if (parseHash().asked && nb.scrollIntoView) nb.scrollIntoView({ block: "start" });
  });

  drawHeat();
  drawDetail();
  drawNeighbourhood();
  if (parseHash().asked && nb.scrollIntoView) nb.scrollIntoView({ block: "start" });
})();
