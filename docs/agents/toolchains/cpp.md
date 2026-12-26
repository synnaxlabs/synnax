# C++ development

## Components

`/driver/` (real-time hardware integration — the main C++ component), `/client/cpp/`,
`/freighter/cpp/`, `/x/cpp/` (shared utilities). All built with Bazel.

## Bazel

```bash
bazel build //...    # everything
bazel build //driver # specific target
bazel build //driver/... --define platform=nilinuxrt
bazel test //driver/...
```

Platform-specific code uses `config_setting` + `select()` — prefer it over `#ifdef` —
for sources (`daemon_linux.cpp` vs `daemon_darwin.cpp`), deps (Modbus excluded on NI
Linux Real-Time), and linkopts (`ws2_32.lib`, `Iphlpapi.lib`). First-party targets set
no `copts`: `.bazelrc` gives all workspace code `WIN32_LEAN_AND_MEAN`, `NOMINMAX`, and
`_WIN32_WINNT=0x0A00` on Windows, so never define them in a target or a source file.

## Dependencies

<!-- R-279a15 ruled Q0182 -->

- When a library's newer major version is stable, you SHOULD move to it instead of
  staying on the old one.

## Style

clang-format (repo-root `.clang-format`: LLVM base, 88-char lines, 4-space indent).
Format with `scripts/clang_format.sh <path>`, check with
`scripts/check_clang_format.sh <path>` (see `scripts/AGENTS.md`); install the pinned
version via `scripts/install_clang_format.sh`, never a plain package-manager install.
Include order: system `<...>`, then vendor, then internal `"..."`. Naming: `PascalCase`
types, `camelCase`/`snake_case` functions (consistent within a component), `snake_case`
variables, `snake_case` members with no `_` or `m_` prefix and no `_` suffix,
`UPPER_CASE`/`kPascalCase` constants, lowercase namespaces.

🚨 **NO NAMESPACE TERMINATION COMMENTS.** Never `} // namespace foo` — bare closing
brace only. Claude sessions add these constantly. Delete on sight when editing a file
that has them.

Docs: Doxygen `///` with `@brief`/`@param`/`@returns` on public functions (`@` tags,
never `\brief`); `/// @brief` above each public struct/class member. A private member
gets one only when its name cannot carry the meaning. The universal body-comment and
doc-comment rules in the root AGENTS.md apply.

```cpp
/// @brief computes the number of days from the civil date to the Unix epoch.
/// @param date the civil date to convert.
/// @returns the number of days since 1970-01-01.
[[nodiscard]] constexpr int32_t days_from_civil(const Date &date);
```

## Linting

clang-tidy (repo-root `.clang-tidy`) runs as a Bazel aspect. Each source and header is
one cached action, and any finding fails the build. CI lints on Ubuntu. A pull request
lints the targets that own its changed files, or every target when it changes a lint
input such as `.clang-tidy`. Nightly lints every target, so a finding that a header
causes in an unchanged file shows there. Bazel fetches the clang-tidy that
`MODULE.bazel` pins, so linting needs no install. Pin clang-tidy and clang-format
(`scripts/install_clang_format.sh`) to one LLVM version, and change both in one pull
request that fixes the new findings.

```bash
bazel build --config=clang-tidy //driver/... # lint
scripts/clang_tidy_fix.sh //driver/...       # apply the fixes clang-tidy offers
```

The aspect lints each header as its own file, so a header must include, and its target
must depend on, everything it uses. Suppress one finding with
`// NOLINTNEXTLINE(<check>): <reason>` above its line, never a bare `NOLINT`. The aspect
skips a file whose header says `Code generated`. A target that holds vendor SDK headers,
or embeds a large generated table, takes `tags = ["no-clang-tidy"]`. In a test, read an
optional with `.value()`: the lint cannot see that `ASSERT_TRUE(opt.has_value())` makes
`*opt` safe.

Repo-specific rules live under `CustomChecks` in `.clang-tidy` as clang-query AST
matchers, and run as `custom-<Name>`. Match on types and AST shape, not on names, unless
the check is about the name itself. Test a new matcher with `clang-query` on one file
before adding it.

## Memory

RAII for all resources. `std::unique_ptr` (exclusive), `std::shared_ptr` (shared),
`std::weak_ptr` (non-owning); raw pointers only as non-owning references. `std::move`
when transferring ownership. Const-correct methods; prefer stack allocation. Dependency
injection via constructor parameters.

## Errors

```cpp
#include "x/cpp/errors/errors.h"

auto [result, err] = operation();
if (err) return {nullptr, err.wrap("failed to perform operation")};
```

## Testing (Google Test + testutil)

Name a test file after its source file (`foo.h` → `foo_test.cpp`), never a feature.

`*_test.cpp` co-located with source. `TEST` / `TEST_F` with `SetUp`/`TearDown` fixtures;
mock via interface implementations. Utilities from `x/cpp/testutil/testutil.h`:

- Async assertions: `ASSERT_EVENTUALLY_EQ/GE/LE/TRUE/FALSE/NIL`. A timed-out
  `ASSERT_EVENTUALLY_*` ends the test. Use the `EXPECT_EVENTUALLY_*` form in a helper
  that returns a value.
- `Error` success path: `ASSERT_NIL(fn());`, or `EXPECT_NIL(fn());` in a helper that
  returns a value, where an `ASSERT_*` macro does not compile.
- `pair<T, Error>` success path: `const auto val = ASSERT_NIL_P(fn());`
- `pair<T, Error>` error path: `ASSERT_OCCURRED_AS_P(fn(), EXPECTED_ERR);`. Use
  structured bindings and `ASSERT_OCCURRED_AS` only when the test then checks the
  error's message.
- Always verify the specific error type, never just that an error occurred.

## Gotchas

- SDKs required to compile: LabJack LJM, NI-DAQmx.
- LabJack and Modbus are excluded on NI Linux Real-Time via Bazel config.
- Include paths differ per platform — conditional includes where unavoidable.
- Check leaks with valgrind/ASAN. `#pragma once` or traditional guards.
- Target platforms: Windows, macOS, Linux, NI Linux Real-Time.
- Linux Drivers run on glibc 2.35 and later (NI Linux Real-Time 23.8 and later). CI
  builds them in `driver/linux.Dockerfile`, and `check_glibc_floor.py` fails a binary
  that needs a newer `GLIBC_` symbol or a shared libstdc++.
