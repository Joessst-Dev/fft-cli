---
name: go-conventions
description: 'House conventions for Go code: readable names, at most 2 nesting levels, functions under 80 lines, at most 2 return values, tests in given/when/then blocks, project defaults, the definition of done and which bundled skill to load for which topic. Use when writing, reviewing or refactoring Go code or tests, or starting a new Go project.'
version: 0.3.0
---

# Go conventions

These rules apply to every piece of Go code you write or change in this project. They take precedence
over the general advice in the other bundled skills where the two disagree.

## 1. Readable names

Name variables, parameters and return values after what they hold. Do not use single letters or
cryptic abbreviations (`a`, `b`, `x`, `s`, `tmp`, `res`, `v`).

```go
// bad
for _, u := range us {
    if u.A { n++ }
}

// good
for _, user := range users {
    if user.Active { activeCount++ }
}
```

Short names are fine only for these idioms, which every Go reader knows:

| Name | Use |
|------|-----|
| `ctx` | `context.Context` |
| `err` | `error` |
| `ok` | comma-ok results (`value, ok := m[key]`) |
| `i`, `j` | integer loop indices |
| `t`, `b`, `f` | `*testing.T`, `*testing.B`, `*testing.F` |
| `w`, `r` | `http.ResponseWriter`, `*http.Request` in handlers |
| receivers | one or two letters of the type (`func (s *Server) …`), kept the same on every method |

Everything else gets a full, descriptive name. The wider the scope of a name, the more descriptive it
must be.

## 2. Function shape

**Nesting is at most 2 levels** inside a function body. When a third level would appear, such as a
`for` in a `for` with an `if` inside, move the inner part into a small function with a name that says
what it does.

```go
// bad: three levels
for _, order := range orders {
    for _, item := range order.Items {
        if item.Quantity > stock[item.SKU] {
            missing = append(missing, item.SKU)
        }
    }
}

// good: two levels, and the inner step has a name
for _, order := range orders {
    missing = append(missing, missingItems(order, stock)...)
}

func missingItems(order Order, stock map[string]int) []string {
    var missing []string
    for _, item := range order.Items {
        if item.Quantity > stock[item.SKU] {
            missing = append(missing, item.SKU)
        }
    }
    return missing
}
```

Keep the happy path flat: handle errors and edge cases first with guard clauses (`return`, `continue`),
and do not put an `else` after a branch that returns.

**80 lines is a refactoring signal.** A function that reaches 80 lines does too much. Split it into
smaller functions, each doing one step. Do not grow an existing function past 80 lines; split it first.

**At most 2 return values.** A function returns one value, or a value and an `error` or `ok`
(`(Order, error)`, `(User, bool)`). When it would return a third value, the results belong together:
return a struct named after what it holds, plus the `error` if there is one. `error` counts as one of
the two, so `(Range, bool, error)` is out too.

```go
// bad: three results the caller has to keep in order
func parseRange(input string) (int, int, error)

// good: the results have a name
type Range struct {
    Start int
    End   int
}

func parseRange(input string) (Range, error)
```

Ginkgo container closures (`Describe`, `Context`, `When`, `It`) are test structure, not control flow,
and do not count as nesting. Control flow inside them follows the same rules.

**Tests have a given, a when and a then block.** Every spec body (`It`, or the function of a
`DescribeTable`) is split into three blocks, in this order, each starting with its comment on its own
line and separated by a blank line:

- `// given`: the setup: inputs, fakes and the object under test.
- `// when`: exactly the one call being tested, its outcome stored in a descriptive name.
- `// then`: the assertions, and nothing else.

```go
var _ = Describe("missingItems", func() {
    It("reports the SKUs without enough stock", func() {
        // given
        order := Order{Items: []Item{{SKU: "apple", Quantity: 3}}}
        stock := map[string]int{"apple": 1}

        // when
        missing := missingItems(order, stock)

        // then
        Expect(missing).To(ConsistOf("apple"))
    })
})
```

- Leave out `// given` when there is nothing to set up. Never leave out `// when` or `// then`.
- When the call and the assertion cannot be separated (`Expect(func() { … }).To(Panic())`), write one
  `// when / then` block.
- Setup in `BeforeEach` is the given of each `It`. The `It` body still marks `// when` and `// then`,
  and `// given` for setup of its own.
- In a `DescribeTable`, the `Entry` parameters are the given; the table function has `// when` and
  `// then`.
- Tests with plain `testing` follow the same rule in the test function or `t.Run` closure.

## 3. Project defaults

For a new project, or when one of these is missing:

- `go.mod` on the latest stable Go release, with a `toolchain` line. Module path is the repository URL.
- Layout: `cmd/<binary>/main.go` (thin: wiring only) and `internal/` for everything else. Add `pkg/`
  only for code other modules really import. Details: `golang-project-layout`.
- A `Makefile` with `build`, `test`, `lint` and `fmt` targets that run the commands of section 4.
- A `.golangci.yml` (golangci-lint v2) that enforces section 2:

```yaml
version: "2"
linters:
  enable:
    - funlen
    - gocognit
    - nestif
    - revive
  settings:
    funlen:
      lines: 80
      statements: -1
      ignore-comments: true
    gocognit:
      min-complexity: 20
    revive:
      rules:
        - name: max-control-nesting
          arguments: [2]
        - name: function-result-limit
          arguments: [2]
  exclusions:
    rules:
      - path: _test\.go
        linters: [funlen]
formatters:
  enable:
    - gofmt
    - goimports
```

The linters only approximate the rules in sections 1 and 2. Follow the rules even where no linter
complains.

## 4. Definition of done

Before you report a change as finished, run these and fix everything they report:

```sh
gofmt -l . && goimports -l .     # no output means formatted
go vet ./...
go test -race ./...              # in Ginkgo suites: ginkgo -r -p --race
golangci-lint run
```

Do not skip, delete or weaken a failing test to make the run pass. If something cannot be fixed, say
so and say which check is still failing.

## 5. Which skill to load

| Topic | Skill |
|-------|-------|
| Formatting, line length, comments | `golang-code-style` |
| Naming packages, types, functions | `golang-naming` |
| Creating, wrapping and logging errors | `golang-error-handling` |
| Directory and module layout | `golang-project-layout` |
| Tests with the standard library or testify | `golang-testing` |
| Tests with Ginkgo: start here | `overview`, then `setup` and `writing-specs` |
| Running Ginkgo suites, parallel runs, filters | `running`, `parallelism`, `filtering` |
| A failing or flaky Ginkgo suite | `debugging-failures`, `ordering-and-flakes` |
| Table specs, async code and timeouts in Ginkgo | `tables-and-dynamic-specs`, `timeouts-and-async` |
| Ginkgo decorators and reports | `decorators`, `reporting` |
| golangci-lint configuration | `golang-lint` |
| CI pipelines | `golang-continuous-integration`, and `ci` for Ginkgo flags |
| Security review, vulnerabilities | `golang-security` |
| Goroutines, channels, locks | `golang-concurrency` |
| `context.Context` | `golang-context` |
| `go.mod`, upgrading dependencies | `golang-dependency-management` |
| Moving code to newer Go features | `golang-modernize` |
