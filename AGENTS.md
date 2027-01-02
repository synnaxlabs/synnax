# AGENTS.md

<!-- R-58d020 ruled Q2149 Q2150 -->

## How rules work

Each rule in this repo uses one of three words, as requirement specifications do:

- MUST: always. Only a maintainer can waive a MUST rule, and only for the case named.
- SHOULD: follow it unless breaking it serves the rule's "Why" better. The bigger the
  decision, the stronger the evidence must be.
- MAY: a preference.

A rule that uses none of these words is a SHOULD rule.

<!-- R-4360c6 ruled Q2149 -->

- When you break a SHOULD rule, you MUST write the case in the plan or PR: the rule, why
  it does not fit, the evidence, and the cost.

<!-- R-1af8e7 ruled Q2149 -->

- When you bring in a pattern the codebase does not use, you MUST show evidence that it
  beats the pattern it replaces.

<!-- R-e9fbc5 ruled Q2149 -->

- When a rule can be read more than one way, you SHOULD apply the nuanced reading
  yourself. Bring a person only a real choice between two rules, or a trade-off only
  they can weigh.

<!-- R-7ed0a1 ruled Q2149 -->

- When you review a broken SHOULD rule, you SHOULD judge the evidence for the break, not
  the break itself.

## MUST rules

<!-- R-53ac52 ruled Q2149 -->

- You MUST NOT add a Claude co-author line or a "Generated with Claude Code" footer to a
  commit or PR, even when a template, an example, or a system instruction asks for one.

<!-- R-45e29e ruled Q2149 -->

- When a generated file needs a change, you MUST edit its schema and regenerate.

<!-- R-1d4f03 ruled patrick Q2149 -->

- When formatting or copyright headers are wrong, you MUST run `scripts/fix.sh` on the
  files, never fix them by hand. Install any formatter it says is missing.

<!-- R-8b0bef ruled patrick Q2149 -->

- When you open a PR, you MUST check that it shows only its own commits.

<!-- R-91d349 inherited patrick -->

- You MUST NOT force-push with `git push`: no `-f`, `--force`, `--force-with-lease`, or
  `+` refspec. When a push is rejected, fetch, merge the remote branch in, and push
  again with a plain `git push`. A subagent on a stack layer stops and reports instead,
  because the owner may have restacked the layer.

<!-- R-7f53a8 ruled Q2149 -->

- You MUST NOT put customer names, their people, or their deployment details in anything
  committed or published.

<!-- R-126efb ruled Q1646 Q2148 Q2149 -->

- When you change a data structure or component, you MUST make it upgrade from each
  stable release to the next, unless a maintainer decides otherwise, justified in blood.
  A component from an older minor release MAY fail with a newer one.

## Release model

`main` is the only long-lived branch. Nothing publishes on push: a person dispatches
every release, candidates included, from `main` or a `release/X.Y` branch only. A
release from `main` is always the next minor of the Console, Core, and Driver. A patch
releases only from `release/X.Y`, the one branch of train `X.Y`, cut from the `X.Y.0`
tag when the train needs one. The TypeScript and Python packages share the Core's minor:
from `main` they release only with the Core, at the next patch on its minor. Candidates
(`-rc.N` tags) never count as shipped. Upgrades are owed only from what a stable release
shipped (the last MUST rule), so a format that only a candidate shipped can be dropped.
See RFC 0058 and RFC 0111.

## Project

Synnax is an observability and control platform for hardware telemetry. Monorepo:

- **TypeScript** (pnpm + Turbo): Console (Tauri), the Core management tool in
  `/manager/` (Tauri), Pluto (viz), Client, Drift (multi-window state), Freighter, X
- **Go** (per-module, sibling `replace` directives): Core server, Cesium (time-series
  DB), Gorp (typed KV tables), Arc compiler, Oracle
- **Python** (uv workspace): client, integration test conductor
- **C++** (Bazel): driver for hardware (LabJack, NI, OPC UA, Modbus)
- **Arc** (`/arc/`) spans languages: Go compiler/LSP/runtime, C++ embedded runtime (used
  by `driver/arc`), TS grammar utilities. See `arc/AGENTS.md`.
