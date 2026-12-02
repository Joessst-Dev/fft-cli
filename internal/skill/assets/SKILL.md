---
name: fft
description: Drive the fft CLI against a fulfillmenttools tenant - read and change orders, facilities, interfacility connections, listings, stock, pick jobs, pack jobs and handovers, manage and activate routing strategies, simulate how an order would be routed, snapshot a whole fulfillment network, find its routing gaps offline and measure how many stores each hub reaches per country and order profile, compare two network snapshots (two tenants, or one tenant over time), and reach any of the API's 576 operations. Use whenever the user mentions fulfillmenttools, fft, an order, a pickjob or packjob, a handover, a listing, stock levels, a routing strategy, or a facility or warehouse in that system - and whenever they ask why an order was routed or sourced the way it was, why a store is not supplied, where an order would be fulfilled from, or how a fulfillmenttools concept works (a handover or pick job lifecycle, routing fences and ratings).
---

# Driving fft

`fft` is a CLI for the fulfillmenttools API. It signs in, refreshes tokens, and reaches
every operation the API has. You do not need an HTTP client, a token, or the API key: if
you find yourself reaching for `curl`, you have taken a wrong turn.

## Before anything else

```sh
fft project current
```

That names the tenant every following command will act on. **Check it before any write.**
A project called `staging` is a claim, not a guarantee, and the CLI will delete a
production facility just as happily as a test one.

Exit code 3 means no project is configured — see [recipes](references/recipes.md), and ask
the user rather than inventing credentials.

`metadata.version` in this file's frontmatter is the fft release that installed it. When
`fft version` names a different one, this skill may describe flags that have since moved:

```sh
fft version
fft skill status
```

`OUTDATED` means the user should run `fft skill install` (`--local` for a project skill);
it writes to their disk, so say so rather than doing it unasked. A `dev` build compares
nothing.

Never run `fft tui`. It is the interactive mode for a person at a terminal, and without one
it refuses with exit 2; every screen in it is an fft command you can run directly.

## Reading

Pass `-o json` whenever you are going to parse the answer:

```sh
fft facility list -o json
fft stock list --facility berlin-warehouse -o json
```

**stdout is data and nothing else.** Counts, notices, warnings, prompts and the
"new version available" banner all go to stderr, so a pipe is always safe and an empty
stdout genuinely means no results. Never scrape the table format; it is for humans.

## Finding the command — do not guess it

The surface has three tiers, and the discovery commands work offline, need no project, and
cost nothing:

```sh
fft api list --search pickjob
fft api describe getPickJob
fft api list --tag picking
```

`fft api list -o json` reports, for every operation, the `command` that runs it — the
fastest route from a word the user said to a command line you can run:

```sh
fft api list --search handover -o json
```

What this user normally runs is on record: `fft history top -o json` lists the operations
used most in the current project, with the `command` behind each.

1. **Curated** — `fft order`, `fft facility`, `fft connection`, `fft listing`, `fft stock`, `fft sourcing`, `fft routing`, `fft network`.
   Typed flags, real tables. Use these when they fit; see [commands](references/commands.md).
2. **Generated** — every other operation, as `fft <group> <operation>`, e.g.
   `fft picking get-pick-job`.
3. **Escape hatch** — `fft api <operationId>`, for anything at all.

Every command's `--help` carries the endpoint's summary, the permission it requires, and a
sample body. Read it. Do not guess a flag name — a guessed flag is a usage error at best,
and at worst it is a real flag that means something else.

## Understanding the domain

fft says what the API can do; it cannot say why the product behaves as it does — what a
handover job's states mean, why routing passed over the nearest facility. The
fulfillmenttools docs answer that, through an interface built for agents. The question you
send them leaves the machine, so it never names the tenant or its data. See
[references/concepts.md](references/concepts.md).

## Writing

The workflow is the same for all three tiers: print the sample body, edit it, send it.

```sh
fft stock create --example > stock.json
fft stock create --file stock.json
```

Rules that are not optional:

- **Show the user the command and the body, and let them confirm, before any write.** They
  can see their tenant; you cannot.
- **Versions.** The API locks optimistically, and how you send the version depends on the
  command. A handful of curated commands take `--if-version` (`facility patch|update`,
  `facility coordinates set`, `listing patch`, `stock update`) — everywhere else it is a
  field *in the body*, which the `--example` body already has. Do not add `--if-version` to
  a command that has no such flag; check `--help`.
- **Exit 7** is a version conflict: the object changed under you. Re-read it, re-apply the
  change, re-send with the version you just read. Never retry the same body — you would be
  undoing someone's work on purpose.
- **Exit 8** is a partial bulk write: some items in the file landed and some did not. Read
  the per-item results and fix those items. Do not re-send the whole file blindly.

A body the user sends often is worth saving. `fft template` keeps one as a file and fills
in the parts that change, and rendering it reaches nothing — it prints a body you then pipe
into the same commands as always:

```sh
fft template save rush-order --file stock.json --require email=order.consumer.email
fft template render rush-order --set email=a@b.de | fft order create --file -
```

See [references/templates.md](references/templates.md).

## Routing

The live routing strategy is what decides where every order is sourced. `fft routing`
manages it:

One strategy is `IN USE`; the rest are drafts. `get -o json` prints the whole tree —
nodes, fences, ratings.

```sh
fft routing strategy list
fft routing strategy get 3f9c1e77-2b4a-4f0e-9d61-8a2c5b7e4d10 -o json
fft routing strategy activate 3f9c1e77-2b4a-4f0e-9d61-8a2c5b7e4d10
fft routing strategy evaluate 3f9c1e77-2b4a-4f0e-9d61-8a2c5b7e4d10 --file order.json
fft routing strategy tree --order 0190d6e8-8c3a-7f1b-9d2e-4a6b8c0d1e2f
```

`activate` makes one strategy live, taking over from whichever was in use. It is versioned
in the body, so exit 7 means the strategy changed under you — re-read and retry.
`evaluate` is a read: it is safe under `--read-only` and answers "what path would this
strategy take for this order" without touching anything. `fft routing decision-logs` is
the audit trail of real routing runs (filter by `--order`, `--routing-plan`, `--process`,
`--tenant-order-id`), and `fft routing category` manages the node config category labels a
strategy references.

For the neighbouring "where would this order actually be fulfilled from" question, use
`fft sourcing simulate`.

`tree` draws the strategy as the tree the router walks; with `--order` it marks the branch
the router actually took for that order.

## Finding routing gaps

