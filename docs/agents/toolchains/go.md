# Go development

## Modules

`/core/` (server), `/cesium/` (time-series DB), `/gorp/` (typed KV tables),
`/freighter/go/` + `/freighter/integration/` (transport + its test server), `/arc/go/`
(Arc compiler), `/alamos/go/` (instrumentation), `/oracle/` (schema codegen CLI),
`/x/go/` (shared utilities).

Modules reference siblings via relative-path `replace` directives in each `go.mod`.
`go.work` is gitignored but fine for local convenience. It needs the `replace` line for
`google.golang.org/genproto` that `writeWorkspace` in `x/go/exports/exports.go` writes:
without it, an import of `googleapis/rpc/status` is ambiguous.

## Commands

- Build: `cd <module> && go build ./...`
- Exports: `cd x/go && go run ./cmd/exports ../../core ../../x/go ...` prints the
  exported identifiers that no other package's non-test code uses. Unexport them, or
  move a helper that other packages' tests need into a `testutil` package. Pass every
  module that can import the package. CI passes `-base` with a checkout of the target
  branch, so it fails on the findings that a change adds. It also fails on every finding
  of a module and usage (`unused` or `tests-only`) that `.github/exports-go.json` lists.
  A PR that brings a pair to zero adds it there. A file in `.github/exports-go/` names
  identifiers and the PR that adds their first caller, so an identifier can land before
  its caller. Use one file per caller, named after the caller's branch with each `/`
  changed to `-`, so PRs with other callers do not conflict. The check fails on a
  subfolder or a file that is not JSON. The check then fails on the caller's PR until
  that PR deletes the file. The nightly check fails when a caller is no open branch or
  open PR of this repository. A caller that is not Go code, such as the golangci-lint
  plugin build, goes in the `kept` list of `.github/exports-go.json`.
- Suites: `cd x/go && go run ./cmd/ginkgosuite ../../core` prints each package with
  Ginkgo specs but no `RunSpecs` call. Its specs never run. The lint job of each module
  runs it.
- Modernize: `CGO_ENABLED=0 GOOS=<os> go fix ./...` applies the modernizer fixes for one
  GOOS. CI fails when `go fix -diff ./...` prints a diff for any GOOS that lint checks,
  so run it for `linux`, `windows`, and `darwin`.
- Test: **always `ginkgo`, never `go test`**. `ginkgo` (package), `ginkgo -r`
  (recursive), `ginkgo -v`, `ginkgo --focus "Name"`. `go tool ginkgo` runs the version
  that the module's `go.mod` sets, as CI does.
- Generate: `go generate ./...`. A module with `stringer` directives pins `stringer` in
  its `go.mod` `tool` block, and the directives call `go tool stringer`.

## Style

golangci-lint built-in formatters (gofmt, gofumpt, gci, goimports, golines, swaggo;
configured in the root `.golangci.yaml`), 88-char lines, standard Go idioms. Imports
grouped: stdlib, then all others (gci). Format with `golangci-lint fmt` in the module,
check with `golangci-lint fmt --diff`. `golangci-lint run` (CI) also fails on
unformatted files. Pull request CI lints only for `GOOS=linux`, and the nightly run also
lints for Windows and macOS. Reproduce a Windows-only failure with
`GOOS=windows CGO_ENABLED=0 golangci-lint run`. A plain run reports only lines changed
since the merge base with `origin/main`. CI lints the whole module with
`--new-from-merge-base=`, but in `arc/go`, `cesium`, `core`, and `oracle` the complexity
linters still report only changed lines.

## Packages & naming

- Package names: lowercase, one word, singular (`channel`, `framer`, `writer`). When the
  natural name collides with a keyword, extend it (`ranger`, not `range`).
- One file per concern inside a package: `service.go`, `writer.go`, `retrieve.go`,
  `resource.go`, `transport.go`. Tests co-located.
- Exported names are contextual to the package: `channel.Service`, `channel.Key`,
  `channel.Writer` (see the root namespace rule). The core type may share the package
  name: `channel.Channel`.
- `internal/` hides implementation packages consumers must not import
  (`cesium/internal`).

## General rules

### Rule 1: Never ignore errors

No `_ = fn()`, no silently dropped returns, no bare `defer conn.Close()`. Handle every
error by: **returning** it (wrapped via `errors.Wrap` for context), **logging** it via
instrumentation when the contract can't return it (deferred cleanup, background
goroutines), **asserting** on it in tests, or **panicking** only on unrecoverable
programmer bugs. No exceptions for "can't fail in practice" or "best-effort cleanup".

