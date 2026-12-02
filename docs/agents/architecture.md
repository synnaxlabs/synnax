# Synnax architecture

Synnax is an observability and control platform for hardware telemetry, optimized for
real-time performance.

## Components

- **Server** (`/core/`, Go) — strict 4-layer architecture, dependencies flow downward
  only. See `core/AGENTS.md` for the deep dive.
  - **Storage** — engine management on a single node: Cesium for telemetry frames,
    Pebble KV for metadata. No cluster awareness.
  - **Distribution** — turns storage into the data plane: the Core's identity, channels
    with node-aware keys, and the framer (reads, writes, and streams).
  - **Service** — business logic: resource search and names across types, groups, auth,
    access control, users, ranges, hardware (task/rack/device), arc automations,
    workspace items (schematic, lineplot, log, table).
  - **API** — transport-agnostic client interface: request/response types, validation,
    Freighter-compatible service definitions.
  - Alongside the stack: **transport** (concrete gRPC/HTTP bindings), **server**
    (multiplexes both protocols on one port), **security** (TLS/cert provider).
- **Cesium** (`/cesium/`, Go) — embedded time-series DB: columnar storage, domain-based
  indexing, transactional writers with conflict detection, streaming iterators. Built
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
  only on `x` and feeds `pluto`, `console`, and `site/docs`. `drift` depends only on
  `x`; `arc` is consumed by `pluto` and `console`.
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
- `drift` — multi-window Redux sync. Knows Tauri + Redux, nothing about Synnax.
- `lyra` — Synnax-blind React primitives. Knows React and the DOM, nothing about the
  Core or Aether.
- `pluto` — reusable Synnax-aware React/viz components. Arrangement-blind: no mosaic, no
  layout registries — that's console.
- `console` — the desktop app: composition + arrangement (see `console/AGENTS.md`).
- `driver` — hardware integration (see `driver/AGENTS.md`).
- `integration` — cross-component integration tests + the tc conductor.

## Design principles

These apply to every design, plan, and review. Each is a default: follow it, or break it
with a deviation record (root `AGENTS.md`, "How rules work"). Client libraries are in
`client.md`, stored data and links in `stored-data.md`, and friction and safety in
`ux/principles.md`.

### 1. Boundaries

**A boundary hides each side's knowledge from the other** (default)

- Default: the lower side never names or assumes the upper side. Control goes up only
  through something the upper side hands down: an observer, a callback, a channel. The
  joint stays narrow (few methods, simple data) and so does what each side must assume
  about the other (side effects, ordering, errors, cost). Both sides stay deep. Place
  the joint where each side owns the knowledge it needs: name what each side hides, and
  compare at least two placements.
- Why: a narrow joint between two deep sides lets each change alone. Moving a joint
  often gives a much simpler design.
- Deviate when: a named client needs power the joint does not offer. Add one deliberate
  escape hatch for it, not ad hoc bypasses.
- Generalizes to: packages, services, processes, and the wire. Where work starts at the
  bottom (the Driver, data coming up from hardware), the rule is about knowledge, not
  call direction.
- Checked by: no import cycles (lint); the plan review for placement.

### 2. Deep modules

**A module hides much behind little** (default)

- Default: a narrow interface (few methods, parameters, and structures) over a powerful
  implementation. `io.Reader` hides disks, networks, and hardware behind one method. A
  task takes a list of channels and hides hardware setup, timing, and reliability. The
  Arc timing selector takes a performance level and works out how to reach it.
- Why: depth lets callers ignore complexity. In the UI, easy setup over deep power is
  one of the best things Synnax can offer.
- Deviate when: a thin layer enforces a boundary (principle 1).
- Generalizes to: user interfaces as much as code. Not to placement: a deep module can
  still hold logic that belongs elsewhere, as control logic inside Cesium did.
- Checked by: the plan and PR reviews. A narrow surface over a trivial body is a shallow
  wrapper: deleting it would push no complexity onto its callers.

### 3. Composition

**Prefer "has a" over "is a"** (default)

