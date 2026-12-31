---
name: design
description: >
  Process for the design stage of a feature, redesign, refactor, or spike that is not a
  routine fix. Use at the start of such work, before the first question or build: it
  proposes the approach (risks, a method and skill for each, criteria, when research is
  done), then runs the research (the code, pattern history, prior art at its primary
  source, user workflows), the prototypes, and the interview, and writes the RFC, plan,
  or research notes. A deep research pass for a design runs here, not in a general
  research skill. Also use when deciding package boundaries or where a behavior lives,
  or whether to follow or break a pattern. For a UI redesign or a new UI interaction,
  load this first, then `ux-work`. Not for a bug fix or a change that fits an existing
  pattern.
---

# Design

A design is a set of claims: this responsibility belongs here, this boundary protects
that, users need this, and the work can land in these pieces. Each claim needs evidence.
The session gathers it, proposes with a recommendation, and the user locks the shapes.
The session's job is to feed the user's judgment the best evidence, never to replace it.
Lead with the long-term structural answer, never a tactical unblock; work each
complication through in the design. Scope in files, tests, and lines before you call
anything expensive. The rules here use MUST, SHOULD, and MAY as root `AGENTS.md` "How
rules work" defines them.

<!-- R-b73733 ruled Q2149 -->

## 1. Propose the approach

Before any other work, send the approach in one message. The user adjusts it in one
exchange, and it is then the plan for the feature.

1. Decide whether the work is routine. It is routine when all four answers are no: Does
   it need technical work this codebase has never done? Does it assume how parts fit
   together? Does it assume a design exists that no one has found? Is there a hard
   decision to settle first? And it adds no new pattern, widens no boundary, adds no new
   kind of interface, replaces no pattern, and breaks no stored shape a stable release
   shipped. An additive field that clearly fits a pattern can be routine. If it is
   routine, say so in one line and build.
2. A request in the user's own words that names its method, such as a demo with no
   questions, skips only the approach exchange: say the method in one line and start. It
   never skips the research floor (section 2) or a redesign's references note
   (`ux-work`). A brief that an agent wrote is not such a request, nor is a message that
   says an agent wrote it, points to a hand-off file, or has a brief's headings (Goal,
   Mode, Method).
3. If your brief holds no approach (risks, a method and skill for each, the bar, and
   when research is done), write one and send it to whoever started you first, even when
   the brief orders research first. Then start the research at once; do not wait for the
   reply. A mode or a method list in a brief an agent wrote is input to the approach.
4. Read enough to name the risks: the code on `origin/main`, the related RFCs, and the
   memory notes for the area. This reading is not research. Check who already owns the
   work: the issue's PRs, recent `main` commits on its files, and open PRs.
5. Send the approach in this form:

   ```markdown
   Approach: <feature>

   - Question: what the user is asking for, in one to three sentences.
   - Path: approach, or "routine" with the reason. For UI work, the mode: fix or
     redesign (`ux-work`).
   - Risks: each as a failure a test or a look can show. Include the parts the user is
     most likely to reject.
   - Methods: for each risk, the method, its skill, its "done when", and why it fits.
   - Floor: each item of the research floor (section 2), or the item dropped and why.
   - Criteria: the bars that apply (performance, durability, UX), with numbers.
   - Principles in force: the principles this feature touches (section 2.2).
   - Research is done when: the claims the decisions will rest on, and how each gets
     confirmed.
   - User needed for: the decisions that come to the user (`interview` Rule 3), and
     previews.
   - Not picked: methods considered and left out, with the reason.
   ```

6. Write the adjusted approach at the top of the plan or RFC file.
7. The approach changes only when a new risk appears. Name the risk and the method you
   add. You SHOULD NOT drop a method in silence.

<!-- R-b2a4e4 ruled Q2149 Q2158 -->

## 2. Research

The approach sets the scope: each risk names a question, and each question names its
method. Every design that is not routine SHOULD also cover this floor, or the approach
names the item it drops and why:

- the code on `origin/main` (2.1);
- the history of each pattern it changes (2.3);
- every domain it touches, not one instance of it;
- prior art wherever other products chose the same shape, at its primary source (the
  live product for a UI or an interaction; the docs and source for a storage, protocol,
  or API design), with the closest product in another domain (2.5);
- for UI, how SCADA products serve operators and the conventions users read, such as
  P&ID symbols, with the bar for beauty set by the best modern software (2.5);
