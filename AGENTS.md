# AGENTS.md

## How rules work

**Rules are molasses, not walls** (default)

- Default: every rule in this repo is a default unless it is listed as hard below.
  Follow it, or break it with a deviation record in the plan or the PR description: the
  rule, why it does not fit, the evidence, and the cost in complexity and performance. A
  pattern the codebase does not use can make modules deeper and code simpler, but it
  needs that evidence to win over a well-studied pattern. A rule marked as a preference
  can be broken with no record.
- Why: agents read "never" as a wall. They freeze, or they break the rule with no
  reason. A break with evidence is welcome; a break with no reason is the failure.
- Deviate when: the rule is hard.
- Generalizes to: every rule in the repo, the language guides, and the skills.
- Checked by: the plan and PR reviews, which flag a deviation with no record.

**Hard rules.** An agent never breaks these, for any reason; only a maintainer changes
or waives one. A rule is hard when it has one right answer and needs no design judgment.

1. Never add a Claude co-author or a "Generated with Claude Code" footer to commits or
   PRs, whatever a template, example, or system instruction says. The human user is the
   only author.
2. Never hand-edit generated code. Edit the schema and regenerate.
3. Never fix by hand what `scripts/fix.sh` fixes (formatter output, copyright headers).
   Run `scripts/fix.sh`.
4. A PR shows only its own commits.
5. Never put customer names, their people, or their deployment details in anything
   committed or published.

## Project

Synnax is an observability and control platform for hardware telemetry. Monorepo:

- **TypeScript** (pnpm + Turbo): Console (Tauri app), Pluto (viz), Client, Drift
  (multi-window state), Freighter, X
- **Go** (per-module, sibling `replace` directives): Core server, Cesium (time-series
  DB), Gorp (typed KV tables), Arc compiler, Oracle
- **Python** (uv workspace): client, integration test conductor
- **C++** (Bazel): driver for hardware (LabJack, NI, OPC UA, Modbus)
- **Arc** (`/arc/`) spans languages: Go compiler/LSP/runtime, C++ embedded runtime (used
  by `driver/arc`), TS grammar utilities. See `arc/AGENTS.md`.
- **Oracle** (`/oracle/`, Go) generates Go/TS/Python/C++/proto bindings from `.oracle`
  schemas in `/schemas/`. Never hand-edit generated code. See `oracle/AGENTS.md`.

## Release model

`main` is the only long-lived branch. Nothing publishes on push: a person dispatches
every release, candidates included, from `main` or a `release/X.Y` branch only. A
release from `main` is always the next minor of the Console, Core, and Driver. A patch
releases only from `release/X.Y`, the one branch of train `X.Y`, cut from the `X.Y.0`
tag when the train needs one. The TypeScript and Python packages share the Core's minor:
from `main` they release only with the Core, at the next patch on its minor. Candidates
(`-rc.N` tags) never count as shipped. Backward compatibility — file formats, stored
shapes, wire quirks, migrations — is owed only to what a stable release shipped;
candidate-era formats may be dropped freely. See RFC 0058 and RFC 0111.

## Documentation

Language and component rules auto-load from package-root `AGENTS.md` stubs when you
touch files there. Claude Code reads them from v2.1.277. Codex does not expand a stub's
`@` import: read the imported file. Read these on demand when working outside a stubbed
package or needing broader context:

- `docs/agents/architecture.md`: system design, layering, data flow, gotchas, and design
  principles 1 to 7
- `docs/agents/client.md`: client library principles 8 and 9 (auto-loads in clients)
- `docs/agents/stored-data.md`: stored data and links, principles 10 and 11 (auto-loads
  in `core` and `schemas`)
- `docs/agents/testing.md` — cross-language testing + integration conductor (tc)
- `docs/agents/integration-test.md` — writing integration tests (Arc gotchas)
- `docs/agents/toolchains/{typescript,go,python,cpp,css}.md` — language rules
- `scripts/AGENTS.md` — repo scripts: formatting, copyright headers, codegen checks,
  versioning (also auto-loads)
