Plan review: 2026-12-12, holds; 18 fixes in place (one I/O thread per connection, login
union in its own schema, frame kind of start and poll, cited lines and touches); the
author then renamed the field `start` to `start_request` (decision 10).

# 131 WebSocket integration

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-12
- **Related**: [RFC 0115 - Integrations on ICDs](0115-integrations-on-icds.md),
  [RFC 0081 - Typed devices](0081-typed-devices.md),
  [RFC 0028 - HTTP driver specification](0028-http-driver.md),
  [RFC 0113 - Driver - Core outages](0113-driver-core-outages.md)

## 0 Summary

The Driver reads from and writes to WebSocket servers as a bus integration. A
`websocket.Server` device holds the address, TLS, login, and headers. Read and write
tasks bind ICD messages to channels, as TCP and UDP tasks do, and each WebSocket message
is one datagram. Every bus read entry also gets an optional `start_request` that the
task sends each time the connection opens. A service that waits for a subscribe message,
or a serial or TCP instrument that waits for a start command, then works from the task
form with no script, across reconnects. The work lands in two phases.

## 1 Motivation

- **Streaming servers**: Embedded web servers, test software, and cloud services stream
  JSON or binary messages over WebSocket. Today that data reaches Synnax only through a
  script that relays it.
- **Subscribe, then stream**: Many of them send nothing until the client sends a
  subscribe message, and a new connection starts with no subscriptions.
- **Start commands**: Some serial and TCP instruments also wait for one command after
  the port opens, and the bus tasks can send a query only at a fixed rate.

## 2 Principles

1. **A WebSocket message is a datagram**: A read gives one message and a write sends
   one, as UDP does with datagrams. An ICD with framing splits each message, and one
   with none reads one ICD message per WebSocket message (RFC 0115 §3.0).
2. **The task picks what it sends**: The read entry holds its start request beside
   `poll`. The device holds how the connection opens: address, TLS, login, and headers.
   Since 2026-12-21 the request's bytes are an ICD message that the entry names (RFC
   0115 decisions 17 and 25), and RFC 0115 Phase 35 moves `start_request` there.
3. **One copy of the HTTP pieces**: Login, TLS, headers, and query parameters reuse the
   types that HTTP uses. The login union moves out of `http_server.oracle` into a schema
   of its own, as TLS sits in `tls.oracle`. The Driver code and the Console section that
   apply them move to shared packages, not into a second copy.
4. **No new library**: The Driver's curl 8.23 speaks WebSocket (§3.2). cpp-httplib's
   WebSocket server, already a test-only dependency of the Driver, serves the specs.

## 3 Design

### 3.0 The start request

`bus.ReadEntry` gains `start_request bytes = ""`: the bytes the device must receive once
before it sends, such as `{"op":"subscribe","topic":"temps"}` or a serial `START`
command. The field goes in `schemas/synnax/versions/bus/v0.oracle`, the version file
that owns the shape. Empty means none, the "not applicable" default of
`oracle/AGENTS.md` ("Field optionality"), because an empty request sends nothing.
`bytes?` was rejected: Go holds both as `[]byte`, and path edits refuse an optional list
(`oracle/plugin/go/patch/patch.go:234`). Oracle gains a `bytes` default of `""` in C++,
Python, and TypeScript, and refuses any other.

- **When**: The read task sends the `start_request` of each enabled entry, in task
  order, on its first turn after it starts and after each open of the connection, before
  any poll query or read. `Source::start` resets the count of opens
  (`driver/bus/read_task.cpp:47`), and `Source::read` finds each change through
  `Guard::opens` (`:60`). A restarted task therefore subscribes again on a connection
  that a write task kept open. A write task on the same device can take the first turn
  after a reopen, so its message can go out before the start request.
- **Framing**: A stream ICD frames `start_request` with its framing, as
  `Receiver::create` frames a poll query (`driver/bus/receiver.cpp:161-171`).
- **Frame kind**: On WebSocket, the start request and the poll query of an entry go out
  in the frame kind of the entry's first message: a text frame for JSON or text, a
  binary frame for binary, and a text frame for an entry with no message (decision 9). A
  COBS, SLIP, or sync framing makes the frame binary: the bytes it adds are not UTF-8,
  and a server closes the connection with code 1007 on a text frame that is not UTF-8.
  The Console keeps the messages of one task in one format (`entryFormats`,
  `console/src/platform/icd/Entries.tsx:91-99`).