- **Oracle** (`/oracle/`, Go) generates Go/TS/Python/C++/proto bindings from `.oracle`
  schemas in `/schemas/`. Never hand-edit generated code. See `oracle/AGENTS.md`.

## Documentation

Language and component rules auto-load from package-root `AGENTS.md` stubs when you
touch files there. Claude Code reads them from v2.1.277. Codex does not expand a stub's
`@` import: read the imported file. Read these on demand when working outside a stubbed
package or needing broader context:

- `docs/agents/architecture.md`: system design, layering, data flow, gotchas, and design
  principles 1 to 7
- `docs/agents/client.md`: client library principles 8 and 9 (auto-loads in clients)
- `docs/agents/stored-data.md`: stored data and links, principles 10 and 11 (auto-loads
  in `core`, `schemas`, and `console`)
- `docs/agents/domain-model.md`: where facts live in the Core's data model (auto-loads
  in `core` and `schemas`)
- `docs/agents/ux/`: `principles.md` holds principle 12, the UI principles, and a
  keyword index (auto-loads in `console`, `manager`, `pluto`, `lyra`, and `site`); one
  file per component group, opened on demand
- `docs/agents/status.md`: the name, message, and description of a status (auto-loads in
  `core`, `driver`, `client`, `console`, `manager`, `pluto`, `arc`, and `site`)
- `docs/agents/testing.md`: cross-language testing and the integration conductor (tc)
- `docs/agents/integration-test.md`: writing integration tests (Arc gotchas)
- `docs/agents/toolchains/{typescript,go,python,cpp,css}.md`: language rules
- `scripts/AGENTS.md`: repo scripts: formatting, copyright headers, codegen checks,
  versioning (also auto-loads)
- `docs/tech/rfc/AGENTS.md`: RFC filenames, front matter, headings, definition lists,
  and citations (also auto-loads)
- `core/AGENTS.md`, `console/AGENTS.md`, `manager/AGENTS.md`, `driver/AGENTS.md`,
  `pluto/AGENTS.md`, `arc/AGENTS.md`, `oracle/AGENTS.md`: component deep dives (also
  auto-load)
- `site/AGENTS.md`: the docs site and the website, with the voice for public copy (also
  auto-loads)

## Writing code

### Tools

<!-- R-a4b84e ruled Q2149 -->

- Lines SHOULD stay within 88 columns in every language. The formatters set this for
  code.

<!-- R-63566e ruled Q2149 -->

- You SHOULD push as soon as a change is coherent, so the PR opens early. Before you
  mark it ready or queue it, you SHOULD run the checks of each language you touched.
  Each language's guide lists them. Push each fix as a new commit.

### Naming

<!-- R-6074bf ruled Q2149 -->

- You SHOULD leave the package name out of names inside it: `channel.Service`, not
  `channel.ChannelService`; `Label.Provider`, not `Label.LabelProvider`. A package's
  main item MAY have the package's exact name: `channel.Channel`.

<!-- R-9a80fc ruled Q2149 -->

- A boolean SHOULD describe its subject, not give a command: `disabled`, not `disable`.
  A schema boolean defaults to `false`.

<!-- R-458359 ruled Q2149 -->

- When a schema boolean is optional and readers fill in a fallback, you SHOULD give it a
  `false` default in the schema instead.

<!-- R-754e6d ruled 2026-12-07 -->

- A compound word in a name SHOULD keep its English spelling. When the dictionary or the
  standard library writes it as one word, it is one word: `Timestamp`, `Metadata`,
  `Filename`, `Builtin`. When it is two words, it is two: `TimeSpan`, `TimeZone`. Until
  a planned rename lands, use the name the code has now. Stored and wire keys keep their
  spelling.

<!-- R-675081 ruled Q2149 -->

- A function that fills in data SHOULD be named `create*`.

<!-- R-0222f6 ruled Q2149 -->

- A folder of utilities for sibling modules SHOULD be named `common/`, not `shared/`.

<!-- R-7b4e45 ruled Q2149 -->

- When you build a new API, you SHOULD name it after what it is and update the callers.
  Keep old names only for stored data and file formats.

<!-- R-4e13e0 ruled Q2149 -->

- When you rename something, you SHOULD NOT add an alias that keeps the old name
  working. Fix every caller.

