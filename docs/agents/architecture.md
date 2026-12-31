# Synnax architecture

Synnax is an observability and control platform for hardware telemetry, optimized for
real-time performance.

## Components

- **Server** (`/core/`, Go) — strict 4-layer architecture, dependencies flow downward
  only. See `core/AGENTS.md` for the deep dive.
  - **Storage** — engine management on a single node: Cesium for telemetry frames,
    Pebble KV for metadata. No cluster awareness.
  - **Distribution** — turns storage into the data plane: the Core's identity, channels
    with node-aware keys, the framer (reads, writes, and streams), and control state.
  - **Service** — business logic: resource search and names across types, groups, auth,
    access control, users, ranges, rack, task, integration devices (ni, labjack, ...),
    arc automations, project items (schematic, lineplot, log, video, table, panel,
    view), retention rules.
  - **API** — transport-agnostic client interface: request/response types, validation,
    Freighter-compatible service definitions.
  - Alongside the stack: **transport** (concrete gRPC/HTTP bindings), **server** (splits
    the traffic of each listener between gRPC, HTTP, and redirects), **security**
    (TLS/cert provider).
- **Cesium** (`/cesium/`, Go) — embedded time-series DB: columnar storage, domain-based
  indexing, transactional writers with conflict detection, time-ordered iterators. Built
  for >1kHz sensor data at microsecond precision.
- **Freighter** (`/freighter/`, multi-language) — protocol-agnostic transport: unary +
  streaming over gRPC/HTTP/WebSockets, middleware, consistent across Go/TS/Python/C++.
- **Lyra** (`/lyra/`, TS/React) — Synnax-blind UI primitives (buttons, inputs, forms,
  menus, theming); subpath-only imports; the docs site uses it without Pluto.
- **Pluto** (`/pluto/`, TS/React) — GPU-accelerated viz components; Aether framework
  renders in a worker thread to hold 60fps; incremental updates. Extends lyra by adding
  Synnax-aware members under the same namespace names.
- **Console** (`/console/`, Tauri + React) — desktop app; Redux Toolkit + Drift
  multi-window state sync; mosaic drag-and-drop layouts. See `console/AGENTS.md`.
- **Core management tool** (`/manager/`, Tauri + React) — the icon, panel, and window
  that control the Core service of a computer. The Core embeds it and installs it. It
  reads the state files of the Core and has no connection to it. See
  `manager/AGENTS.md`.
- **Driver** (`/driver/`, C++) — task-based hardware integration (LabJack, NI, OPC UA,
  Modbus). See `driver/AGENTS.md`.
- **Arc** (`/arc/`, Go) — DSL for control systems: reactive event-driven stages,
  channel-based communication, value variables (literal stateful cell, channel read,
  channel read/write), compiles to WebAssembly (runtime provides host functions). Parser
  → Analyzer → Compiler + LSP.
- **Alamos** (`/alamos/`, multi-language) — instrumentation: OpenTelemetry
  traces/metrics/logs with cross-service context propagation.

## Dependency graph

Every language stacks the same way, low to high: `x` (utilities) → `alamos`
(instrumentation) → `freighter` (transport) → client → application. Higher depends on
lower, never the reverse.

- **Go**: `x` and `alamos` are mutually dependent modules (packages stay acyclic) →
  `freighter` → `arc` → `core`. `cesium` uses only `x` + `alamos` (no transport).
  `oracle` uses only `x` + `alamos`.
- **TS**: `x` → `alamos` → `freighter` → `client` → `pluto` → `console`. `lyra` depends
  only on `x` and feeds `pluto`, `console`, `manager`, and `site/docs`. `manager` uses
  only the types and parsers of `client`, and
  `@synnaxlabs/client/installation/internal`. `drift` depends only on `x`; `arc` is
  consumed by `pluto` and the sites.
- **Python**: `x` → `alamos` → `freighter` → `client` (synnax) → `integration`.
- **C++**: `x` → `freighter` → `client` → `driver`.

## What belongs where

Put code in the lowest package that can hold it without gaining a forbidden dependency.

- `x/*` — generic utilities with no Synnax concepts: telemetry primitives, errors, data
  structures, config. If it mentions channels or clusters, it doesn't belong.
