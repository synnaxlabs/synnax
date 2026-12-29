# 81 Typed devices

- **Author**: Patrick Dotson
- **Date**: 2026-10-15
- **Related**: [RFC 0017 - General purpose device drivers](0017-drivers.md),
  [RFC 0034 - Gorp indexes](0034-gorp-indexes.md),
  [RFC 0053 - Oracle explicit schema versioning](0053-oracle-explicit-schema-versioning.md),
  [RFC 0079 - Kafka integration](0079-kafka-integration.md),
  [RFC 0091 - Modbus driver](0091-modbus-driver.md)

## 0 Summary

The generic `device` table goes away. Each integration defines its device resources in
its own Oracle schema: typed fields in place of the `properties` blob, its own Gorp
table, ontology type, migrations, and endpoints, owned by that integration's Core
service as concrete code. Every device gets a UUID key; discovered hardware carries a
`serial`. The scanner and the user write disjoint field groups. NI chassis and EtherCAT
masters become resources.

## 1 Motivation

A device today is `key`, `rack`, `location`, `make`, `model`, `name`, `configured`, and
a `properties` blob the Core never reads
(`core/pkg/service/device/versions/v1/types.gen.go:55`). The blob is typed by hand three
times, and the copies disagree:

- The Console: a Zod schema per make under `console/src/feature/*/device/types.ts`, plus
  property migrators for OPC UA and HTTP. No other client migrates data the Core
  persists.
- The Driver: C++ structs for four makes (`driver/opcua/device/device.h`,
  `driver/modbus/device/device.h:141`, `driver/http/device/device.h`,
  `driver/ethercat/slave/slave.h:72`). NI and LabJack read nothing from the blob.
- The Python client: an untyped dict in each per-make `Device` subclass.

Two writers share one record. The scanner upserts the whole device after a shallow merge
against its own cache (`driver/common/scan_task.h:40-51,506-519`). The Console writes
identifiers, index keys, and channel maps through the same `create`. A stale scanner
cache overwrites a Console edit; EtherCAT guards `enabled` against exactly that
(`driver/ethercat/scan_task.cpp:128-131`).

The generic fields mean something different per make. `location` is a DAQmx alias for
NI, `USB` or `TCP` for LabJack, `host:port` for Modbus, an endpoint for OPC UA, a host
for HTTP, and `<master>.Slot <n>` for EtherCAT. `model` is a free string, a three-value
enum, or a constant. `make` drifts: the Driver filters Modbus servers by `modbus`, the
Console and Python write `Modbus`, so Console-created Modbus servers never get a health
check (SY-5129).

Every consumer dispatches on `make` before it can act:
`console/src/platform/device/Select.tsx:52-64`, the registry in
`console/src/feature/device/make.tsx`, the tree item at
`console/src/feature/device/tree.tsx:56,99`, and the Driver's scan cache
(`driver/common/scan_task.h:140-147`). The abstraction hides nothing.

### 1.1 Why the task shape does not transfer

Tasks keep a generic row with a per-type config table (RFC 0051), and the obvious move
is to shape devices the same way. The task row works because every field on it is true
of every task. `rack`, `name`, `type`, `config_hash`, `internal`, `snapshot`, and a
status with `running` and `cmd` describe a Modbus read task and an Arc task alike
(`schemas/synnax/task.oracle:61-127`). Every task shares one lifecycle: the Driver
starts, stops, and reconfigures each through the same commands, and the Console lists
tasks of every type with the same columns. The config table holds only what differs.

The device row has no such core. Three of its seven fields are true of every resource:
`key`, `rack`, and `name`. The other four hold a different meaning per make, or none:

| Resource       | `location`          | `model`                | `configured`     |
| -------------- | ------------------- | ---------------------- | ---------------- |
| NI device      | DAQmx alias         | product name           | user has set it  |
| NI chassis     | DAQmx alias         | product name           | never meaningful |
| LabJack device | `USB` or `TCP`      | `T4`, `T7`, `T8`       | user has set it  |
| EtherCAT slave | `<master>.Slot <n>` | always `slave`         | user has set it  |
| OPC UA server  | endpoint URL        | always `OPC UA server` | always `true`    |
| Modbus server  | `host:port`         | always `Modbus`        | always `true`    |
| HTTP server    | host                | always `HTTP server`   | always `true`    |

`location` holds six different things, and only NI's matches its doc string, "the
physical location or address of the device"; the three connect forms copy a connection
field into it (`console/src/feature/opcua/device/useConnectModal.tsx:63`,
`modbus/device/useConnectModal.tsx:57`, `http/device/useConnectModal.tsx:80`). `model`
is a constant for four of the seven (`driver/ethercat/ethercat.h:36`). `configured`
cannot be false for a server and means nothing for a chassis, which has no channels to
name. `make` is a dispatch tag; no reader uses the row without switching on it first. A
base row kept under the task shape would carry three real fields and four that each
integration fills with a placeholder, and every reader would join two tables to render
one thing.

The remaining case for the row is listing devices across makes. Two screens do that
today. The Devices group in the resource tree renders ontology resources and reads
`make` off each to choose its icon and menu
(`console/src/feature/device/tree.tsx:56,99`); under §4.4 it lists the rack's children
and needs no device table. The device select always narrows to one make before it lists
(`console/src/platform/device/Select.tsx:40,50`), so it is a per-resource select
already. No screen shows a server beside a slave with a shared column set, because there
is no shared column: a server has no location and a slave has no model. Status is the
one shared behavior, and it stays in the status service (§4.2).

## 2 Vocabulary

- **Resource**: One typed record for one piece of hardware or one server, in a table
  that belongs to one integration.
- **Discovered resource**: A resource the scanner creates: NI chassis and devices,
  LabJack devices, EtherCAT masters and slaves.
- **Connected resource**: A resource a user creates from a connect form: OPC UA, Modbus,
  HTTP, and TCP servers, MQTT brokers, Kafka clusters, Sift environments, serial ports,
  and UDP sockets.