- **Checks**: An entry with a `start_request` needs `check_send` to pass, as an entry
  with a `poll` does (`driver/bus/factory.h:153-157`). The Core refuses a
  `start_request` on a CAN entry, as it refuses a `poll`
  (`core/pkg/service/can/check.go:60-83`): a CAN frame needs an identifier that the
  bytes do not hold.
- **No reply wait**: The first message that matches the entry's ICD is the reply. A
  device that rejects the request shows as an entry that reads nothing. A reply that is
  not data, such as an acknowledgment, matches no message when the ICD message has a
  match rule, and the reader drops it (`driver/icd/reader.h:151-152`). With no match
  rule it reads as the message, so the docs tell the user to add one.
- **One sender**: One read task holds a device (`ReadClaims`, `driver/bus/holders.h`),
  so two tasks never send the same subscription. A write task sends no `start_request`.

The Console shows `start_request` as **Start request** in `ICD.Entries`, on its own line
above the poll's Query and Rate (`console/src/platform/icd/Entries.tsx:237-242`), with
the placeholder "None". For an entry of JSON or text messages it shows the bytes as text
with escapes, as the framing editor shows a delimiter
(`console/src/feature/icd/editor/Framing.tsx:206-207`). For an entry of binary messages
it shows hex, as `PollFields` shows a query (`console/src/platform/icd/Poll.tsx:32-38`).
CAN hides both. The `pollUnsupported` prop that hides them becomes
`requestsUnsupported`, because it now hides two requests (`Entries.tsx:166, 264`,
`console/src/platform/bus/read.tsx:54`, and `console/src/feature/can`).

### 3.1 The WebSocket server

`schemas/synnax/websocket_server.oracle` defines `websocket.Server` (resource type
`websocket_server`), a connected device under RFC 0081 §4.0, shaped like `tcp.Server`:

```
Server struct {
    key, rack, name, group, status   // as tcp.Server
    transport        tls.Transport = tls      // wss:// over TLS, ws:// in plain text
    address          net.Address              // host; port 443 over TLS, 80 in plain text
    path             http.Path = ""           // empty requests /
    query            http.QueryParam[] = []   // query parameters of the URL
    auth             http_auth.Auth = none    // bearer, basic, API key in a header or query
    headers          http.Header[] = []       // sent on the upgrade request
    max_message_size uint32 = 16777216        // bytes
    reads, writes                    // channel maps, as tcp.Server
}
```

`path`, `query`, and `headers` are the `x/http` types that HTTP requests use
(`schemas/x/http.oracle`), so the Driver adds an API key query parameter to a list, not
to a string it must parse. A subprotocol is a `Sec-WebSocket-Protocol` header in
`headers`; the spike connected to a server that requires `graphql-transport-ws` that
way.

The login union `Auth` moves unchanged from `http_server.oracle` to
`schemas/synnax/http_auth.oracle`, with a version chain of its own
(`schemas/synnax/versions/http_auth/v0.oracle`), as `tls.oracle` holds the TLS types
that four integrations share. `http_server` and `websocket_server` both import it, so
neither integration's schema, Core package, or client depends on the other's, and a new
version of `http_server` never moves the pin of `websocket_server` (`oracle/AGENTS.md`,
"Version files pin every versioned dependency"). Its generated outputs sit at
`http/auth` in each language (`core/pkg/service/http/auth`, `client/ts/src/http/auth`),
as every two-word schema maps to nested folders (`tcp_server` to `tcp/server`). The Go
package imports nothing from `core/pkg/service/http`.

`schemas/synnax/websocket.oracle` defines `ReadConfig` (`device`,
`entries bus.ReadEntry[]`) and `WriteConfig` (`device`, `targets bus.WriteTarget[]`), as
`tcp.oracle` does. Both shapes go in version files
(`schemas/synnax/versions/websocket_server/v0.oracle`,
`schemas/synnax/versions/websocket/v0.oracle`), as TCP's do. `websocket_server` joins
the resource types in `schemas/synnax/versions/resource/v0.oracle` and the status owner
types in `schemas/synnax/status.oracle:109`, as `tcp_server` did.
`core/pkg/service/websocket` owns both stores and the migrations, as
`core/pkg/service/tcp` does, and `core/pkg/api/websocket` owns the routes.

### 3.2 The transport

`driver/websocket` implements `transport::Transport` on curl in connect-only mode
(`CURLOPT_CONNECT_ONLY` set to 2). One I/O thread owns each open connection (decision
7):

- **Open**: Builds the URL from the device, adds the login and headers, sets TLS through
  `driver/curl` (§3.3), and fails on a refused upgrade. A connect timeout bounds the
  open, as `CONNECT_TIMEOUT` bounds a TCP open (`driver/tcp/tcp.h:38-39`). The Driver
  reads the secrets when a task starts, and a reopen uses the values that the last start
  on the server read, so it does not need the Core (RFC 0113). The open starts the I/O
  thread, and the close joins it.