- `alamos/*` — instrumentation only: traces, metrics, logs.
- `freighter/*` — transport abstraction: unary/stream interfaces, middleware. No
  business logic.
- `cesium` — single-node time-series storage. No networking, no cluster awareness.
- `arc` — the Arc language toolchain: parser, analyzer, compiler, LSP, runtime.
- `oracle` — schema codegen CLI. Generators only, no runtime code.
- `core` — the server: composes Cesium + Gorp under the 4-layer architecture (see
  `core/AGENTS.md`).
- `client/*` — cluster API clients, feature parity across languages. No UI, no hardware.
  The words that the Console and `manager` both show are in
  `@synnaxlabs/client/installation/internal`, which never publishes.
- `drift` — multi-window Redux sync. Knows Tauri + Redux, nothing about Synnax.
- `lyra` — Synnax-blind React primitives. Knows React and the DOM, nothing about the
  Core or Aether.
- `pluto` — reusable Synnax-aware React/viz components. Arrangement-blind: no mosaic, no
  layout registries — that's console.
- `console` — the desktop app: composition + arrangement (see `console/AGENTS.md`).
- `manager` — the Core management tool: the state of the service and the changes to it.
  Anything that needs a connection to the Core is for the Console.
- `driver` — hardware integration (see `driver/AGENTS.md`).
- `integration` — cross-component integration tests + the tc conductor.

## Design principles

These apply to every design, plan, and review. Each rule is a SHOULD rule unless it says
MUST or MAY. When you break one, write the case in the plan or PR (root `AGENTS.md`,
"How rules work"). Client libraries are in `client.md`, stored data and links in
`stored-data.md`, and friction and safety in `ux/principles.md`.

### 1. Boundaries

<!-- R-2b4d3d ruled Q1975 Q1896 Q1408 -->

**A boundary SHOULD be a narrow joint between two deep sides, and almost always
one-way**

- Default: the layer above calls the layer below, and the layer below never calls up.
  Think of two funnels joined at their narrow ends: wide and complex inside, narrow and
  clearly defined where they join. The joint has a simple interface (few methods, few
  arguments, simple data), and each side knows little about the other's behavior and
  side effects. Where the joint sits matters most: know what lives on each side and why,
  and why the joint shows what it shows and hides the rest. A moved joint often gives a
  much simpler design.
  - A lower or generic layer holds the mechanism and carries no domain payload. The
    upper layer holds the policy: Drift numbers windows, and the Console formats titles.
    As tiebreakers, put a decision where its inputs already live, keep the transport
    simple and the edges smart, and place each new piece by layer, by domain, and as
    general or Synnax-specific.
  - Where input comes in several formats, the core works on one model that no format
    owns, and each format is an adapter. Keep the model whole; never shrink it to fit
    the weakest format.
  - For a package choice, show which packages exist and why, their boundaries and APIs
    and why, and their dependencies.
  - Check each placement for deep coupling and leaks: list the modules that read and
    write the fact, run change scenarios (rename, move, retype, delete, a capability
    added later), and name every leak.
  - You MAY also check that the lower side never names or assumes the upper side. Where
    work starts at the bottom (the Driver, data from hardware), control goes up only
    through something the upper side hands down: an observer, a callback, a channel. You
    MAY name what each side hides and compare at least two placements.
- Why: a one-way boundary gives a clear call direction and makes the code simpler to
  reason about.
- Deviate when: the boundary is one of the rare ones that is not one-way; say why. You
  MAY give a named client that needs more power one deliberate escape hatch, instead of
  ad hoc bypasses.
- Generalizes to: packages, services, processes, and the wire. Not to small modules,
  where principle 2 says more, or to boundaries with many sides (ports and adapters).
- Checked by: `knip --cycles` (TypeScript) and the Go compiler, which catch only cycles;
  the plan, PR, and feature reviews check placement and direction.

### 2. Deep modules

<!-- R-ad1dd7 ruled Q1976 Q1977 Q1983 -->

**A module SHOULD hide a lot of work behind a small interface**

