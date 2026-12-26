# 142 Allen-Bradley integration

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-25
- **Related**: [RFC 0081 - Typed devices](0081-typed-devices.md),
  [RFC 0115 - Integrations on ICDs](0115-integrations-on-icds.md),
  [RFC 0113 - Driver - Core outages](0113-driver-core-outages.md),
  [RFC 0140 - WebSocket integration](0140-websocket-integration.md)

Plan review: 2026-12-25, the shape holds with fixes in place (what a bad tag costs the
other tags, binding keys, the reason for no ICD, health checks, browse limit, touches).

## 0 Summary

The Driver reads and writes the tags of Allen-Bradley ControlLogix and CompactLogix
controllers over EtherNet/IP, with no OPC UA server between them. A `logix.Controller`
device holds the address and the CIP path. Read and write tasks bind tags, named as
Studio 5000 names them (`Program:Main.Pump.Speed`, `Temps[3]`), to channels. The Driver
uses libplctag for the protocol. The work lands in two PRs: tasks with typed tag names,
then a tag browser.

No physical controller has tested this design. §7 lists what only one can confirm, and
the docs say so until it does.

### 0.0 Approach

| Risk                                                    | Method                                                   | Result                                                    |
| ------------------------------------------------------- | -------------------------------------------------------- | --------------------------------------------------------- |
| The library is too slow for thousands of tags           | Benchmark against its simulator, `ab_server`             | Holds with our own read loop and four connections (§3.2)  |
| An outage hangs a task, or sends an old command late    | Stop, freeze, and restart the simulator during reads     | The library reconnects; a failed write was not sent later |
| A program download makes the Driver store wrong numbers | Change a tag's type under an open handle                 | It does. We patch the library (§3.1)                      |
| The library does not build on a Driver platform         | Bazel spike on Linux                                     | Passes on Linux. Phase 1 proves the others in CI          |
| Tests agree with our own mistakes                       | Test controller written from Rockwell's published frames | Phase 1. §7 holds what a test cannot settle               |

## 1 Motivation

- **A gateway stands in the way**: A Logix controller speaks EtherNet/IP. Reaching
  Synnax today takes an OPC UA server beside it, with its own license, computer, and
  configuration.
- **The names are already there**: A Logix controller reports its own tag names and
  types, so a user should pick tags, never type addresses and byte layouts.

## 2 Principles

1. **The tag name is the address**: Every request carries the tag's name, never a cached
   number for it. A program download then cannot point a read or a command at the wrong
   tag.
2. **Never a wrong number**: A tag whose type changed fails its read. It never decodes
   under the old type.
3. **One bad tag never stops a task**: A missing or refused tag warns by name, and the
   task keeps running. What the other tags record meanwhile is in §3.4.
4. **The controller describes itself, so there is no ICD**: A Logix controller reports
   the name and type of each tag, so an ICD would hold a second copy of its facts. The
   task holds the tag names, as an OPC UA task holds its nodes. This departs from the
   second-unit test of `docs/agents/domain-model.md`: a second controller with the same
   program has the same tags. That document moves Modbus to ICDs later, but a register
   has no name or type to report, so there the ICD is the only copy.

## 3 Design

### 3.0 Stored shapes

`schemas/synnax/logix_controller.oracle` defines `logix.Controller` (resource type
`logix_controller`), shaped like `opcua.Server`:

```
Controller struct {
    key, rack, name, group, status   // as opcua.Server
    address net.Address              // host; port 44818 when absent
    path    string = "1,0"           // CIP path from the address to the controller
    reads   Read[] = []              // {key, tag, channel}
    writes  Write[] = []             // {key, tag, channel}
}
```

- **`path`**: `1,0` is the backplane (port 1) and slot 0, where every CompactLogix sits.
  A ControlLogix in slot 3 is `1,3`, and a longer path crosses a bridge. It is one
  string because Rockwell's tools write it that way. The schema checks that it is comma
  separated. A slot field beside a path was rejected: they are two copies of one fact.