- **Read**: The I/O thread calls `curl_ws_recv` when the socket has data, joins
  fragments, and puts each whole message in a queue with its arrival time. `read` takes
  the next message, or waits for one until the timeout. The queue holds at most
  `max_message_size` bytes and drops its oldest message beyond that, so a connection
  that no read task reads holds a bounded backlog. A message over `max_message_size` is
  drained and dropped, and the connection stays up. Each drop counts in a new
  `Chunk::dropped`, and the receiver turns it into a task warning, as it does for
  `Chunk::errors` (`driver/bus/receiver.cpp:45-56`).
- **Write**: Sends one message per call, under a lock that the I/O thread also takes for
  each curl call: a text frame for a JSON or text ICD message in a framing that adds
  only UTF-8 (§3.0), and a binary frame otherwise. `Transport::write` gains a frame
  kind, which the byte transports ignore. The CAN way, a `bus::Header` that puts a
  message's metadata in its bytes (`driver/bus/sender.h:44-51`), was not used: it fits
  the SocketCAN frame layout, but here it would make up a byte layout, and the
  receiver's start and poll sends do not pass through it.
- **Liveness**: curl's automatic pong waits until a later read returns a data message
  (`lib/ws.c:1664-1696` at `curl-8_23_0`). A server that pings a quiet client and waits
  for the pong then drops it. The transport sets `CURLWS_NOAUTOPONG`, and the I/O thread
  answers each ping. It pings every 10 s and fails the connection when no pong comes
  back within 10 s, and the bus backoff reopens it. The I/O thread keeps this up between
  turns: a bus write task takes a turn only for a command or a due periodic target
  (`driver/bus/write_task.cpp:56-63, 70-76`), and Python's `websockets` server pings
  every 20 s and allows 20 s for the pong by default. A write task alone would otherwise
  lose its connection while idle, and the next command with it.

A spike on the repository's Bazel build (libcurl 8.23.0, BoringSSL) passed each curl
behavior above in plain text and over TLS with a CA from memory. It read 20,000 messages
of 1 KiB in 160 ms to 210 ms on the Mac, at a load of 6 on 16 cores. The spike read on
the task's thread; the I/O thread makes the same curl calls on one thread, and adds one
queue hop per message, which the spike did not measure.

The factory is `bus::Factory` with `datagram = true` (`driver/bus/factory.h`). It
registers in `driver/rack/factories.cpp` with the secret reader, as HTTP does
(`factories.cpp:211-218`), and joins `built_integrations`
(`driver/rack/rack.h:182-198`).

### 3.3 Shared pieces moved out of HTTP

- **`driver/curl`**: The curl global init (`driver/http/processor/processor.cpp:31-38`),
  the TLS options (`processor.cpp:165-180`), and the readers of login and TLS secrets
  (`driver/http/device/device.cpp:107-165`) move here, and HTTP and WebSocket both call
  them. The login reader takes the shared `http_auth.Auth`, so `driver/curl` names no
  HTTP integration type. No Driver integration depends on a sibling integration. Shared
  code lives in `driver/bus`, `driver/transport`, and `driver/codec`, and this follows
  them.
- **`console/src/platform/http`**: The Authentication section of the HTTP connect form
  (`console/src/feature/http/server/Connect.tsx:158-213`) and its helpers (`:40-58`,
  `:90-108`, `:290-309`, `:329-343`) move here, because a feature never imports a
  sibling feature (`console/AGENTS.md`). Headers and query parameters use
  `PlatformForm.KeyValueEditor` (`console/src/platform/form/KeyValueEditor.tsx`), which
  is already shared.

### 3.4 Console

`console/src/feature/websocket` follows `console/src/feature/tcp`. It holds the connect
form (address, path, query, TLS from `platform/tls`, login, headers, maximum message
size), the tree items, the select, the commands, and the link handler. The read and
write forms are `Bus.createRead` and `Bus.createWrite`. The device picker lists
WebSocket in `NETWORK` (`console/src/feature/device/integrations.ts`) with the servers
connected by address. The location reads as the host and hides `ws://` and `wss://`, as
HTTP hides its schemes (`console/src/feature/http/server/Connect.tsx:266`,
`docs/agents/ux/tasks.md`, "Devices"). The integration joins the registries that TCP
joins: `console/src/feature/task`, `console/src/feature/device`,
`console/src/feature/rack/tree.tsx`, `console/src/app/tree/Context.tsx`, and
`console/src/app/link/useDeep.ts`.

