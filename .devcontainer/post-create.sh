#!/usr/bin/env bash
# Installs the tools the make targets call that the base image does not carry. Every
# pinned version here mirrors a pin in .github/workflows — bump them together, or the
# container lints and builds with a different tool than the gate that judges the PR.
set -euo pipefail

cd "$(dirname "$0")/.."

gobin="$(go env GOPATH)/bin"

# Also fetches the go.mod `tool` directives (oapi-codegen, ginkgo), which `make generate`
# and the suites reach through `go tool`, so neither needs a separate install.
go mod download

# Must match the golangci-lint `version:` in ci.yml. golangci-lint type-checks with its
# own vendored go/types, so a different release can fail on the stdlib rather than on our
# code. Installed from its release binary, as upstream recommends, not built with go
# install, which upstream does not support.
golangci_lint_version=v2.14.0
if ! "$gobin/golangci-lint" version 2>/dev/null | grep -q "version ${golangci_lint_version#v} "; then
  curl -sSfL "https://raw.githubusercontent.com/golangci/golangci-lint/${golangci_lint_version}/install.sh" |
    sh -s -- -b "$gobin" "$golangci_lint_version"
fi

# The tools below are built, not linked into fft, so let go fetch whatever toolchain each
# one's go.mod declares — the same reasoning as ci.yml's govulncheck install step. Our own
# code is still built with the toolchain go.mod pins.
export GOTOOLCHAIN=auto

# Must match the goreleaser-action `version:` in ci.yml and release.yml (`make snapshot`).
go install github.com/goreleaser/goreleaser/v2@v2.17.1

# Unpinned, like the CI vulncheck job and `make vulncheck`.
go install golang.org/x/vuln/cmd/govulncheck@latest

# The static scanners CLAUDE.md asks a security review to run where installed; CI does
# not run them, so these pins have nothing to track.
go install github.com/securego/gosec/v2/cmd/gosec@v2.30.0
go install github.com/zricethezav/gitleaks/v8@v8.30.1

# changesets (root) and VitePress (docs/), from their lockfiles.
npm ci
npm ci --prefix docs
