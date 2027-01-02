# Repo scripts

Scripts developers run, most also used by CI. Prefer them over hand-rolled equivalents:
they encode repo-wide conventions (file lists, ignore patterns, header formats) that are
easy to get wrong by hand.

## Formatting

- `fix.sh` — adds copyright headers to files and formats them with Prettier, Ruff,
  `golangci-lint fmt`, and clang-format. With no arguments it fixes files changed
  against the merge base with `origin/main`; `--staged` fixes staged files and stages
  the fixes, in a merge only the files that differ from both sides; file arguments fix
  only those files. With no Prettier, it fails for a file that CI checks with Prettier:
  run `pnpm install`. It skips any other formatter it cannot find. It leaves Go files
  under `testdata` unformatted, as a module run of `golangci-lint fmt` does, because
  analyzer fixtures need their long lines.
- Go has no repo script: format with `golangci-lint fmt` in the module (dry run:
  `--diff`), driven by the formatters in the root `.golangci.yaml`.
- `clang_format.sh <path>` / `clang_format.sh --files <f1> <f2> ...` — formats
  `.cpp`/`.hpp`/`.h`/`.cc` in place, parallelized across cores. Excludes come from the
  root `.clang-format-ignore`. `check_clang_format.sh <path>` — dry run, non-zero exit
  on diffs.
- `install_clang_format.sh` — installs the pinned clang-format with `uv tool install`.
  Always use this over a package manager, so the version matches CI. Bazel fetches
  clang-tidy itself (`MODULE.bazel`).

## Linting

- `clang_tidy_fix.sh <bazel targets...>` — applies the fixes clang-tidy offers for the
  C++ files in the targets, then formats the changed code. Lint without fixing through
  `bazel build --config=clang-tidy <targets>`.
- `clang_tidy_wrapper.sh` — the clang-tidy the Bazel aspect runs. Never call it
  directly.
- `python3 scripts/check_client_includes_cpp.py` reports C++ files in `driver` and
  `arc/cpp` that include `client/cpp/synnax.h` but do not use the `Synnax` client.
  Include the client modules the file uses instead. The C++ test job runs it.
- `python3 scripts/check_test_briefs_cpp.py [paths...]` reports C++ tests with no
  `/// @brief it should ...` comment above their `TEST` or `TEST_F`. No CI job runs it
  until the existing tests have briefs.

Prettier (TS) and Ruff (Python) run via each toolchain's own CLI, not a repo script.

- `uv run --project scripts scripts/check_exports_py.py` — reports top-level Python
  names without a leading underscore that only their own module or test code imports.
  Tests may import names from a test utility (`testutil`, `test`, or `mock`). Fix a
  finding with a leading underscore, or move the helper into a test utility. The package
  list is `PACKAGES` in the script.
- `python3 scripts/check_docstrings_py.py [directory ...]` reports Google-style
  docstring sections (`Args:`, `Returns:`, `Raises:`, `Yields:`) and `:return:` fields.
  Each Python package's CI job runs it.
- `uv run --project scripts scripts/check_suppressions_py.py` reports every Python
  suppression in the tracked and untracked files: `# type: ignore`, `# noqa`, and
  `# pyright: ignore` comments, file-level directives such as `# ruff: noqa` and
  `# mypy: ignore-errors`, `typing.cast` calls under any name, and any use of
  `TYPE_CHECKING`. It skips generated files. The `suppressions-py` CI job runs it.
- `python3 scripts/check_exports_ts.py` — reports TypeScript exports that only their own
  module or test code use. It runs Knip in production mode, then traces each finding. An
  export that only other modules' tests use is allowed only in a test utility directory
  (`testutil`, `test`, or `mock`).
- `uv run --project scripts scripts/check_dead_code_go.py` — runs the pinned `deadcode`
  in each Go module for Linux, Windows, and macOS, and reports the functions that no
  main package or golangci-lint plugin of any module reaches on any of them, and the
  files that none of them compiles and no generator writes. Tests are not callers: move
  a helper that only specs use to a `testutil` package, which the check skips. It fails
  on any finding; remove the dead function or file. The `dead-code-go` CI job runs it.
