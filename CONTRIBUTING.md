# Contributing to fft

```sh
make build      # build ./fft
make test       # go test -race -shuffle=on ./...
make lint       # go vet + golangci-lint — must be 0 issues
make fmt        # gofmt -s -w .
make generate   # regenerate everything derived from the swagger
make docs       # regenerate the documentation-site sources
```

## Devcontainer

`.devcontainer/` gives VS Code and Codespaces a container with every tool the make
targets call: Go 1.26, Node 24 (`.nvmrc`), golangci-lint, GoReleaser, govulncheck,
gosec, gitleaks and `gh`. The golangci-lint and GoReleaser versions in
`.devcontainer/post-create.sh` mirror the pins in `.github/workflows/ci.yml`; bump them
together, because a different golangci-lint can fail on the stdlib, not on our code.

The container has no OS keychain, so `fft login` cannot store a credential in it.
Nothing the make targets do needs a tenant. To log in from the container anyway,
`export FFT_NO_KEYRING=1`, which keeps credentials in a 0600 file instead.

## Generated code must be reproducible

**After a swagger update, run `make generate` and commit the result.** The upstream spec
is versionless and is regenerated without notice, so CI enforces that generated code is
reproducible: if `make generate` produces a diff, the build goes red. That red build is
the signal that the spec moved under you — it is a feature, not a nuisance.

`make generate` runs two generators, both writing into `internal/api/`:

- `oapi-codegen` → `fft.gen.go` — the typed client and models.
- `tools/specgen` → `opmeta.gen.go` — operation metadata: summaries, permissions, and
  the synthesized sample bodies behind `--example`.

**Widening endpoint coverage is a one-line change.** The generated commands and
`fft api <operationId>` already reach every operation; what
`api/openapi/oapi-codegen.yaml` controls is which tags get a *typed generated client*.
Add a tag to its `output-options.include-tags` list, run `make generate`, and commit.

## The agent skill is held to the same bar as the code

**Rename a flag and the suite will tell you which snippet of the agent skill you just
broke**, with its file and line. Fix the snippet in `internal/skill/assets/`, not the
spec: the skill is documentation an agent acts on.

Note that the drift spec only walks skill→command tree. A *new* command can go
undocumented and stay green, so when you add a curated noun, update `SKILL.md` (including
the frontmatter `description`) and `references/commands.md` yourself.

## A new `Deps` field needs a decision

`fft tui` runs many commands at once in one process. Each run gets its own `Deps`
from `Deps.forRun` (`cmd/fft/root.go`), and `forRun` lists the fields it copies by name
rather than copying the struct. So a field you add to `Deps` does not reach a run inside
the UI until you decide what happens to it:

- **shared** — safe for concurrent runs to share: a store that serialises its own access,
  a pure function, a seam a spec sets;
- **per run** — set by `forRun` itself, such as the run's stdin;
- **rebuilt** — left zero, because `Deps.complete`, `newRootCmd` or `execute` rebuilds it
  from the run's own flags and streams. Sharing such a field would be a data race, or one
  run's `--project` leaking into another's. A few fields, like `StartTUI`, are left zero
  because a run must never have them;
- **caller** — set by the runner on each run, like `Prompt`, which asks the run's questions
  in the UI.

Put the field in `forRun` if it is shared or per run, and record the decision in
`runDepsClassification` in `cmd/fft/tui_runner_test.go`. The spec *"a Deps for one TUI run
has every field classified"* fails for any `Deps` field missing from that map, and names
the field.

## The documentation site

`docs/` is a VitePress site published to GitHub Pages. Its guide pages come from two
places, and the front matter says which:

- **Generated.** A page whose front matter carries a `source:` key is rendered by
  `tools/docsgen` from that skill asset. Edit the asset and run `make docs`; editing the
  page directly is undone on the next run. `docsgen` also deletes a generated page whose
  source has gone away.
- **Hand-written.** A page with no `source:` key — install, the setup and auth guides,
  read-only projects, AI agents — is edited in place and `docsgen` never touches it. Add
  a new one to the sidebar in `docs/.vitepress/config.mts`; nothing generates that list.

