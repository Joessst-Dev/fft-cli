---
title: fft network report
editLink: false
---

# fft network report

Draw a network snapshot as a self-contained HTML page

Draw a network snapshot as a page you open in a browser.

The page shows what 'fft network check' assumed (the hubs, the peer groups, the
kinds of order) and a coverage heatmap: one row per peer group of stores, one
column per kind of order, each cell the share of the group's stores a hub (or a
supplier, or any source) reaches. A gap most of a country shares, which no
outlier rule reports, is the dark row. A flag counts the missing stores a
finding names about the cell's sources: no-source, peer-coverage, or an
expectation's reachableFrom. Choose a cell to list the stores it misses, each
with why: a line per source of the heatmap, the reasons 'fft network reach
--to' gives ("HUB-02: excluded: FACILITY NOT lists it"), or for a large set of
sources, the sources bundled by what their connections do. A kind of order is
named as fft-network.yaml writes it: its name, or its tags and its categories
by tenant:&lt;tenantCategoryId> with their names, when the snapshot has them.
Under "Findings by rule" each rule opens into its findings, every one 'fft
network check' reports, with the facility's name, the evidence and the next
step, a filter by rule and a search over ids and names.

Kinds of order whose cells are the same in every peer group share one column,
labelled as 'fft network coverage' labels a folded line ("every profile", or
"restock DE, restock AT +3 more"), so thirty kinds of order that differ in two
are three columns. "Show every profile" gives each its own column again.

The heatmap's source can also be each hub on its own, each custom role, and
each set of sources an expectation's reachableFrom names: "some hub" hides a
store HUB-02 misses while HUB-01 reaches it. These count what 'fft network
coverage --from &lt;source>' counts: a store counts as reached when some member
reaches it, and reach that depends on an item's category or the recipient's
address does not count. The page carries at most 50 of them, and says which
sources it leaves out.

"Reached within [any | 1 | 2 | 3 | 5] days" counts every heatmap at a transit
limit: a cell within 2 days equals 'fft network coverage --from &lt;source>
--max-transit-days 2' for its group and kind of order, and a connection without
a transit time counts at no limit. The limits are 1, 2, 3 and 5 days and every
maxTransitDays the config's expectations use, up to 8 (the expectations' first).
At any transit time a cell shows its transit range ("1-2 d"); at a limit, its
detail lists the stores reached only beyond it, each with its fastest transit,
apart from the stores not reached at all. The check's flags stay with the
stores not reached at all: a store reached only beyond the limit carries no flag
here, even when an expectation with a maxTransitDays reports it (see the
Expectations and Findings).

The header says when the snapshot was taken, in UTC and how long ago (worked
out when the page is opened, so the file itself holds no clock time), its
--scope, and which fft took it and which drew the page. A snapshot of --scope
managed is marked incomplete there, with what the scope left out.

Choose a store to see its neighbourhood: every connection that could lead to
it, as 'fft network reach' lists them, drawn in bundles of the same kind of
source, result and reason. Where one context entry shuts out two thousand
connections, that is one line. It explains the facilities --facility and
--explain ask for first, then every facility a finding names, then the stores
the cells list, up to --max-facilities, and the page says how many it explains
for each reason. Type an id it does not explain and it says whether that is a
facility of the snapshot, which it names, or no facility at all, and for a
real one gives the 'fft network reach' line that explains it.

--explain takes a selector as 'fft network coverage --from' does: role:&lt;name>,
or type:&lt;TYPE>, &lt;field>=&lt;value> and facility ids, comma-separated, which all
must match; repeat it for any of them. Each explained facility adds to the page,
less where stores share the same connections, which the page stores once, and
stderr says how large it is.

With a config file, an Expectations section lists every expectation in force,
the base file's included: the stores it is about, what it requires, the kinds of
order its profiles: covers, and how many stores hold and fail it, counted from
the expect findings 'fft network check' reports. Failing expectations come
first, the ones that hold are folded away. Its details list each failing store
with the finding's reason, a suppressed one marked as such with the
suppression's reason. One the check could not judge is marked not checked.

With a config file, it lists each suppression in force: the rule, what it
matches, its reason, its until date and how many findings it suppressed, which
add up to the header's count. One whose date is within 30 days of the day the
page is opened is marked; expired ones, which suppress nothing, are listed apart.

  fft network report
  fft network report --baseline check.json
  fft network report --facility BER-01 --out gaps.html
  fft network report --explain role:hub --explain type:SUPPLIER
  fft network report -o json | jq '.coverage[] | select(.kind == "hub")'

With --baseline, the page is set against an earlier check as 'fft network
check --baseline' sets it, by the same rules: the header counts what is new and
resolved since that file, each new finding is marked, each rule folds away the
findings it no longer makes, and a filter shows only the new ones. Each
expectation counts its new and resolved findings. A baseline it cannot match is
refused with exit 3, as the check refuses it.

Every number is the check's own, from the same snapshot and config file; the
page only draws them, and names the config file (and any base it extends) it
was drawn with. It is one file with nothing to fetch: it needs no server, works
offline, and its Content-Security-Policy forbids it any request.

The report holds the tenant's network, as the snapshot does. It is written
next to the snapshot, in the cache directory, readable by its owner only; keep
it out of a repository. stdout carries its path, or with -o json the data the
page draws (--out - prints the page instead, so it cannot be
combined with -o json). It sends no request, and exits 0 whatever it shows: 'fft network
check' is the gate.

## Usage

```
fft network report [flags]
```

## Flags

```
      --baseline string        Compare with the output of an earlier check, and mark what changed
      --config string          The config file to follow, when it exists (default "fft-network.yaml")
      --explain stringArray    Explain the connections of every facility this selector picks too: role:<name>, or type:<TYPE>, <field>=<value> and facility ids, comma-separated, which all must match (repeat for any of them)
      --facility stringArray   Explain this facility's connections too, by tenant id or platform id (repeatable)
      --max-facilities int     Explain at most this many facilities' connections (default 500)
      --out string             Write the page here instead of next to the snapshot; '-' prints it on stdout
      --snapshot string        Read this snapshot instead of the project's file in the cache directory
```

## See also

- [fft network](./fft_network.md) — parent command

> This command also accepts the [global flags](./fft.md#flags).
