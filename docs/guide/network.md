---
title: Routing gaps
source: internal/skill/assets/references/network.md
---

# Network: finding routing gaps

Orders reach the wrong facility, or no facility, mostly because the connection rules have
**gaps**: a store no hub reaches, a `NOT` filter that shuts out one kind of order, a
connection to a facility that has gone offline. The API reports none of these, and no
single request can show them: there is no tenant-wide connection list, and most connections
name no target at all, only a `context` that decides which facilities they reach.

`fft network` reads the whole network once into a local snapshot and works on that,
offline. Everything it does is a read. **Fixing a gap is a change to where real orders go,
and that is the network owner's decision, not yours.**

## The workflow

```sh
fft network status
fft network snapshot
fft network check
fft network check -o json
fft network reach --to BER-01 --tag orderType=express
fft routing strategy tree --order 0190d6e8-8c3a-7f1b-9d2e-4a6b8c0d1e2f
fft network infer --out -
fft network config validate
```

1. **`snapshot`** crawls every facility and every facility's connections, plus the facility
   groups, tags, item categories, routing strategies, node config categories, and one page of
   recent routing decision logs with the tags of the orders they routed.
   - A user without `CATEGORY_READ` still gets a snapshot, without the item categories, and
     stderr says so. Only a config that names a category by `tenantCategoryId` needs them.
   - It is one paged request per facility, so a large network takes an hour or more.
   - It allows itself 4h unless `--timeout` is set, reads `--concurrency` facilities at a
     time (3 by default), and backs off when a gateway throttles.
   - If it stops (an expired session, a gateway that will not recover, Ctrl-C), run the
     same command with `--resume`. A run without `--resume` discards the earlier progress,
     and says so. `fft network status` says whether a journal is there to resume.
   - The file goes to the cache directory, one per project and base URL, readable by its
     owner only. **Never commit a snapshot or paste it anywhere: it is the tenant's whole
     network.**
   - `--scope managed` still reads every facility, but only the managed facilities'
     connections. Use it when suppliers make up most of the network and the question is
     what the hubs reach: it skips most of the crawl. A check of such a snapshot runs the
     rules it can, and names the rest on stderr (see "Scoped snapshots"). Never read a
     skipped rule as clean.
   - There is no incremental snapshot. The API cannot list the connections that changed
     since a given time, and a connection's version is its own: editing one does not change
     its facility. Every snapshot reads the connections in its scope afresh.
2. **`check`** runs the rules over the snapshot and sends no request. **Exit 0 means no
   problems; exit 11 means it ran and found some.** Any other code means it could not run,
   for example 3 when there is no snapshot.
3. **`reach`** explains one finding: every connection that could lead to a facility, for an
   order with the tags you give, and the first thing that rules each one out.
4. **`routing strategy tree`** explains the strategy side: the tree the router walks and,
   with `--order`, the branch it took for a real order.
5. **`infer`** and **`fft-network.yaml`** turn what the check guessed into what the team
   decided (see below).

## Reading a check

stderr says what the check **assumed**. Read it before the findings, because every
finding is only as good as these:

