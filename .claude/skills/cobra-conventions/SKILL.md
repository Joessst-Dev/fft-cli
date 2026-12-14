---
name: cobra-conventions
description: 'House conventions for Go command-line tools with Cobra and Viper: command/service layering, CLI interface rules (flags, arguments, exit codes, stdout/stderr), project defaults, the definition of done and which bundled skill to load. Builds on go-conventions. Use when writing, reviewing or testing Cobra commands, flags, arguments or configuration, or starting a new Go CLI.'
version: 0.1.0
---

# Cobra conventions

These rules add to `go-conventions` for command-line tools built with [Cobra](https://cobra.dev) and, where the tool
reads configuration, [Viper](https://github.com/spf13/viper). Everything in `go-conventions` still applies: readable
names, at most 2 nesting levels, 80 lines as the refactoring signal and its definition of done. Where this skill and
`golang-cli`, `golang-spf13-cobra` or `golang-spf13-viper` disagree, this skill wins.

## 1. Layering

Split every feature into layers, each in its own file or package under `internal/`:

| Layer | Does | Knows about Cobra/Viper |
|-------|------|-------------------------|
| command | read flags and arguments, call the service, print the result, return errors | yes |
| service | business rules, talking to other systems | no: takes `context.Context` and plain types |
| repository | files, databases, remote APIs (`go-postgres-conventions` from `go-postgres-starter` for PostgreSQL) | no |

Commands hold no business logic, and services never see `*cobra.Command`, flags or Viper. Pass `cmd.Context()` down
as the `context.Context`.

**Build the command tree in a function, not in `init()`.** This overrides the `cmd/<tool>/` + `init()` layout and the
global `viper` shown in `golang-cli`:

- `internal/cli` holds one file per command and `NewRootCommand(newServices ServiceFactory) *cobra.Command`, which
  creates every subcommand and calls `AddCommand`. No package-level `*cobra.Command`, flag variables or `viper`
  calls: each root gets its own `viper.New()`, so tests build a fresh, isolated tree.
- Services that need configuration are created from it: `type ServiceFactory func(Config) (Services, error)`, called
  in the root's `PersistentPreRunE` after the config is loaded. Tests pass a factory that returns fakes.
- `cmd/<tool>/main.go` only starts the tree and turns its error into the exit code:

```go
func main() {
    os.Exit(run())
}

func run() int {
    ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
    defer stop()
    err := cli.NewRootCommand(app.NewServices).ExecuteContext(ctx)
    if err != nil {
        fmt.Fprintln(os.Stderr, "error:", err)
    }
    return cli.ExitCode(err)
}
```

## 2. CLI interface rules

- The root sets `SilenceUsage: true` and `SilenceErrors: true`; `main` prints the error once. Use `RunE` and the
  other `*E` hooks only, and never call `os.Exit` outside `main`.
- Validate arguments with `Args` (`cobra.ExactArgs(1)`, `cobra.MatchAll(…)`), never with `len(args)` in `RunE`.
  Group related flags with `MarkFlagRequired`, `MarkFlagsMutuallyExclusive` and `MarkFlagsOneRequired`.
- Commands are verbs or nouns the user types (`deploy push`, `config show`); flags are kebab-case (`--dry-run`).
  Every command has a `Short`, and an `Example` when it takes arguments.
- **Exit codes are mapped in one place**, `cli.ExitCode(err)`: `0` for success, `2` for a usage error, `130` when a
  signal cancelled the context (`errors.Is(err, context.Canceled)`), `1` for everything else. Mark usage errors with
  a `*UsageError` type: wrap flag errors through `root.SetFlagErrorFunc` and argument errors through a small
  `usageArgs(validator)` wrapper. Services return sentinel errors; commands wrap them with context
  (`fmt.Errorf("push %s: %w", name, err)`).
- **stdout is for results, stderr for everything else.** Print results with `cmd.OutOrStdout()`, and progress, logs,
  prompts and warnings with `cmd.ErrOrStderr()`. Never use `os.Stdout`, `os.Stderr` or `fmt.Println` in a command.
- A command that prints data supports `--output text|json`. JSON output is one document with a stable shape, so
  scripts can rely on it. Colors only when stdout is a terminal, and never when `NO_COLOR` is set.
- Configuration precedence is flag > environment > config file > default. Environment variables are
  `<TOOL>_<KEY>` (`DEPLOY_API_URL` for `api-url`). Use Viper only when the tool has a config file or reads more than a
  few environment variables; then bind every configurable flag and wire `SetEnvPrefix`, `SetEnvKeyReplacer` and
  `AutomaticEnv` together (`golang-spf13-viper`). A missing config file is not an error.
- Never take secrets as flag values: they end up in the shell history and in `ps`. Read them from an environment
  variable, a file (`--token-file`) or stdin.
- Destructive commands ask for confirmation when stdin is a terminal and accept `--yes` to skip it. Without a
  terminal and without `--yes`, they fail with a usage error instead of waiting for input.

## 3. Project defaults

For a new project, or when one of these is missing:

- `github.com/spf13/cobra` at the latest release; `github.com/spf13/viper` only under the condition of section 2.
- A `version` command (and `root.Version` for `--version`) that prints version, commit and build date. Set them with
  `-ldflags "-X <module>/internal/cli.version=…"` in the `Makefile` build target, and fall back to
  `debug.ReadBuildInfo()` so `go install <module>/cmd/<tool>@latest` builds still report a version.
- Logging with `log/slog`, a text handler on stderr at level `warn`; a persistent `--verbose` flag switches to
  `debug`.
- Keep Cobra's built-in `completion` command. Add `ValidArgsFunction` and `RegisterFlagCompletionFunc` for arguments
  and flags whose values the tool knows (`golang-spf13-cobra`).
- Long-running work checks `ctx.Done()`, so `Ctrl-C` stops it cleanly through the signal context in `main`.
- When the binaries are distributed, a `.goreleaser.yaml` with the same `-ldflags` and a release job on tags
  (`golang-continuous-integration`). Not before.

## 4. Definition of done

Run the checks of `go-conventions` section 4. On top of them:

- Every command has tests that run the real tree: build it with `NewRootCommand` and a factory that returns fake
  services, then call `SetArgs`, `SetOut`, `SetErr` and `ExecuteContext`. Cover the happy path (stdout content, and
  the JSON shape for `--output json`), invalid flags or arguments (`ExitCode` is `2`) and each service error that
  the command maps. Build a fresh tree for every test case.
- Build the binary (`go build -o bin/<tool> ./cmd/<tool>`) and run `bin/<tool> --help` and one real command before
  you report a new command as finished.

Do not skip, delete or weaken a failing test to make the run pass. If something cannot be fixed, say so and say which
check is still failing.

## 5. Which skill to load

| Topic | Skill |
|-------|-------|
| CLI architecture: I/O, exit codes, signals, completion, testing | `golang-cli` |
| Cobra API: hooks, `Args`, flags, completions, doc generation | `golang-spf13-cobra` |
| Config files, environment variables, binding flags, `Unmarshal` | `golang-spf13-viper` |
| SQL, pgx, sqlc, migrations, repositories | `go-postgres-conventions` (bundle `go-postgres-starter`) |
| Everything else: naming, errors, tests, linting, security, concurrency | see the routing table of `go-conventions` |