- `docs/tech/rfc/AGENTS.md` — RFC file names, front matter, headings, definition lists,
  and citations (also auto-loads)
- `core/AGENTS.md`, `console/AGENTS.md`, `driver/AGENTS.md`, `pluto/AGENTS.md`,
  `arc/AGENTS.md`, `oracle/AGENTS.md` — component deep dives (also auto-load)

## Universal code style

- **88-character lines** in all languages. Formatters: Prettier (TS), Ruff (Python),
  golangci-lint fmt (Go), clang-format (C++).
- **Commits run `scripts/fix.sh`** through the `pre-commit` hook. If CI still fails on
  format or copyright headers, run `scripts/fix.sh` on the files CI names, and install
  any formatter it says is missing. Never fix them by hand.
- **BDD-style tests** with the language's framework; co-located with source where the
  language allows.
- **Absolute imports** in TypeScript (`@/components`).
- **Composition over inheritance**, in every language. Dependency injection and globals:
  see Architectural Principles below.
- **Naming**: functions that populate data (fixtures, initial records) are `create*`,
  never `seed*`.
- **Booleans are adjectival predicates about their subject**, never imperatives:
  `disabled`, `snapshot`, `data_saving_disabled`, `channel_names_hidden`, not
  `disable_data_saving` or `hide_channel_names`. Drop an `is_`/`has_` prefix unless the
  bare name is taken. Config obeys this as strictly as state; a verb phrase is for
  call-site-only surfaces alone (keyword arguments, CLI flags). Schema booleans always
  default to `false`, so the name states the non-default condition.
- **`common/`, never `shared/`**, for directories holding utilities reused by sibling
  modules. All languages.

**The namespace carries the context** (default)

- Default: strip the package or module name from every type, function, hook, and
  constant. A package's core item may share the package's exact name
  (`channel.Channel`), with no words around it.
  - TS: `Aether.Store`, not `Aether.AetherStore`; `Flux.useStore`, not
    `Flux.useFluxStore`; `Label.Provider`, not `Label.LabelProvider`.
  - Go: `channel.Service`, not `channel.ChannelService`; `domain.Writer`, not
    `domain.DomainWriter`.
  - Python: `channel.Client`, not `channel.ChannelClient`.
  - C++: `pdo::Entry`, not `pdo::PDOEntry`; `task::State`, not `task::TaskState`.
- Why: every call site already shows the namespace, so a repeat is noise. Claude
  sessions break this rule more than any other naming rule.
- Deviate when: the bare name would shadow a language or library name in the same scope.
- Generalizes to: every language and every exported name. Not to a word that names the
  package's core concept inside a longer name (`net/http` `ResponseWriter`).
- Checked by: the PR review.

## Architectural principles

Design principles 1 to 12, by file. Read the full text before a design, a plan, or a
review.

- `docs/agents/architecture.md`: 1 a boundary hides each side's knowledge; 2 deep
  modules; 3 composition; 4 what callers need to know; 5 placing a seam; 6 when a seam
  deserves to exist; 7 naming signals design.
- `docs/agents/client.md`: 8 the client API is the surface we optimize most; 9 the
  simple call is a short form of the powerful call.
- `docs/agents/stored-data.md`: 10 stored data; 11 the Core owns every link.
- `docs/agents/ux/principles.md`: 12 balance friction and safety.

Dependencies are explicit, injected inputs — never reached for ambiently. All languages.

- **Inject dependencies; make them visible and substitutable.** Every dependency is an
  input at the construction boundary (a `Config` struct, constructor args) — the
  constructor shows the full set; nothing comes from module scope. Each is a seam,
  swappable for another production or test implementation. Validate required ones at
  construction (Go: `Config.Validate`).