- Default: an extremely narrow interface on top of an extremely tall box. `io.Reader`
  hides disks, networks, and hardware behind one method. A task takes a list of channels
  and hides the hardware setup, the timing, the communication, and the reliability: the
  user gets well-sampled data out of a channel. The Arc timing selector takes a
  performance level and works out how to reach it on the target machine. A thin layer is
  right only when it enforces a boundary: a layer that forwards to its neighbor so
  callers cannot reach past it. Without that boundary, inline it.
- Why: deep modules carry over into the user experience. Setup that is easy over deep
  power goes against the norm in the industry, and it is one of the best things Synnax
  can offer.
- Deviate when: none beyond the boundary case in the Default.
- Generalizes to: user interfaces as much as code. Not to:
  - showing every internal choice: hide what the system chose, and show it when it
    changes what the user should do or believe;
  - placement: a deep module can still hold logic that belongs elsewhere, as Cesium held
    control logic until it moved to the framer;
  - you MAY also exclude a module with one implementation modeled on `io.Reader` whose
    contract pushes work onto callers, a hardware limit that is the user's concern, and
    the forwarding methods a composed type needs to show its parts' behavior.
- Checked by: the plan and PR reviews; `interfacebloat` (Go). A narrow surface over a
  trivial body is a shallow wrapper: deleting it would push no complexity onto its
  callers.

### 3. Composition

<!-- R-bdfeea ruled Q1978 Q1986 Q1987 -->

**You SHOULD almost always prefer "has a" over "is a"**

- Default: a symbol has states, a car has wheels, a task has a status. In React, prefer
  trees of composed components and hooks over APIs heavy with render props: a dialog has
  a header; it does not take an injected one. The caller builds a component from its
  parts, and the parts read shared state, such as `close`, from a context hook. Then, in
  order: an element passed as a prop when the parent owns its position; a render
  function only when the parent must create the children (virtualized lists); a typed
  prop for a required part that appears once. You MAY let callers compose shared parts
  across packages and own their control flow, instead of a framework that owns the loop.
- Why: composition is much stronger than inheritance. Composed parts change alone.
- Deviate when: inheritance or another pattern we rarely use gives a deeper module, less
  complexity, or better code, with extreme care and a strong case. Inheritance is very
  useful; the failure is reaching for it when composition fits.
- Generalizes to: components, types, services, and ownership links between records. Not
  to variants, where "is one of" is a union, or open plugin sets, where "is a" through
  an interface is right.
- Checked by: the PR review.

### 4. What callers need to know

<!-- R-511b84 ruled Q1979 Q1988 -->

**You SHOULD design complexity out of the caller where it makes sense**

- Default: think hard about what callers need to know about a module, which errors they
  should see, and which errors to design out of existence. For two error types A and B,
  ask whether a caller needs to tell them apart and handle them differently; the real
  decision needs nuance. As a default, add an error type when a caller acts differently
  on it. Add no second error or data type that duplicates one that exists. A failure in
  an optional detail keeps the rest of the result and marks it incomplete.
  - You MAY otherwise use the parent type with a clear message. You MAY design an error
    out of existence when the new result is right for every caller (deleting a missing
    key succeeds), and keep it when a miss can mean a bug in the caller. On the wire,
    you MAY start with a stable parent category and add detail under it.
  - You MAY change an API that makes callers write the same boilerplate, instead of
    adding a shared helper.
- Why: each distinction a caller must learn costs every caller. A missing one forces
  callers to parse message text.
- Deviate when: an error added before its first caller clearly and obviously makes
  sense.
- Generalizes to: any distinction an interface offers (enum values, status kinds,
  options). Not to messages, because a person reading one still needs the detail, or to
  cases where security forces a merge (a generic login error).
- Checked by: the PR review.

### 5. Placing a seam

<!-- R-0b4ba7 ruled Q1980 Q1989 -->

**You SHOULD place a seam where it makes the modules on both sides deepest**

- Default: when you place a seam and keep adding methods or interfaces to it, rethink
  where it sits and why. Ease of testing also places a seam: an injected transport
  splits the business logic from the transport, so each can be tested alone and a test
  can inject a faulty transport. A test fake counts as a second implementation only when
  it stands in for something outside the process, passes the same suite as the real one,
  and brings real yield in software, test, or production quality. A fake that does
  little is reconsidered. Build fakes to a high standard.
  - You MAY name the decision a seam hides, then check depth on both sides. You MAY
    diagnose growth before acting: a change that crosses the seam each time means it
    cuts one concept in two (move it); one side changing for many reasons means split
    it; clients that need different methods mean separate interfaces. You MAY put I/O
    and nondeterminism (transports, clocks, the filesystem, hardware) behind an injected
    dependency at its root, and try a value seam first: logic returns a request, and a
    thin shell sends it.