- **`reads` and `writes`**: The channels that a deploy made for each tag, which the next
  deploy reuses. As in `opcua.Server`, each is a list with `@validate unique channel`,
  its `key` is the channel key as a string, `tag` and `channel` are required, and the
  delete of a channel drops its entry.
- **One write for each tag**: The controller writer refuses a second write to a tag, as
  `modbus.Server` does for an address. Two reads of one tag are fine, because two tasks
  can sample it at different rates. Logix tag names are not case sensitive (1756-PM004),
  so tags compare without case, and the record keeps the case that the user typed.
- **Which channel a deploy takes**: One that the controller binds to the same tag. From
  another task, it must be a stored channel of a data type that a tag can have. With no
  such channel, the Console creates one. A channel that exists keeps its data type, and
  the task form shows and edits that type on the channel itself, as it does the name. So
  a new data type changes the channel (RFC 0120 §4.6), and its plots go on.
- **No setting for timeouts or connections**: The Driver picks both (§3.2, §3.4). Either
  can become an optional field later with no migration.

`schemas/synnax/logix.oracle` defines the tasks, shaped like the scalar mode of OPC UA:

```
ReadConfig extends task.ReadConfig   { device, channels ReadChannel[], nan_fill_enabled }
WriteConfig extends task.StartConfig { device, channels WriteChannel[] }
ScanConfig extends task.ScanConfig   {}

ReadChannel  { key, name, disabled, tag, data_type = "float32", channel }
WriteChannel { key, name, disabled, tag, data_type = "float32", cmd_channel }
```

`tag` is one string: a tag, `Program:<name>.<tag>`, structure members after dots, array
indexes in brackets, and a bit number last (`Flags.4`). `data_type` is the type of the
channel that a deploy creates: a number type or `boolean`, which a `BOOL` tag gets. The
type of the tag is not stored, because the controller reports it with every read. The
Driver converts each value to the type of the channel, as OPC UA does: a value out of
range is a bad value, and a `DINT` above 2^24 rounds in a `float32` channel. The docs
tell the user to match the types.

Supported tags are `BOOL`, `SINT`, `INT`, `DINT`, `LINT`, their unsigned forms, `REAL`,
and `LREAL`. A `STRING` or a whole structure fails with an error that names the tag and
says what to pick instead.

### 3.1 The library

libplctag 2.7.3 becomes a pinned submodule at `vendor/libplctag/libplctag`, built by
Bazel from its sources, as `vendor/libmodbus/libmodbus` is. Writing the protocol
ourselves was rejected: it is about 22,000 lines of C that others already test on real
controllers.

- **License**: We take it under MPL 2.0. It asks us to tell customers where the source
  is, our changes included. The Allen-Bradley docs name the library, its license, and
  both sources.
- **Patch**: The library keeps the type from a tag's first read and skips the type bytes
  of later replies (`src/libplctag/protocols/ab/eip_cip.c:892`). After a tag changed
  from `DINT` to `REAL`, its handle still reported `DINT` and read 2.5 as 1,075,838,976.
  `vendor/libplctag/patch.py` makes such a read fail. It follows `vendor/soem/patch.py`,
  which fails the build when the patched text changes.
- **Settings we never use**: `auto_sync` costs about three times the CPU of our own
  loop. `read_cache_ms` returns old values, and a user reports reads that never end with
  it (libplctag issue 699, cause not confirmed).
- **Known defect**: A user reports that a packed request that the controller refuses is
  retried until it times out (issue 697). It delays an error and changes no value. The
  maintainer says that 2.7.4 will fix it, and we take that release when it ships.

### 3.2 Reads

`driver/logix` implements `common::Source` with an `x::loop::Timer`, as the unary OPC UA
read task does. Each sample starts one read for every tag at once and waits for the
replies. A frame holds sample rate / stream rate samples. The library packs the requests
into as few packets as fit.