- **Hubs.** These are the facilities whose connections reach far more facilities than
  anybody else's. The cut goes at the largest jump in reach between neighbours, if that
  jump is at least 5×. Reach counts facilities, not connections: one wildcard connection
  reaches thousands. A facility above the cut whose reach all comes through one
  connection (a second one that adds nobody to its reach does not count), with a transit
  more than twice the median of the hubs that reach through several connections, is a
  fallback catch-all, not a hub: it is **set aside**, the cut is taken again without it,
  and stderr names it with that connection ("one connection to group G, 9-12 days,
  ..."). A connection without a transit time is never judged slow, and with no hub of
  several connections to measure by, nothing is set aside: fallbacks that reach ratio
  times further than every real hub stay among the hubs.
- **Stores and suppliers.** Stores are the other online managed facilities; suppliers are
  the online `SUPPLIER` facilities.
- **Peer groups.** Stores are compared with the others in their country, and groups
  smaller than 10 are not compared.
- **Order profiles.** These are the tag combinations of recently routed orders, reduced to
  the tags some connection reads, or the ones `profiles.declared` lists (see below).
- **Coverage.** For each country, how many stores a hub and a supplier reach. **A gap most
  of a country shares is no outlier, so no finding reports it; only this line shows it.**

`-o json` gives each finding as `{rule, subject, facilities, profiles, detail, evidence,
next}`, plus `state` on a rule that tells its cases apart (`offline-ref`, with
`offline.closedSince` set). Branch on `rule`, report `detail`, and start from `next`.

| Rule | What it finds |
| --- | --- |
| `no-source` | a store no online source reaches, for some order profile; the most severe |
| `peer-coverage` | a store no hub (or supplier) reaches, though one reaches at least 90% of its peers |
| `facility-ungrouped` | a store in no facility group, though at least 90% of its peers are in one; connections that target a group never reach it. A country where no store is in a group gives no finding |
| `expect` | a declared expectation a facility does not meet: too few sources reach it (`atLeast`), or too many (`atMost`), or a facility field fails its `has` (needs a config) |
| `dangling-ref` | a target, exclusion or `context` value naming a facility, group or tag value that does not exist |
| `offline-ref` | an offline facility that connections still lead to, once per facility; with `offline.closedSince` set, its `state` tells `closed` from `temporary` |
| `duplicate-edge` | connections of one source that are the same connection |
| `strategy-in-use` | no routing strategy in use, or more than one |
| `strategy-category` | a node's `categoryRef` that names no category |
| `strategy-inactive` | an inactive condition or node with nodes below it |
| `strategy-expired` | a node or condition whose time frames have all ended |
| `strategy-fallback` | a fallback facility that is missing or offline |
| `strategy-no-rating` | a path whose merged config has no active rating |
| `toolkit-hardcoded-id` | a facility id in a toolkit rule that names no facility |
| `connection-never-delivers` | a connection whose recurring non-delivery weekdays cover all seven days for some country |
| `connection-no-cutoff` | a connection with no cut-off time on any day, though at least 80% of its peers have one |
| `connection-cost-outlier` | a fallback cost of zero, or more than 5× above or below the median of its peers' |
| `config-drift` | the network has moved away from what `fft-network.yaml` pins |

The three `connection-*` rules read each connection's `cutoffTimes`, `fallbackCosts` and
`nonDeliveryDays`:

- **Peers** are the other connections from the same kind of source (hub, store, supplier).
  `connection-no-cutoff` also needs the same target type; `connection-cost-outlier` the same
  target, the same currency and the same cost unit. A group with fewer than 5 other
  connections says nothing.
- A cost of zero is a finding only where the peers' median is not zero: a tenant that prices
  nothing has no outliers. Costs are in major units (4.50, not 450 cents).
- `connection-never-delivers` counts only recurring non-delivery *weekdays*, per country.
  Single dates and recurring dates leave other days open.
- Each finding's subject is the connection's source; `evidence.connection` is the connection
  id, and a cost finding adds the value, the peer median and the peer count.
  `evidence.target` is where the connection leads: the tenant id of the facility it names,
  or the one facility a wildcard is narrowed to, or `*` when it leads to several, or to
  customers (`evidence.targetType` says which). The detail names it too. Many findings that
  share one target are usually one decision, not many problems:
  `jq 'group_by(.evidence.target) | map({target: .[0].evidence.target, n: length})'`.
- **Snapshot version.** A snapshot taken before fft read these fields (format 1) still
  loads, but the three rules, and any expectation with `maxCost`, are skipped: stderr says
  `Skipped <rules>: <reason>.` and names them. `-o json` stays the findings array, so a script reads the
  skip from stderr, or checks that the snapshot is current. Take a new snapshot to run them.

### Scoped snapshots

A snapshot taken with `--scope managed` holds no connections of suppliers. `check`,
`report` and `reach` never read that absence as "no connection".

- **Skipped** (stderr: `Skipped <rules>: <reason>.`):
  - `no-source`, because the store a hub misses may be reached by a supplier;
  - `peer-coverage (supplier)`;
  - `connection-no-cutoff (<kind>)` and `connection-cost-outlier (<kind>)` for each source
    kind with a facility whose connections were not read (by default `supplier`): they
    compare a connection with its peers, and a partial peer group says nothing;
  - each expectation whose sources include a supplier, by its name;
  - `config-drift (pinned hubs)` when a pinned hub is a supplier.
- **Checked in part** (stderr: `Checked <rules> only on the connections the snapshot holds: <reason>.`):
  `dangling-ref`, `offline-ref`, `duplicate-edge` and `connection-never-delivers`. What
  they find is real. What a supplier's connection would have shown, they never saw.
- **Run in full:** `peer-coverage` for hubs, `facility-ungrouped`, expectations sourced from hubs or other
  managed facilities, the `strategy-*` rules and `toolkit-hardcoded-id`.
- **The report** draws no supplier and no any-source column, and no single-source view of a
  source whose connections were not read, and says so in a banner at the top of the page,
  with what else the scope left out; `-o json` carries it as `unread` ("2 suppliers"),
  `leftOut` (the kinds' columns not drawn) and `sourcesUnread`. `reach` warns that a supplier's
  route is not in the snapshot.
- **Which scope?** `fft network status` and `check`'s stderr say which scope a snapshot has.
  `-o json` stays the findings array.

A connection whose `context` depends on an item's category or the recipient's address is
**conditional**: it is never counted as coverage, and a finding says when one exists. A
declared profile can say what the order has, which turns those entries into a verdict (see
"Declared profiles").

## Comparing with an earlier check

On a network with known gaps, `check` prints the same findings every run, and a new one is
easy to miss. Keep a run, and compare with it:

```sh
fft network check -o json > check.json
fft network check --baseline check.json
```

The first keeps a run; the second reports what changed since it.

- **How findings match.** By rule, subject and order profile, plus the connection, the
  expectation or the strategy node where a rule has several findings for one subject. A
  strategy finding goes by the ids of its strategy, node and condition, not by their names,
  so a rename is not news. A duplicate group goes by each connection id: deleting one copy
  of three leaves the gap unchanged, and only a copy that was added is new. A finding's text,
  counts and evidence otherwise do not matter, so a gap that grows is still the same gap. A
  finding that now holds for another order profile is **new**. A strategy whose tree cannot
  be read is not compared: its baseline findings are neither resolved nor new.
- **Three groups.** *New* and *resolved* are listed on stdout (`BASELINE` column); the
  *unchanged* are only counted on stderr, unless `--baseline-show unchanged` lists them too.
- **Exit code.** 11 only if there is a new finding; 0 when everything is unchanged or
  resolved. `--fail-on any` keeps exit 11 for any finding at all.
- **`-o json`** is one document, not the findings array: `findings` holds every current
  finding with `"baseline": "new"` or `"unchanged"`, `resolved` the baseline's own findings
  that are gone, and `counts` the three numbers. That document is also accepted as the
  next `--baseline`. Without `--baseline`, `-o json` is still the plain array.
- **Never resolved by a rule that did not run in full.** A finding of a rule left out with
  `--rule`, skipped, run on part of the network (`--scope managed`, an old snapshot), or
  `config-drift` without a config file is not called resolved: stderr counts it as `Not
  compared`. A finding the config now suppresses is counted as `Now suppressed`, not
  resolved either.
- **Refused, exit 3.** A file that is not what `check -o json` prints, a `baselineFormat`
  newer than this fft reads, a rule this fft does not know, or a finding written without
  the evidence needed to match it. Run `fft network check -o json > check.json` again with
  this fft.

## Explaining a finding

```sh
fft network reach --to BER-11
fft network reach --to BER-11 --tag orderType=bulky --result excluded -o json
fft network reach --to BER-11 --category HAZMAT --recipient-country DE
```

`reach` lists every connection from an online source whose target could be the facility:
one that names it, or a wildcard of its type.

- **`RESULT`** is `applies`, `conditional` or `excluded`. `--category <id>` (repeatable) and
  `--recipient-country <CC>` say what the order has, so a `CATEGORY` or `TARGET_COUNTRY`
  entry is evaluated instead of making the connection `conditional`.
- **`REASON`** names the first thing that rules the facility out, in the order the router
  meets it: the target, its exclusions, then each `context` entry
  (`context[2] FACILITY_GROUP does not list it`).
- **stderr** counts the results and names the reasons that exclude the most connections.
  On a real network one entry typically excludes thousands, and that line is the answer to
  give the user.

The `context` rules `reach` applies are the router's:

- entries combine with AND, and the values of one entry with OR;
- `FACILITY` and `FACILITY_GROUP` match the **receiving** facility;
- `NOT` means none of its values may match;
- a tag the order lacks fails a positive entry and passes a `NOT`.

## Measuring coverage

```sh
fft network coverage --from HUB-01,HUB-02,XD-01
fft network coverage --from role:hub --by address.country
fft network coverage --from HUB-01 --for role:store --profiles orderType=restock
fft network coverage --from role:hub --max-transit-days 2 --missing -o json
```

`coverage` is the numbers behind an `expect` entry, one row per source, group of stores
and order profile, without writing an expectation per row. Reach for it before writing or
loosening an `expect`, and to answer "how many of Germany's stores does HUB-01 reach, for
which orders, within how many days?".

- **`--from`** names the sources as `reachableFrom` does: `role:<name>`, or `type:<TYPE>`,
  `<field>=<value>` and facility ids, which all must match. A role and a selector exclude
  each other. **`--for`** is the stores counted (default `role:store`), **`--by`** the field
  they are grouped by (the config's `peers.by`, else `address.country`).
- **`--profiles`** takes `id=value[,id=value]` (every tag must match), repeated for "any of
  these". Without it every profile `check` uses is shown, declared or from the decision logs.
- **`REACHED`** is `118/120`: stores reached, over the stores in the group. **`TRANSIT`**
  is the smallest and largest `maxTransitDays` at which the source still reaches a reached
  store (`1-2d`, or `1d`). A store reached only through connections that declare no transit
  time is `untimed`: `maxTransitDays` would not count it, so `--max-transit-days` leaves
  it out. `--missing` names the stores not reached.
- Profiles with identical numbers are **folded** into one table line ("every profile");
  `-o json` is one record per source, group and profile, unfolded.
- It sends no request, and exits 0 whatever the numbers: it measures, `check` judges. A
  source whose connections the snapshot's scope did not read, or that is offline, has no
  rows, and stderr says so.

**A row is an expectation's answer.** `HUB-01`, group `DE`, profile `orderType=restock`,
within 2 days is the expectation

```yaml
for: {role: store, where: {address.country: DE}}
profiles: [{orderType: restock}]
reachableFrom: {facilities: [HUB-01], atLeast: 1, maxTransitDays: 2}
```

with `size - reached` findings, and the missing stores as their subjects. Two differences
to know: a source is never counted among its own group (it is left out of `size`, where
the expectation would report it as unreached); and the `(none)` group, the stores with no
value for the field, cannot be written as a `where`.

## Comparing two snapshots

```sh
fft network diff --base prod.snapshot.json.gz --other test.snapshot.json.gz
fft network diff --base last-week.snapshot.json.gz
fft network diff --base a.json.gz --other b.json.gz --fields status,customAttributes.kind
fft network diff --base a.json.gz --other b.json.gz --from HUB-01,HUB-02 -o json
```

`diff` answers "what is different between test and production?" and "what changed since
last week?". `--other` is the project's current snapshot when left out. Nothing is matched
by platform id, which differs on every tenant: a facility is the same by its
`tenantFacilityId` (one without it, by its platform id), a group by its tenant group id, a
category by its `tenantCategoryId`. Two facilities of one side with the same tenant id: the
first is compared, and stderr says so.

- **Facilities**: present on one side only, or a compared field differs. `--fields` takes
  `status`, `type`, `name`, `address.country`, `address.postalCode` and
  `customAttributes.<key>`; the default is `status,type,address.country`.
- **Connections**, per source both sides have and both read. A connection has no natural
  key, so it is the same connection when its source, its target and its context's shape
  (the types and operators of its entries) are the same; its id is not. Several connections
  of one shape are paired by the values they share. A changed one gives `differs`
  (`transit`, `context FACILITY`, `excludedFacilities`, ...) and, per list, the values only
  one side has, by tenant id: a `FACILITY` list that is shorter on one side names the
  facilities it misses.
- **Reach**, per source, group of stores and order profile: how many stores each side
  reaches, the transit range (as `coverage` measures them, so the same numbers), and the
  stores only one side reaches. `--from` names the sources as `coverage` does; the default
  is the role `hub`, taken from either side and measured on both.
- **Order profiles are the same on both sides.** With `profiles.declared` in the config, the
  i-th profile of one side is compared with the i-th of the other, each side's `tenant:`
  categories resolved against its own snapshot. Without them each side infers its kinds of
  order from its own connections and orders, which differ between tenants, so both are
  measured on the union of them, as tag-only profiles.
- The table has the columns `SECTION SUBJECT FIELD BASE OTHER` and a row per difference, so
  `grep ^reach` picks out one section; reach rows that differ the same way across profiles
  are folded into "every profile". `-o json` is one object with `base`, `other`,
  `facilities`, `connections` and `reach`, whose entries carry both sides' values; an empty
  section is `[]`, never missing.
- **It exits 0 whatever it finds**: tenants are expected to differ, and `set -e` scripts
  want the data. A source whose connections a snapshot's scope did not read is skipped, and
  stderr says so. It compares facilities, connections' targets, context, exclusions and
  transit times and reach; costs, cut-offs, non-delivery days, packaging and facility group
  membership are not compared.

## Seeing it

```sh
fft network report
fft network report -o json
fft network report --baseline check.json
```

`report` draws the check's own numbers as one HTML page beside the snapshot (the cache
directory, mode 0600): what the check assumed, and a heatmap with one row per peer group,
one column per kind of order, each cell the share of the group's stores a hub, a supplier
or any source reaches. A gap a whole country shares, which `peer-coverage` does not report
because it is no outlier, is a dark row there. A flag (⚑ n) counts the missing stores a
finding names about a source of that heatmap: `no-source` (every heatmap), `peer-coverage`
(the kind of source it names) or an `expect` finding that a store is reached too rarely (the
sources its `reachableFrom` names, so an expectation on HUB-01 flags the hubs' cells and
HUB-01's, not HUB-02's). The cell's tooltip splits the count by rule. Kinds of order whose
cells are the same in every group share one column, labelled as `coverage` labels a folded
line ("every profile"); the page's "Show every profile" unfolds them. Under "Findings by
rule" each rule opens into its findings, every one `check` reports for the same snapshot and
config: the subject with the facility's name, the detail, the evidence and the `next` step,
with a rule filter and a search over ids and names.

The heatmap's source can also be one hub on its own (when there are several), a custom role,
or a set of sources an expectation's `reachableFrom` names by facilities, type or where:
"some hub" hides a store HUB-02 misses as long as HUB-01 reaches it, and HUB-02's own
heatmap shows it. These count what `fft network coverage --from <source>` counts. A store
counts as reached when some member of the role or set reaches it, and reach that depends
on an item's category or the recipient's address does not count. A store that is itself
in the set counts as missed unless another member reaches it. The expectation's
`maxTransitDays` and `maxCost` are not applied to its heatmap (the transit filter below
offers the days), and expectations that name the same facilities share one heatmap. An
expectation that names a role is that role's heatmap. The page carries at most 50 of these;
it and stderr name the sources it leaves out, and the sources the snapshot's scope did not
read.

"Reached within [any | 1 | 2 | 3 | 5] days" counts every heatmap at a transit limit, as
`fft network coverage --from <source> --max-transit-days N` counts it: only connections whose
transit is at most N days, so a connection without a transit time counts at no limit. The
limits are 1, 2, 3 and 5 and every `maxTransitDays` the expectations use, up to 8 (the
expectations' first; the page names any left out), and there are none when no connection
has a transit time. At any transit time a cell shows its transit range (`1-2 d`), as
`coverage` prints a row's. At a limit, the cell detail lists the stores reached only beyond
it, slowest first with each one's fastest transit (up to 20), apart from the stores not
reached at all, and counts the ones only an untimed connection reaches; columns fold at a
limit only where they agree within it. The check's flags (`flagged`, `flaggedBy`) stay with
the stores not reached at all: a store reached only beyond a limit carries no flag, even when
an expectation with a `maxTransitDays` reports it (see the Expectations and Findings). Under `-o json`, `transitLimits` are the
limits, each matrix's `within[k].have` its counts at `transitLimits[k]` and `within[k].folds`
its folds there, `transitLimitsLeftOut` the expectations' limits the cap of 8 left out, and a
cell's `transit`, `untimed` and `beyond` the range, the untimed count and the slow stores.

With a config file, an Expectations section lists every expectation in force, the base
file's included, once each: the stores it is about, what it requires, the kinds of order a
`profiles:` scopes it to, and how many stores hold and fail it, the failing ones first and
the rest folded away. The counts are the `expect` findings `check` reports: a store fails
when it has an unsuppressed finding of that expectation, and holds when it has none. Its
details list each failing store with the finding's detail ("HUB-02 does not reach it"),
a suppressed failure marked as such with the suppression's reason, and an expectation the
check could not judge (a `maxCost` without one currency, a scope that left its sources
unread, `profiles:` that match no kind of order) is marked not checked, holding for none.

With a config file, a Suppressed section lists each suppression in force with what it
matches, its reason, its `until` date and how many findings it suppressed, marks one whose
date is within 30 days of the day the page is opened, and lists expired ones apart.

With `--baseline check.json`, the page is set against an earlier check, exactly as
`fft network check --baseline` sets it, with the same matching rules and the same refusal
(exit 3) for a baseline it cannot match: the findings tile says how many are new and
resolved since that file, each new finding is marked "new", each rule lists the findings it
no longer makes in a folded "Resolved since the baseline" list (at most 200 per rule), and
an "Only new" filter hides the rest. Each expectation's row counts its new and resolved
findings. stderr carries `check --baseline`'s `Baseline …: N new, N resolved, N unchanged.`
line. The baseline file holds no date, so the page names it as given on the command line, or by
its file name when the path is absolute.

Choosing a store opens its neighbourhood: what `reach` lists, counted into bundles of one
kind of source, result and reason, and drawn as lines into the store. It explains the
facilities asked for first, then every facility a finding names, then the stores the cells
list, up to `--max-facilities` (500), and the page says how many it explains for each
reason. `--facility BER-01` adds one; `--explain` adds every facility a selector picks, in
the grammar of `coverage --from` (comma-separated items all match; repeat for any of them):

```sh
fft network report --explain role:hub --explain type:SUPPLIER
fft network report --explain type:MANAGED_FACILITY,address.country=AT
```

Each explained facility makes the page larger; stderr says how many it explains by reason,
and the page's size. An id typed into the page that it does not explain gets a message that
says which it is: a facility of the snapshot (named, with its type) comes with the
`fft network reach --to` line that explains it and the `--facility` line that adds it, and
an id that is no tenant facility id of the snapshot (a typo) is told so, with no command; the
check covers tenant ids only, and the message points a platform id or a URN to `reach --to` and
`--facility`. The search
box completes every facility of the snapshot once two characters are typed.

For each store a cell lists, the cell's detail says why the heatmap's sources miss it: a
line per source (`HUB-01: no connection could lead here`, `HUB-02: excluded: FACILITY NOT
lists it`), the same reasons `reach --to` gives for that store and kind of order. A source
set of more than 20 (the suppliers, any source, a large role) is bundled instead, by what
the sources' connections do (`4,210 suppliers: no connection could lead here`), the five
largest bundles. A store `--max-facilities` left out keeps only the `reach` command.

- **Its header** says when the snapshot was taken (in UTC, with its age when the page is
  opened), its scope, the fft that took it and the fft that drew the page. Under `-o json`
  these are `snapshotAt`, `scope` (absent for `all`), `snapshotFftVersion` and
  `fftVersion`; the JSON holds no other time, so two reports of one snapshot diff clean.
- **You read `-o json`**, the data the page draws: `coverage[].cells[peer][profile]` with
  `have`, `missing` (at most 200 labels, `more` counts the rest), `flagged`, the missing
  stores a finding names about the matrix's sources, and `flaggedBy`, that count by rule (a
  store two rules name counts once in `flagged` and under both). Each matrix has a
  `source` (`kind:hub`, `hub:HUB-02`, `role:<name>`, `expect:<name>`), a `label` and a
  `group` (`kinds`, `hubs`, `roles`, `expectations`). The others also carry `from`, the
  argument that makes `fft network coverage --from` count the same matrix (`HUB-02`, `role:xd`,
  `type:SUPPLIER`); it is absent when the sources have no portable spelling, and a role's
  bare `label` is not a valid `--from`. Only the kinds' matrices carry `kind`, so
  `select(.kind == "hub")` still finds the one for all hubs. The others name at most 20
  missing stores per cell and leave `conditional` at 0.
  Each matrix's `folds` groups the profile indices whose columns are the same in every
  group (the same stores missed, not just the same 200 names, the same flags by rule and
  the same transit range): the page's folded columns.
  `sourcesOmitted` and `sourcesUnread` list the sources with no matrix, each with its
  `label`, `group` and `from`.
  `index` lists every facility of the snapshot, which `facilities` does not (it describes
  only the ones the view names), in parallel columns sorted by `labels`: row k is
  `labels[k]`, its `names[k]` (empty when it has none or it is the label), its type
  `typeNames[types[k]]` and its peer group `peers[k]`, an index into `peers` (-1 for a
  facility in no group).
  `neighbourhoods[label]`, whose `sets[profiles[k]]` are
  the bundles for `profiles[k]`, each with `kind`, `result`, `reason`, `count` and up to
  20 `sources`. Its `missed[source]`, for each matrix whose cells list the store, says
  why that matrix's sources miss it. A matrix of up to 20 sources lists them in `sources`
  (`itself` when the store is one of them), and `bySource[label][set]` holds each one's
  reasons: indexes into `sets[set]`, empty when none of its connections could lead to the
  store. A larger matrix has `bundled[set].lines` instead, each with up to 3 `sources`, a
  `count` and the same `bundles` indexes; `more` counts the sources past the fifth line.
  `explained` counts the neighbourhoods as `asked`, `findings` and `cells`,
  and `omitted` the ones the cap left out.
  `decided.profilesFrom` says where the kinds of order came from
  (`declared`, `orders` with `decided.routedOrders`, or `connections`), as `check`'s
  `Order profiles:` line on stderr does.
  `decided` says what the page drew with: `configFile` as `--config` gave it (an absolute
  path by its file name only), `configBase` as its `extends:` wrote it, and how many
  `expectations` and `suppressions` in force, the counts `check` prints on stderr.
  `suppressions[]` are the config's suppressions in force, in file order, each with
  `rule`, `matches`, `reason`, `until` and `count`, the findings it suppressed (each
  finding counts for the first one that accepts it, so the counts add up to
  `suppressed`); `expiredSuppressions[]` are those whose `until` has passed.
  `findingList` is every finding of the check once, in its order, with the fields
  `check -o json` prints (an evidence list the check keeps whole is cut to 10, and
  `cut[key]` counts the rest).
  `expectations[]` are the config's expectations in file order, each with `name`, `for`,
  `requires`, `targets`, `holds`, `fails` and `suppressed`; `scoped` and `profiles`
  (indices into `profiles`) when it has `profiles:`; `source`, the matrix of its sources;
  `skipped` with the reason when the check could not judge it; and `stores`, at most 100
  failing ones (`more` counts the rest), each with `findings` (indices into
  `findingList`) and `suppressed` (`detail`, `profiles`, and `by`, an index into
  `suppressions`).
  With `--baseline`, each `findingList` entry carries `baseline` (`new` or `unchanged`),
  each expectation `baseline` (`new`, `unchanged`, `resolved`: its findings, not stores),
  and `baseline` is `{source, counts: {new, unchanged, resolved}, notCompared,
  nowSuppressed, resolved, resolvedCut}`, the counts `check --baseline -o json` gives and
  `resolved` the baseline's own findings (`resolvedCut[rule]` counts those past 200).
  Without `--baseline` none of these keys is there.
  Give the user the page's path to open.
- It sends no request and exits 0 whatever it shows; `check` is the gate.
- The page is the tenant's network, like the snapshot: never put it in a repository or
  share it outside the user's own machine.

## fft-network.yaml

```sh
fft network infer
fft network config validate
fft network config show
fft network config schema
```

`infer` writes a starter file next to the code, with the reason for every value as a
comment above it. It pins the hubs it found, the peer grouping, where the order profiles
come from, and one `expect` per country a hub already covers. The facilities it set aside
as catch-alls go under `roles.hub.notHubs`, each with its reason as a comment above it:
delete an entry that is a hub after all, and pin it.

- **What stays in the file is pinned.** `check` follows it, and reports `config-drift` when
  the network moves away from it, so a changed result is a reviewed change to the file.
- **What is deleted is inferred again** on every run.
- `check` reads `./fft-network.yaml` when it exists. A file named with `--config` must
  exist, so CI cannot silently run without it.

**One base, a file per tenant.** A file can extend one other, so that a test and a
production tenant share their profiles and expectations, and each file holds only what
differs:

```yaml
# fft-network.test.yaml
version: 1
extends: fft-network.base.yaml   # relative to this file
roles:
  hub: { facilities: [HUB-01] }  # replaces the base's roles.hub; its store stays
expectAppend: [...]              # added to the base's expect
```

- A key the file does not write is the base's. Where both write a mapping (`roles`,
  `peers`, `profiles`, `offline`), each key the file writes under it replaces the base's
  value for that key whole. A list or scalar the file writes replaces the base's, and
  `null` removes it.
- `expectAppend` and `suppressAppend` add to the base's `expect` and `suppress`; a file
  writes a list one way or the other, not both.
- One level deep: a base that extends another file, or that appends, is refused. Both files
  say `version: 1`, and the base is a relative path that leads, symlinks followed, to a regular `.yaml` or `.yml` file.
- A problem in the base is reported with the base's file and line (`-o json`: `file`).
- **`config show` prints the effective file**, the two merged, as YAML (`-o json` for
  JSON), with categories named by tenant id as written. `--resolved` also resolves them
  against the snapshot and prints the ids a check of it uses. Run it to review a change to
  either file, and pair it with categories named by `tenantCategoryId` (below), whose
  platform ids differ per tenant.

**Declared profiles.** `profiles: {from: declared, declared: [...]}` replaces the profiles
taken from routed orders. An entry is either a plain map of tag id to value, or an object
with `name`, `tags`, `categories` and `recipient`:

```yaml
profiles:
  from: declared
  declared:
    - { orderType: restock }
    - name: Hazmat restock DE
      tags: { orderType: restock }
      categories: [HAZMAT]
      recipient: { country: DE }
```

- YAML anchors and aliases work as a whole entry or as the value of `tags`, `categories` or
  `recipient`, so profiles that share one category list can write it once (`categories: &ordinary
  [CAT-1]`, then `categories: *ordinary`). A YAML merge key works only in the plain form. An
  entry that is neither form is reported once, at its own line, with the two accepted forms.
- With `categories`, a `CATEGORY` entry passes when it lists every one of them; under `NOT`,
  when it lists none. An entry naming only some of several declared categories is
  `conditional`: category is a property of the item, so it holds for some of the order's
  items and not the rest. With `recipient.country` (two upper-case letters), a `TARGET_COUNTRY`
  entry is evaluated the same way. Without them the entry makes the connection
  `conditional`, as before.
- `TARGET_POSTALCODE` stays `conditional` always: fft does not know whether its values are
  exact codes, prefixes or ranges.
- The profile string carries them, `orderType=restock category=HAZMAT recipient.country=DE`,
  which is how findings, `config-drift` and the report tell profiles apart.
- `name` is a label for people: the report's columns and `fft network check`'s `PROFILES`
  column and coverage notes show it in place of the profile string. It changes nothing
  else: `-o json` findings, suppressions and `expect[].profiles` still use the profile
  string, so renaming a profile never turns it into a different one. Each name must be
  unique and non-empty. An entry whose only key is `name` is still a plain map (a tag
  called `name`); to name a profile without tags, write `{ name: Any order, tags: {} }`.
- `config validate` rejects an empty `categories` list or `recipient`, an empty or repeated
  `name`, and with a snapshot
  reports a category id no connection's `CATEGORY` entry names.

**Categories by tenant id.** A category's platform id differs on every tenant, so a file
that names it cannot be shared between a test and a production tenant. Wherever a category
is written (`profiles.declared[].categories`, `expect[].profiles[].categories`,
`suppress[].connection.categories`), name it by its `tenantCategoryId` instead:

```yaml
categories: [tenant:books-general]              # the short form
categories: [{ tenantCategoryId: books-general }]
```

- `check`, `reach` and `report` resolve each one against the snapshot's item categories
  before anything else, and refuse to run (exit 3) on one that matches no category or more
  than one, or on a snapshot that has no item categories (taken before fft read them, or
  without `CATEGORY_READ`): a profile with an unresolved category would match nothing.
- The resolved platform id is what the profile string carries, so findings and
  suppressions are the same as with the id written out; `name` still labels the profile.
- The report shows a category as the config writes it, `tenant:books-general`, with its
  name when the snapshot has one, whichever form the file used; `-o json` carries it per
  profile as `written` (the profile string so spelled) and `categoryRefs` (`id`, `ref`,
  `name`). `name` stays the identity. The Suppressions table and the exclusion reasons
  ("the order line is in none of …") spell their categories the same way, with the
  platform id as a tooltip; `-o json` carries them as `categories` on the view (by platform
  id) and on a suppression, and a suppression's `matches` is spelled with the reference. The
  `reach` line it offers keeps the platform id, since `reach --category` takes the id and
  resolves no `tenant:` reference.
- `config validate` resolves them when it has a snapshot and lists each one that does not
  resolve with its line; without a snapshot it checks only their spelling, and says so.

```yaml
version: 1
roles:
  hub:
    facilities: [HUB-01, HUB-02]
    notHubs: [SHIP-07]   # one wide default connection, long transit
peers:
  by: address.country
  minSize: 10
expect:
  - name: hub-coverage-de
    for: {role: store, where: {address.country: DE}}
    reachableFrom: {role: hub, atLeast: 2, maxTransitDays: 2}
  # maxCost counts only connections with a flat fallback cost of at most this much
  # (major units); it is read in one currency, and an expectation is skipped, with
  # a note on stderr, where the snapshot's costs are in several or it has none.
  #   reachableFrom: {role: hub, atLeast: 1, maxCost: 4.5}
  - name: replenishment-de
    for: {role: store, where: {address.country: DE}}
    profiles:
      - {orderType: [restock, transfer]}
    reachableFrom: {role: hub, atLeast: 1, maxTransitDays: 1}
  - name: main-warehouse-de
    for: {role: store, where: {address.country: DE}}
    reachableFrom: {facilities: [HUB-01], atLeast: 1}
offline:
  closedSince: customAttributes.closingDate
suppress:
  - rule: hub-coverage-de
    facility: BER-11
    reason: opens 2027-01, hub connections are added at go-live
    until: 2027-01-15
  - rule: offline-ref
    where: {customAttributes.kind: technical}
    reason: technical facilities are offline by design
    until: 2027-06-30
  - rule: connection-cost-outlier
    connection:
      to: {facilities: [XD-01]}
    reason: crossdock legs are priced at zero by design
    until: 2027-03-31
```

- **Roles of your own.** `roles` takes any other lower-case name beside `hub`, `store` and
  `supplier`, with the same selector (`type`, `facilities`, `where`). Use it to make a kind
  of facility the subject of an expectation, or the source it asks for, when `store` has
  been narrowed and would leave it out:

  ```yaml
  roles:
    store:   {type: MANAGED_FACILITY, where: {customAttributes.kind: branch}}
    webshop: {type: MANAGED_FACILITY, where: {customAttributes.kind: online}}
  expect:
    - name: webshops-reachable
      for: {role: webshop}
      reachableFrom: {role: hub, atLeast: 1}
  ```

  A custom role is only ever named in `expect`: `no-source`, `peer-coverage` and hub
  detection look at the three built-in roles and never change because of it. Its members
  are the online facilities it selects, and may also be in a built-in role. `check` and
  `reach` print each custom role and its count on stderr. A name that is a built-in, or one
  typo from one (`stroe`), is refused: the file would otherwise read it as a new role and
  leave `store` on its default. `outDegree` and `minJump` stay hub-only.
- **`profiles` scopes an expectation to some kinds of order.** Without it every order
  profile, declared or inferred, must meet the expectation, so one written for
  replenishment fails on online orders that reach the store through a slower catch-all
  connection. Each entry maps a tag id to a value or a list of values; a profile matches
  when it carries one of the values for every listed tag, and entries combine with OR.
  A finding lists the profiles it failed for, and its `of` counts only the profiles the
  expectation is scoped to. `validate` rejects an empty entry (`{}` matches everything)
  and, with a snapshot, reports an entry that matches none of the profiles; when every
  entry is dead it adds that the expectation never runs.
  An entry can also name categories and the recipient, in the shape a declared profile
  uses, to tell apart profiles that share their tags. A profile then matches when it
  carries one of the listed values for every tag, carries **every** listed category (it may
  carry more) and has the listed recipient country; a profile that declares no categories
  or recipient matches no entry that names one, so these only work with
  `profiles.from: declared`:

  ```yaml
  profiles:
    from: declared
    declared:
      - {tags: {orderType: restock}, categories: [ORDINARY], recipient: {country: DE}}
      - {tags: {orderType: restock}, categories: [CROSSDOCK], recipient: {country: DE}}
  expect:
    - name: crossdock-reaches-stores
      for: {role: store, where: {address.country: DE}}
      profiles:
        - tags: {orderType: restock}      # the plain {orderType: restock} would also
          categories: [CROSSDOCK]         # select the ordinary profile
          recipient: {country: DE}        # optional
      reachableFrom: {facilities: [XD-01], atLeast: 1}
  ```

  The plain form (`{orderType: restock}`) still means tags only. The object form is told
  apart by shape: every key is `tags`, `categories` or `recipient`, `tags` and
  `recipient` are mappings, `categories` is a list, and `tags` or `recipient` is present.
  `{categories: [A, B]}` alone is therefore still a plain match on a tag named
  `categories`; match on categories alone with `tags: {}`. `validate` rejects an empty
  `categories`, an empty category id and a recipient that is not a two-letter upper-case
  country, and with a snapshot names the category or country no profile has. Anchors and
  aliases work in an entry as they do in a declared profile; an entry that mixes the two
  forms is reported once, at the offending key.
- **A hub the list leaves out.** With pinned `roles.hub.facilities`, `config-drift` reports a
  facility whose connections reach as many facilities as a hub's do ("roles.hub does not
  pin it"). One that reaches many through a single wide connection with a long transit
  time is no supply hub: record that review with `roles.hub.notHubs: [SHIP-07]`, not by
  pinning it. It is then never reported as an unpinned hub and never counted as a hub,
  with pinned hubs or with `outDegree: relative`. A facility cannot be in both lists.
  `infer` already writes the facilities the heuristic sets aside there, and
  `config-drift` does not report a set-aside facility as unpinned; one you pin anyway
  is reported with the reason.
  `minJump` is the ratio the reach heuristic uses, for `outDegree: relative` and for
  `config-drift` alongside pinned hubs; the default is 5.
- **`reachableFrom` names its sources one way**: a `role`, which counts any facility of
  that role, or a selector (`facilities`, `where`, `type`, the same shape a role selector
  has). `atLeast` and `atMost` then count within the named set, so `facilities: [HUB-01,
  HUB-02], atLeast: 2` means both and `where: {group: G}, atMost: 0` that none of the
  group may reach the store; use it when a second hub covering a store must not hide that
  `HUB-01` does not reach it. A selector counts only the members that are online. An
  `expect` finding in this form names the members that do not reach the store, in its
  detail and in `evidence.missing`, and `profiles` lists the order profiles it fails for;
  a store the selector also picks is not counted as a source of itself. When fewer
  members are online than `atLeast` (a named hub is offline), the finding says the set is
  too small and `evidence.offline` names the offline members. `role` together with a
  selector, or neither, an empty `where` or `facilities`, or an `atLeast` above a bare
  `facilities` list, is a problem `config validate` reports.
- Run **`config validate`** before you propose any change to the file. It lists every
  problem with its line: unknown fields, values out of range, expectation names that clash,
  expired suppressions, an expectation naming a role nobody defined, an expectation's `has`
  with an unknown predicate or field path or with none or several predicates on a field,
  and, with a snapshot, names, and roles, that match nothing in the network, and a `has`
  field no facility carries.
  Exit 3 means the file has problems.
- `config schema` prints the JSON Schema, for an editor or before you write YAML.
- `config show` prints the config a run uses, merged with its base; read it, not the two
  files, before you reason about what a check will do.
- **A suppression needs a `reason` and an `until` date.** It applies through that day and
  then suppresses nothing; `check` warns about it and the finding comes back. Suppressed
  findings are counted on stderr, never hidden silently.
- **A suppression names its subject one way: `facility`, `where` or `connection`.** `where`
  takes the fields a selector does (`address.country`, `address.postalCode`, `group`,
  `customAttributes.<key>`) and silences that rule's findings for every facility that
  matches. It only suits rules about a facility: `no-source`, `peer-coverage`, `facility-ungrouped`, `expect`
  (and an expectation's name), `offline-ref` and `duplicate-edge`. `config validate`
  refuses it on `dangling-ref`, `config-drift` and the `strategy-*`, `toolkit-*` and
  `connection-*` rules.
- **`connection` suppresses `connection-*` findings by the connections they are about**, not
  by their source, and only for those three rules. Suppressing by `facility` would hide every
  future finding on that source's other connections too. All the keys given must hold:
  - `from` and `to` take a role, or `facilities`, `where` and `type`, as `reachableFrom`
    does. `to` matches only a connection whose every possible target is one it names, so a
    wildcard narrowed to `XD-01` by its context matches `to: {facilities: [XD-01]}`, and one
    that may also reach a store does not. A closed facility counts only when `to` names it: a
    connection that leads to `XD-01` and a closed `XD-02` matches `to` naming `XD-01` alone, and
    one that leads only to the closed `XD-02` matches only a `to` that names `XD-02`. A connection
    to customers never matches `to`.
  - `categories` matches a connection with a `CATEGORY` context entry naming one of them. A
    `NOT` entry, which keeps the category out, does not count. A category can be named by its
    `tenantCategoryId` (`tenant:crossdock`), as in a declared profile.

  `config validate` refuses an empty `connection`, one beside `facility` or `where`, and one
  on any other rule. With a snapshot it names a facility, role or category that matches
  nothing.
- **`offline.closedSince`** names the facility field (`customAttributes.<key>`) holding the
  day a facility closed, as `YYYY-MM-DD` or an RFC 3339 timestamp. Each `offline-ref`
  finding then carries a `state` (also in `evidence.state`), which you can branch on:
  - `closed`: the date is today or has passed. Its connections and the `context` entries
    naming it are dead weight to clean up.
  - `temporary`: the date lies ahead. Nothing needs doing yet.
  - `unknown`: no facility date to tell by. Set the field on the facility.

  Without `offline.closedSince` the finding has no `state`, and reads as before.

### An exclusion: `atMost`

`atLeast` only says "reached by enough". When the invariant is that a facility must **not**
be reached, for example a default lane that excludes a warehouse group with `NOT` so goods
do not pass a warehouse that has its own lane, write the upper bound. Dropping the `NOT`
or widening the group leaves every `atLeast` met, and only `atMost` reports it:

```yaml
expect:
  - name: default-lane-skips-warehouses
    for: {role: hub, where: {group: warehouse-group}}
    reachableFrom: {role: supplier, atMost: 0}
```

- `atMost` stands alone or pairs with `atLeast` (`atLeast <= atMost`). `atMost: 0` is valid;
  a file with neither bound is not.
- A finding names the facility that is reached too often. Its `detail` says who reaches
  it, and its evidence lists those `sources` and the `connections` that carry them, so
  `fft network reach --to <facility>` explains each one.
- `atMost` works with a selector too: `reachableFrom: {facilities: [SHIP-07], atMost: 0}`
  says that one facility must not reach the stores, whichever role it plays. Only the
  online members of the set count.
- **Limit: a conditional connection is not counted.** One that depends on an item's
  category or the recipient applies to some orders and not others, so it counts toward
  neither bound. An exclusion that is broken only for such a connection is not reported.

### Facility data: `has`

Many reach gaps start as a data gap: a field on a facility that the network's owner turns into
connection context (a `FACILITY` whitelist built from each store's list of suppliers) lacks an
entry, and the connection leaves the store out. `check` reports the missing reach eventually;
`has` reports the missing entry directly, from the facilities already in the snapshot:

```yaml
expect:
  - name: crossdock-supplier-listed
    for: {role: store, where: {address.country: DE, customAttributes.crossdockEnabled: true}}
    has:
      customAttributes.suppliers[].tenantFacilityId: {contains: XD-01}
```

- A `has` key is a field path: `address.country`, `address.postalCode` or
  `customAttributes.<key>`. Unlike `where`, a `customAttributes` path **goes into nested
  objects** with dots, and a `[]` after a key **takes each element of a list**
  (`customAttributes.suppliers[].tenantFacilityId`). Indices such as `[0]` and `group` are
  refused. In flow style (`has: {...}`) quote a key that holds `[]`.
- Each field names **one predicate**, read over the values the path yields:
  - `equals: v`: the field has a value and every value is `v`.
  - `contains: v`: some value is `v`. On a field that is not a list this is plain equality,
    never a substring match.
  - `in: [a, b]`: the field has a value and every value is listed.
  - `exists: true` / `notExists: true`: the field has a value, or has none. There is no
    `exists: false`; write `notExists: true`.

  A field that is missing, `null` or an empty string has no value, so does a list that is empty
  or a `[]` over something that is not a list. Numbers and booleans compare as `where` compares
  them (`equals: 5`, `contains: true`). Two conditions on one field are two expectations.
- The facilities are the `for` set: the role's online members, narrowed by `for.where`. No
  request is sent.
- **One `expect` finding per failing facility**, whatever the number of fields that fail: its
  `detail` names each field and its value, and `evidence.has` lists `field`, `predicate`, `want`
  and `value` (capped) for each, so a script can read the actual value. Its `next` points at
  `fft facility get <facility>`.
- **`has` and `reachableFrom` can be used alone or together.** Together the facility must meet
  both and each part reports its own finding; a part the check cannot judge (a `maxCost` with
  no costs in the snapshot) is skipped and named, and `has` still runs. A `has` finding is told
  from a reach finding by `evidence.has` (a reach one has `have` and `want`).
  An expectation with neither is a problem `config validate` reports. `profiles` needs
  `reachableFrom`: a facility's fields are the same for every order.
- A `suppress` entry by the expectation's name and `facility` (or `where`) accepts the `has`
  finding of that facility and its reach finding alike.
- With a snapshot, `config validate` names a `has` field that no facility carries: a typo, or a
  field since renamed. Every facility then fails it (`notExists` always holds).

## In CI

Commit `fft-network.yaml`, take a snapshot in the job, and gate on the check:

```sh
fft network snapshot --out network.json.gz
fft network check --snapshot network.json.gz --config fft-network.yaml
```

To fail only on what a change introduced, keep the last accepted run (`check.json`, from
`fft network check -o json`) and compare:

```sh
fft network check --snapshot network.json.gz --config fft-network.yaml --baseline check.json
```

Exit 11 then means a new finding. The baseline names facilities, so keep it out of public
artifacts, like the snapshot.

A job per tenant names its own file (`--config fft-network.prod.yaml`), each extending the
shared base.

Exit 11 fails the job with the findings on stdout. Anything else non-zero is the job
itself failing, not the network. Give the job a password-based session (see
[recipes](./recipes.md)), not a fixed `FFT_ID_TOKEN`: a fixed token cannot be renewed, and a
large crawl can outlast it. Keep the snapshot out of the job's artifacts, and the report
too: it is the same network, drawn.

## What you must not do

- **Never add a `suppress` entry, or loosen an `expect`, to turn a check green.** Propose it
  to the user with the reason and an expiry date. A person decides whether a gap is
  accepted.
- **Never change connections or the routing strategy to fix a finding** unless the user
  asks for that exact change. A finding describes the network; it does not authorise
  editing it.
- Do not read a `no-source` or `peer-coverage` finding as "the store gets no orders". A
  store fulfils from its own stock to the customer without any inbound connection. The
  finding says nothing **supplies** it, for the order profiles listed.
- Do not report tenant facility ids, group ids or tag values outside the user's own
  conversation.