- Why: stubs that replace production calls in tests teach agents to rewrite production
  code instead of keeping a correct seam.
- Deviate when: you MAY let a seam over a wide vendor C API mirror that API, with a
  contract suite that runs against the fake and the real library.
- Generalizes to: every source of I/O or nondeterminism. Not to pure logic in the
  process; test it directly.
- Checked by: the plan review.

### 6. When a seam deserves to exist

<!-- R-8dc39c ruled Q1981 Q1990 -->

**A costly seam SHOULD earn its place**

- Default: a seam is a contract to keep and track, and we tend to place too many. When
  users of a module need more and more of its internals as public API, the seam grows
  until the deep module is lost. This aims at the costly kind of seam: interfaces that
  other code implements, and contracts that outside users depend on. A boundary that
  callers only call is cheap, because one PR can change it and every caller. Every
  current user fits a costly seam without reaching inside it.
  - Code is concrete by default. An interface needs real polymorphism at run time; a
    speculative interface with one implementation is a smell. Keep a warranted one
    small, with one role. A test fake for outside I/O counts as an implementation
    (principle 5).
  - Add no interface or plumbing when the existing mechanism handles the case, or when
    the consumer can derive the signal from data it already has.
  - Code with one user lives with that user. Do not stage it in `x/` or a `common/`
    package for a later move, and do not add a type parameter only to avoid importing
    its user's types. A helper that does not fit its package moves.
  - You MAY require a reason for a costly seam: an existing process, trust, or storage
    boundary; a published contract; two or more real implementations; or a hard decision
    it hides. Signs that a user does not fit: an export added for one consumer, a cast
    on an interface value, optional members piling up for one consumer, a flag in shared
    code for one caller. At the second consumer that needs internals, you MAY stop
    widening: remove the seam, move it, or generalize it on purpose.
- Why: seams can make great software, and misplaced seams make bad software. The Pluto
  log source widened the telemetry seam one optional member at a time, and Cesium, a
  storage engine, held control logic until it moved to the framer.
- Deviate when: a general-purpose seam has a clear shape and a second user planned in
  the current program.
- Generalizes to: any shared extension point. Not to removing a seam with many
  implementations because one consumer does not fit, or to internal module boundaries
  that one PR changes with every caller.
- Checked by: the plan and feature reviews; `interfacebloat` (Go). A tool MAY flag
  `as unknown as` casts and reach-through such as `.wrapped`.

### 7. Naming signals design

<!-- R-8029df ruled Q1991 Q1997 Q2076 -->

**When a module will not take a good name, you SHOULD treat it as a sign that the module
is cut wrong**

- Default: a beautiful module has a name that is short within reason, uses clear verbs
  that match what it does, and states its scope. Diagnose before acting. Only the name
  is bad: rename it. A concept is missing: find it. The module does two jobs or has the
  wrong scope: split, move, or widen it. A compound name, or a prefix that a new package
  would absorb (`home::ControlGate` to `control::Gate`), asks for that split. Express a
  new need with existing words first. You MAY write the honest name in full and split
  along its clauses, and check a new name against words other components already use.
- Why: naming is a tool for judging design, and a name that will not come usually means
  a deeper problem. Research also finds that agents always produce a fluent name, so the
  struggle does not show.
- Deviate when: you MAY keep a codename for a deep module (`cesium`, `freighter`); short
  is a result, not a goal.
- Generalizes to: modules, packages, and plans, before code exists. Not to layout words
  ("ListAndDetails") or a repeated word that names the package's core concept.
- Checked by: the plan review.

## Product principles

<!-- R-9bf655 ruled Q1805 Q1806 Q1838 Q0688 -->

**The system SHOULD stay operational: speed generally comes before data integrity**

