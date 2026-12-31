C++ development rules: @../docs/agents/toolchains/cpp.md

Status text: @../docs/agents/status.md

# Driver system

C++ real-time hardware integration connecting industrial hardware (LabJack, NI, OPC UA,
Modbus TCP/IP, Allen-Bradley, EtherCAT, HTTP, WebSocket, serial, TCP, UDP, CAN) to
Synnax.

## Architecture (4 layers)

**Rack → Task Management → Pipelines → Device Integrations**

1. **Rack** (`/driver/rack/`) — top-level orchestrator: cluster connection, 1Hz
   heartbeat, config loading (files/env/CLI), factory registration (`factories.cpp`),
   platform-aware compilation.
2. **Task Management** (`/driver/task/`) — `task::Factory` (plugin interface),
   `task::Task` (base), `task::Manager` (lifecycle + commands), `task::Context` (DI:
   Synnax client, state updates). Task types: read (acquisition), write (control), scan
   (discovery).
3. **Pipelines** (`/driver/pipeline/`) — generic streaming: **Acquisition** (Source →
   Writer → Synnax) and **Control** (Synnax → Streamer → Sink). Automatic retry when
   `synnax::errors::classify` returns `TRANSIENT` (or `INTERRUPTED` for the control
   streamer), and for up to 1 min when the Core refuses a writer for a control subject
   that another writer holds (`x::errors::SUBJECT_TAKEN`). A source read or sink write
   that fails with `TEMPORARY_HARDWARE_ERROR` waits on the breaker and retries. Any
   other error of the source or sink stops the pipeline, with no retry. Breaker pattern
   (exponential backoff), thread management.
4. **Device integrations** — each implements
   `Factory → {Read|Write|Scan}Task → Source/Sink → Device API`.

Shared task bases in `/driver/common/`: `sample_clock.h` (hardware/software timed),
`read_task.h` (`common::Source`), `input.h` (a channel and its scale), `scaler.h`,
`tare.h`, `write_task.h` (`common::Sink`), `scan_task.h`, `status.h`, `factory.h`.

## Integrations

- **LabJack** (`/driver/labjack/`) — LJM wrapper + device manager. ReadTask has two
  modes: `StreamSource` (high-performance LJM streaming) and `UnarySource` (polled T7
  thermocouples). The Driver converts thermocouples with `LJM_TCVoltsToTemp`.
  Windows/macOS/Linux. **Excluded on NI Linux Real-Time.**
- **NI** (`/driver/ni/`) — NI-DAQmx + NISysCfg wrappers. Analog/digital read/write +
  scanner. The scanner saves typed NI chassis and devices through `ni::Resources`
  (chassis first), and puts each module under its chassis by link properties
  (`ConnectsToLinkName`/`ProvidesLinkName`). Each scan stores the NI MAX `alias` that
  tasks name DAQmx channels by. Error codes: `DEVICE_DISCONNECTED`, `REQUIRES_RESTART`,
  `APPLICATION_TOO_SLOW`. Windows/Linux/NI Linux Real-Time. **Excluded on macOS.**
- **Modbus** (`/driver/modbus/`) — vendored libmodbus. `device::Connection` (RAII around
  `modbus_t*`, shared by the units on one endpoint), `device::Device` (one unit on a
  shared connection), `device::Manager` (connection pooling via weak_ptr cache),
  byte/word swap config. Readers: `RegisterReader` (holding/input registers),
  `BitReader` (coils/discrete inputs). Channel types: `holding_register`,
  `input_register`, `coil`, `discrete_input`. **Excluded on NI Linux Real-Time.**
- **Allen-Bradley** (`/driver/logix/`): vendored libplctag, for ControlLogix and
  CompactLogix tags. `connection::Client` opens tag handles, `tags::Reader` and
  `tags::Writer` move values, `browse` reads the controller's lists of tags, and
  `testutil::Controller` simulates a controller for the specs. Never set `read_cache_ms`
  or `auto_sync`: the scheduler of libplctag costs about three times the CPU of our own
  reads.
- **OPC UA** (`/driver/opcua/`) — vendored open62541 on BCR OpenSSL. `connection::Pool`
  shared clients; ReadTask modes for array vs scalar reads; NodeId-based writes;
  security policy support. Windows/Linux/macOS.
- **EtherCAT** (`/driver/ethercat/`): SOEM and IgH masters. Read `ethercat/DEWESOFT.md`
  before work on Dewesoft modules: it holds hardware facts the code does not show.

## Plugin pattern

Every integration implements `task::Factory::configure_task` (return `{nullptr, false}`
for unrecognized types) and `configure_initial_tasks`; registered in
`rack/factories.cpp` gated by `config.integration_enabled(<name>)`.

## Device hierarchy

Each scanner saves its own typed resources. A typed resource names the resource that
holds it, such as `ni.Device.chassis`; with none, it sits directly on its rack. At
startup the Core moves legacy devices to their typed tables, then deletes each legacy
device that no migration moved (`core/pkg/service/legacy/device`). The Console's rack
tree item lists the typed resources of its rack (`console/src/feature/rack/tree.tsx`).

## Tests

Many driver tests (rack, http, task suites) connect to a live Core. See "Live-Core
tests" in `docs/agents/testing.md`. The user runs bazel test invocations.

## Gotchas

- SDKs required: LabJack LJM, NI-DAQmx.
- Connection pooling: Modbus, OPC UA, and LabJack share connections; NI doesn't.
- Minimize blocking in real-time acquisition loops.
- Platform differences via Bazel `select()`, not `#ifdef`.
- Each integration has specialized error types — wrap with context when propagating.
