"use strict";
// fft network report. Everything this draws was worked out by fft from the
// snapshot; nothing here decides what reaches what. Tenant-supplied text only
// ever reaches the page through textContent, never as markup.
(function () {
  var view = JSON.parse(document.getElementById("view").textContent);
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
  // gives a declared profile, or else its tags. p.name stays the profile's
  // identity, the string findings and suppressions use.
  function profileLabel(p) { return p.alias || p.name; }
  var kindNames = { hub: "Hubs", supplier: "Suppliers", any: "Any source" };
  var kindNoun = { hub: "a hub", supplier: "a supplier", any: "some source" };

  // --- Header -----------------------------------------------------------------

  var date = view.snapshotAt ? view.snapshotAt.slice(0, 10) : "unknown";
  app.appendChild(el("header", null, [
    el("h1", { text: "Routing coverage — " + (view.project || "snapshot") }),
    el("div", { class: "sub", text: "Snapshot taken " + date + ", drawn by fft " + (view.fftVersion || "dev") +
      ". Every number comes from the same analysis as 'fft network check'." }),
    el("div", { class: "tiles" }, [
      tile(view.counts.facilities, "facilities", num(view.counts.online) + " online"),
      tile(view.counts.connections, "connections"),
      tile(view.counts.hubs, "hubs"),
      tile(view.counts.stores, "stores"),
      tile(view.counts.suppliers, "suppliers"),
      tile(totalFindings(), "findings", view.suppressed ? num(view.suppressed) + " suppressed" : null)
    ])
  ]));

  function tile(value, label, extra) {
    return el("div", { class: "tile" }, [
      el("div", { class: "value", text: num(value) }),
      el("div", { class: "label", text: label + (extra ? " · " + extra : "") })
    ]);
  }
  function totalFindings() {
    return Object.keys(view.findings).reduce(function (s, k) { return s + view.findings[k]; }, 0);
  }

  var decided = el("section", { class: "card" }, [el("h2", { text: "What the check assumed" })]);
  var facts = el("dl", { class: "facts" });
  function fact(term, value) { facts.appendChild(el("dt", { text: term })); facts.appendChild(el("dd", null, [value])); }
  if (view.decided.hubCut) {
    fact("Hubs", view.counts.hubs + " facilities whose connections reach " + num(view.decided.hubCut) +
      " or more online facilities, " + view.decided.hubJump.toFixed(1) + "× the next one down");
  } else {
    fact("Hubs", view.counts.hubs ? view.counts.hubs + " facilities, as the config file pins them" :
      "none: no facility's connections reach far more facilities than the rest");
  }
  if (view.decided.hubs.length) {
    var details = el("details", null, [el("summary", { text: "Show the hubs" }),
      el("p", { class: "note", text: view.decided.hubs.join(", ") +
        (view.decided.hubs.length < view.counts.hubs ? " …" : "") })]);
    fact("", details);
  }
  fact("Peer groups", "stores grouped by " + view.decided.peerBy + ": " + view.peers.length + " groups");
  fact("Order profiles", view.profiles.length + " kinds of order" +
    (view.profiles.some(function (p) { return p.orders > 0; }) ? ", taken from routed orders" :
      ", one per tag value a connection asks for (the snapshot has no routed orders)"));
  fact("Config file", view.decided.fromFile ? "fft-network.yaml decided part of this" : "none; everything was inferred");
  if (view.scope) {
    fact("Snapshot scope", "--scope " + view.scope + ": the crawl read every facility, but only some facilities' " +
      "connections, so the rules and columns that need the others are left out (see below)");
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

  var rules = Object.keys(view.findings);
  if (rules.length) {
    var list = el("ul", { class: "rules" });
    rules.forEach(function (r) {
      list.appendChild(el("li", null, [el("span", { class: "count", text: num(view.findings[r]) }), el("code", { text: r })]));
    });
    app.appendChild(el("section", { class: "card" }, [
      el("h2", { text: "Findings by rule" }), list,
      el("p", { class: "note", text: "'fft network check' lists each one with its evidence and next step." })
    ]));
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

  var state = { kind: view.coverage[0].kind, cell: null };
  var heat = el("section", { class: "card" });
  app.appendChild(heat);
  var detail = el("section", { class: "card", id: "detail" });
  app.appendChild(detail);
  var nb = el("section", { class: "card", id: "neighbourhood" });
  app.appendChild(nb);

  function matrix() {
    for (var i = 0; i < view.coverage.length; i++) if (view.coverage[i].kind === state.kind) return view.coverage[i];
    return view.coverage[0];
  }

  function drawHeat() {
    heat.textContent = "";
    var m = matrix();
    heat.appendChild(el("h2", { text: "Coverage by " + view.decided.peerBy + " and kind of order" }));
    heat.appendChild(el("p", { class: "note", text: "Each cell: the share of the group's stores " + kindNoun[m.kind] +
      " reaches, whatever the order's items and recipient. The darker the cell, the more stores it misses. " +
      "A flag counts the missing stores the check reported." }));

    var seg = el("div", { class: "segmented", role: "group", "aria-label": "Kind of source" });
    view.coverage.forEach(function (c) {
      var b = el("button", { type: "button", "aria-pressed": String(c.kind === m.kind), text: kindNames[c.kind] || c.kind });
      b.addEventListener("click", function () { state.kind = c.kind; state.cell = null; drawHeat(); drawDetail(); });
      seg.appendChild(b);
    });
    heat.appendChild(el("div", { class: "controls" }, [seg]));

    var thead = el("tr", null, [el("th", { scope: "col", text: view.decided.peerBy })]);
    view.profiles.forEach(function (p) {
      thead.appendChild(el("th", p.alias ? { scope: "col", title: p.name } : { scope: "col" },
        [el("span", { class: "name" }, breakable(profileLabel(p))),
        el("span", { class: "orders", text: p.orders ? num(p.orders) + " orders" : "declared" })]));
    });
    var tbody = el("tbody");
    view.peers.forEach(function (peer, gi) {
      var row = el("tr", null, [el("th", { scope: "row" }, [el("span", { class: "name", text: peer.key }),
        el("span", { class: "size", text: num(peer.size) + (peer.size === 1 ? " store" : " stores") })])]);
      view.profiles.forEach(function (p, pi) {
        var c = m.cells[gi][pi];
        var missing = peer.size - c.have;
        var selected = state.cell && state.cell[0] === gi && state.cell[1] === pi;
        var label = peer.key + ", " + profileLabel(p) + ": " + kindNoun[m.kind] + " reaches " + num(c.have) + " of " +
          num(peer.size) + " stores" + (missing ? "; " + num(missing) + " missing" : "") +
          (c.conditional ? ", " + num(c.conditional) + " of them only for some items or recipients" : "") +
          (c.flagged ? "; " + num(c.flagged) + " reported by the check" : "");
        var b = el("button", { type: "button", class: bucket(missing, peer.size), title: label, "aria-label": label,
          "aria-pressed": String(!!selected) }, [
          el("span", { class: "share", text: pct(c.have, peer.size) }),
          c.flagged ? el("span", { class: "flag", text: "⚑ " + num(c.flagged) }) : null,
          el("span", { class: "of", text: num(c.have) + "/" + num(peer.size) })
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
    l.appendChild(el("span", { class: "gap" }, [el("span", { class: "flag", text: "⚑ n" }), " reported by the check"]));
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
    detail.appendChild(el("h2", { text: peer.key + " · " + profileLabel(profile) }));
    if (profile.alias) detail.appendChild(el("p", { class: "note" }, [el("code", { text: profile.name })]));
    detail.appendChild(el("p", { class: "note", text: missing ?
      num(missing) + " of " + num(peer.size) + " stores no " + (m.kind === "any" ? "source" : m.kind) +
        " reaches for this kind of order" + (c.conditional ? "; " + num(c.conditional) +
        " of them are reached only for some items or recipients" : "") + "." :
      "Every store in the group is reached." }));
    if (!missing) return;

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
        rulesCell, el("td", null, [command(f, profile)])]));
    });
    detail.appendChild(listTable(heads, rows));
    if (c.more) {
      detail.appendChild(el("p", { class: "note", text: "… and " + num(c.more) + " more. 'fft network check -o json' lists them all." }));
    }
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
    var omitted = view.omitted ? " " + num(view.omitted) + " more were left out; 'fft network reach' explains them." : "";
    if (!at.label) {
      if (at.asked) nb.appendChild(unlisted(at.asked, view.profiles[at.profile]));
      nb.appendChild(el("p", { class: "note" }, ["Choose a facility: " + num(neighbourhoods.length) +
        " are explained here"].concat(explainedBy(), ["." + omitted])));
      return;
    }

    var f = view.facilities[at.label] || {};
    var n = view.neighbourhoods[at.label];
    var profile = view.profiles[at.profile];
    var bundles = n.sets[n.profiles[at.profile]] || [];
    var count = { applies: 0, conditional: 0, excluded: 0 };
    bundles.forEach(function (b) { count[b.result] += b.count; });

    nb.appendChild(el("p", null, [el("strong", { text: at.label }), (f.name ? " — " + f.name : "") + ", " +
      [n.role || "no source role", f.status ? f.status.toLowerCase() : "", f.country || ""].filter(Boolean).join(", ") +
      ". Connections for " + (profile.alias ? profile.alias + " (" + profile.name + ")" : "an order with " + profile.name) + ": " + num(count.applies) + " apply, " +
      num(count.conditional) + " apply only for some items or recipients, " + num(count.excluded) + " excluded."]));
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

  // explainedBy says why the page explains the facilities it does, as counts:
  // what the search box can find. It is a list of nodes for a note to hold.
  function explainedBy() {
    var e = view.explained;
    if (!e) return [];
    var parts = [];
    if (e.asked) parts.push([num(e.asked) + " asked for with ", flag("--facility"), " or ", flag("--explain")]);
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

  // unlisted is the answer to an id the page does not explain: that it does
  // not, why, and the two lines that would. The id is the reader's own text,
  // quoted here as Go quotes tenant text, since a user pastes these lines.
  function unlisted(label, profile) {
    var q = shellQuote(label);
    // Own property only: 'constructor' is no facility.
    var known = hasOwn.call(view.facilities, label);
    return el("div", { class: "unlisted", role: "status" }, [
      el("p", null, [el("strong", { text: label }), known ?
        " is a facility of this snapshot, but this report does not explain its connections: it explains only " :
        " is not in this report: it explains only ",
        "the facilities asked for with ", flag("--facility"), " or ", flag("--explain"),
        ", the ones a finding names and the stores the coverage cells list",
        view.omitted ? ", up to " : null, view.omitted ? flag("--max-facilities") : null, "."]),
      el("p", null, ["This explains it, for " + (profile.alias || "an order with " + profile.name) + ":"]),
      commandBox(reachCommandLine({ reachArg: q.quoted }, profile), !q.portable || !!profile.unportable),
      el("p", null, ["Or draw the report again with it:"]),
      commandBox("fft network report --facility " + q.quoted, !q.portable)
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
        svg("text", { class: "reason", x: 0, y: y + 12, "data-max": textMax, text: b.reason })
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
      var more = b.sourceCount > b.sources.length ? " and " + num(b.sourceCount - b.sources.length) + " more" : "";
      body.appendChild(labelled(heads, [
        el("td", { class: "result", text: resultIcon[b.result] + " " + b.result }),
        el("td", { text: b.kind }),
        el("td", { class: "num", text: num(b.count) }),
        el("td", { text: b.reason }),
        el("td", { text: b.sources.join(", ") + more }),
        el("td", { text: transit })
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