- Default: Synnax is a control system first. Live writes, streams, and control keep
  flowing when storage has a problem, and integrity work goes off the live path. A
  storage fault raises a status; it never stops a writer, a stream, or the Core. Take
  the cheap choice that keeps the system up and stop there: if staying up needs a new
  subsystem, stored shape, or state machine, keep `main`'s behavior and say so.
  - A durability change keeps auto-commit writers as fast as on `main`, tail latency
    included.
  - Judge a cost by its real size, not its percentage: microseconds or milliseconds,
    allocations, held or contended locks. CPU and allocations count on every Core path.
    Prefer generated code over reflection.
  - You SHOULD measure a change to a hot path of the Core or Cesium against `main`
    before it ships, on a named machine. Elsewhere you MAY. A read stays within 10 to
    15% of `main`. Storage work is measured on the bench host, never gated in CI.
- Why: the system must stay up. Synnax reaches its speed through a simple architecture.
- Deviate when: you show the numbers in the plan or PR.
- Generalizes to: durability, checksum, repair, and refuse-to-open designs, and every
  hot path in the Core, Cesium, the Driver, and Pluto. Not to building the whole
  architecture around a storage fault.
- Checked by: benchmarks against `main` on a real disk, with p99 and max; the plan
  review.

<!-- R-4a2330 ruled Q0763 Q1324 Q1726 Q0726 -->

**You SHOULD build the best experience for the user at a reasonable complexity**

- Default: balance a reasonable build against the best user experience, and weigh the
  user higher. Support a capability even when it is hard to build; never restrict one
  because support is hard. Turn down internal complexity that buys the user little, and
  keep correctness even when the build grows. You MAY prefer fewer rules for the user
  over fewer internal mechanisms.
- Why: the user's experience is the product.
- Deviate when: the build cost is not reasonable. Bring the trade.
- Generalizes to: integrations, forms, task setup, and the client API (principles 2 and
  9).
- Checked by: the plan review; the `ux-work` skill for UI.

<!-- R-86281c ruled Q1175 Q0907 Q0769 Q0482 -->

**You SHOULD design for growth, not completeness**

- Default: set up the approach so that later capabilities do not hit a roadblock; you do
  not solve every problem now. Get right now what is costly to change later: stored
  shapes, boundaries, names, and extension points. For each later capability, show the
  additive path and name what would force a break. Answer "what about X?" by showing
  that X fits later with no rework, not by designing X in full. Solve a problem in
  general when it applies to every task type or integration, and keep vendor-specific
  code in its own module. A first version MAY leave a known gap when the path to close
  it stays open.
- Why: we ship small and often, so the costly mistake is a shape that forces a migration
  or a rewrite when the next capability comes.
- Deviate when: the general form has no second user and no clear shape. Build what has a
  caller.
- Generalizes to: designs, RFC phases, and integrations.
- Checked by: the plan review.

<!-- R-37c86f ruled Q2149 -->

**You SHOULD pick the architecture first, then decide for each part whether to use a
library or build our own**

- Default: be careful about which third-party libraries we use. When we need a
  production-grade part, such as Raft or gossip, we can build it. Crates and binary size
  are cheap. Use a library for a protocol transport it covers, when the library lets us
  inject the I/O, and be careful about writing raw HTTP transports. You MAY judge a
  library by every future user, not the first caller.
- Why: a library picked before the shape is known bends the architecture around it.
- Deviate when: no library fits the architecture. Then build our own, to production
  grade.
- Generalizes to: every third-party dependency.
- Checked by: the plan review.

## Data flow

- Ingestion: Hardware → Driver → Core framer → Cesium (history) and relay (live) →
  Clients.
- Control: Client → Server (validation) → Distribution → Driver → Hardware.

## Development guidelines

- **Protocol agnostic** — use Freighter abstractions, never direct HTTP/gRPC.
- **Multi-language API parity** across Go, TS, Python, C++.
- **Real-time focus** — low latency, high frequency.

## Gotchas & performance

- **Cesium**: overlapping time ranges cause write conflicts; structure queries for
  columnar reads.
- **Pluto**: incremental rendering — avoid full re-renders on data updates.
- **Freighter**: reuse pooled clients, don't construct new ones per call.
- **Driver**: minimize blocking operations in real-time acquisition loops.
- **Integration tests**: need running server instances — watch for port conflicts.