### 3.5 Docs

`site/docs/src/docs/reference/hardware/websocket` gets pages to connect a server, and
for the read and write tasks, with a nav in
`site/docs/src/pages/reference/hardware/websocket/_nav.ts`. They follow the bus pages
that #11138 writes for CAN. The read task pages of serial, TCP, and UDP document the
start request in Phase 1.

## 4 Compatibility

`bus.ReadEntry` is in no stable release: `schemas/synnax/bus.oracle` is absent at
`core/v0.62.0` and `console/v0.62.1`. `start_request` joins v0 in place, and nothing
migrates. `websocket` and `websocket_server` start at v0. `http_server` is also in no
stable release, so its v0 changes in place to import `http_auth`, and the stored bytes
of its `auth` do not change. A new resource type and status owner type join their lists
in place, as `tcp_server` did. No stored shape, import, or client API that a stable
release shipped changes.

## 5 Out of scope

- **A login message that waits for a reply**: Home Assistant (`auth`, then `auth_ok`)
  and GraphQL subscriptions (`connection_init`, then an ack) need one. It would live on
  `websocket.Server` and be sent by the transport's open, leaving `start_request`
  unchanged.
- **Listening for clients**: No bus integration listens for connections. TCP and HTTP
  servers are servers that the Driver connects to.
- **The Core's Go driver**: WebSocket tasks run on any Driver, including a standalone
  one, so they live in the C++ Driver.

## 6 Implementation phases

Two PRs. Phase 1 stands alone: serial, TCP, and UDP entries use `start_request` without
WebSocket. Phase 2 branches from Phase 1 and opens against it.

- **Phase 1** (about 170 hand-written lines, estimated): Specs check that the receiver
  sends each `start_request` once after each reopen and after a task restart, before the
  first poll; that a stream ICD frames it; that a datagram transport sends it whole;
  that `check_send` refuses an entry with a `start_request` on a device that cannot
  send; that the Core refuses a `start_request` on a CAN entry; and that the Console
  field saves the bytes as text and as hex.
- **Phase 2** (about 4,200 hand-written lines, estimated, of which about 400 move from
  HTTP):
  - Transport specs run against cpp-httplib's WebSocket server: each spike behavior,
    plus the ping deadline, a write task alone that keeps its connection past the
    server's ping timeout, a dropped message that warns, the frame kind of a start
    request, and a reconnect that sends `start_request` again through the bus.
  - Service specs cover RFC 0081 §4.10: create, dispatch, a rack move, a refused delete,
    and the cascade.
  - Route specs, client specs in TypeScript and Python, and Console browser specs follow
    the TCP ones.
  - The HTTP specs pass unchanged after the move. Windows runs the Driver specs in the
    PR's CI. Pull requests skip the macOS C++ tests (`.github/workflows/ci.yaml:12-17`),
    so a full CI dispatch runs them before the PR queues.

| Phase | Scope                                       | Touches                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                            | Depends on |
| ----- | ------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Send a start request on each bus read entry | `schemas/synnax/versions/bus/v0.oracle`, `schemas/synnax/bus.oracle`, `oracle/analyzer`, `oracle/plugin/cpp`, `oracle/plugin/py`, `oracle/plugin/ts`, `core/pkg/service/bus`, `core/pkg/service/can`, `client/ts/src/bus`, `client/py/synnax/bus`, `client/cpp/bus`, `driver/bus`, `console/src/platform/icd`, `console/src/platform/bus`, `console/src/feature/can`, `site/docs/src/docs/reference/hardware`, `docs/tech/rfc/0115-integrations-on-icds.md`                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                                        | -          |
| 2     | Add WebSocket read and write tasks          | `oracle/plugin/cpp`, `schemas/synnax/http_auth.oracle`, `schemas/synnax/versions/http_auth`, `schemas/synnax/http_server.oracle`, `schemas/synnax/versions/http_server/v0.oracle`, `schemas/synnax/websocket.oracle`, `schemas/synnax/versions/websocket`, `schemas/synnax/websocket_server.oracle`, `schemas/synnax/versions/websocket_server`, `schemas/synnax/resource.oracle`, `schemas/synnax/versions/resource/v0.oracle`, `schemas/synnax/status.oracle`, `core/pkg/service/websocket`, `core/pkg/service/http`, `core/pkg/service/layer.go`, `core/pkg/service/access/rbac`, `core/pkg/service/group`, `core/pkg/service/rack`, `core/pkg/api/websocket`, `core/pkg/api/status`, `core/pkg/api/layer.go`, `core/pkg/transport`, `client/ts/src`, `client/py/synnax`, `client/cpp`, `driver/websocket`, `driver/curl`, `driver/http`, `driver/transport`, `driver/bus`, `driver/rack`, `driver/task`, `console/src/feature/websocket`, `console/src/feature/http`, `console/src/feature/device`, `console/src/feature/task`, `console/src/feature/rack`, `console/src/app`, `console/src/platform/http`, `site/docs/src/docs/reference/hardware/websocket`, `site/docs/src/pages/reference/hardware`, `docs/tech/rfc/0081-typed-devices.md` | 1          |