- `uv run --project scripts scripts/check_dead_code_py.py` — runs the pinned `vulture`
  with a minimum confidence of 80 over the uv workspace members. It fails on a finding
  that `.github/dead-code-py.json` does not list, and on a listed finding that is gone.
  Line numbers do not count. Remove a new finding, or prefix an argument that a
  signature needs with an underscore; after you remove listed code, `--write` updates
  the list. The `dead-code-py` CI job runs it.
- `pack_ts.sh <package> <dir>` — builds and packs `@synnaxlabs/<package>` and its Synnax
  dependencies, then installs it in a new project in `<dir>`.
  `check_declarations_ts.sh <package> <dir>` then runs `tsc` on that project with
  `skipLibCheck` off, with `bundler` and `nodenext` resolution, and with each supported
  TypeScript minor (pinned in the script). It also checks a Node.js consumer with no DOM
  lib, with the types of the oldest Node.js line in the package's `engines`. With
  `--window`, it only fails if the pins are not the newest patch of each minor less than
  two years old (Nightly runs it).
- `check_wheels_py.sh <dir> <python>...` — builds the Python packages as the release
  does (`.github/scripts/build_py.sh`), then installs the wheels in a new virtual
  environment per Python. In each, it imports every module, checks that `Synnax()` with
  no Core raises `Unreachable`, runs `sy --help`, and runs strict mypy on a script that
  uses the installed `synnax`. It runs on Linux, macOS, and Windows.
- `check_frozen_py.sh <dir> <python>` — run after `check_wheels_py.sh` with the same
  `<dir>`. It builds a PyInstaller app that uses the wheels, with no flags. The app
  checks the client version, the keyring backends, and that `Synnax()` with no Core
  raises `Unreachable`. It runs on Linux, macOS, and Windows.

## Copyright headers

- `update_copyrights.sh` — rewrites or inserts the BSL header (from
  `licenses/headers/template.txt`) on every tracked file, repo-wide. Comment style and
  leading-line handling (shebangs, `@echo off`, astro frontmatter fences) are resolved
  per file extension. Reads `.copyrightignore` for exclusions. Never call its `__batch`
  worker mode directly.
- `check_copyrights.sh [subdir]` — read-only check of the same rules, scoped to an
  optional subdirectory; non-zero exit on missing, stale-year, malformed, or duplicate
  headers. Last year is not stale, so CI stays green at New Year until a person runs
  `update_copyrights.sh` on the repo. Run before push after adding or copying files.

Neither script touches `.oracle` schema files. An Oracle output (a `*.pb.go` file, or a
file with the `Code generated by oracle. DO NOT EDIT.` banner in its first 30 lines)
keeps any past header year, because Oracle keeps that year and freezes the files in
`versions/vN` packages. Files that other tools generate, such as stringer output, get
the current year. Both scripts source the rule from `common/copyright.sh`.

## Codegen

- `check_go_generate.sh <path>` — runs `go generate ./...` in `<path>` (repo-root
  relative), then `git add --intent-to-add` so new generated files show up in
  `git diff`. Verifies generated Go output is checked in and current; not a fix-up.

- `python3 scripts/common_passwords.py` writes the list of common passwords that the
  Core refuses, `core/pkg/service/auth/password/common.txt`. It downloads about 150 MB
  from pinned commits.

## Agents

- `dispatch_agent_task.sh [--dry-run] [--agent claude|codex] [--repo owner/name] SY-####`
  — sends an `agent-task` dispatch that asks a remote agent to fix a Linear issue, then
  prints the run link. Used by the `bug-from-email` skill.

## Versioning and release

- `python3 scripts/release_notes.py check|preview|join`: checks, prints, or publishes
  the release notes in `site/docs/src/releases/next/`, one file per PR.
  `preview --version X.Y.Z` prints the page, and `join --version X.Y.Z` writes
  `X-Y-Z.mdx` and deletes the notes. The "Release notes" CI job runs `check`.
  `site/docs/README.md` gives the note format.
- `uv run reliability.py <run-url> --version <X.Y.Z>`: builds the docs reliability page
  data from a CI run and uploads it to DigitalOcean Spaces, under the release's train.
  Redeploy the docs to publish it. Needs `gh` auth, `DO_SPACES_KEY`, and
  `DO_SPACES_SECRET`. `--hitl <run-url>` adds the tests of a `Test - HITL` run of the
  same code, which ran on real hardware. `--manual-pass <skip reason>` notes that the
  tests skipped for that reason were run by hand and passed; `--manual-note <text>` says
  why, on the page.