- the user story for every UX claim (2.4).

When a test seems to force the design, challenge the test too. A question that no risk
covers is a new risk: name it and its method.

<!-- R-a8395f ruled Q2149 -->

### 2.1 Implementation research

The recurring failures are APIs that do not exist, utilities rebuilt that already exist,
and seams ignored. Make each impossible:

1. **The existence ledger.** Every symbol the design names (function, type, service,
   channel, Oracle field) is _exists_, with file:line, read, signature confirmed, or
   _NEW_. No third state. A design that names an API it has not read invents one.
2. **Search before invent.** Nothing is NEW until the design records where it looked
   (`x/`, the owning package, the nearest sibling feature) and why each candidate does
   not fit. Audit the tests and machinery that exist before you design replacements.
3. **The precedent rule.** Everything NEW names its nearest existing analog and follows
   its shape or justifies the difference in blood. A pattern absent across a large
   codebase is itself a principle: a session once added a Go `init()`, and it had no
   justification.

Read code on `origin/main` (`git show origin/main:<path>`), never a worktree that may be
stale. Implementation research is complete when the session can produce: the current
flow end to end across every layer and language touched, with file:line; the pattern
classification (2.3); the kill list (everything the design deletes: sentinels,
workarounds, compensating constants, dead flows); and the reference implementation (the
nearest analogous feature traced end to end, with the why read from code, never from PR
summaries). For a change to a shared primitive, the blast radius has three layers: every
caller, where each caller's inputs come from, and the validators downstream.

<!-- R-7504bc ruled Q2149 -->

### 2.2 Principles in force

Before designing, assemble the principles that govern the area from five sources:

1. **Written law**: root and package `AGENTS.md` files, `docs/agents/*`
   (`architecture.md`, `client.md`, `stored-data.md`, and `ux/principles.md`), and the
   Principles and decisions of related RFCs. Those decisions show the alternatives past
   designs already rejected.
2. **Placement**: the grid in section 5, and the invariants each axis imposes there.
3. **Negative space**: what the code around it never does (no `init()`, no reflection,
   no singletons). Find it by reading the neighbors, not only the changed files.
4. **Unwritten whys**: the reasons behind the load-bearing patterns of 2.3.
5. **Violation precedents**: past decisions that broke a pattern on purpose, and why.

Every structural claim SHOULD cite this list or propose a new principle for the user to
approve. The approach names the principles in force.

<!-- R-c1a659 ruled Q2149 -->

### 2.3 Load-bearing or incidental

Each pattern is an invariant that protects something real, or an accident of history
that looks like architecture. Score each pattern the design touches:

1. **Breadth**: conformers span domains, packages, or languages: load-bearing.
2. **Nameable casualty**: you can say what breaks if the rule goes. None: suspect an
   accident.
3. **Instance of a general principle**: dependency direction, single ownership of state,
   or one source of truth gives the pattern that principle's authority.
4. **Deliberate arrival**: an RFC or a sweeping refactor brought it: declared. A one-off
   commit or a sideways copy: accident.
5. **Enforcement**: an `AGENTS.md` line, a lint rule, codegen, or a defense in review:
   load-bearing. Violations that survived review: the pattern may be dead.
6. **Benefit or compliance**: conformers gain reuse, safety, or simpler reasoning:
   structure. Boilerplate everyone works around: friction.

Classify every touched pattern as _conform_, _extend_, or _replace everywhere_. You
SHOULD NOT deviate in silence. A replace verdict, or signals that disagree, goes to the
user with the evidence and a recommendation. Conforming without need is cheap; rotting a
boundary is not, so under doubt, conform. New code never quietly differs from old code,
except in a migration phase with a committed end.

<!-- R-dad013 ruled Q2149 -->

### 2.4 UX claims

"The operator wants X" proves nothing alone. Each UX claim names a role, a moment in the
workflow, and the cost if the claim is wrong. Two moves ground a claim: scenario prose
that grounds a hard budget ("close a valve within 5 ms of detecting an overpressure
condition"), and a map against the tools users already know. Roles: test operator (runs
procedures on live hardware; low tolerance for surprise), instrumentation and controls
engineer (configures channels, devices, tasks; the Console power user), test and data
engineer (review and analysis after a test), automation engineer (writes Arc, builds
schematics), admin and IT.