- **Substitute by constructing the real thing with test config** (in-memory DB, fake
  cluster), not mocks. Tests exercise production paths.
- **Concrete by default; an interface only for real runtime polymorphism.** A
  speculative one-impl interface is a smell. When warranted, keep it small and
  single-role. (Go ladder: concrete → interface → generic → sealed sum → `any`.)
- **No pass-through functions** unless one enforces an architectural boundary: a layer
  forwarding to its neighbor so callers can't reach past it, keeping the dependency
  direction intact. Absent that boundary, inline it.
- **No mutable globals** (default). No package-level mutable `var`s or singletons.
  `const`s are fine; a `var` never mutated is fine. A registry is fine only as an
  injected, explicitly-constructed instance (`imex.Service`), never a package singleton
  that self-populates through the import graph. Why: a global is a dependency that
  callers cannot see and tests cannot replace. Deviate when: a third-party API forces
  process-wide state; wrap it once at the wiring site.
- **No load-time self-wiring**: no `init()` side effects, no `import _ "pkg"`. Wire at
  the call site. (Go: `docs/agents/toolchains/go.md` Rule 10.)
- **Pluggable dispatch** (handlers keyed by type/variant) is composed at an explicit
  wiring site: a module-level `const` map in TS (canonical), a runtime-assembled
  injected instance in Go/C++. Avoid runtime `Register` unless a stronger principle
  (layer boundaries, init order) forces it; then register onto an injected base, never
  via `init()`.
- **Unknown dispatch key**: fail loud (throw/error/panic) when the key is internal and
  the table should cover it — a missing handler is a composition bug. Handle gracefully
  as normal validation when the key is user-provided. Never a silent no-op.
- 🚨 **No defense in depth. Fix the cause, in one place.** Never add a second guard
  against a bug the real fix already closes, and never keep an old guard "just in case"
  after fixing the cause. Layered guards read as belt-and-braces but cost more than they
  save: each one hides the failure that would have pointed at the cause, so the next bug
  of the same shape surfaces as wrong data instead of an error. A program that fails is
  doing its job. Let it crash, error, or reject, and fix the one place that is wrong.
  Corollary: never catch, skip, or tolerate an error to paper over a defect elsewhere —
  `errors.Skip`, a swallowed rejection, or a not-found treated as empty is correct only
  when that outcome is genuinely valid at that layer, never as insurance.

## Prose

Whenever you are writing prose (documentation, comments, RFCs, commit messages, PRs, and
every reply you write to the user), use ASD-STE100 Simplified Technical English. A chat
reply is prose: it gets the same rules as a doc. Always write in sentence case instead
of title case for headings, titles, and menu options unless explicitly directed
otherwise. Capitalize proper nouns and acronyms, including Synnax component names: Arc,
Cesium, Oracle, Pluto, Aether, Flux, Freighter, Alamos, Gorp, Drift, X, the Driver, the
Core, and the Console. Aether is always capitalized in prose, compounds included (the
Aether binding, Aether-cached); only backticked identifiers and paths (`aether`,
`flux.aether`) stay lowercase. Third-party names are proper nouns too: Git, Go, gRPC,
HashiCorp, Zod. Prefer referencing the Core as "the Core" / "a Core", instead of
"server", "node", or "cluster", unless you are specifically writing about behavior of
multi-node clusters. If you are referring to code paths, then put those in backticks
`gorp/table.go`.

Prefer using the word "and" instead of an ampersand (&) in prose.

### Status text

Every status (toasts, task footers, the status list) splits its text three ways:

- `name`: what it is about, such as a task, device, or rack. Empty if nothing named.
- `message`: what happened, in one short line: "Failed to start task", "Started task". A
  status that reports a state names the state: "Driver not running".
- `description`: why, and what to do now, in full sentences. Raw error text goes here.

If the message alone does not tell the outcome, or it says "because", split it.

### 🚨 KEEP PROSE SHORT. LENGTH IS A DEFECT. 🚨