- **Arrays**: Neighboring elements of one array become one block read, with gaps of up
  to 16 elements. `block::plan` of Modbus does this grouping today, so it moves to
  `driver/common` with a wider start index, and both use it. A refused block splits in
  halves until the bad index stands alone, so one index past the end does not lose the
  rest.
- **Large blocks**: A block of more than 64 elements travels in its own packet. In a
  shared one, it takes the room of the small tags beside it.
- **Structures**: Each member is read by name. Reading a whole structure in one request
  was rejected. It needs the layout from the controller and a check for program changes
  on every cycle, Rockwell's structure handle does not change with every layout change,
  and one member with no external access blocks the whole read (1756-PM020). It can come
  later with no change to a stored shape.
- **BOOL arrays**: The controller stores them as 32-bit words, so `Bits[33]` reads word
  1 and takes bit 1.
- **Connections**: A read task opens one connection for each 250 tags, up to four, which
  is the number Rockwell's own client opens for reads (1756-RM094). A write task opens
  one, and the scan task another, so a browse never delays a command.
- **Time**: A sample is stamped at the midpoint of its read, without the wait for the
  next one, as OPC UA does. Values in one sample can come from different scans of the
  controller's program, and the docs say so.
- **Overload**: Reads never overlap. When a read takes longer than the period, the task
  warns that the controller answers too slowly for the sample rate. The text holds no
  measured rate: a number that changes would make each read a new warning
  (`docs/agents/status.md`).

Measured on synnax-server-2 against `ab_server`, single tags with 40-character names:

| Tags at 10 Hz | Controller reply | Connections | Median read | CPU of one core | Holds 10 Hz |
| ------------- | ---------------- | ----------- | ----------- | --------------- | ----------- |
| 5,000         | 2 ms             | 1           | 182 ms      | 80%             | No          |
| 5,000         | 2 ms             | 4           | 46 ms       | 52%             | Yes         |
| 5,000         | 5 ms             | 4           | 106 ms      | 64%             | No          |
| 1,000         | 5 ms             | 1           | 81 ms       | 13%             | Yes         |

With one-character names, the second case takes 26% of a core. Names cost more than
values, so the docs advise arrays for large tag sets: a whole array takes under 3%.

### 3.3 Writes

`common::Sink` with one handle for each tag. A bit goes out as a read-modify-write
request that the controller applies itself, so its other bits keep their values. A
command that arrived more than 5 s ago is dropped (`common::MAX_COMMAND_AGE`). A write
that the controller refuses because the tag's type changed gets a new handle and one
more try.

### 3.4 Errors and outages

A request times out after 1 s. The library reconnects by itself, with a delay that we
cap at 5 s (`connection_retry_max_delay_ms`). A controller that stops answering holds
its connection for 2 s, the fixed reply limit of the library, before the reconnect
starts. In the test, a handle made while the controller was off read its first value 0.8
s after the controller started.

| Condition                    | Read task                                     | Write task                           |
| ---------------------------- | --------------------------------------------- | ------------------------------------ |
| Controller off at start      | Starts, warns, and reads when it answers      | Starts, warns                        |
| Connection lost, or no reply | `TEMPORARY_HARDWARE_ERROR`: waits and retries | Same, until the command is 5 s old   |
| Tag missing or refused       | Bad value (below); warns by name              | Drops that command and warns by name |
| Tag changed type             | One bad value, then reads the new type        | New handle, one more try             |
| Program download in progress | Bad values, with one warning                  | Commands refused, with one warning   |
| Tag appears later            | A refused handle is made again every 5 s      | Made again on the next command       |

A bad value follows the OPC UA rule. The stored channels of a task share one time group,
so a bad value skips the sample of all of them. With **NaN fill** on, a float channel
takes NaN instead, and the others keep their samples. A bad `BOOL` or integer still
skips the sample. A tag that a program download removed therefore stops the recording of
the whole task until the user disables its channel. A time group for each tag would
avoid that, but it stores 8 bytes of time beside each 4-byte value.