- Default: a symbol has states; a task has a status. In React, the caller builds a
  component from its parts, and parts read shared state from a context hook. Then, in
  order: an element passed as a prop when the parent owns its position; a render
  function only when the parent must create the children (virtualized lists); a typed
  prop for a required part that appears once.
- Why: composed parts change alone. Inheritance and render-prop APIs tie them together.
- Deviate when: inheritance or a render prop gives a clearly deeper module. Inheritance
  is useful; reaching for it without evidence is the failure.
- Generalizes to: components, types, and services.
- Checked by: the PR review.

### 4. What callers need to know

**Design complexity out of the caller where it makes sense** (default)

- Default: expose only what a caller acts on. Add an error type when some caller handles
  that case differently; otherwise use the parent type with a clear message. Design an
  error out of existence where you can.
- Why: each distinction a caller must learn costs every caller. A missing one forces
  callers to parse message text.
- Deviate when: the evidence clearly shows a distinction is needed before its first
  caller exists. Name the caller you expect.
- Generalizes to: any distinction an interface offers (enum values, status kinds,
  options). Not to messages: a person reading one still needs the detail.
- Checked by: the PR review.

### 5. Placing a seam

**Find a seam by the decision it hides; judge it by depth** (default)

- Default: put a seam where it hides a decision that is hard or likely to change, then
  check that both sides are deep. A seam that callers keep widening is in the wrong
  place. Diagnose before acting: a change that crosses the seam each time means it cuts
  one concept in two (move it); one side changing for many reasons means split it;
  clients needing different methods means separate interfaces. Put I/O and
  nondeterminism (transports, clocks, the filesystem, hardware) behind an injected
  dependency at its root, so tests can inject faults. Try a value seam first: logic
  returns a request, and a thin shell sends it.
- Why: a well-placed seam makes each side testable alone. Patching production calls in
  tests hides the seam and puts no pressure on the design.
- Deviate when: the seam wraps a wide vendor C API. It mirrors that API and grows with
  it, so keep a contract suite that runs against the fake and the real library.
- Generalizes to: every source of I/O or nondeterminism. Not to pure in-process logic:
  test it directly.
- Checked by: the plan review. A test fake counts as a second implementation only when
  it stands in for something outside the process, passes the same suite as the real one,
  and brings real yield in software, test, or production quality.

### 6. When a seam deserves to exist

**A costly seam earns its place** (default)

- Default: this aims at interfaces that other code implements and contracts that outside
  users depend on. A module boundary that callers only call is cheap. A costly seam
  needs a reason: an existing process, trust, or storage boundary; a published contract;
  two or more real implementations; or a hard decision it hides. Every current user fits
  it without reaching inside. Signs that one does not: an export added for one consumer,
  a cast on an interface value, optional members piling up for one consumer, a flag
  added to shared code for one caller. At the second consumer that needs internals, stop
  widening: remove the seam, move it, or generalize it on purpose.
- Why: a misplaced seam grows until it is shallow. The Pluto log source widened the
  telemetry seam one optional member at a time.
- Deviate when: a general-purpose seam comes before its second implementation. That is
  fine while no caller has to widen it.
- Generalizes to: any shared extension point.
- Checked by: the plan and feature reviews. A tool can flag `as unknown as` casts and
  reach-through such as `.wrapped`.

### 7. Naming signals design

**A name that will not come is a design signal** (default)

- Default: when a module is hard to name, or its name cannot say what it does, diagnose
  before acting. Only the name is bad: rename it. A concept is missing: find it. The
  module does two jobs or has the wrong scope: split, move, or widen it. Write the
  honest name in full and split along its clauses. Check a new name against words other
  components already use.
- Why: agents always produce a fluent name, so the struggle that signals a bad split
  never shows. Models also trust names, so a wrong one misleads later agents.
- Deviate when: a codename names a deep module (`cesium`, `freighter`). Short is a
  result, not a goal.
- Generalizes to: modules, packages, and plans, before code exists. Not to a repeated
  word that names the package's core concept.
- Checked by: the plan review.

## Data flow

- Ingestion: Hardware → Driver → Server → Cesium → Distribution → Clients.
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