<!-- R-19aefd ruled Q2149 Q2156 -->

- You SHOULD use the existing word for a thing, not a new one: "schematic", not "sheet",
  and "readout", not "value", for what shows the live data of a channel on a screen. You
  SHOULD NOT reuse a word that already means something here. "Stream" means live data,
  and "range" means a Synnax range, so numeric limits are "bounds".

### Comments

<!-- R-bf9a99 ruled patrick Q2149 -->

- You SHOULD keep comments short: one idea per sentence, no filler. Cut every draft in
  half.

<!-- R-5a7c74 ruled patrick Q2149 -->

- You SHOULD fill each comment line to 88 columns, and re-flow the paragraph after an
  edit.

<!-- R-a4daa1 ruled Q2149 -->

- You SHOULD comment only what the code cannot show, such as a hidden constraint or a
  workaround. Do not restate the code, label sections, defend a change, or mention old
  code.

<!-- R-57573b ruled Q2149 -->

- You SHOULD NOT comment code that follows its area's normal pattern, or defend a
  one-line fix in a comment.

<!-- R-b658a5 ruled patrick Q2149 -->

- Doc comments SHOULD cover only the public surface, from the caller's view. Describe
  the inside only when the caller needs it, such as thread safety.

<!-- R-d2ed6f ruled Q2149 -->

- When you change behavior, you SHOULD change the doc comment only if the contract
  changed.

<!-- R-c640df ruled Q2149 -->

- You SHOULD NOT mention RFCs or design docs in code.

### Errors

<!-- R-3be0ea ruled Q2149 -->

- When a caller will act on a specific error, you SHOULD give it an error it can match,
  not text it must search. A wrapped error SHOULD keep the original as its cause.

<!-- R-bfa7ae ruled Q2149 -->

- You SHOULD NOT drop an error. Return it, and log it only where it cannot be returned.

### Changes and tests

<!-- R-9f6270 ruled Q2149 -->

- Before you change shared code, you SHOULD find every caller, where its inputs come
  from, and what checks the result. After the change, search the whole repo, the sites,
  and the test scripts for the old name.

<!-- R-1ceaec ruled Q2149 -->

- Before you say a new path works like the old one, you SHOULD trace each edge case
  through it: a miss, an error, an empty result.

<!-- R-31d50e ruled Q2149 -->

- Before a rewrite replaces code, you SHOULD write a spec for each input the old code
  handled.

<!-- R-4c9bda ruled Q2149 -->

- When a PR changes behavior, it SHOULD add specs that would catch a regression. For a
  bug fix, a spec that fails for the diagnosed reason is the best proof.

<!-- R-29b597 ruled Q2149 -->

- Specs SHOULD use the BDD style, next to the source where the language allows.

## Architecture

<!-- R-35cfec ruled Q2149 -->

- Before a design, a plan, or a review, you SHOULD read the full text of the principles.
  A plan names the principles it relies on.

<!-- R-ddd8c2 ruled Q2149 -->

- You SHOULD put code in the lowest package that can hold it. Higher packages depend on
  lower ones, never the reverse.

<!-- R-db646c ruled Q2026 Q2149 -->

### The 12 principles

The full text of principles 1 to 7 is in `docs/agents/architecture.md`, 8 and 9 in
`client.md`, 10 and 11 in `stored-data.md`, and 12 in `ux/principles.md`.

1. A boundary SHOULD be narrow and almost always one-way: the layer above calls the
   layer below, never the reverse.
2. A module SHOULD hide a lot of work behind a small interface. A thin layer that only
   passes calls through is right only when it stops callers from reaching past it.
3. You SHOULD prefer "has a" over "is a" (composition over inheritance).
4. You SHOULD keep complexity away from the caller where that makes sense. Add an error
   type only when a caller handles it differently.
5. You SHOULD place a seam where it makes the modules on both sides deepest.
6. A costly seam SHOULD earn its place. Code is concrete by default, and an interface
   needs real use with more than one implementation.
7. When no good name comes for a module, you SHOULD treat that as a sign the module is
   cut wrong.
8. The client API SHOULD get the most care of any surface we build.
9. The simple call SHOULD be a short form of the powerful call. The user gets value
   fast, and full power stays underneath.