- **Identity group**: The fields that the scanner, or a connected resource's connect
  form, owns: rack, serial, NI-MAX resource name, model, chassis, bus topology,
  connection settings.
- **Configuration group**: The fields a user owns: a discovered resource's name,
  identifier, index channel keys, channel maps, enabled flags.
- **Identifier**: The prefix a user chooses for a discovered resource's channel names. A
  discovered resource with an empty identifier is unconfigured.
- **Scanner**: An integration's scan task in the Driver. It discovers hardware, reports
  health, and answers test-connection commands.

## 3 Principles

1. **One resource type per kind of hardware**: A chassis, a module, a master, a slave,
   and a server have different fields. Each gets its own struct, table, and ontology
   type. No base struct, no union.
2. **Oracle is the only source of a device shape**: Go, TypeScript, Python, and C++
   consume generated types. Hand-written Zod, C++ structs, and Python dicts are deleted.
3. **The integration owns its devices**: The Go service that owns an integration's task
   config stores owns its device tables, endpoints, and migrations
   (`core/pkg/service/ni/service.go:69-176` is the shape).
4. **Repeat, then deduplicate across every resource**: Device services repeat the writer
   code that racks and schematics also carry. A later project removes that overlap for
   all resources, not for devices alone.
5. **One writer per field**: The scanner or connect form writes the identity group and
   the user writes the configuration group. Neither write path touches the other group.
   The OPC UA scan task alone also writes a connected resource: the pin and the resolved
   bindings.
6. **Core-minted keys**: Every key is a UUID the Core creates. Hardware identity is an
   indexed field, never a key.
7. **Delete refuses, then cascades**: A resource a task references cannot be deleted. A
   deleted parent takes its children.

## 4 Design

### 4.0 Resources

| Integration | Resource           | Ontology type      | Class      |
| ----------- | ------------------ | ------------------ | ---------- |
| NI          | `ni.Chassis`       | `ni_chassis`       | discovered |
| NI          | `ni.Device`        | `ni_device`        | discovered |
| LabJack     | `labjack.Device`   | `labjack_device`   | discovered |
| EtherCAT    | `ethercat.Master`  | `ethercat_master`  | discovered |
| EtherCAT    | `ethercat.Slave`   | `ethercat_slave`   | discovered |
| OPC UA      | `opcua.Server`     | `opcua_server`     | connected  |
| Modbus      | `modbus.Server`    | `modbus_server`    | connected  |
| HTTP        | `http.Server`      | `http_server`      | connected  |
| MQTT        | `mqtt.Broker`      | `mqtt_broker`      | connected  |
| Kafka       | `kafka.Cluster`    | `kafka_cluster`    | connected  |
| Sift        | `sift.Environment` | `sift_environment` | connected  |
| Serial      | `serial.Port`      | `serial_port`      | connected  |
| TCP         | `tcp.Server`       | `tcp_server`       | connected  |
| UDP         | `udp.Socket`       | `udp_socket`       | connected  |
| CAN         | `can.Bus`          | `can_bus`          | connected  |
| WebSocket   | `websocket.Server` | `websocket_server` | connected  |
| Logix       | `logix.Controller` | `logix_controller` | connected  |

An `ni.Device` is a module in a chassis or a standalone USB or PCIe device; the two
differ only in whether `chassis` is set. A chassis carries identity only: no task
references it, so it has no identifier and no channel maps.

### 4.1 Schemas

Each resource is a struct in its own `.oracle` file with its own package, such as
`ni_device.oracle` and `core/pkg/service/ni/device`, because Oracle allows one
`@retrieve` per output. Each file has `@go`, `@ts`, `@py`, and `@cpp` outputs. Every
struct carries `@create`, `@retrieve`, `@go marshal`, `@go migrate`, and
`@resource type`, and declares `key uuid = create` with `@key`, `rack rack.Key` with
`@ref kind place` and `@ref on_delete restrict`, `name string` with `@filter` and
`@search`, and a `status` of its own `Status` type with `@go marshal omit`. A base
struct would carry nothing else, so the three fields repeat.

