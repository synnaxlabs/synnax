Go development rules for this module: @../docs/agents/toolchains/go.md

Stored data and link principles: @../docs/agents/stored-data.md

Domain model decisions: @../docs/agents/domain-model.md

Status text: @../docs/agents/status.md

# Core server

The Synnax server: composes Cesium (time-series) and Gorp (typed KV) into a telemetry
engine, exposed over Freighter transports.

## Layered architecture (`core/pkg/`)

Four strictly-ordered layers, each with a `layer.go` composition root. Dependencies flow
downward only — a layer never imports one above it:

1. **`storage/`** (lowest) — engine management: Cesium for telemetry frames + Pebble KV.
   Single-node, no cluster awareness.
2. **`distribution/`** — turns storage into the data plane: the Core's identity,
   channels with node-aware keys, the framer (reads, writes, and streams), and control
   state.
3. **`service/`** — business logic on top of distribution: resource (search and names
   across types), group, auth, access, user, ranger, rack, task, integration devices
   (ni, labjack, ...), arc, project items (schematic, lineplot, log, video, table,
   panel, view), label, status, retention.
4. **`api/`** (highest) — transport-agnostic client interface: request/response types,
   validation, Freighter-compatible service definitions.

Supporting packages outside the stack:

- `transport/` — concrete Freighter bindings (`grpc/`, `http/`) for the api layer.
- `server/` — splits the traffic of each listener between gRPC, HTTP, and redirect
  branches (`branch.go`).
- `profiler/` — serves Go profiles on a loopback port, only with `--profiler-port`.
- `security/` — TLS/cert provider (secure + insecure modes).
- `driver/` — embeds and manages the C++ driver binary lifecycle, and serves Driver
  releases.
- `console/` — serves the Console web build and the desktop update manifest.
- `release/` — downloads release files and checks their signatures.
- `version/` — build version stamping.
- `installation/` — the Core service on this computer: the files in which it reports its
  state, a hold, the last update, and the last move of its data, its log, and the
  support file.
- `manager/` — embeds the Core management tool (`/manager/`), and installs, updates, and
  removes it with the service on Windows and macOS.

## Placement rule

New functionality goes in the lowest layer that can implement it: needs only local
storage → storage; needs channel keys or frame flow → distribution; needs Synnax
business concepts → service; only shapes requests/responses → api. An api handler must
stay thin — logic in api that belongs in service is a defect.