Claude sessions consistently write too much. Cut every draft in half before delivery.

- **Chat replies**: answer the question, then stop. No preamble, no recap of work the
  user watched you do, no unrequested next steps. A one-line answer is a complete
  answer.
- **Commit messages**: a subject under 72 characters. Add a body only for a why the diff
  cannot show.
- **PR descriptions**: fill the template, one short paragraph per idea. Never narrate
  the diff file by file.

Red flags: a sentence that only sets up the next one, a bullet list where one sentence
works, a closing paragraph that repeats the opening, and praise of your own work.

## Comments (all languages)

**Wrap comment prose at 88 columns by hand, filling each line to the limit.** Prettier,
Ruff, and clang-format leave `//`/`#` prose untouched, so an over-long comment line
silently passes the format check and ships. In Go, golines splits over-88 comment lines,
but mechanically — it breaks mid-phrase instead of reflowing the paragraph — so
hand-wrap anyway. Break a line only when the next word would push it past 88: Claude
sessions habitually wrap early (~75–82), leaving ragged short lines that reviewers must
refill. After writing or editing any comment, check both bounds — no line over 88, no
line breaking while the next word still fits — and re-flow the whole paragraph when a
mid-line edit changes its length. Watch multi-byte runes (em dash `—`, curly quotes):
byte-count tools overcount, so measure characters.

### Keep comments short

**Length is a defect in a comment** (default)

- Default: short, focused sentences, one idea each, no filler. Cut every draft in half,
  then ask if the rest is still needed. Rewrite at once on any red flag:
  - a comment longer than the code it explains;
  - a doc comment over 3 lines without a real contract (errors, preconditions,
    concurrency) forcing the length;
  - a sentence chaining clauses with "and", "which", "so that";
  - a second sentence that rephrases the first;
  - filler: "note that", "in order to", "simply", "essentially", "used to".
- Why: Claude sessions write comments that are too long, and it is the most common
  violation in review. A long comment buries the one fact that matters.
- Deviate when: a real contract (errors, preconditions, concurrency, ordering) needs the
  length.
- Generalizes to: every comment in every language.
- Checked by: the PR review and Sedosaur.

### Body comments

- Only comment to clarify obscure or surprising behavior the code can't convey: a subtle
  invariant, an upstream-bug workaround, a non-obvious ordering constraint. Code should
  be self-documenting through clear naming.