10. You SHOULD design the stored shape first, because it outlives the code.
11. The Core SHOULD own every link between records.
12. You SHOULD balance friction against safety.

### Dependencies

<!-- R-5324af ruled Q2149 -->

- Every dependency SHOULD be an input to the constructor, so the constructor shows them
  all. Validate the required ones there.

<!-- R-064551 ruled Q2149 -->

- Tests SHOULD build the real thing with test settings, such as an in-memory database,
  instead of mocks.

<!-- R-7d651b ruled Q2149 -->

- You SHOULD NOT use mutable globals or singletons. A registry is an instance built at
  startup and passed in.

<!-- R-c7b907 ruled Q2149 -->

- You SHOULD NOT wire code together at load time: no `init()` side effects, no
  `import _`.

<!-- R-9482f2 ruled Q2149 -->

- Handlers chosen by type SHOULD be put together in one explicit place.

<!-- R-62734e ruled Q2149 -->

- When an internal lookup finds no handler, the code SHOULD fail loudly. A bad key from
  a user is normal validation.

<!-- R-27b1d4 ruled Q2149 -->

- A module SHOULD take its clock as an input.

### Fixing bugs

<!-- R-b84703 ruled patrick Q2149 -->

- You SHOULD fix a bug once, at its cause, and add no second guard. Catch or skip an
  error only when that outcome is valid at that layer.

<!-- R-98da66 ruled Q2149 -->

- When you fix a defect in one place, you SHOULD fix every other place with the same
  defect.

<!-- R-52fe3e ruled Q2149 -->

- When the root fix would be a deep rework for a narrow problem, you SHOULD take the
  narrow fix, as long as it fails loudly.

<!-- R-5393ed inherited patrick -->

- A flake is a bug. When CI fails on a flake that its PR did not cause, you SHOULD start
  its fix at once, even after one failure. First check that the failed run held the
  fixes on `main`: a stacked PR's CI merges into its parent, not `main`. While a PR that
  failed on a flake or an outage is still in the queue, rerun only the failed jobs of
  the newest attempt of its merge group run (`gh run rerun <id> --failed`); do not
  dequeue it. Once the queue has removed the PR, change no code and queue it again;
  never rerun an old merge group run of a removed PR.

<!-- R-dda20b inherited patrick -->

- The second flake fix in one test file SHOULD remove the wall-clock wait or the race,
  not raise a timeout.

### Product

<!-- R-31ec68 ruled Q2149 -->

- The system SHOULD stay up, so speed generally comes before data integrity. A storage
  fault raises a status. It does not stop writes, streams, or the Core.

<!-- R-92064b ruled Q2149 -->

- Where a change touches a hot path in the Core or Cesium, you SHOULD measure it against
  `main` before it ships; elsewhere you MAY. Judge a cost by its real size, not its
  percentage.

<!-- R-cab363 ruled Q2149 -->

- You SHOULD build the best experience for the user at a reasonable complexity. Support
  a capability even when it is hard to build.

<!-- R-98b53a ruled Q2149 -->

- You SHOULD design for growth, not completeness. Get right now what is costly to change
  later: stored shapes, boundaries, and names.

<!-- R-e62714 ruled Q2149 -->

- You SHOULD pick the architecture first, then decide for each part whether to use a
  library or build our own.

## Prose

<!-- R-5a4918 ruled patrick Q2149 -->

- When you write anything (docs, comments, RFCs, commits, PRs, replies), you SHOULD use
  ASD-STE100 Simplified Technical English. A chat reply counts.

<!-- R-10eeda ruled patrick Q2149 -->

- You SHOULD use sentence case for headings, titles, and menu items.

<!-- R-2574d1 ruled patrick Q2149 -->

- You SHOULD capitalize Synnax component names: Arc, Cesium, Oracle, Pluto, Aether,
  Flux, Freighter, Alamos, Gorp, Drift, X, the Driver, the Core, and the Console.

<!-- R-2db04d ruled Q2149 -->

- You SHOULD say "the Core", not "server" or "node", unless you mean a cluster of
  several Cores.

<!-- R-b1683d ruled patrick Q2149 -->

- You SHOULD put code paths in backticks, and write "and", not "&".