_(Amended by [RFC 0120](0120-channel-storage-and-time.md) §4.9 item 4: a device name
follows the channel name rule of RFC 0119 and is unique across device types within a
project's path space.)_

Gorp names a table by its Go type, so each resource sets `CustomTypeName`. Otherwise
`ni.Device` shares a table with the legacy `Device`.

The NI resources are the pattern for every discovered make:

```
Chassis struct {
    key           Key = create    { @key }
    rack          rack.Key        { @ref }
    name          string          { @filter @search }
    serial        string = ""     { @filter @index lookup }
    resource_name string          { @filter @index lookup }
    model         string          { @filter }
    status        Status?         { @go marshal omit }

    @create
    @go marshal
    @go migrate
    @resource type "ni_chassis"
    @retrieve
}

Device struct {
    key        Key = create       { @key }
    rack       rack.Key           { @ref }
    name       string             { @filter @search }
    serial     string = ""        { @filter @index lookup }
    resource_name string          { @filter @index lookup }
    model      string             { @filter }
    chassis    Chassis.Key?       { @ref }
    identifier string = ""
    analog_input    AnalogInputPorts
    analog_output   map<uint16, AnalogOutputChannels>
    counter_input   map<uint16, CounterInputChannels>
    digital_input   map<uint16, DigitalInputChannels>
    digital_output  map<uint16, DigitalOutputChannels>
    status     Status?            { @go marshal omit }
    ...
}
```

`rack` and `serial` through `chassis` are the identity group. `name`, `identifier`, and
the port maps are the configuration group. The port maps are the typed form of today's
`analogInput.channels` and friends (`console/src/feature/ni/device/types.ts:18-63`).

Every channel binding of a resource is `@ref kind use` and `@ref on_delete restrict`,
because a binding does work that a delete would break. A loose reference is
`@ref on_delete detach`, as for groups, labels, log channels (`log.oracle:44`), and the
PagerDuty alert status (`pagerduty.oracle:26`).

_(Amended by [RFC 0120](0120-channel-storage-and-time.md) §4.9: no typed device stores
an index key, and a channel appears once across the port maps of a device.)_

Field groups per make:

- **LabJack**: identity `rack`, `serial`, `model`, `connection` (USB, Ethernet, Wi-Fi);
  configuration `name`, `identifier`, `read_index`, `write_state_index`, `ports`.
  `ports` is a union on `model` with its port maps; the T7's `AIN48`-`AIN127` need its
  `mux80_attached`. `model` never changes.
- **EtherCAT master**: identity `rack`, `interface`, `network_name`,
  `slaves Slave.Key[]` in bus order.
- **EtherCAT slave**: identity `rack`, `serial`, `vendor_id`, `product_code`,
  `revision`, `master Master.Key`, `pdos`, `op_modes`, `switched_at`; configuration
  `identifier`, `disabled`, `op_mode`, `startup_parameters`, `read_index`,
  `write_state_index`, input and output channel maps.
- **OPC UA server**: identity `rack`, `name`, and `connection` (`auth`, `security`, and
  nested `server_trust` unions); configuration `reads`, `writes`, and `unresolved`, the
  parked `ns=` bindings (§4.8). Each `unresolved` entry is a union: a `read` with its
  `index` and `field`, or a `write`. Node IDs name their namespace by URI.
- **Modbus server**: `connection` and `request_policy` from the connect form; `reads`
  (location, index, and channel) and `writes` (location and channel), each unique by
  channel, from the task forms. A location is a table and an address; a holding or input
  register holds a whole, bit, or string value. Durations are `TimeSpan`; `baud_rate`
  and `stop_bits` are enums.
- **HTTP server**: identity is the connect form's fields; configuration is `reads` and
  `writes`. `address` (a shared `net.Address`) and `base_path` replace `location`.
  `transport` is the shared `tls.Transport` (`plaintext`, or `tls` with a `server_trust`
  and an optional client certificate), replacing `secure` and `verify_ssl`. Credentials
  are `secret.Key` references. A write is keyed by its method, path, and query; a read
  also by its pointer.
- **MQTT broker**: `address` (a shared `net.Address`), `transport` (a shared
  `tls.Transport`: `plaintext`, or `tls` with a `server_trust` union and an optional
  client certificate), `auth`, `client_id?`, `keep_alive` (whole seconds), `mode`
  (`passive`, or `primary` with `host_id`), `groups`; unique `reads`, `writes` (`plain`
  or `sparkplug`), and `edge_commands`.
- **Kafka cluster**: unique `brokers` (`host`, `port?`), `transport` (`plaintext`, or
  `tls` with an optional CA), `auth`; `reads` by topic, record key, message, pointer.
- **Sift environment**: `host`, `port?`, `transport`, `api_key`.
- **Serial port**: `path`, and `line`, today's `serial.Properties` without `port`
  (`baud_rate`, `data_bits`, `parity`, `stop_bits`, `flow_control`).
- **TCP server**: `address net.Endpoint`; TCP has no default port.
- **UDP socket**: `local net.BindAddress`, `remote net.Endpoint?`. Absent replaces the
  `""` and `0` sentinels. The writer refuses an absent `local.port` with no `remote`.
- **CAN bus**: `interface`, the name of the network interface that the Driver opens,
  such as SocketCAN's `can0`, and `backend`, `bitrate`, `fd?`, and `listen_only`:
  today's `can.Properties` without `port`. `rack` names the Driver that opens it.
- **WebSocket server**: `transport` (a shared `tls.Transport`: `wss://` over TLS,
  `ws://` in plain text), `address` (a shared `net.Address`; an absent port takes 443
  over TLS and 80 in plain text), `path`, `query`, and `headers` (the `x/http` types),
  `auth` (the shared `http_auth.Auth`, as `http.Server` holds it), and
  `max_message_size` (RFC 0140 §3.1).
- **Serial port, TCP server, UDP socket, CAN bus, WebSocket server**: also
  `reads map<string, bus.ReadChannels>`, keyed `<entry>#<message>`. It holds the
  channels that a read task deploy made, which the next deploy reuses. Each channel key
  in it is `@ref direction write`, `@ref kind use`, and `@ref on_delete detach`: a
  delete drops its entry, and the next deploy makes a new channel.
- **`net.Endpoint` and `net.BindAddress`**: new `x/net` types. `Endpoint` is a
  `net.Address` with a required `port`. `BindAddress` has an optional `host` that only
  takes an IP address, and an optional `port`; an absent `host` binds every interface.
- **Writer**: credentials are `secret.Key`s and TLS material `certificate.Key`s. It
  refuses a `file` certificate of another rack, or a rack that does not run them.

A connected resource has no scanned identity: the connect form writes its identity
group, `rack` included. Serial, TCP, and UDP resources hold no TLS and no channel
bindings: their task configs hold the ICD entries and the bindings, and `reads` holds
only the channels that a deploy can reuse. No index makes `path` unique: the Driver
claims a port when it opens (`driver/serial/ports.h`), because a path moves when USB
re-enumerates. `driver/serial/list.h` fills the connect form and writes no resource. The
OPC UA certificate pin is a `pin` action on `dispatch` that moves `server_trust` from
`first_use` to `pinned`, and only a `pin` pins a certificate. `configured` does not
exist. A discovered resource is unconfigured while `identifier` is empty.

Task configs reference a resource by its typed key: `ni.Device.Key` on NI channels
(`schemas/synnax/ni.oracle:489,941,1389`), `labjack.Device.Key` on `labjack.oracle:216`,
and so on. `task.WriteConfig.device device.Key` (`schemas/synnax/task.oracle:197`) moves
into each integration's write config under its typed key.

- **Kafka**: a present `record_key`, never empty, matches that key. An absent one
  matches any key that no other read of the topic claims, keyless records included. The
  reader tries the exact key first, then the absent entry. A topic, message, and pointer
  have at most one absent entry, which key uniqueness already gives, so a shipped `""`
  read with many channels or messages migrates with no extra rule.

### 4.2 Core services

Each integration service owns its resources beside its config stores: the NI service
gains `Chassis` and `Devices`, the EtherCAT service `Masters` and `Slaves`. Each
resource has a concrete writer and generated retrieve, in the shape of
`core/pkg/service/rack`. No generic device store exists.

Opening a resource opens its Gorp table with its migration chain and Oracle-generated
indexes and references, and publishes `sy_<type>_set` and `sy_<type>_delete` through
`signals.PublishTable`. `Resources` returns its provider for the resource service. Its
writer runs in the transaction of the caller and exposes `Create`, `Apply`, and
`Delete`, as `core/pkg/service/rack/writer.go` does. `Create` writes the row and an
initial unknown status, and refuses a key that exists. The `@ref` fields put the
resource under its chassis or rack. `Apply` runs the patch actions of §4.3 on one row,
and in the same transaction writes the side effects of a move: the modules of a chassis,
the status, and the `slaves` of an old master. `Delete` removes the row. Gorp deletes
its status, and the modules of a chassis, through the references. The API binder checks
delete access on each record that the delete removes.

Phase 22 gives each NI config channel a `device` field that references `ni.Device` with
`@ref on_delete restrict`. Gorp then refuses to delete a device that a task uses, also
when a chassis delete cascades to it. Until then, no check refuses the delete.

Status stays in the status service, with the resource as its owner. Each resource
defines its own `Status` and `StatusDetails`; a server reports different fields from a
slave.

### 4.3 Writes

The scanner creates a resource it has not seen with both groups filled: the identity
group from the hardware, and the configuration group with today's defaults (`name` is
`NI <model>` or `<type>-<last4 of serial>`, `identifier` is empty). After creation the
scanner writes only the identity group. The scanner and the user send patch actions to
the same `dispatch` route, and each action changes one field, so concurrent edits to
different fields both survive. The route does not check field groups: each writer keeps
to its group. A connected resource has no scanned identity, so its user writes both
groups. `server_trust` changes only through named actions: `pin` (to `pinned`),
`disable_validation` (to `validation_disabled`), and `reset_trust` (to `first_use`). A
`patch.Set` that turns security on must carry `first_use`, one that turns security off
removes it, and one that keeps security on must carry the stored value. `Apply` refuses
every other `patch.Set` or `patch.Remove` that would change it. To trust a renewed
certificate, the user sends `reset_trust`.