## Bazel

- `run_bazel.sh <bazel arguments...>` — runs Bazel, and recovers once from an external
  repo that a repo contents cache deletion left unloadable, or from an external link or
  compile against outputs of another dependency version. Only the Windows CI steps use
  it, because those runners hold one output base for weeks.

## Coding agents

- `agent/run` — runs Claude Code or Codex headless, then opens a PR, comments on a PR,
  or writes a report under a GitHub App bot identity. `--dry-run` pushes nothing. The
  module docstring in `agent/agent.py` lists the flags and the environment.
- `python3 scripts/agent/pr_board.py [N ...] [--mine] [--format text|markdown|json]` —
  the live state and readiness of PRs from one batched, fully paged GraphQL query. Use
  it, not `gh pr view` or `gh pr checks` loops, for any PR status. It caches each PR for
  60 s in `~/.cache/synnax-agent/pr`, so parallel sessions share one API budget.
  `--fleet NAME` reads the PRs of a fleet.
- `python3 scripts/agent/fleet.py NAME add-pr|remove-pr|add-agent|decision|show` — keeps
  a session's PRs, agents, and open decisions in
  `~/.cache/synnax-agent/fleet/NAME.json`, so a restarted session can pick them up.
- `python3 scripts/agent/pr_watch.py` — watches the PRs of every fleet under launchd and
  appends each change (review, score, CI failure, conflict, dequeue, ready, merge) as a
  JSON line to `~/.cache/synnax-agent/events/NAME.jsonl`. GitHub events
  (`gh event listen`, one subscription per PR) drive it, with a full poll every 15
  minutes. It reads queued PRs, and PRs GitHub refuses a subscription for, every 3
  minutes, and writes a `watch_mode` line when that starts and ends. A session watches
  that file with `tail -n 0 -F`. Run `pr_watch.py install` once from the main checkout
  to load the launchd agent.

An agent in an isolated worktree runs these by path with literal arguments, so the
worktree guard accepts them:

- `agent/git-sync-pr <pr>` — from the PR's head branch: fetches, merges the remote head
  and a `main` or `release/` base, and pushes with no force. It never merges a stacked
  child's parent; the stack's owner restacks with `gh stack`. It stops when the remote
  head was force-pushed, and refuses to push when someone pushed after the fetch; run it
  again. Its last line gives the pushed SHA.
- `agent/gh-thread-reply <pr> <thread id> <body file>` — replies to a review thread of
  that PR with the file's text. `agent/gh-thread-resolve <thread id>` resolves one.

## Disk space

- `python3 scripts/clean_caches.py --cap-gb <size> [--dry-run]`: keeps all the Go and
  golangci-lint caches of a machine under one size together, and deletes stale Go
  scratch folders and Bazel output bases. It finds them by the files the tools write,
  wherever a session put them. On macOS, it skips folders such as `Documents`, and in
  `Library` it looks only in `Caches`. Start it with `--dry-run` first. The shared
  machines start it on a schedule. CI runners have their own cleanup.

## Toolchain bootstrap

- `install_antlr4.sh` — installs a pinned, checksum-verified antlr4 4.13.2 onto PATH,
  bypassing `antlr4-tools`' unreliable "latest version" lookup. Used by Arc grammar
  codegen (`arc/AGENTS.md`).

## Sanitizers (`sanitizers/`)

`lsan_suppressions.txt` — leak suppressions for the `--config=asan-leak` C++ tests in
CI. Add an entry here instead of turning LeakSanitizer off.

## Runner fleet (`runners/`)

The controller for the self-hosted CI runners, deployed to the `Sandbox-Windows` EC2
instance. `controller.py` polls GitHub and EC2, writes fleet state to the Synnax Core on
that box, and runs the scaler; `dispatch.py` turns the scaler's commands into EC2 starts
and stops. The scaler deletes a runner's registration, then drains it with
`<runner>_gh_cmd`, so GitHub cannot give a job to a runner that is stopping. Once the
runner is offline, the scaler deletes the registration again, then stops its instance;
the GitHub App needs administration write for the delete. Its own uv project and CI job.
A pool in `pools.py` must use the label the workflows request (`windows-test-bot`, not
`windows-latest`), or its jobs never start an instance. A queued job starts an instance
only after it waited 15 s (`START_GRACE` in `scaler.py`), because a runner that ends its
job usually takes the next one in that time. A younger job still keeps idle runners up.