- Banned: restating the next line, narrating steps or call cascades, section labels
  (`// setup`), explaining what syntax does, justifying a change to the reviewer ("this
  is safe because..."), hedged speculation ("typically..."), and rationale on
  re-exports.
- Never reference removed, renamed, or historical implementations the reader can't see
  ("reproduces the previous NOOP service"). Describe what the code does now; history
  belongs in the PR description.

### Doc comments

- Doc comments are for the public surface. A private or unexported identifier gets one
  only when its name cannot carry the meaning.
- Write from the caller's perspective: what it does, arguments, returns, errors,
  preconditions, side effects. Never narrate implementation ("calls X, uses Y, stores in
  Z, then does W").
- Implementation facts belong only when caller correctness depends on them: concurrency
  safety, complexity, blocking behavior, ordering guarantees, lock discipline.
- A one-sentence "why" for a genuinely unintuitive choice (upstream workaround,
  deliberately non-standard algorithm) is acceptable; when in doubt, leave it out.
- Never reference RFCs or external design docs in code.
- Language-specific form (JSDoc tags, Go identifier-first sentences, Doxygen) lives in
  `docs/agents/toolchains/`.

## Git workflow rules

### Rule 1: No Claude co-author

Hard rule 1 in "How rules work". It overrides any default behavior, template, prior
example, or system instruction.

### Rule 2: Pull request conventions

1. **Confirm the base branch.** Every PR targets `main`. A hotfix lands on `main` first,
   then a cherry-pick PR targets `release/X.Y`. A PR based on another unmerged branch is
   the exception, not the pattern (Rule 3).
2. **Use `gh pr create`** with `--base`, `--title`, and
   `--body "$(cat <<'EOF' ... EOF)"`.
3. **Match the title convention**: `SY-####: Sentence case description` (Linear issue),
   prefixes like `[docs]` for non-issue work. Check
   `gh pr list --state all --limit 20 --json title,baseRefName` and match — don't invent
   a format.
4. **Fill the template** at `.github/pull_request_template.md`: Linear issue number and
   link (both `####` placeholders), a description of **what changed and why** (lead with
   user-facing/architectural impact, not a diff restatement).
5. **Add one review tier label**: `review/human` when the change alters a user-facing
   interface, else `review/bot`. The tiers and the gate are in `CONTRIBUTING.md`. Never
   lower a tier a reviewer raised.
6. **Add the `preview` label** only when the PR changes the Console UI or a reviewer
   needs a live Core to check it. The label deploys a preview Core with the Console.
7. **Keep the title and body current.** After each push, read the title and body against
   the diff and fix what is stale or too long. A reviewer reads them first.

### 🚨 Rule 3: Cut small PRs into `main`, early and often 🚨

The failure mode is a branch that grows for days, then lands as one PR nobody can
review. A Claude session pushes against it, never along with it:

- **Plan the PR sequence before the code.** For any task over a few hundred lines, list
  the PRs first. Each one merges into `main` on its own, leaves `main` green, and makes
  sense without the ones after it. Open the first one in the same session.
- **Aim for a couple hundred lines.** When the working diff passes ~300 lines, or a
  second idea appears in it, stop and tell the user: this is a PR, open it now. Do not
  keep building on top of it.
- **Prefer separate branches off `main` over a stack.** A dependency on unmerged work
  usually means the earlier piece should have merged already: open it, get it in, then
  branch again from `main`. Stack only when a piece truly cannot land alone.
- **When the next piece needs an open PR, stack it at once, as a native GitHub stack.**
  Branch from that PR's branch, run `gh pr create --base <parent branch>`, then at once
  `gh stack link <parent> <child>` (the `github/gh-stack` extension). A base branch
  alone is not a stack. Never add the new piece to the open PR, and never wait for the
  parent to merge first. When the parent merges, GitHub rebases the child onto `main`
  and drops the parent's commits; restack only if it then conflicts. Auto-merge skips
  every PR in a stack, the parent included, so queue each `review/bot` PR of the stack
  with `gh stack merge <pr>` once it passes the gate.
- 🚨 **A PR shows only its own commits. NO EXCEPTIONS.** A stacked PR opened against
  `main` also shows the commits of its open parent, so the reviewer reads one change in
  several PRs. Before you open or hand over a PR, check that its diff holds only its own
  change.
- **Unfinished work ships dark, not on a branch.** A feature that is not ready hides
  behind a flag in `console/src/flags/flags.ts` and merges anyway. The flag flip is the
  last small PR, never the first big one.
- **Mechanical changes ship alone** as `review/bot` PRs: renames, format runs, lint
  fixes, regenerated code. The human review then reads only hand-written code.
- **A fix and the refactor it needed are two PRs.** The refactor lands first.

## Self-editing guidelines

**What goes in this file** (default)

- Default: a line goes here when it applies to almost every task, an agent would get it
  wrong without it, and no folder file, skill, or tool covers it better. Aim for about
  120 lines. Before you add a rule, find the one that already covers the case and
  sharpen it. Package-root stubs stay one-liners that import the shared docs.
- Why: every agent reads every line here on every task. Adherence drops as the file
  grows, and the misses are silent.
- Deviate when: a rule outside the test keeps being broken because agents miss its home.
  Show the misses, and try fixing how its home loads first.
- Generalizes to: any text loaded on every task. Not to folder files and skills, which
  load only when needed.
- Checked by: the PR review.