The OPC UA scan task resolves the parked `unresolved` bindings of a server when it
connects. Each entry of `reads`, `writes`, and `unresolved` has a string `key`, its
channel key, which `@validate unique channel` keeps unique. Validation refuses an entry
whose `key` is not its `channel`, so a `patch.Set` on `channel` alone fails. For each
resolved binding, the scan task sends one dispatch with a `resolve` action that holds
`key`, `from`, `node`, and the `endpoint` it connected to. `Apply` moves the parked
binding with `key` to `node`, into `reads` when the entry is a `read` and into `writes`
when it is a `write`. It does nothing when no parked binding has `key`, when the parked
node is no longer `from`, or when the endpoint of the server is no longer `endpoint`, so
a user edit made after the scan read the server survives. It refuses the action when the
target list already has `key`. The binding then stays parked, the scan task sets a
warning status, and the other bindings still resolve, since each has its own dispatch.
These fields are in the configuration group, so the scan task and the user both write
them. Clients write a keyed list one entry at a time, with `patch.Insert`,
`patch.Remove`, and `patch.Set` on `<list>/<key>`; `patch.diff` diffs a keyed list by
key, never as one whole-list `patch.Set`. The Driver writes a resource only through
`dispatch`.

When hardware appears on another rack, the scanner sends `patch.Set` on `rack`. `Apply`
treats it as a move: it moves the modules of a chassis to the new rack and rewrites the
status. `name` stays as the user left it. A master matches by `interface` on its rack,
so it never moves; the scanner creates a new master on the new rack. When a scan sets
the `master` of a slave, `Apply` also removes the slave from the `slaves` of its old
master. A zero-serial slave matches only within its master, so after a move the scanner
creates it again, and its old row stays with a warning status. The shallow merge in
`driver/common/scan_task.h:40-51` and the EtherCAT `enabled` guard are deleted.

Each scan matches found hardware to stored rows by a per-resource rule:

- **NI chassis, NI device**: `serial` through the lookup index when set, else
  `resource_name` through its lookup index. Simulated hardware has no serial, and its
  resource name survives renames.
- **LabJack device**: `serial` through the lookup index. A vendor serial is unique
  within its make.
- **EtherCAT slave**: `serial` through the lookup index, then `vendor_id` and
  `product_code` must match; today's key already carries all three
  (`driver/ethercat/scan_task.cpp:190-201`). A slave with serial zero matches by
  `master.slaves[i]`, `vendor_id`, and `product_code`.
- **EtherCAT master**: `interface` on the rack.

A resource the scanner no longer sees gets a warning status, as today. The scanner never
deletes.

### 4.4 Hierarchy

`ni.Device.chassis` and `ethercat.Slave.master` are `@ref kind place` fields with
`@ref on_delete cascade`, so the tree shows modules under their chassis and slaves under
their master, and a deleted parent takes its children. A resource with no parent key
sits under its rack.

The master holds an ordered `slaves Slave.Key[]`. A slave's position is its index, so
two slaves cannot share one, and a scan writes the bus order as one `patch.Set` of the
whole list. The list holds bare keys, which patch actions cannot address one by one, so
`Apply` refuses `patch.Insert`, `patch.Move`, and `patch.Remove` on `slaves`. The slave
stores no position. Topology validation (`driver/ethercat/topology/topology.h:27-58`)
reads the master's list. The `network` string and the `<master>.Slot <n>` location
encoding are deleted.