Sources, in order of trust: the user's rulings on record (`docs/agents/ux/`, memory, RFC
decisions, never an `Open:` sentence); the docs site; the integration tests (real
workflows); demo schematics; then tools users already know (Ignition, TIA Portal,
LabVIEW, Grafana, VS Code), for what users expect and how those tools serve them, never
as the bar for the look. You MUST NOT name customers. Customer evidence: weight paying
users higher, name the segment of each finding, flag a finding from one segment, and
mark ideas users could not yet see as "no ask yet", never as weak.

<!-- R-e2ff35 ruled Q2149 Q2158 -->

### 2.5 Prior art

Prior art is required when the design picks a shape other products already picked: an
interaction model, a data or lifecycle model, a migration strategy. It is not needed for
internal plumbing with no outside analog.

- Open three or more products, each at its primary source: the live product for a UI or
  an interaction; the docs and source for a storage, protocol, or API design. A summary
  of a product is not prior art. Include the closest product in another domain and
  products outside industrial software.
- For UI, you SHOULD research how SCADA products serve operators, and learn the UI
  conventions users read, such as P&ID symbols. The bar for beauty (look, motion, and
  color) SHOULD come from the best modern software, and the austere SCADA style never
  limits a design.
- For each decision, write one line: matches, differs on purpose, or likely wrong.
- The write-up is a pointed paragraph per decision, never a survey. The research behind
  it is as deep as the decision needs.

For UI, the `ux-work` skill writes the references note.

<!-- R-fafd5f ruled Q2149 -->

### 2.6 Research agents

A brief to a research agent states the questions, never the expected answers; names the
sources, the closest other domain included; and sets no word limit. The agent returns a
claim table: claim, quote or screenshot, file:line or URL, and status (seen, inferred,
guessed). One agent per topic; independent topics run in parallel. Parallel Explore
agents suit the inventories of 2.1; an Explore agent loads no instruction files, so its
brief restates the rules it needs. A subagent's note is a lead: reopen the primary
source for each claim a decision rests on.

<!-- R-f1ed25 ruled Q2149 -->

### 2.7 Research is done when

Each risk has its method's evidence. Check each claim a decision or a question rests on
when a check is in reach in this session. Mark "not confirmed" a claim that no check in
reach can settle, and say why. No decision or question SHOULD rest on a claim marked not
confirmed: settle it or drop it. Check a recommendation against the code, the owner's
own guidance (vendor docs, the spec), and one independent source, name the sources, and
name its cost in performance and lock-in. After research, say whether the earlier
recommendation still holds, and name the new fact when it changed. Before the user locks
a shape, do one more pass on its fit with the architecture and the principles.

For a small fix inside the repo (a few hundred lines or less), give the recommendation
first, from a direct read of the code, with no deep report, even when the user asks for
deep research, then ask whether more depth is needed. The checks above still hold. A
redesign or a new interaction is not a small fix.

<!-- R-c7740b ruled Q2149 -->

## 3. Prototypes

When the approach picks a prototype, build it in the real product with real or demo
data, and let the user try it. For UI, follow `ux-work`. A request in the user's own
words for a prototype or demo means build now: no RFC, no PR plan, and at most one or
two questions, each the one that shapes the most. The research floor and a redesign's
references note still come first. A prototype may change data structures. Between
tweaks, skip lint, type checks, and tests. No review stage runs on a prototype.
Prototype code SHOULD reach `main` only rebuilt or brought to the production bar.

<!-- R-bd96dc ruled Q2149 -->

## 4. The interview

Load the `interview` skill before the first question, and follow it. Design adds one
gate: no question before the existence ledger (2.1) and the principles in force (2.2)
exist for the area, and each question leads with a recommendation drawn from them.

<!-- R-e8d2b0 ruled Q2149 -->

## 5. Where a behavior lives

When a behavior could live at several layers, decide by:

1. **Deep modules.** The placement that gives a simpler interface over a more powerful
   implementation wins. This is the golden rule; most of the others follow from it.
2. **Cross-language dedup.** Logic in the Core is written once; logic in the clients is
   written four times (Go, TS, Python, C++) and drifts.
3. **The Core owns persisted data.** Persisted data structures live in the Core, and the
   Core is the source of truth for migrations. Exceptions: session state for the Driver,
   the Console, and the clients.
4. **The general-purpose seam.** Some infrastructure could build a SaaS CRM (Pluto
   buttons, `x` math and spatial utilities); some is Synnax domain. Boundaries often
   split on this seam; keep it visible when you place new code.