`docs/reference/commands/` is rendered from the real command tree by the hidden
`fft gen-docs` command, so a new curated command gets its reference page from `make docs`.

CI's `docs no drift` job re-runs `make docs` and fails on any diff or uncommitted page,
exactly as it does for `make generate`. The README is **not** a source for the site: keep
it short and let it link out.

## Changesets

A pull request that changes what `fft` does carries a changeset: run `npx changeset` (after
`npm ci` at the repo root), pick the bump, and describe the change for someone running the
CLI. That text is the changelog entry and the release note, so write it for them, not as a
commit summary. [`.changeset/README.md`](.changeset/README.md) says which bump fits which
change.

The `changeset` check fails a pull request without one. Docs-, CI- and tooling-only pull
requests are labelled `no-changeset` instead; Dependabot's are exempt automatically.

## Conventions

Go 1.26. Comments explain **why**, not what — a comment that restates the code is noise;
the existing files are the reference. Commit messages and PRs carry no AI attribution.

**Nothing that identifies a live tenant leaves the machine.** Checking a change against a
real tenant is encouraged — it is the bar for a hand-written `--example` body — but the
tenant's identity is not part of the finding. Base URLs, project ids, usernames, emails,
and the ids of real facilities, connections and orders stay out of commit messages, PR and
issue text, code comments and docs. "A pre-production tenant" carries exactly the same
evidence, and examples use obvious placeholders (`BER-01`,
`8f14e45f-ceea-467a-9575-25a1b5c8b3a1`) for the same reason.

This repository is public, and the removal is never clean: GitHub keeps the pre-edit body
of every issue, PR and comment and serves it through the content-edit history, so an
identifier published by accident cannot be taken back without asking GitHub Support to
purge it. Getting it right the first time is the whole of the control.

## Releasing

Merge the "Version packages" pull request. Nobody tags by hand.

On every push to `main`, `release.yml` collects the pending changesets into that pull
request: it bumps `version` in `package.json` and moves the changeset texts into
`CHANGELOG.md`. Merging it leaves no changesets pending, so the next run tags `vX.Y.Z`
and GoReleaser builds and publishes that tag, with the version's `CHANGELOG.md` section as
the release notes. A `v*` tag pushed by hand no longer starts a release.

If GoReleaser fails after the tag exists, use "Re-run failed jobs" on that run, or dispatch
`release.yml` with the tag (`gh workflow run release.yml -f tag=v0.11.0`).

For a prerelease, `npx changeset pre enter rc` on a branch and merge it: the Version pull
request then produces `v0.11.0-rc.0` and so on, which GoReleaser marks as prereleases and
keeps out of the tap and the bucket. `npx changeset pre exit` returns to normal releases.

This requires these to exist:

- The tap repository **`Joessst-Dev/homebrew-tap`** — a separate repo, created by hand.
- A repository secret **`HOMEBREW_TAP_TOKEN`**: a fine-grained PAT with `contents: write`
  on that tap repo. The workflow's built-in `GITHUB_TOKEN` cannot push to another
  repository, which is the whole reason this secret exists.
- The Scoop bucket **`Joessst-Dev/scoop-bucket`** — also a separate repo, shared with
  other Joessst-Dev tools; the release writes only `bucket/fft.json`.
- A repository secret **`SCOOP_BUCKET_TOKEN`**: a PAT with `contents: write` on the
  bucket repo. The tap PAT with its repository access widened to the bucket can serve
  as both.
- A GitHub App installed on this repository, with its client id in the repository
  variable **`RELEASE_APP_CLIENT_ID`** and a private key in the secret
  **`RELEASE_APP_KEY`** (the release App argus-table uses serves). A pull request opened
  with `GITHUB_TOKEN` starts no workflows, so without the App the Version pull request
  gets no CI until someone closes and reopens it. The workflow falls back to
  `GITHUB_TOKEN` when the App isn't configured, but that fallback also needs **Settings →
  Actions → General → "Allow GitHub Actions to create and approve pull requests"** turned
  on, which it is not here. Without it the `version` job fails when it opens the Version
  pull request, so a missing App is a red run, not a quiet one.