### 4.5 API and clients

Each resource gets routes under its integration: `/ni/device/create`,
`/ni/device/retrieve`, `/ni/device/dispatch`, `/ni/device/delete`, and the same for
`/ni/chassis`, `/ethercat/master`, `/opcua/server`, and the rest. `dispatch` serves the
Driver and the Console. It takes `patch.Set`, `patch.Remove`, `patch.Insert`, and
`patch.Move` actions, as the other dispatch resources do, and an OPC UA server also
takes `pin`, `disable_validation`, `reset_trust`, and `resolve`. No resource has an
`update` route: `dispatch` is the one write path, and a batch accepts it. `create`
refuses a key that exists. Access control stays per resource. Retrieve filters are the
struct's `@filter` fields plus `search_term` and `include_status`. The generic
`/device/*` routes are deleted. The trust changes and the resolve are actions, not
routes.

Clients expose one namespace per resource: `client.ni.devices`, `client.ni.chassis`,
`client.labjack.devices`, `client.ethercat.masters`, `client.ethercat.slaves`,
`client.opcua.servers`, `client.modbus.servers`, `client.http.servers`,
`client.mqtt.brokers`, `client.kafka.clusters`, `client.sift.environments`,
`client.serial.ports`, `client.tcp.servers`, `client.udp.sockets`. Retrieve returns the
typed struct, and `rename(key, name)` dispatches one `patch.Set` on `name`. The generic
`client.devices`, Python `sy.Device`, and `synnax::device::Client` are deleted, and so
are the Python per-make `Device` classes that build legacy rows. The generated typed
classes take keyword arguments, so no wrapper replaces them.

The cache table is the TS client's, not Pluto's
(`client/ts/src/device/client.ts:184-218`), and each resource client owns its own, as
every client resource does. Pluto's `device` module exists to bind Flux to
`client.devices` and to re-parse untyped cached records through a make's Zod schemas
(`pluto/src/device/queries.ts:46-110`). Both jobs end: a resource client returns typed
records, and each integration binds `Flux.createRetrieve`, `createList`, and
`createForm` to its own client in the Console, as EtherCAT already does
(`console/src/feature/ethercat/device/queries.ts`). `StatusIndicator` reads only
`variant` and `message`, so it becomes a status-level component. The module is deleted
in Phase 23.

### 4.6 Driver

`ScanTask` keeps the scan loop, the signal stream, and the commands. A per-resource
`common::Sync<D>` tracks the stored resources on the rack, matches found hardware to
them, creates new hardware, sends identity fields as `patch.Set` actions to `dispatch`,
and marks missing hardware as disconnected. NI finds chassis and modules in one scan,
and a module needs its chassis key, so NI runs `Sync<Chassis>` and then `Sync<Device>`.
EtherCAT runs `Sync<Master>`, then `Sync<Slave>`, then writes each master's `slaves`
list in bus order with the slave keys. `Sync<Master>` leaves `slaves` out of its
actions, so `Sync<Slave>` matches zero-serial slaves by the stored list, and only the
last step writes it. A single-resource integration runs one `Sync`. Read and write tasks
take the generated struct in place of `parser.field` reads. NI looks up the DAQmx alias
for physical channel names from `resource_name` when a task starts. LabJack opens by
`serial` (`driver/labjack/read_task.h:535` uses the key today). The Core's scan task,
factories, MQTT edge session, and Sift uploader subscribe to the typed resource, then
read it. The serial, TCP, and UDP tasks read the typed resource, and
`transport::Connections` keys a shared connection by its key.

### 4.7 Console

Each integration's Console code consumes its generated types and resource client, and
registers its own tree items, context menu, link handler, and palette commands, as task
layouts do. Modules are named for the resource: `server` for OPC UA, Modbus, and HTTP,
`master` and `slave` for EtherCAT, `chassis` and `device` for NI, and `broker`,
`cluster`, `environment` for MQTT, Kafka, Sift, and `port`, `server`, `socket` for
Serial, TCP, UDP. `console/src/feature/device/make.tsx` loses one entry per integration
moved and is deleted with the last one. Serial, TCP, and UDP have no entry. The
unconfigured-device toast moves into the three discovered makes, each on its own
`sy_<type>_set`. `platform/device` keeps `Configure`, `wrapTaskForm`, and the menu items
as generics over a resource with an `identifier`. The Console property migrators for OPC
UA and HTTP are deleted; the Core's migration chain owns both.

### 4.8 Migration

Release 0.59 shipped the single table. One ordered startup migration cuts over:

1. Read every legacy row. Match `make` case-insensitively, which absorbs the `modbus`
   and `EtherCAT` drift. Decode `properties` into the make's struct; NI rows become a
   chassis or a device by `is_chassis`.