5. **The grid.** Place every new piece on three axes: layer, domain or feature, and
   general-purpose or Synnax-specific.

Corollaries, as tiebreakers: put the decision where its inputs already live; keep the
transport dumb and the edges smart; lower layers export mechanism, and upper layers
inject policy. The lower layer never reaches up. The principles in
`docs/agents/architecture.md`, `client.md`, and `stored-data.md` govern where these
differ.

Extract a package when it is a shared utility, makes a clean seam between layers, or
splits a large parent. Two checks:

- **The naming tell**: extract when the split makes names simpler. The namespace takes
  the context the identifiers carried (`task.ConfigService` wanting to be
  `config.Service`). A package whose contents no one sentence "this package protects X"
  covers wants splitting.
- **The testability tell**: a good boundary is easy to test alone, with real
  dependencies injected at the seam. If a test of the candidate needs the whole parent,
  the seam is not clean.

<!-- R-551edc ruled Q2149 -->

## 6. The deliverable

Write an RFC when design picks a shape (an interaction model, a stored or wire format, a
boundary). Write a plan when the shape is settled. Write research notes and decisions
when the user asks for those in place of an RFC.

- Before you write an RFC, find the one that exists (a draft on any branch, or the RFC
  this design extends) and amend it.
- RFCs live in `docs/tech/rfc/`. Read `docs/tech/rfc/AGENTS.md` first: file names, front
  matter, headings, definition lists, the phase table, and prose.
- The spine: `0 Summary`, `Motivation` or `Vocabulary`, `Principles`, `Design`,
  `Implementation phases`. No `Resolved decisions` or `Open questions` section.
- State each decision in the Design subsection it governs, in one sentence. Name a
  rejected alternative in one clause only when a reader would ask about it. An open item
  goes there too, as one sentence that starts with `Open:` and gives its default. An
  `Open:` sentence is not a decision.
- State only what gets built. No future-work section. The scope exclusion goes in its
  own section and names where that work belongs.
- Claims cite code (file:line) and sibling RFCs by number. Code comments never cite
  RFCs.
- Tables for matrices (state by action); prose for reasons. A short RFC is fine when it
  earns its place. A plan kept in the repo takes RFC form.
- Draft at half your first length: about 100 lines for a medium design, near 250 for a
  large one.

<!-- R-b36c88 ruled Q2149 -->

## 7. The plan

- Cut PRs under root `AGENTS.md` "PR shape" and the two lines at the end of this
  section, or the override of them that loads for you. State the PR count in the plan's
  first line.
- Order: the quick, low-risk fixes and the work that unblocks others first; the most
  complex and contested changes last.
- No dates and no schedule. Size work in lines, PRs, and session hours, and give a pace
  fact only when it decides a choice.
- Migrations are entries in the list, and a compatibility statement closes the plan.
- An RFC's phases end in the phase table that `docs/tech/rfc/AGENTS.md` defines. Each
  phase lists the files it touches, so workers can split by file set.
- Then the plan review, where your rules call for one, checks the plan before the build.

<!-- R-1ad16c inherited patrick -->

- Split along seams, then by size. Wire or identity changes, behavior, and UX land
  separately so bisection points at one culprit. Within a seam, split again when a phase
  would pass a few hundred lines. Mechanical work (renames, regeneration) is its own
  phase.

<!-- R-dee6f8 inherited patrick -->

- A migration prefers additive-introduce, then an atomic cutover.

<!-- R-5dcd0b ruled Q2149 -->

## 8. Back to design

A build that shows a locked decision is wrong comes back here. Before you build a
departure from a locked decision, name it and its cost, and send it to whoever locked
it.

## Quick reference

| Activity                  | Gate                                                          |
| ------------------------- | ------------------------------------------------------------- |
| Starting non-routine work | Approach sent; research goes on while the user adjusts it     |
| Naming any API            | Existence ledger: _exists_ (file:line, read) or _NEW_         |
| Marking anything NEW      | Search recorded; precedent named                              |
| Differing from a norm     | Justified in blood; an absent pattern is a principle          |
| Touching a pattern        | Conform, extend, or replace everywhere; never silent          |
| Any UX claim              | Role, moment, cost if wrong                                   |
| A shape others chose      | Three or more products at their primary source; a line each   |
| Asking the user           | `interview`; existence ledger and principles first            |
| Cutting PRs               | "PR shape" and the seam split, or their override; count first |