When the question is about the network rather than one order ("which stores does no hub
supply?", "why does nothing reach BER-01?"), take a snapshot and check it offline:

```sh
fft network snapshot
fft network check -o json
fft network reach --to BER-01
fft network coverage --from role:hub
fft network diff --base prod.snapshot.json.gz
fft network report
```

When the question is how many stores a hub reaches, per country and kind of order, within how many
days, `fft network coverage` measures it without writing an `expect` entry per number.
When the question is what differs between test and production, or what changed since last
week, `fft network diff` compares two snapshots by tenant ids and exits 0 whatever it finds.
When the user wants to see the coverage rather than read findings, `fft network report`
writes a page they open in a browser. A network with known gaps is checked against an earlier
run with `fft network check --baseline check.json`, which reports only what is new or resolved;
`fft network report --baseline check.json` marks the same on the page. Exit 11 from `check` means it found problems. Report them; **fixing one is a change to
where real orders go, and that is the network owner's decision.** Read
[network](references/network.md) before you go further.

## Exploring safely

`--read-only` on any command refuses everything that would change the tenant, before it is
sent — no token, no request. It can tighten but never loosen, so it is safe to add to any
command line you are not sure about:

```sh
fft facility patch berlin-warehouse --name "Berlin" --read-only
```

**Exit 10** means fft itself refused a write because the project is read-only. Nothing left
the machine. This is not an authentication problem and there is nothing to route around:
tell the user, and let them decide.

## Working offline

`fft emulator` runs a local server that mimics the API in memory — for a demo, a test, or
trying a command out without touching a tenant:

```sh
fft emulator --port 8080
```

It prints an `FFT_*` recipe to export in another shell; once those are set, every command
runs against the emulator. The top-level collections (facilities, stocks, orders, users)
are stateful — a create is remembered, a get reflects it, versions and pagination work —
and every other operation answers from a response synthesized from the spec. Signing in is
what does not work against it, so `fft project add` does not either; the printed
`FFT_ID_TOKEN` recipe is the way in. It holds all state in memory and forgets it on exit.

**Listings are the exception, and they will fool you.** Nothing can write the listings
store, so `fft listing list` is always empty, `fft listing get` returns a canned sample
listing that was never written, and `fft listing set` reports `1 updated` having stored
nothing. Rehearse a read-modify-write loop against facilities, stocks or orders instead.

It can also deliver domain events to a subscription's target, and all three targets the
API defines work — each bounded to your own machine. A `WEBHOOK` needs no flag but reaches
only a local callback URL (`--webhook-allow-remote` widens it); Pub/Sub and Azure Service
Bus reach a **local** emulator you run yourself (`--pubsub-emulator-host`,
`--servicebus-emulator-host`), never a real cloud. Startup prints which are live. A
mutation on one of a curated set of collections (facilities, orders, pickjobs, shipments
and a few more — not stocks or subscriptions) then delivers the matching lifecycle event,
and `fft emulator emit <EVENT>` delivers one that no mutation maps to. The full story —
seeding, the stateful model, the listings trap, and eventing end to end — is in
[references/emulator.md](references/emulator.md).

## Components

Some commands come from **components** — binaries installed alongside fft that add to its
command tree. `fft component list` says which are installed and who wrote them, and
`fft component info` says what each one is allowed to do.

A component runs as the user, with their credentials. **Never install one on their behalf
without asking**, and never pass `-y` to `fft component install` for them: that flag
answers the one question in the whole CLI that is about trust rather than about data.
`fft component init` scaffolds a new one (a command or a transport, in shell, Go, Python or
Node) that installs and runs straight away. See
[references/components.md](references/components.md).

## Never

- Print, echo, paste or log an ID token. `fft auth token` exists for scripts, not for chat.
- Ask for a password on a command line. There is no `--password` flag; there is
  `--password-stdin`, and that is deliberate.
- Add a `suppress` entry to `fft-network.yaml`, or loosen an `expect`, to make a check
  pass. Propose it with a reason and an expiry date; a person decides.
- Re-encode an id. They are strings that look like numbers and are up to 64 bits wide; a
  tool that parses them as floats will corrupt them silently. fft passes the API's own bytes
  through untouched — keep it that way.

## Read when you need it

- [references/commands.md](references/commands.md) — the curated commands, and the
  addressing rules that will otherwise bite you (a listing has no id of its own).
- [references/discovery.md](references/discovery.md) — getting from a word the user said to
  a command, across all 576 operations.
- [references/concepts.md](references/concepts.md) — asking the fulfillmenttools docs how
  the product works, and what must never go into the question.
- [references/recipes.md](references/recipes.md) — whole tasks: set up a project, bulk
  upsert, page a large result, run in CI.
- [references/troubleshooting.md](references/troubleshooting.md) — every exit code, and what
  to actually do about it.
- [references/emulator.md](references/emulator.md) — the offline emulator in full: its
  stateful model, seeding fixtures, and publishing events to a local Pub/Sub emulator.
- [references/components.md](references/components.md) — the components installed alongside
  fft: what one is allowed to do, and why installing one is the user's decision and not
  yours.
- [references/templates.md](references/templates.md) — saving a request body and sending it
  again with the parts that change filled in.
- [references/network.md](references/network.md) — finding routing gaps across the whole
  network: the snapshot, every check rule, explaining a finding, the HTML report,
  `fft-network.yaml`, and CI.