## 7 Resolved decisions

1. **The start request lives on the read entry** (2026-12-12): A message stored on
   `websocket.Server` and sent on every open was rejected. It could also carry a login
   message, but it would subscribe while no read task runs, and it serves WebSocket
   alone. Redpanda Connect's `open_message` and Vector's `initial_message` both sit on
   the input that reads, and both go out on every connect. graphql-ws, MQTT.js, and the
   Home Assistant client send each subscription again after a reconnect.
2. **A device type of its own**: A WebSocket task on `http.Server` was rejected. That
   device holds HTTP fields (reads, writes, health check, request concurrency) that a
   WebSocket server has no use for, and RFC 0081 §3 (principle 1) gives each kind of
   device its own type. Vector, Redpanda Connect, and Insomnia also keep WebSocket apart
   from HTTP while they reuse its login types, as §3.1 does.
3. **curl, not cpp-httplib's client**: curl already runs in production in the Driver for
   HTTP, and the TLS options, the TLS secrets from memory, and the login reader that
   §3.3 shares are curl code. cpp-httplib is test-only in the Driver, so its client
   would add a second production HTTP stack and a second TLS setup. Its ping interval
   and missed-pong limit are settings of each client (`httplib.h:4702-4703` at v0.63.0),
   so they do not decide it.
4. **An oversized message drops, and the connection stays up**: Redpanda Connect closes
   with code 1009 and reconnects (`internal/impl/io/input_websocket.go:62-63` in
   `redpanda-data/benthos`), which loses the messages behind it. A drop matches RFC 0115
   decision 22: a failure drops only what failed. The spike showed the stream stays in
   step after a drop.
5. **The frame type follows the ICD's format**: Vector's sink and Node-RED pick it from
   the encoder or the payload. A setting on the device was rejected, because the ICD
   already says whether a message is text or binary.
6. **The transport answers pings**: curl's automatic pong was rejected for the reason in
   §3.2. Node-RED's heartbeat and Vector's `ping_interval` also ping on a timer.
7. **One I/O thread owns each connection** (2026-12-12, plan review): The bus tasks
   service a transport only during their turns, and a write task takes a turn only for a
   command (`driver/bus/write_task.cpp:56-63`), so pings would go unanswered on a
   connection that no read task reads. A keeper that services the socket only between
   turns was rejected: it is a second receive path beside `read`. A `Transport::idle`
   call from the write task was rejected: it widens the shared interface and still needs
   the queue, because a curl read cannot skip data frames. Vector services the socket in
   its event loop, and cpp-httplib's client pings from its own thread
   (`httplib.h:23539-23568` at v0.63.0). HTTP's curl processor already runs its own
   thread in the Driver.
8. **The login union gets a schema of its own** (2026-12-12, plan review): An import of
   `http_server.Auth` was rejected. It makes the WebSocket schema, Core package, and
   clients in four languages depend on the HTTP integration, and it ties the version pin
   of `websocket_server` to each new version of `http_server`. `tls.oracle` is the
   pattern for a stored type that several integrations share. `http_server` is in no
   stable release, so the move migrates nothing.
9. **A start request and a poll query take the frame kind of their entry's messages**
   (2026-12-12, plan review): Redpanda Connect needed a setting for this
   (`open_message_type`, binary by default, `input_websocket.go:57-61` in
   `redpanda-data/benthos`), and Vector always sends text. A setting on the entry was
   rejected, as a setting on the device was in decision 5: the messages of the entry
   already say whether the stream is text or binary.
10. **The field is `start_request`, not `start`** (2026-12-12, plan review): In Synnax,
    `start` already names a time bound (`TimeRange.start`, `schemas/x/telem.oracle:44`)
    and the task start command (`auto_start`, `schemas/synnax/task.oracle:210`), so
    `ReadEntry(start=b"...")` reads as a timestamp. `start_request` matches the Console
    label, **Start request**. The name is free to change now; once a stable release
    ships it, a rename migrates stored task configs.