```go
defer func() {
    if err := conn.Close(); err != nil { s.L.Warn("close conn", zap.Error(err)) }
}()
```

`errcheck` skips `fmt.Fprint`, `fmt.Fprintf`, and `fmt.Fprintln`. The `fprint` linter
reports them when they drop the error, except on a `*strings.Builder` or a
`*bytes.Buffer`, which cannot fail.

### Rule 2: Only `github.com/synnaxlabs/x/errors`

`fmt.Errorf` is forbidden in all cases (including `%w`), as are the std `errors` package
and third-party error packages. Use `errors.New(msg)`, `errors.Newf(format, ...)`,
`errors.Wrap(err, msg)`, `errors.Wrapf(err, format, ...)`. The `depguard` and
`forbidigo` linters enforce it.

`errors.Newf` makes only a `%w` argument a cause; `%v` or `%s` hides it from
`errors.Is`. Use `%w` for a cause, or pass `err.Error()` for a message. The `wrapverb`
linter enforces it.

### Rule 3: Sentinel errors for matchable conditions

If callers (including tests) will branch on an error condition, represent it as an
exported package-level `var Err<Condition>` — never a one-off `errors.New` that forces
substring matching. **Reuse existing sentinels first** by wrapping them
(`query.ErrNotFound`, `validate.ErrValidation`, `freighter.ErrStreamClosed`) — this
keeps `errors.Is` matching for both the specific and general shape:

```go
var ErrNotFound = errors.Wrap(query.ErrNotFound, "channel not found")
```

Create a new sentinel only when no existing one fits and the error is part of the
package's public contract. Never speculatively. Message starts lowercase, no trailing
period, doc comment says when it's returned.

Every package-level variable of type `error` starts with `Err`, or `err` when
unexported. The `errvar` linter enforces it.

### Rule 4: Validation errors wrap `validate.ErrValidation`

Any error for caller-provided data failing a rule, format, or completeness check wraps
`validate.ErrValidation` (`github.com/synnaxlabs/x/validate`), never a bare
`errors.New`. Prefer its helpers: `validate.New()` returns a `*Validator` whose methods
join multiple field failures. `Ternary`/`Ternaryf` take an arbitrary condition;
`NotNil`, `Positive`, `InBounds`, `NonZero`, `NotEmptySlice`, `NotEmptyString` cover
common checks; `PathedError` prefixes a field path for nested structs.

```go
v := validate.New()
v.NotEmptyString("address", cfg.Address)
return v.Error()
```

This generalizes: wrap the best-fitting existing general-purpose error
(`validate.ErrValidation`, `query.ErrNotFound`, `freighter.ErrStreamClosed`, ...)
instead of a fresh one-off. Introduce a new error type only when none fits, and justify
it in conversation, not a comment.

<!-- R-809a7c ruled Q2149 -->

- A check that finds validation problems SHOULD return them as path errors, which
  clients already decode.

<!-- R-e7f177 ruled Q2149 -->

- A validation message SHOULD state the limit plainly, never with the word "legacy".

### Rule 5: No throwaway debug scripts

Never create ad-hoc `main` packages or scratch files to explore behavior. Write a
focused Ginkgo `It("reproduces ...")` in the package under investigation and iterate
with `ginkgo --focus`. Temporary `fmt.Println` inside the test is fine (remove before
committing).

### Rule 6: Never edit generated code

Identified by `Code generated ... DO NOT EDIT.` headers and `.gen.` / `_gen` suffixes.
Edit the source `.oracle` schema in `/schemas/` instead, then run `oracle sync` — always
installing first via `./oracle/install.sh`, the only blessed install method (see
`oracle/AGENTS.md` Sync Workflow). If the schema language can't express the change,
investigate the generator in `/oracle/` (`analyzer/`, `resolution/`, `pipeline/`,
`codegen/`, `plugin/`), describe the gap and blast radius, and wait for user approval
before touching it.

### Rule 7: `any`, never `interface{}`

Everywhere — params, returns, map/slice elements, constraints, fields, assertions. Fix
`interface{}` to `any` when editing existing code.

### Rule 8: Use `any` with extreme caution