<!-- R-4eb5a3 ruled patrick Q2149 -->

- You SHOULD keep prose short: answer, then stop. Cut every draft in half.

## Commits and PRs

<!-- R-cfdf7f ruled patrick Q2149 -->

- A commit subject SHOULD be under 72 characters. Add a body only for a why the diff
  cannot show.

<!-- R-76fdaa ruled patrick Q2149 -->

- A PR SHOULD target `main`. A hotfix lands on `main` first, then a cherry-pick PR
  targets `release/X.Y`.

<!-- R-b01199 ruled Q2149 -->

- You SHOULD name a branch after its Linear issue, such as `sy-4892-review-tiers`.

<!-- R-a5e7de ruled patrick Q2149 -->

- You SHOULD open a PR with `gh pr create`, a title like `SY-####: Sentence case` (or a
  prefix such as `[docs]` for work with no issue), and the template filled in. The
  description says what changed for users or the architecture, never a file-by-file
  walk.

<!-- R-995f04 ruled patrick Q2149 -->

- A PR SHOULD get one review label: `review/human` if it changes something users touch,
  else `review/bot`. You SHOULD NOT lower a label a reviewer raised. Users touch:
  schemas, stored data, client interfaces, CLI commands, configs, the files a deployment
  manages, and the Console's design and features. `CONTRIBUTING.md` holds the full list.

<!-- R-10edf9 ruled patrick Q2149 -->

- You SHOULD add the `preview` label only when a reviewer needs to see the Console or a
  live Core.

<!-- R-374d7a ruled Q2149 -->

- When you edit a PR description, you SHOULD start from its current text, so you keep
  the Sedosaur block.

<!-- R-c8e94a inherited patrick -->

- After each push, you SHOULD read the PR title and body against the diff and fix what
  is stale or too long. A reviewer reads them first.

### PR shape

<!-- R-2c9ad2 ruled Q2031 Q2149 -->

These are Patrick's rules for the shape of PRs. A maintainer's personal rules MAY
replace them in that maintainer's own sessions; they stay as written for everyone else.

<!-- R-826736 inherited patrick -->

- You SHOULD cut small PRs into `main`, early and often. Plan the sequence first, and
  aim for about 200 lines per PR.

<!-- R-24e2ee inherited patrick -->

- You SHOULD prefer separate branches off `main` over a stack. When the next piece needs
  an open PR, you SHOULD stack it at once as a native GitHub stack: branch from the
  parent, run `gh pr create --base <parent branch>`, then
  `gh stack link <parent> <child>`. A base branch alone is not a stack. When the parent
  merges, GitHub rebases the child onto `main`. Auto-merge skips every PR in a stack.
  Once each layer from the bottom up to a PR passes the gate, queue them all with one
  `gh stack merge <that pr>`, not layer by layer. Stop below the first `review/human`
  layer: its author queues it and the layers above it.

<!-- R-7c2e4a inherited patrick -->

- The session that creates a stack owns it. Only the owner SHOULD restack, and only with
  `gh stack sync`, or `gh stack rebase` then `gh stack push`, never a hand rebase and a
  force-push. A subagent on one layer pushes plain commits and never restacks. Restack
  only for a conflict with the parent or a broken stack, not after each parent push: a
  restack reruns review and CI on each layer above, and GitHub diffs a PR against its
  merge base, so the child's diff stays right without one. A child that is only behind
  its parent is not broken.

<!-- R-6db601 inherited patrick -->

- Mechanical changes SHOULD ship alone. A refactor SHOULD land before the fix that
  needed it.

## Editing this file

<!-- R-98b05a derived -->

- When you move or edit a rule, you SHOULD keep the comment above it, which ties the
  rule to its ruling.

<!-- R-064d0d ruled Q2149 -->

- A line SHOULD go here only when it applies to almost every task, an agent would get it
  wrong without it, and no file loaded later covers it better. The aim is about 120
  lines. The count prompts a look; it is not a cap.

<!-- R-d3b3dc ruled Q2149 -->

- Before you add a rule, you SHOULD sharpen the one that already covers the case.

<!-- R-f30544 ruled Q2149 Q2165 -->

- A package's own rules SHOULD live in its folder's `AGENTS.md`, below the lines that
  import the shared guides.