2. Write each typed row under the UUIDv5 of its legacy key, in one fixed namespace, so
   later migrations compute the same key with no stored map. A row with an unknown make
   or undecodable properties is dropped with a warning that names its key, name, and
   make, never fatal. The legacy table holds no EtherCAT masters; each slave row carries
   the master key in `network` and its bus order in `position`
   (`console/src/feature/ethercat/device/types.ts:155-156`). Slave rows grouped by
   `rack` and `network` yield one `ethercat.Master` per group, `rack` and `interface`
   from the group, `slaves` ordered by `position`, and each slave's `master` set to the
   new key. A master has no legacy key, so its key is the UUIDv5 of its `rack` and
   `network` in a second namespace. OPC UA and LabJack rows change as follows:
   - Timeouts in ms become `TimeSpan`; 0 takes the default, a lower value the minimum.
   - A user name becomes `username` auth; a password alone becomes `anonymous`, warned.
   - Mode `None` plus a policy is `sign`; secured with no policy gets `Basic256Sha256`.
   - Trust: `validation_disabled`, else `pinned` to its certificate, else `first_use`.
   - A read takes its channel's index; a binding to a missing channel drops, warned.
   - An `ns=` binding is parked in the server's `unresolved` list, warned.
   - `read_node_timeout` carries over; a missing or non-positive one stays absent.
   - An endpoint without a scheme gains `opc.tcp://`; another bad one is dropped.
   - LabJack `model` `LJM_dtT4`-`T8` maps to `t4`-`t8`; a non-`uint32` key drops the
     row.
   - LabJack `location` `WIFI` types map to `LJM_ctWIFI`; `TCP`, `ETHERNET`, `NETWORK`
     types to `LJM_ctETHERNET`; anything else to `LJM_ctUSB`.
   - LabJack T7s mapping `AIN48`-`AIN127` get `mux80_attached`; bad identifiers clear.

   Modbus rows change as follows:
   - No `transport` is TCP; `*_ms` become spans; `swap_*` become `*_swapped`.
   - TCP `host` and `port` become `address`; port 502 becomes absent. An empty host or
     port 0 drops the row.
   - `requests` becomes `request_policy`. `max_registers` becomes `max_read_registers`
     and `write_codes` becomes `write_function`. A `max_gap` above 125 clamps to 125.
   - A channel key parses (type prefix, address, data type or bit) to a location; a read
     takes its channel's index, or drops with a warning. A whole-value register key with
     no data type takes its channel's. When two keys give one location, the key with a
     data type wins. A key that does not parse drops with a warning.
   - A value takes its task channel's swap overrides, and a string its `length`. A
     string with no task channel drops with a warning. When task channels of one binding
     disagree on overrides or `length`, the binding drops with a warning.
   - A binding to a missing channel drops with a warning, and so does a second binding
     to one channel.

   HTTP rows change as follows:

   - Credentials become stored secrets; an API key's `send_as` picks `api_key_header` or
     `api_key_query_param`.
   - `secure: false` becomes `plaintext`; otherwise `tls` that trusts the system roots,
     or disables validation when `verify_ssl` is `false`. A missing `verify_ssl` is
     `true`.
   - `location` parses into `address` (`host`, `port`) and `base_path`, or the row is
     dropped.
   - `timeout_ms` clamps to between 10 ms and 1 h; concurrency caps at 64.
   - `max_response_size` is dropped; the Driver default caps each response.
   - Task read fields and write endpoints become bindings; a read with index 0 takes its
     channel's index, or is dropped with a warning.

   An EtherCAT slave row also converts, with a warning per drop:
   - Nanosecond integers become spans. A zero `switched_at` or cycle, an empty mode or
     PDO name, and a zero state or index channel become absent.
   - A SYNC0 or SYNC1 cycle that is negative or does not fit in `uint32` nanoseconds is
     dropped with its op mode choice.
   - `disabled` is `!enabled`, and a missing `enabled` is `true`. Bad identifiers clear.
   - Startup parameters take their `data_type` variant; out-of-range ones are dropped.
   - PDO entries without a PDO index in the range of their direction are dropped.
   - Bindings, map form included, convert as the Console reads them; ones to a missing
     or repeated entry are dropped. `scaled` and `calibrated` become `samples`.
   - `network_name` moves to the master.

3. Re-key statuses, ontology resources and edges, and policy object IDs.
4. Each integration's task config migration rewrites its device references to the UUIDv5
   of the legacy key. OPC UA keeps `ns=` task node IDs parked in the config. The OPC UA
   scan task resolves them when it connects to the server. For each one it sends a
   `patch.Set` on `config/channels/<key>/node_id` to `/task/dispatch`, outside task
   configure. An empty reference stays absent. A key with no typed row, because its
   device was dropped or deleted, is dropped as a missing reference, with a warning.
5. Drop the legacy rows that no move took, such as one of a make a user made up, with a
   warning that names its key, name, and make. The status it owns and each policy object
   that names it go too. CAN rows stay in the legacy table until the CAN cut moves them.

Steps 1 to 3 are one migration, step 4 is one per integration, and step 5 runs last.
They are ordered by version, so a 0.59 Core runs all of them on its first start.

Step 2 moves every plaintext credential into a secret, and fixes MQTT, Kafka, and Sift:

- **MQTT**: `location` is `address.host`; `secure` sets the transport. Its
  `server_trust` is `validation_disabled` when `verification_skipped` is true, and the
  `ca_file` is dropped; else a `certificate_authority` with `ca_file` as a `file`
  certificate; else `system_roots`. `cert_file` with `key_file` becomes a stored
  certificate with a secret key. A row whose files are unreadable is dropped.
- **MQTT fields**: an empty `client_id` stores the ID derived from the legacy key; a
  password with no user name gives `none` and a warning; `keep_alive` seconds become a
  span, absent 30 s; an empty `host_id` is `passive`; `groups` carry over.
- **MQTT keys**: a `spBv1.0/` key takes four levels and the rest as the tag, unless a
  plain task subscribes to that topic; others split at the last `#`. A bare `<topic>`
  loses to `<topic>#<message>`, else takes the message that binds its channels, else the
  first, else is dropped with a warning. `edge` keys become `edge_commands`.
- **Kafka**: brokers split at the last `:` and deduplicate; `secure` sets the transport;
  a PEM CA becomes a stored certificate; SASL follows MQTT auth; `read` keys split at
  the first and last `#`; a `""` record key becomes an absent one.
- **Sift**: drop the scheme and trailing `/`, split; a loopback host is `plaintext`,
  others `tls`. `UploadDetails.device` is re-keyed.
- **Serial, TCP, UDP**: no stable release up to 0.62 has them, so these rules apply only
  if one ships them before Phase 21. Serial `port` is `path`, the rest `line`. TCP
  `host` and `port` are `address`. UDP `local_address` and `local_port` become `local`,
  a `""` address and `0` port become absent, and `remote` becomes a `net.Endpoint`. A
  host that fails its `net` pattern is dropped, and so is a UDP local host that is not
  an IP address. Legacy `read` becomes `reads` as it is, and an entry whose channel no
  longer exists drops with a warning.