A wrong port or slot in the path fails every tag with the code of a missing tag. The
Driver reads the state of the connection to tell the two apart, and then names the path,
not the tags.

The scan task checks each controller and sets its status. A check reads the identity of
the controller over the same kind of connection that the tasks use, so it also proves
the path. The scan task answers `test_connection` for the connect form in the same way.

### 3.5 Core and clients

`core/pkg/service/logix` owns the controllers and the task configs, as
`core/pkg/service/opcua` does. Task files import and export the configs
(`@go imex body`). `logix_controller` joins each list that names `opcua_server`: the
built-in roles, the permissions of a rack, the rack monitor, group members, signals,
batch routes, status owners, and the status cache of the Driver. The clients get
`client.logix.controllers` and typed read and write tasks. In Python:

```python
plc = client.logix.controllers.create(
    sy.logix.controller.Controller(
        name="Stand PLC", rack=rack.key, address=net.Address(host="10.0.0.5")
    )
)
task = sy.logix.ReadTask(
    name="Stand read",
    device=plc.key,
    sample_rate=10,
    channels=[sy.logix.ReadChannel(tag="Program:Main.Pump.Speed", channel=speed.key)],
)
```

### 3.6 Console

The device is **Allen-Bradley** on every screen, and `logix` is only the code's name.
`console/src/feature/logix` follows `console/src/feature/rtsp` for the device and
`console/src/feature/modbus` for the tasks. Its icon is the Rockwell Automation mark.

- **Connect form**: Name, address, path, and location. **Connect** tests the connection
  and saves only a controller that answers, as the Modbus form does. The path starts at
  `1,0`, and its help text says which number is the slot.
- **Phase 1**: In the read and write forms, the user adds a channel and types its tag.
- **Phase 2**: The form gains the browser on its left, as OPC UA has. Controller tags,
  then programs, open to structure members and array elements. A search covers every
  program, and the structures and arrays that the user opened. Dragging a tag, or a
  structure with its members, adds channels with the data type that the controller
  reports.

The browser's list, search, and drag, and the search under a dropped folder, move from
`console/src/feature/opcua` to `console/src/platform/device`, because a feature never
imports a sibling. Each feature keeps how it loads and names items.

### 3.7 Browse

The scan task answers two forms of `browse`, through the library's `@tags` and `@udt`
requests. One form lists the tags of the controller and all its programs, because the
library reads them in one pass and a search then covers every program. The other lists
the members of one structure, by the number of its layout. The Console lists the
elements of an array itself, from the dimensions in the reply.

A reply leaves out system tags and names that start with `__`, by the rules in
1756-PM020. Those rules also drop the tags of I/O modules, such as `Local:1:I`, but a
reply keeps them, because they hold the raw inputs and outputs. A reply holds at most
10,000 items and says when it was cut, as an OPC UA browse does
(`connection::MAX_CHILDREN`).

A dropped structure, array, or program adds a channel for each tag under it, up to
1,000, after the user confirms the count, as an OPC UA folder does.

## 4 Compatibility

`logix` and `logix_controller` start at v0. The resource type, the status owner type,
and the rack integration join their lists in place, as those of RTSP cameras did, and an
older reader drops an integration it does not know (`@unknown drop`). No shape, import,
or client API that a stable release shipped changes, so nothing migrates.

## 5 Out of scope

- **Older and smaller controllers**: PLC-5, SLC 500, and MicroLogix use numbered data
  files, not tags. Micro800 uses tags, but its limits differ and nothing here tests it.
- **Produced tags and I/O connections**: They make the Driver part of the controller's
  I/O tree. That is a separate integration.
- **CIP Security**: The library does not support it. A controller that requires it
  refuses the connection, and the docs say so.
- **CSV files of channels**: OPC UA tasks import and export them. Here a Python script
  adds many tags after Phase 1, and the browser does after Phase 2.

## 6 Tests