The agent deploy also installs `start-runner.sh` and `start-runner.ps1`. On each start
they set the labels of a runner GitHub lists, and register a runner it does not list. On
Ubuntu, the agent deploy also sets the labels of each runner GitHub lists, so a runner
that is up or busy gets them before its next start. `STARTS` in `agent_deploy.py` gives
each pool's runner name prefix and labels by the instance's `Name` tag; a new pool needs
an entry. Each runner carries the label of one pool only, because the scaler starts
instances for a pool's own jobs only. The build bots (16 GB) do not take C++ jobs: a
Driver test that misses the remote cache outruns its timeout on them.

`reruns.py` reruns the failed jobs of a run once it completes, when a scaled runner's
instance went down during its job without a stop from the scaler, such as by a spot
interruption. It reruns only attempt 1, and leaves merge group runs to `Merge - Rerun`.
The GitHub App needs actions write for the rerun. On a spot interruption notice or a
rebalance recommendation in the instance metadata, `agent.py` stops the GitHub runner
after its job, so no new job starts on the instance.

`fail_fast.py` cancels the CI run of a merge group on its first failed job, which frees
the runners of its other jobs. On attempt 1 it also starts `Merge - Rerun`. While the
controller is down, a failed group runs to its end and gets no rerun. When the webhook
of a failed job never arrives, the failure of `OK` or the queue read every 5 minutes
takes its place.

`seats.py` starts a stopped agent, review, or issue seat (`infra/agent-runner`) when a
job that asks for its labels queues. It finds a seat by its instance tags, because the
seat runners belong to the organization. A seat stops itself when it is idle. Each seat
it starts gets a usable Claude login from `logins.py`, the shared pool of subscription
tokens in Secrets Manager.

The Core on the box stores the scaler log in `runner_scaler_history`, one line per
sample, timestamped by `runner_scaler_history_time`. Each line names its pool or runner.
`<Pool>: N jobs queued, ...` logs each change in a pool's queue. It ends with
`starting <runners>` when the scaler starts instances, `none needed` when runners cover
the queue, `waiting out the 15s start grace` when runners cover the jobs past the grace,
`none ready to start` when a stopped instance waits out its last command, and
`none to start` when no stopped instance is left. `<Pool>: 0 jobs queued` ends the
queue. A closed gate hides the queue, so it logs no end.
`<runner> online <span> after its start` is when a runner in a `starting` line connects.
Read it next to `runner_<pool>_queue_wait`.

Deploy with the `Deploy - Runners` workflow. Its checkboxes select the controller, a
Core release or dev build, a backup of the Core, and the runner agents, and the steps
run in one fixed order. It copies the `RUNNERS_*` repo secrets into Parameter Store and
runs `deploy.ps1` and `core.ps1` on the box over SSM. Never start the scripts by hand on
the box.

`agent.py` runs on each runner. From the box, `agent_deploy.py` starts each stopped
runner and installs `agent_boot.py` on all of them. The scaler stops the idle runners
again. `agent_boot.py` downloads the agent at the deployed commit on each start.

The agent deploy skips a stopped runner that AWS has no capacity to start, spot or
on-demand, and puts a warning on the run. That runner updates its agent when it starts,
but it keeps its old start scripts and services until a later agent deploy reaches it.

On Ubuntu, `runner-updates.service` runs `security_updates.py` at boot, once a day, and
the GitHub runner starts once it reports ready. The package timers of Ubuntu stay
masked, because they fire minutes after a boot, during a job. A run that is not done 110
s after the boot stops, and goes on at a boot at least an hour later, so a large backlog
takes a few boots. The runner starts 150 s after the boot at the latest, which must stay
below `--boot-grace` in `controller.py`. Packages from outside Ubuntu, such as Docker
and LLVM, never change. `uv run updates_check.py` lists the runners that are behind,
stopped ones included, from the reports in SSM Compliance.

A host with no GitHub runner, such as the Bazel cache, gets the agent alone. Give its
instance the `RunnerAgent` tag, with the name its agent reports under as the value. It
needs no `STARTS` entry. The deploy never stops its agent and never starts the host.

The `Sync - Runner webhook ranges` workflow runs `hook_ranges.py` daily. It keeps the
controller's TCP 9091 rules in sync with the `hooks` ranges in GitHub's meta API.