- **CAN**: no stable release up to 0.62 has it. The CAN cut still moves each legacy
  `can` row: `port` is `interface`, `read` and `write` are `reads` and `writes`, and the
  rest carry over. CAN task configs take the bus key.
- **WebSocket**: no legacy device holds a WebSocket server, so nothing moves.

Between the typed services landing and this migration landing, a development Core with
0.59 rows shows them only through the legacy path. Writes through that path in the
candidate era are not carried forward; the migration reads the latest stable shape.

### 4.9 Access control

`ontology.ResourceType` gains the sixteen types. The builtin role lists that name
`resource.TypeDevice` (`core/pkg/service/access/rbac/builtin/builtin.go:33,97,148`) name
all sixteen; provisioning rewrites them on the next boot. The migration expands a custom
policy object `{type: "device"}` into the fifteen typed objects that legacy devices move
into, and maps a per-key `device:<key>` object to its typed successor. No legacy device
holds a WebSocket server, so the expansion leaves out `websocket_server`.

### 4.10 Testing

Each integration service gets specs for create, `dispatch`, a rack move, a slave that
changes master, refused delete, and cascade. The migration suite seeds shipped rows for
every make, including one that drops and a Kafka `""` record. Driver specs build devices
from generated structs. Console specs for each make's forms and tree items run against
the typed client.

## 5 Prior art

Ignition stores one `DeviceSettingsRecord` row plus one per-driver record; OPC UA DI
subtypes an abstract `DeviceType` per companion spec; Grafana, Azure IoT Hub, and Home
Assistant keep a generic row with a JSON blob. All of them load drivers at runtime, so
the base table cannot change per driver. Kubernetes alone has no generic table: every
kind is its own typed resource, and cross-kind listing is discovery plus N lists. Synnax
compiles its integrations into the Core and the Driver, the type set is closed, and no
consumer lists devices across makes, so the Kubernetes shape fits.

## 6 Implementation phases

Each phase is one pull request into `main`. Typed paths land first and serve empty
tables on an existing Core, so the integration suite, which creates fresh data, stays
green at every step. The migration brings 0.59 data forward near the end.

- **Phase 0: Modbus make.** `MAKE = "Modbus"` in the Driver (SY-5129). Independent of
  this RFC.
- **Phase 1: Legacy move.** `core/pkg/service/device` moves to
  `core/pkg/service/legacy/device` (SY-5190). The package name, proto package, and C++
  namespace stay `device`, so only import paths change. Mechanical, `review/bot`.
- **Phase 2: Ontology types and roles.** The eight `ResourceType` members, regenerated
  clients, and the builtin role lists.
- **Phases 3 to 8: Schemas and services, one integration each.** NI, LabJack, EtherCAT,
  OPC UA, Modbus, HTTP: the Oracle structs, generated types in four languages, the
  writers, and routes. Each lands dark. NI, OPC UA, EtherCAT, and HTTP landed with an
  `Update` union and `/update` routes, which Phases 8e to 8j delete. OPC UA gains
  `unresolved`, a `key` on each `Read` and `Write`, and the `pin`, `disable_validation`,
  `reset_trust`, and `resolve` actions. These shapes have not shipped, so no migration
  rewrites them.
- **Phases 8a to 8c: Schemas and services.** MQTT, Kafka, Sift, with types and roles.
- **Phase 8d: Create and rename.** For every make, LabJack included, `Create` refuses a
  key that exists. For every make with a `dispatch` route, a batch accepts it and each
  client gets `rename`. EtherCAT and HTTP get both in their phase below.
- **Phases 8e to 8j: Dispatch-only edits, one resource each.** NI chassis, NI device,
  OPC UA server, EtherCAT master, EtherCAT slave, and HTTP server. EtherCAT and HTTP
  have no `dispatch` route yet, so their phases first add one: actions, `Writer.Apply`,
  the action channel, the batch entry, and `rename` in each client. Each phase then
  deletes the `Update` union, the `Update` handler, and the `/update` route, and moves
  every client and the Console to `dispatch`. After 8j, `dispatch` is the only edit
  route.
- **Phase 8k: Edit route guard.** A Core spec fails when an API service registers an
  `update` route for a resource that has a `dispatch` route.
- **Phases 8l to 8n: Schemas and services.** Serial, TCP, UDP, with types and roles. TCP
  and UDP need `net.Endpoint` and `net.BindAddress` first.
- **Phases 9 to 14: Driver, one integration each.** Scanner and tasks on the typed
  client. Phase 9 also adds `common::Sync<D>`. OPC UA adds certificate login, and its
  scan task pins with `pin` and resolves parked `ns=` bindings on connect with
  `resolve`. It also resolves the parked `ns=` node IDs of the server's tasks through
  `/task/dispatch`.
- **Phases 14a to 14c: Core tasks.** MQTT, Kafka, Sift; 14a makes the scan task generic.
- **Phases 14d to 14f: Driver.** The serial, TCP, and UDP tasks move from `Properties`
  to the typed resource. 14d adds a serial scan task that the factory creates at boot
  through `configure_initial_tasks`. Its `list_ports` command returns the
  `driver/serial/list.h` ports in the task status.
- **Phases 15 to 20: Console, one integration each.** Forms, tree items, menus, links,
  and palette commands on the typed client. Each phase removes its make from `make.tsx`;
  Phase 20 deletes the file. Phase 15 first makes `patch.diff` diff a keyed list by key,
  with `patch.Insert`, `patch.Remove`, and `patch.Set` on `<list>/<key>`.
- **Phases 20a to 20c: Console.** MQTT, Kafka, and Sift. Phase 20 waits for them.
- **Phases 20d to 20f: Console.** Serial, TCP, and UDP connect forms and tree items. The
  20d form reads the serial ports from the scan task of Phase 14d. Each phase adds
  `reads` to its resource, and the read task deploy writes it.