- **Test controller**: `driver/logix/testutil` serves tags in the test's process, as the
  Modbus and OPC UA test servers do. `ab_server` was not enough: it refuses program tags
  and structure members. The expected frames come from the examples in 1756-PM020, so
  the server and the library check each other against a third source.
- **Driver specs**: Each condition in §3.4, each data type, bits, BOOL arrays, block
  reads and their split, a type change, and a clean stop during an outage.
- **Platforms**: Windows, macOS, Linux, and NI Linux Real-Time. Pull requests skip the
  macOS C++ tests, so a full CI dispatch covers them before Phase 1 queues.
- **No conductor case or preview device**: Both take a simulator in Python, as OPC UA
  and Modbus have, and the test controller is C++ inside the Driver specs. WebSocket
  landed without them too. The Driver specs write through a live Core instead.

## 7 What only a controller can confirm

Until a pass on hardware settles these, the docs pages open with a note that Synnax has
tested the integration only against a simulated controller.

1. Reads and writes by the name of a program tag, which 1756-PM020 says cannot be
   accessed directly, and which other clients do.
2. The word and bit of a BOOL array element.
3. The large connection size (4,002 bytes) on a 5380 and a 5580, and the step down on
   older controllers.
4. What the controller answers during and after a program download.
5. The reply time under load, and so the limits in §3.2.
6. Recovery after a pulled cable, a power cycle, and a change from Run to Program mode.
7. How long a controller with thousands of tags takes to send its list. The Driver waits
   8 s for it (`BROWSE_TIMEOUT`).

## 8 Implementation phases

Two PRs. Phase 1 stands alone: a user who knows the tag names can connect a controller
and read and write it. Phase 2 branches from Phase 1 and opens against it. The sizes are
estimates, judged by the WebSocket integration.

- **Phase 1**: About 5,500 lines of source, schemas, and docs, and 7,000 of tests.
- **Phase 2**: About 1,500 lines of source and docs, of which about 400 move from OPC
  UA, and 1,200 of tests.

| Phase | Scope                                   | Touches                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                          | Depends on |
| ----- | --------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Read and write Allen-Bradley Logix tags | `vendor/libplctag`, `.gitmodules`, `.copyrightignore`, `.prettierignore`, `schemas/synnax/logix.oracle`, `schemas/synnax/logix_controller.oracle`, `schemas/synnax/versions/logix`, `schemas/synnax/versions/logix_controller`, `schemas/synnax/rack.oracle`, `schemas/synnax/versions/rack`, `schemas/synnax/resource.oracle`, `schemas/synnax/versions/resource`, `schemas/synnax/status.oracle`, `core/pkg/service/logix`, `core/pkg/service/layer.go`, `core/pkg/service/access/rbac`, `core/pkg/service/group`, `core/pkg/service/rack`, `core/pkg/service/resource`, `core/pkg/service/signals`, `core/pkg/service/status`, `core/pkg/api`, `core/pkg/transport`, `core/pkg/driver`, `core/cmd/start`, `core/testdata/filter`, `client/cpp`, `client/py`, `client/ts/src`, `driver/logix`, `driver/common`, `driver/modbus`, `driver/rack`, `driver/AGENTS.md`, `x/cpp/telem`, `lyra/src/icon`, `console/src/platform/task`, `console/src/feature/logix`, `console/src/feature/modbus`, `console/src/feature/device`, `console/src/feature/task`, `console/src/feature/rack`, `console/src/app`, `site/docs/src/docs/reference`, `site/docs/src/components/hardware`, `site/docs/src/pages/reference`, `integration/framework`, `docs/tech/rfc/0081-typed-devices.md`, `.clang-format`, `cspell-words.txt` | -          |
| 2     | Browse the tags of a Logix controller   | `driver/logix`, `driver/AGENTS.md`, `console/src/platform/device`, `console/src/platform/task`, `console/src/feature/opcua`, `console/src/feature/logix`, `integration/console/task`, `site/docs/src/docs/reference/hardware/allen-bradley`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                      | 1          |