Default answer is no. Prefer, in order: concrete type → focused interface → generic type
parameter → sealed sum-like interface with one documented type switch → `any`.
Legitimate uses (exceptions, not the pattern): variadic logging/formatting args,
reflective serialization boundaries (`json.Marshal`), truly heterogeneous framework-edge
containers (DI registry). Justify each use in conversation with the user, not in an
inline comment.

### Rule 9: `set.Set[T]` for set membership

Use `set.Set[T]` from `github.com/synnaxlabs/x/set` — never hand-rolled `map[T]struct{}`
or `map[T]bool`. Same performance, clear intent. A map-of-bool is legitimate only when
the bool carries real tri-state/toggle meaning ("explicitly disabled" vs "not
configured").

### Rule 10: No `init()` functions, no ambient imports

Never use `init()` to run package-load-time side effects, and never import a package
solely for its `init()` (`import _ "pkg"`). Both hide behavior behind an import graph
instead of an explicit call. Wire the setup explicitly at the call site (a constructor,
an app-startup function) instead.

## Comments

The universal body-comment and doc-comment rules in the root AGENTS.md apply.
Go-specific form:

**Every exported identifier gets a doc comment.** Standard Go conventions: start with
the identifier's name, complete sentences ending in periods, single `//` block directly
above the declaration. An unexported identifier gets one only when its name cannot carry
the meaning: a subtle invariant, lock discipline, a surprising constraint.

```go
// Create persists a new channel with the given name and returns its populated
// record. It returns validate.Error if name is empty or already taken.
func (s *Service) Create(ctx context.Context, name string) (Channel, error)
```

**Exported struct fields get a tight one-line `//` comment above the field**: semantic
role, units, valid range, invariants. An unexported field gets one only for a real
invariant or lock discipline (`// mu guards pending and closed.`). Never a restatement
of the type, never trailing inline.

A config field comment ends with a blank `//` line, then its `[REQUIRED]` or
`[OPTIONAL]` marker line.

## Testing (Ginkgo/Gomega)

Suites in `*_suite_test.go`, tests in `*_test.go`, blackbox `package foo_test`. BDD
structure: `Describe`/`Context`/`It`/`Specify`; `Ordered` for sequential execution;
`Eventually`/`Consistently` for async; goroutine leak detection via
`ShouldNotLeakGoroutines()`. Utilities from `github.com/synnaxlabs/x/testutil`:
`MustSucceed`, `MustSucceed2`, `MustBeOK`, `MustOpen`, `DeferClose`.

These are SHOULD rules (root `AGENTS.md`, "How rules work"). When you break one, write
the case in the plan or PR.

### Rule 1: Unwrap `(T, error)` with `MustSucceed` / `MustSucceed2`

Never bind the error and assert `Expect(err).ToNot(HaveOccurred())` separately.

```go
ch := MustSucceed(svc.Create(ctx, "my-channel"))
frame, release := MustSucceed2(reader.Read(ctx))
```

### Rule 2: Assert errors inline with `Expect(fn()).Error().To(MatchError(...))`

Never capture the error into a variable first, not even the other return with `_`: that
discard means the test can't catch a partial-result bug, where the function wrongly
returns non-zero alongside the error. `.Error()` matches the error and asserts every
other return value is zero-valued.

```go
// Bad: discards the Source; a half-built Source on this error path would still pass.
_, err := auto.Factory{}.NewSource(cfg)
Expect(err).To(MatchError(myError))

// Good: asserts the Source is zero-valued too.
Expect(auto.Factory{}.NewSource(cfg)).Error().To(MatchError(myError))
```

### Rule 3: Unwrap `(T, bool)` with `MustBeOK`

```go
ch := MustBeOK(registry.Get("my-channel"))
```

When asserting `ok` is false (absence), use a matcher directly instead.

### Rule 4: Closer teardown via `MustOpen` / `DeferClose` / `DeferCleanup`

Never call `Close` from `AfterEach`/`AfterAll`/`AfterSuite` — cleanup belongs next to
the open. `MustOpen(v, err)` unwraps and registers `DeferCleanup(v.Close)`;
`DeferClose(v)` registers for an already-opened closer; raw `DeferCleanup` only for
multi-step shutdowns. `DeferCleanup` runs LIFO within scope.

```go
db := MustOpen(pebble.Open("", opts))
w := DeferClose(svc.NewWriter(ctx, cfg))
```

### Rule 5: Never read raw from a channel

`<-ch` blocks forever on failure; non-blocking `select` is flaky. Use
`Eventually(ch).Should(Receive())` / `Receive(&v)` (prefer when the value is needed) /
`Receive(Equal(expected))` / `BeClosed()`, and `Consistently(ch).ShouldNot(Receive())`
sparingly (it takes real time).

### Rule 6: Errors from `defer` in tests must be asserted

Prefer `MustOpen`/`DeferClose`/`DeferCleanup` (assertion built in). If plain `defer` is
genuinely clearer: `defer func() { Expect(w.Close()).To(Succeed()) }()`.
`defer w.Close()` and `defer func() { _ = w.Close() }()` are both discards.

### Rule 7: `DescribeTable` for parameterized tests

Same assertion over varying inputs → `DescribeTable` with one `Entry` per case (failures
name the case; focus/skip work per-entry). Never a `for` loop of cases inside one `It`,
never repeated near-identical `It`s. Separate `It`s only when cases need meaningfully
different setup or assertions.

### Rule 8: Never assert only that an error occurred

`HaveOccurred()`, `Not(Succeed())`, `Not(BeNil())` on errors are forbidden — they pass
when the code fails for the wrong reason. Always identify the error:
`MatchError(sentinel)`, `MatchError(ContainSubstring("..."))`, or both via
`SatisfyAll(...)`. The `errmatch` linter enforces it.

### Rule 9: No export_test.go

Never create `export_test.go` files (or any pattern that re-exports unexported
identifiers for tests). Tests exercise the public API; if a behavior is only reachable
through an unexported symbol, test it through the exported surface that uses it, or
reconsider whether the symbol should exist. The `testpackage` linter puts every
`*_test.go` file in a `_test` package, `package main` included. To test a `main`
package, move its logic into a package that `main` imports.

### Rule 10: Every suite wires goroutine leak detection

Every `*_suite_test.go` must call the leak checkers from
`github.com/synnaxlabs/x/testutil`. The `goroutineleak` linter enforces both:

- `var _ = ShouldNotLeakGoroutinesPerSpec()` at file scope (bottom of the file, after
  `RunSpecs`). Snapshots goroutines before each spec and asserts none leak after,
  catching leaks with per-spec precision.
- `ShouldNotLeakGoroutines()` as the first statement of every `BeforeSuite`, each
  function of a `SynchronizedBeforeSuite`, and every `BeforeAll`, so the snapshot is
  taken before the node creates its fixtures.

The linter also reports a check in any other place, except `ShouldNotLeakGoroutines()`
as the first statement of a `BeforeEach`.

```go
func TestChannel(t *testing.T) {
	RegisterFailHandler(Fail)
	RunSpecs(t, "Distribution Channel Suite", SuiteConfig())
}

var _ = ShouldNotLeakGoroutinesPerSpec()
```

Every `RunSpecs` call passes `SuiteConfig()` from `x/testutil`, which puts all specs in
random order and fails the suite on a pending spec. These settings live in code because
a Ginkgo flag disables the `go test` result cache. The `suiteconfig` linter enforces it.

### Rule 11: Every exported symbol gets its own specs

Adding an exported function, method, or type means adding specs for it in that package,
in the same change. Cover the success path and every documented failure condition — for
a validating helper, one entry per rejection it can produce.

Coverage through a caller in another package does not count. A helper exercised only by
its consumers has no spec that names it, so a regression surfaces as an unrelated
failure elsewhere, and deleting the last consumer silently drops the coverage.

### Rule 12: Test helpers that assert start with `GinkgoHelper()`

Any function or closure outside a spec body that runs an assertion — `Expect`,
`Eventually`, `MustSucceed`, `MustOpen`, and friends — opens with `GinkgoHelper()`.
Without it a failure reports the line inside the helper, which is the same line for
every caller; with it the report points at the spec that called the helper. The
`ginkgohelper` linter enforces it.

```go
importAndRetrieve := func(ctx SpecContext, path string) lineplot.LinePlot {
	GinkgoHelper()
	id := MustSucceed(imexSvc.Import(ctx, db, LoadEnvelope(path), opts))
	...
}
```

This covers named helpers, closures assigned to a variable, and exported helpers in a
`testutil` package (call `ginkgo.GinkgoHelper()` there). Spec bodies themselves — the
functions passed to `It`, `BeforeEach`, `DescribeTable` — already report their own
location and must not call it.