- **Phases 20g to 20m: CAN bus.** The schema and service, the TypeScript, Python, and
  C++ clients, the Driver, the Console, and the cut. Phase 23 keeps the CAN rows, and
  the cut moves them.
- **Phase 20n: WebSocket server.** The schema and service, the TypeScript, Python, and
  C++ clients, the Driver, and the Console (RFC 0140 Phase 2). It has no cut.
- **Phase 21: Migration.** §4.8 steps 1 to 3 and the policy rewrite.
- **Phase 22: Task config references.** Typed device keys on every config, with the
  config migrations of §4.8 step 4 computing the same keys. _(Amended by
  [RFC 0120](0120-channel-storage-and-time.md) §4.9: a config holds the typed device
  key, ports, hardware facts, and scales, and no clock: each task writer declares its
  time groups at open. Until RFC 0120 Phase 54 the Console still makes data channels.)_
- **Phase 23: Delete the legacy path.** §4.8 step 5, the legacy service and its property
  checks, `/device/*` routes, `client.devices`, `sy.Device`, `synnax::device::Client`,
  `pluto/src/device`, and the Console's generic device layer.
- **Phase 24: Documentation.** Device pages per integration and the Python and
  TypeScript examples.

Compatibility: a 0.59 Core upgrades through Phase 23 with each device that a cut moves,
and its status, references, and policies, carried forward. A device that no cut can
move, such as one of an unknown make or one with invalid properties, is dropped with a
warning (§4.8 step 5). A client older than Phase 23 gets a not-found on `/device/*` from
a Core at Phase 23; clients and the Core ship in one train.

## 7 What this RFC does not cover

- Device import and export. The typed structs are shaped for a later `@go imex`.
- Integrations that do not exist yet; each follows §4.1.

## 8 Resolved decisions

1. **No generic device table**: Only `key`, `rack`, and `name` mean the same thing for
   every resource; the rest are placeholders for most makes, and every consumer
   dispatches on `make` (§1.1). The trade is real: sixteen ontology types instead of
   one, sixteen client namespaces, and a custom policy migration.
2. **No `device.Base` struct**: `key`, `rack`, and `name` are cheap to repeat, and a
   base would force one `Status` shape on every type. The trade is real: three fields
   are declared sixteen times.
3. **UUID keys, serial as a field**: Natural keys made the scanner's upsert free but put
   hardware identity in the key, which the pre-0.54 key normalization migration shows is
   fragile. The trade is real: one indexed lookup per found device.
4. **One record with two field groups, not two records**: A discovered row plus a
   configuration row would reintroduce the two-table shape of task configs. The trade is
   real: the group boundary is a convention in the write paths, not a table boundary.
5. **`configured` is derived**: It summarized "identifier chosen" and could drift from
   it. Connected resources never had the state.
6. **Chassis and master are resources**: A chassis has no channels and no tasks; a
   master owns the bus order. Folding either into its children left the hierarchy in
   string fields and position uniqueness as a scanner convention.
7. **Position lives on the master**: An ordered list cannot hold two slaves at one
   index. The trade is real: a slave's position needs its master row.
8. **Delete refuses on task references and cascades to children**: The rack guard is the
   precedent, and the integration owns both tables.
9. **Drop, not failure, on a row with no typed home**: A blocked startup over one bad
   device is worse than one lost device with a warning. A quarantine kept rows that no
   code reads. The trade is real: the warning log is the only record of the row.
10. **Per-resource namespaces, no EtherCAT union**: `masters` and `slaves` share almost
    no fields; a union would restore the generic-plus-discriminator shape one level
    down.
11. **Naming by what the thing is**: `opcua.Server`, not `opcua.Device`. The `model`
    constants `HTTP server` and `OPC UA` existed only to fill a generic column.
12. **No generic device store**: A `device.Service[D]` needed 8 hooks, did not fit
    racks, and left the same code in every other resource. The trade is real: sixteen
    hand-written writers until a project deduplicates all resources.
13. **Patch dispatch, not a group `Update` union**: The other dispatch resources write
    through patch actions. A whole-group update loses one of two concurrent edits to
    different fields. The trade is real: the Driver and the Console share one route, so
    no route check keeps a writer to its group.
14. **An absent Kafka `record_key` is the catch-all**: The shipped `""` ("Any key")
    record reads every unclaimed key, and the migration keeps that. The trade is real:
    no read binds only keyless records.
15. **Bus `reads` detaches**: `reads` is a cache of channels to reuse, not a binding.
    The read task config holds the binding, which restricts. With `restrict`, a user
    could not delete a channel that no task reads, and no form edits `reads`. The trade
    is real: a deploy after such a delete makes a new channel with a new key.
16. **Racks at the top of the device tree**: The Console lists the device groups and the
    racks in no group, with no `Devices` root group above them. A resource sits under
    its group, else its chassis or master, else its rack.
17. **A slave stores its rack**: `rack` on an EtherCAT slave is a stored reference and a
    filter, so the Driver lists the slaves of its rack in one query. The trade is real:
    a slave and its master both name the rack, and the scanner keeps them the same.
18. **The connect form sends only what the user changed**: The OPC UA form dispatches
    the fields that differ from the ones it loaded. While security stays on, it changes
    the trust only through a trust action, so a pin that the scanner writes after the
    form loads survives the save. Turning security on starts at `first_use`, and turning
    it off removes the trust (§4.3). The trade is real: a save that changes the endpoint
    keeps the pin of the old server until the user resets the trust.
19. **The task holds the wiring**: Each entry of a task names its port, its channel, and
    its scale, and it is the only link between a port and a channel. The file of the
    task holds the channel by its path, and the file of a device holds no channels (RFC
    0135 §4.3). A resource keeps the channels of its last deployed tasks until RFC 0120
    Phase 54 removes that map. An RTSP camera keeps its channels, in its file too, until
    the same phase gives its read task a channel. The trade is real: a person opens the
    tasks to see what uses a port. This replaces the first form of this decision, where
    the resource held the channel of each hardware value and a deploy reused it.
