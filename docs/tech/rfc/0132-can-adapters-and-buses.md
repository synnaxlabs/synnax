# 132 CAN adapters and buses

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-12
- **Related**: [RFC 0115 - Integrations on ICDs](0115-integrations-on-icds.md),
  [RFC 0081 - Typed devices](0081-typed-devices.md),
  [PR #10598 - SY-7448: Run CAN tasks on typed CAN buses](https://github.com/synnaxlabs/synnax/pull/10598)

Plan review: 2026-12-12, revised in place with no ruling needed: the session follows the
EtherCAT engine pattern, health gets one writer and a closed state, a task names a
security access library and never a path, and each phase names its version files and
docs.

## 0 Summary

The Driver reads and sends CAN frames only through Linux SocketCAN. It opens one socket
per task, reports no bus health, and the bus record stores a Linux interface name as its
adapter. This RFC defines the CAN support that we hold as sufficient: Windows and Linux,
the six adapter families that most test labs use, bus health and recovery, J1939 and
NMEA 2000 multi-frame messages, a raw frame trace, and a nightly test of every backend
on a real adapter. Later phases add the protocols of sectors we do not serve yet: UDS
and OBD-II for EV and battery test, J1939 as a node for off-highway machines, CANopen
for industrial and robotics, and XCP and CCP for ECU calibration. It reaches all of that
in 24 phases over five levels. Phase 1 changes the stored bus shape and must land before
0.63.0 freezes it.

### 0.0 Approach

- **Question**: what CAN support serves most Synnax users with broad, reliable, robust,
  and easy hardware access, and in what order to build it.
- **Risks**: a stored shape that 0.63.0 freezes before the backends need it; adapters
  that refuse a second open; vendor licenses; bus faults that stay silent; clock drift;
  and backends that pass only against mocks.
- **Methods**: the code on `origin/main` and the prototype branch; vendor manuals,
  headers, and forums for eight adapter families; the Linux kernel CAN drivers; the live
  docs of CANalyzer, PCAN-View, CanKing, Vehicle Spy, SavvyCAN, and the CANedge; the
  J1939, ISO-TP, and XCP standards and their open-source stacks; and the sales, support,
  and meeting records of our users.
- **Criteria**: no lost frames at 1 Mbit/s with 8-byte frames, a status change within 1
  s of a fault, recovery with no redeploy, hardware time where the adapter has a clock,
  and no command-line step on Windows.

## 1 Motivation

### 1.0 Where CAN stands

- **Linux only**: `can::socketcan::open` is the one backend, and
  `//driver/can:socketcan` links only on Linux (`driver/can/BUILD.bazel:76-91` at
  `11c7a1ef638`, `driver/rack/BUILD.bazel:102-108`). Phase 2 makes it the
  `can::socketcan::Backend` port backend (§4.2). A Windows or macOS Driver refuses a CAN
  task as a type no integration runs (`driver/rack/factories.h:75-77`).
- **A Linux-shaped record**: `can_bus.interface` is "the name of the network interface
  ... such as can0", and `Backend` has one value, `socketcan`
  (`schemas/synnax/can_bus.oracle:26-32`, `125-132` at `11c7a1ef638`). Phase 1 moves
  `interface` into the `adapter` union (§4.0).
- **No bus health**: the CAN factory sets `connectionless = true`, so the Driver writes
  no bus status (`driver/can/factory.cpp:81` at `11c7a1ef638`,
  `driver/bus/factory.h:125-133` at `11c7a1ef638`). Bus-off and a missing interface show
  only as a task warning that retries.
- **One socket per task**: "Each task opens a socket of its own"
  (`driver/can/can.h:48-50` at `11c7a1ef638`). Phase 2 shares one session per bus
  (§4.1).
- **Single frames only**: the ICD check caps a CAN message at 8 bytes, or 64 with CAN FD
  (`core/pkg/service/icd/check.go:32-33`), and DBC import marks any message over 8 bytes
  as CAN FD (`core/pkg/service/icd/dbc.go:612`). A multi-frame J1939 message cannot be
  read.
- **Wrong advice**: on a Windows Driver the Console says "Enable CAN in the Driver
  config", which cannot work (`console/src/platform/rack/racks.ts:79-85` at
  `11c7a1ef638`). Phase 1 replaces it with the platform each integration runs on.

### 1.1 What users ask for

Ten outside organizations mention CAN in our sales and support records. Nine are space
or aerospace engine test, so the evidence comes from one segment. The strongest asks
come from hosts that run LabVIEW, likely on Windows (inferred), or from NI CAN hardware.
One paying customer needs J1939 devices. Five want raw CAN messages with layouts they
define, which the ICD model covers. No one named an adapter vendor, CAN FD, ISO-TP, UDS,
or XCP.

### 1.2 What the market uses

No survey gives market shares. Developer activity is the best proxy: python-can issues
name PCAN 116 times, Vector 94, Ixxat 55, and Kvaser 35. MathWorks and Qt ship the same
set: PEAK, Kvaser, Vector, NI-XNET, and SocketCAN. Low-cost candleLight (`gs_usb`)
adapters are common: the `gs-usb` package has 124k PyPI downloads per month, against
26.5k for Kvaser's `canlib`.

### 1.3 Sectors we do not serve yet

Each CAN-heavy sector reads data through a protocol on top of frames:

| Sector                      | Protocol                       | What it needs from the Driver       |
| --------------------------- | ------------------------------ | ----------------------------------- |
| EV powertrain, battery, BMS | UDS on ISO-TP, XCP             | requests, replies, and ECU setup    |
| Combustion vehicles         | OBD-II on ISO-TP               | requests and replies                |
| Off-highway, trucks         | J1939                          | multi-frame messages, address claim |
| Marine                      | NMEA 2000                      | fast packet messages                |
| Industrial, robotics        | CANopen                        | node start, SDO reads and writes    |
| Motorsport                  | XCP and CCP                    | DAQ list setup from an A2L file     |
| Aerospace                   | plain frames, ARINC 825, J1939 | the ICD model as it is              |

EV state of charge is "not available via OBD2", so tools read it by UDS (CSS
Electronics). The CiA 401 and 402 profiles cover most industrial I/O and drives. XCP "is
typically disabled once ... a vehicle finishes the development process", so it is a test
and development protocol, which is our market.

## 2 Vocabulary

- **Bus**: the Synnax record (`can_bus`) that a rack's Driver opens.
- **Adapter**: the hardware that connects a host to a CAN bus, such as a Kvaser Leaf.
- **Interface**: one CAN connector of an adapter, as the OS or vendor library names it:
  `can0` on Linux, `CAN1` in NI MAX, channel 2 of a Kvaser.
- **Backend**: the library through which the Driver reaches an interface.
- **Session**: the Driver's one open of a bus, which every task on the bus shares.
- **Transport**: how one message crosses the bus: one frame, or many frames joined by a
  protocol such as ISO-TP.
- **ECU**: an electronic control unit, the controller that a protocol talks to.

## 3 Principles

1. **The bus stores a stable identity**: each backend stores the vendor's stable
   identity of its interface, never a handle that follows plug order (`stored-data.md`
   10.3, 10.4). SocketCAN is the one exception: the kernel names a USB interface in
   probe order (`can0`, `can1`), so a host with two USB adapters names them with a udev
   rule, as Linux CAN setups do. A later field on the `socketcan` variant can add a USB
   serial number.
2. **One open per bus**: the Driver opens a bus once and hands frames to each task, as
   the EtherCAT `engine::Engine` shares one network among its tasks and starts with the
   first and stops with the last (`driver/ethercat/engine/engine.h:86-89`), with an
   `engine::Pool` that keys each engine (`driver/ethercat/engine/pool.h:39`).
   `transport::Connection` does not fit: its tasks take turns
   (`driver/transport/connection.h:52-57`), but every CAN task must see each frame that
   matches it.
3. **Health lives in the bus status**: never in health channels
   (`docs/agents/domain-model.md:31-32`).
4. **The Driver owns recovery and time**: every backend restarts after bus-off and
   aligns clocks the same way, because vendor defaults differ (§4.4, §4.5).
5. **A backend ships with its adapter test**: it is visible only after its tasks pass on
   a real adapter (RFC 0115 decision 16), and a nightly test keeps it passing.
6. **Vendor libraries load at run time**: from the vendor's own install, as NI-DAQmx
   loads (`driver/ni/daqmx/prod.cpp:20-31`, `x/cpp/lib/lib.h`). Synnax ships none. Each
   loads on first use through `x::lib::Lazy`, as LabJack LJM does
   (`driver/labjack/ljm/api.h:31`), so a vendor driver installed after the Driver starts
   works with no restart.
7. **Transports move bytes and the ICD parses**: reassembly and ISO-TP are transport;
   the ICD declares which transport a message uses and holds each request with the
   messages that answer it, and the task picks which requests it sends
   (`docs/agents/domain-model.md:15-30`).
8. **The Driver never sends unasked**: a bus sends only what a task asks for. Address
   claim, node start, and ECU setup are opt-in, because each can disturb a live machine.

## 4 Design

### 4.0 The bus record

`backend` and `interface` become one union, so each backend stores its own identity:

```
Bus {
    key, rack, name, bitrate, fd, listen_only, reads, writes, status  // unchanged
    adapter Adapter                          // replaces backend and interface
}

Adapter union on backend {
    socketcan { interface string }   // Phase 1
    kvaser    { ean string, serial uint64, interface uint8 }
    gs_usb    { serial string, interface uint8 }
    pcan      { guid string, interface uint8 }
    nixnet    { interface string }   // the NI MAX name, such as CAN1
    vector    { hardware_type uint32, serial uint32, interface uint8 }
    ixxat     { hardware_id string, interface uint8 }
    slcan     { port string }
}
```

Phase 1 ships only `socketcan`. Each other variant lands with its backend, which settles
its fields, and a new variant needs no migration. PCAN handles (`PCAN_USBBUS1` to `16`)
follow plug order, so the record stores the device GUID that PCAN-Basic 4.10 added. CAN
is not in `core/v0.62.0`, so Phase 1 changes the shape in place: it edits the unshipped
`schemas/synnax/versions/can_bus/v0.oracle`, which owns the stored shape
(`oracle/AGENTS.md`, "Change workflow"). The `v63_can_typed_buses` cutover writes
`socketcan { interface }` from the legacy `port`
(`core/pkg/service/can/cutover.go:145-151`). After 0.63.0 ships, the same change would
need a migration.

### 4.1 One session per bus

```
read task A ──┐                           ┌─► frames matching A's filters
read task B ──┼─► Session (bus key) ──────┼─► frames matching B's filters
write task C ─┘      │  one open           └─ sends from C, in order
                     ▼
                Backend port ──► adapter interface
```

The Driver keeps one session per bus key, in `driver/can`, as `driver/ethercat/engine`
keeps one engine per network. The first task opens it and the last closes it. One
receive loop reads each batch and gives each frame to every task whose filters match.
Each task reads from a bounded queue of its own, so the receive loop never waits on a
task. A slow task loses only its own frames, and its task status warns of the loss.
Sends go through one queue in order. A port also reads the frames that it sends, so a
read task records the frames of a write task on its bus. A backend turns this on in its
adapter, or adds the frame itself when the adapter cannot. candleLight firmware returns
a frame when the controller takes it, before another node acknowledges it. So on a
gs_usb adapter, a returned frame does not prove that it was sent. The session owns the
bus state, the counters, recovery, and the clock alignment, so it is the one writer of
the bus status.

Each session claims its adapter interface while it is open, as `serial::Ports` claims a
port for one device (`driver/serial/ports.h:28-39`). A task on a second bus that names
the same interface fails with an error that names the bus that holds it. PCAN-Basic
allows one open per channel: a second open fails with "channel occupied" (PEAK forum,
t=2988 and t=6607). gs_usb and slcan allow one USB claim or one serial port. The session
sets the union of its tasks' filters on its port. CANlib shows a handle the frames of
other handles only, so the Kvaser port opens the interface three times: one handle
reads, one sends, and one takes the CANlib callback at each change of the state of the
controller, because a Kvaser adapter can leave the bus and come back between two
requests for its state (§4.4).

### 4.2 Backends

```cpp
struct Backend {
    Listing list();                                  // interfaces, and failures
    std::pair<std::unique_ptr<Port>, Error> open(const Bus &bus);
};
struct Port {
    Error read(Batch &out, TimeSpan deadline);       // frames, state changes, errors
    Error write(const Frame &frame);
    void close();
};
```

`Backend` and `Port` take the shape of the EtherCAT `master::Manager`, which finds and
creates masters, and `master::Master`, which SOEM and IgH each implement
(`driver/ethercat/master/master.h:144-145`, `254-255`). A `Frame` holds the identifier,
the extended, FD, bitrate switch, and remote flags, up to 64 bytes, a time, and the
clock it came from. It no longer holds the SocketCAN byte layout
(`driver/can/frame.h:56-69` at `11c7a1ef638`). Each vendor backend loads its library
through `x::lib::Lazy` over `x::lib::Shared` (principle 6), from one file per platform
that Bazel `select()` picks. A missing library gives `driver::errors::missing_lib` with
the vendor's download URL. The prototype branch
`sy-4971-add-a-shared-codec-and-serial-tcp-udp-and-can-integrations` holds a first
version of each backend, tested only against mock libraries. Each phase rebuilds its
backend from that branch and tests it on a real adapter.

| Backend       | OS               | Library          | Identity              | CAN FD  | Sharing         |
| ------------- | ---------------- | ---------------- | --------------------- | ------- | --------------- |
| SocketCAN     | Linux, NI LRT    | kernel           | interface name        | yes     | many sockets    |
| Kvaser CANlib | Windows          | `canlib32.dll`   | EAN, serial, channel  | yes     | one init access |
| gs_usb        | Windows, macOS   | WinUSB (Windows) | USB serial, channel   | adapter | one USB claim   |
| PCAN-Basic    | Windows          | `PCANBasic.dll`  | device GUID, channel  | yes     | one open        |
| NI-XNET       | Windows, NI LRT  | `nixnet.dll`     | NI MAX interface name | yes     | many sessions   |
| Vector XL     | Windows (64-bit) | `vxlapi64.dll`   | serial, channel       | yes     | one init access |
| Ixxat VCI     | Windows          | VCI 4            | hardware ID, channel  | yes     | one bus owner   |
| slcan         | all              | serial port      | port path             | no      | one serial port |

WinUSB is part of Windows, and candleLight firmware asks Windows to load it, so the
gs_usb backend needs no library and no install. The USB calls sit behind one interface
(`driver/can/gs_usb/usb.h`), so Phase 23 picks the USB library for macOS and adds only a
macOS version of it.

On Linux, Kvaser, PEAK, and gs_usb adapters already work through SocketCAN with mainline
kernel drivers, so a vendor backend there would add nothing. An Ixxat USB driver is
still under review upstream.

### 4.3 Bus health and status

The session writes the bus status when its state changes, and at most once per second
while its counters change. The per-task report of `driver/bus`, which writes a device
status from each task's connection (`driver/bus/factory.h:125-133` at `11c7a1ef638`),
stays off for CAN, so the bus status has one writer.

| State           | Variant  | Message           | Description gives                                     |
| --------------- | -------- | ----------------- | ----------------------------------------------------- |
| Error active    | success  | Connected         | the interface and the clock source                    |
| Error warning   | warning  | Bus errors        | what to check                                         |
| Error passive   | warning  | Error passive     | the likely causes                                     |
| Bus off         | error    | Bus off           | what to check, and who restarts the controller        |
| Adapter missing | warning  | Adapter not found | the stored identity, and the interfaces from Phase 4  |
| Closed          | warning  | Adapter not ready | why the adapter does not open, such as a down link    |
| Closed          | disabled | Bus not connected | that the Driver opens the bus while a task on it runs |

The counters go only in the details, because the Console tells statuses apart by their
text (`lyra/src/status/core/Aggregator.tsx`, `console/src/app/analytics/status.ts`).

Some kernel drivers change the state only when an error occurs, such as `kvaser_usb` for
a Leaf v3 (Linux 6.18). On SocketCAN, a warning or passive state is therefore over once
256 frames pass with no new bus error, when the kernel driver counts bus errors and
gives no error counters. A driver that gives the counters keeps the state itself.

An adapter that is missing is a warning while the session retries, as a serial or TCP
device that the Driver cannot reach is (`driver/serial/factory.cpp:75-83`).
`StatusDetails` keeps `connected`, which the Console reads on every kind of device
(`console/src/platform/device/integration.ts:58`) and which is false while the
controller is bus-off. It gains the state, `tx_errors`, `rx_errors`, `error_frames`,
`dropped` (frames the host lost), and `overruns` (frames the adapter lost). `tx_errors`
and `rx_errors` are unset when the adapter does not report them, as a Leaf v3 does not.
It gains `bus_load` only where the adapter reports it, as Kvaser does. These are the
fields that CANalyzer, PCAN-View, CanKing, and Vehicle Spy show.

### 4.4 Faults and recovery

- **Bus-off**: the session restarts the controller after 100 ms, doubling to 5 s until
  it stays on the bus for 5 s. SocketCAN `restart-ms` and PCAN auto-reset are off by
  default, and NI-XNET waits for a restart. On SocketCAN the restart takes the interface
  down and up, only while the kernel says that the controller is bus-off. The restart of
  the CAN netlink API (`ip link set type can restart`) is not enough: `gs_usb` refuses
  it, and `kvaser_usb` leaves a Leaf v3 stopped after it (Linux 6.18, on the station).
  Each other socket on the interface gets one `ENETDOWN`, and the frames that wait to be
  sent are lost. When the adapter does not start again, the next restart brings the
  interface up. The restart needs `CAP_NET_ADMIN`, which the Driver service does not
  have (`driver/daemon/daemon_linux.cpp:60`), so the capability is the switch; without
  it, the status gives the `ip link` command. A Kvaser adapter ends a bus-off by itself,
  about 17 ms later on a Leaf v3 (the station), and CANlib has no setting that stops it:
  no `canIOCTL_` code in `canlib.h` does, and the Linux driver keeps a controller off
  only by stopping it after the event (`kvaser_usb_hydra.c`, `CMD_STOP_CHIP_REQ`). So
  the port takes its handles off the bus when it reads a bus-off, up to 20 ms after the
  event, and keeps them off until the restart. On CANlib the controller starts again
  only after every handle goes off the bus, so a restart takes all three handles of the
  port off. It fails while another program is on the interface, and the status says so;
  the controller then ends each bus-off by itself. On gs_usb the restart resets the
  controller, sets its bit timing again, and starts it. Some candleLight versions also
  recover by themselves, and others never do.
- **State on gs_usb**: the adapter sends an error frame when the state changes, and can
  lose that frame on a full bus. The backend therefore also asks for the state each
  second, on firmware that answers. Other firmware gives only the error frames.
- **Unplug**: the port reports the adapter missing, and the session reopens with
  backoff. Tasks keep their configuration and resume without a redeploy, as the
  SocketCAN reopen on `ENODEV` already does (`driver/can/socketcan_linux.cpp:158-160` at
  `11c7a1ef638`).
- **Loss**: the session counts host drops (`SO_RXQ_OVFL` and vendor queue overruns) and
  adapter overruns (`CAN_ERR_CRTL_RX_OVERFLOW` and vendor counters) apart. CANlib flags
  a loss with no count, so each flagged message adds 1. A full receive queue sets both
  overrun flags of CANlib, and counts as a host drop. The gs_usb overflow flag has no
  count either, and older candleLight firmware loses frames with no flag at all.
- **Full send queue**: a write waits and retries within its deadline. A SocketCAN
  interface queues 10 frames by default, and `write` fails with `ENOBUFS` when full.

### 4.5 Timestamps

A frame takes its adapter's hardware time when the adapter has a clock, and host receive
time otherwise. The session maps hardware time to host time with an offset and a drift
rate, estimated from pairs of hardware and host times and slewed, never stepped. The
estimate starts again when a clock jumps, when frames stay more than 100 ms late for a
second, and when the first frame after 1 s of silence is that late. So a clock that
stops or runs at a wrong rate stays near the host, and never gives a time more than 100
ms ahead of it or 10 s behind it. Adapters differ widely: on the station, the clock of
the CANable 2 runs about 2,260 ppm fast and wanders by 100 ppm in 10 s, and that of the
Kvaser Leaf v3 is 21 ppm off. Linux drivers anchor hardware time differently (`gs_usb`
to wall time at open, `kvaser_usb` to raw ticks), and none corrects drift continuously.
The clock of a gs_usb adapter counts microseconds in 32 bits, so it wraps every 71.6
minutes, and the backend extends it. The status description names the clock source.

### 4.6 Finding adapters

The connect form asks the rack's Driver for the interfaces each backend finds, through a
command to a CAN scan task that Phase 4 adds, as the OPC UA browser does with
`BROWSE_COMMAND_TYPE` (`console/src/feature/opcua/device/scan.ts:130`). The CAN
integration has no scan task today. The form lists each interface with its backend,
adapter name, and serial number. Picking one fills the adapter. A user can still type a
SocketCAN interface name. A host can have several backends, so a backend that fails to
list its interfaces is reported beside the interfaces of the others, and never hides
them. The Driver never creates a bus on its own, because a bus opened at the wrong
bitrate puts error frames on a live bus. The Console says that CAN needs a Driver on
Linux or Windows, the platforms that have a backend.

### 4.7 Linux interface setup

When the Driver has `CAP_NET_ADMIN`, the SocketCAN backend sets up the interface of a
bus at the open: the bitrate, CAN FD, and listen-only mode through rtnetlink. Without
the capability, `check` reports the mismatch with its `ip link` text, as before.

The Driver changes an interface only when nobody set it up since it appeared (it is down
and has no bitrate), or when it still is as this Driver left it. An interface that
anyone else set up, changed, or took down keeps the text of `check` until it appears
again, also when its settings come back. So the Driver leaves the interface of an
administrator alone, and a user can still correct a wrong bitrate in the Console without
root. The backend keeps how it left each interface in memory, so after a Driver restart,
an interface that is up counts as set up by someone else until it appears again.
systemd-networkd follows the same idea: it brings a link up when it configures it, and
leaves it down when an administrator takes it down later (`ActivationPolicy=up`).

The interface comes up only after the kernel gives back each setting. One message with
the settings and `IFF_UP` is not safe: Linux 6.18.0 reports no error for a mode that the
adapter does not support, so a listen-only bus would acknowledge frames. The Driver does
not set `restart-ms`, because the session restarts the controller (§4.4).

### 4.8 Multi-frame messages

The ICD's CAN identifier gains a `transport` union:

```
Transport union on type {
    frame       { }                                 // one frame, as today
    j1939       { }                                 // J1939-21 TP: BAM and RTS/CTS
    fast_packet { }                                 // NMEA 2000 fast packet
    iso_tp      { address uint8? }                  // ISO 15765-2, Phase 16
}
```

Phase 9 ships `frame`, `j1939`, and `fast_packet`. Phase 16 adds `iso_tp`. A request is
an ICD message of its own, so its identifier is the CAN identifier of that message
(decision 15). A new variant adds to the union and needs no migration.

| Transport     | Longest payload | The session                                          |
| ------------- | --------------- | ---------------------------------------------------- |
| `frame`       | 8 or 64 bytes   | matches one frame, as today                          |
| `j1939`       | 1,785 bytes     | joins TP.BAM and RTS/CTS transfers, only listening   |
| `fast_packet` | 223 bytes       | joins frames by sequence and frame counters          |
| `iso_tp`      | 4,095 bytes     | sends flow control for a reply that a task asked for |

The session joins J1939 transfers per source, destination, and parameter group, with the
J1939-21 timeouts. It follows a transfer between two other ECUs, which a test stand that
only listens needs. The Linux `CAN_J1939` socket cannot: it drops a transfer that it is
not part of, and it runs only on Linux. AgIsoStack++ (MIT) is the reference. Nothing on
the wire marks an NMEA 2000 group as fast packet, so the ICD must say it. Two thirds of
the 654 groups in the canboat database use it.

DBC import sets `j1939` for a long group in a J1939 file
(`core/pkg/service/icd/dbc.go:281`), where it used to mark the group as CAN FD. It sets
`fast_packet` for a message whose `TransportProtocolType` attribute is `NMEATP`, the one
marker of a fast packet in a DBC file that we found, which CSS Electronics defines. A
long group in an NMEA 2000 file with no marker gets `j1939`, and a user changes it in
the ICD editor. The joined payload goes to the ICD reader as one message, so field
decoding does not change. A group can be shorter than its ICD length: active faults
(DM1) has 8 bytes with one fault and 10 with two. A field past the end takes its
default. With no default, the task skips the channels on its index, and the warning says
to set one.

The CAN identifier shipped in v0.62.0, so a migration sets `frame` on each stored
identifier. A long J1939 group that v0.62.0 imported is stored as CAN FD, and stays so:
the import stored a group on a real CAN FD bus in the same way, and a wrong guess would
break a write task. A user imports the DBC file again, or changes the transport in the
ICD editor. A J1939 transfer does not carry the priority of its message, so a `j1939`
message matches at any priority.

The receive loop joins frames after it aligns their times and before it fills the queues
of the tasks, so a full queue never breaks a transfer. The joiner treats the frames that
the Driver sends as any other frame. A joined message takes the time of its last frame,
after the clock alignment, because the samples of a task must stay in time order. It
does not take the time of its first frame: at 50 ms between frames, a broadcast of 1,785
bytes takes 13 s, and other messages arrive in that time.

A lost frame, an abort, a new start, and a wait of 750 ms for a broadcast or a fast
packet, or of 1,250 ms for a connection, each lose the open message. The receiver of a
connection can ask for a lost frame again, so the joiner places the frames of a
connection by their numbers. Only the tasks that read the lost message warn. The port
reads the J1939 transport groups (`0xEC00` and `0xEB00`) only while a task reads a
`j1939` message. A session holds at most 1,024 open transfers, about 2 MB, and opens one
only for a message that a task reads. At the limit it loses the transfer that waited
longest for a frame.

### 4.9 Raw frames and the trace

A CAN read task can capture every frame on its bus to three channels: an index, the
identifier with its flags, and the payload as `bytes` (`x/go/telem` `BytesT`). With data
saving off, this feeds a live trace. With it on, it records the bus for decoding later
against a new ICD. The Console trace shows frames scrolling or one line per identifier,
decoded with the bus's ICDs where a message matches. CANalyzer, CanKing, Vehicle Spy,
and SavvyCAN each have both views.

### 4.10 Requests and replies

A CAN request is an ICD message with its own identifier that names the messages that
answer it (RFC 0115 decision 17). A read entry lists the requests it sends, each with a
rate, and may name a start request. The read task sends each request through the session
at its rate, waits for a message that the request names, and decodes it with the ICD. A
request message may state the device's reply time; with none, the task waits 100 ms. The
wait ends when the session has joined the whole reply, so a request whose reply comes by
ISO-TP or a J1939 transfer states a reply time that covers the transfer (§4.8). A reply
that comes after the wait still decodes by its identifier.

Phase 15 sends requests of one frame:

- **Core**: `checker.read` (`core/pkg/service/can/check.go`) refuses on save a request
  or a start request on a listen-only bus, a CAN FD request on a bus with no CAN FD, a
  request of a J1939 or NMEA 2000 transport, a CAN ID past its width, and a payload
  longer than its frame. Write targets get the same frame checks. The check at start
  refuses a request message with no CAN identifier.
- **Driver**: `can::Requester` (`driver/can/requester.h`) keeps one `bus::Poller` per
  entry, so a device that does not answer holds back only its own entry. Each send
  encodes the message again with `icd::Request`, and `can::fill` puts it in the frame
  that `can::carrier` makes from its CAN identifier. A frame with the CAN ID of the
  request never ends the wait, since the session gives a task each frame that it sends.
  A start request goes out each time the task starts and each time the bus comes back.
- **Console**: a request is typed as the can-utils `cansend` tool writes a frame, such
  as `7DF#02 01 0D`, so a typed request makes a message with its CAN ID.

- **ISO-TP**: for an `iso_tp` message, the session sends the request in ISO-TP frames,
  sends flow control after the reply's first frame, and joins the consecutive frames. It
  runs in user space, as J1939 does: the kernel `CAN_ISOTP` socket is Linux only.
  isotp-c (MIT) is the reference.
- **UDS**: a request of `22 F4 0D` reads data identifier `0xF40D`, and names its
  positive reply and the negative reply. The session waits through "response pending"
  replies and names the negative response code of a refusal in the task status. The
  reply decodes with an ICD that multiplexes on the identifier bytes, as CSS Electronics
  decodes UDS with a DBC. A write target sends `2E`, the identifier, and the value, and
  waits for the positive reply.
- **OBD-II**: a request of mode `01` and a PID to `0x7DF`, with replies on `0x7E8`. It
  needs no code beyond ISO-TP. The docs ship an OBD-II ICD with each request and its
  reply.

### 4.11 J1939 as a node

A bus may join a J1939 network as a node: `can.Bus` gains an optional
`j1939 { name uint64, address uint8 }`. At open, the session claims the address with the
J1939-81 address claim, defends it, and reports a lost claim in the bus status. With an
address, the session answers RTS with CTS for transfers sent to it, sends long messages
by BAM or RTS/CTS, and a read entry can send a request (PGN 59904) for a group that a
device sends only on request. A claim on a live machine can push another ECU off its
address, so the field is off by default (principle 8).

### 4.12 CANopen

- **EDS import**: `ImportFormat` gains `eds`. An EDS or DCF file becomes one ICD for the
  device type: its PDO messages from the PDO mappings, its heartbeat and emergency
  messages, and an SDO message for each object a user picks.
- **SDO**: `Transport` gains `sdo { index uint16, subindex uint8 }`. A read entry polls
  the object by SDO upload, expedited or segmented. A write target sets it by SDO
  download.
- **Node start**: a read task names its CANopen nodes. A node that the task also marks
  to start is opt-in (principle 8), since another master may already run the network. At
  task start, the session writes each such node's PDO mapping by SDO, then sends NMT
  start. A heartbeat that stops sets the task status to a warning that names the node.
- **SYNC**: a write target with a period sends SYNC, with no new code.

The node ID changes with the unit, and a CAN bus is a shared connection, so the task
entry that stands for the node holds it (`docs/agents/domain-model.md:15-30`). So the
ICD stores PDO and SDO identifiers relative to the node ID, and the task names the node
ID. We build a small master: the matching parts of python-canopen (MIT) are about 2,000
lines, while Lely CANopen is 140,623 lines with its own I/O loop. The EtherCAT CoE code
already holds the CiA 301 SDO abort codes (`driver/ethercat/errors/sdo.cpp`) and the SDO
read errors (`driver/ethercat/coe/coe.h`). CoE is CANopen over EtherCAT, so Phase 18
moves those parts to `driver/canopen`, which both `driver/ethercat` and the CAN master
import, instead of a second copy.

### 4.13 XCP and CCP

XCP reads values from inside an ECU by memory address. An A2L file describes those
values: names, addresses, data types, conversions, and the settings of the link.

- **The A2L record**: an A2L file is a copy of another system's data, so it gets its own
  record and table (`a2l`), as an OPC UA node index does
  (`docs/agents/domain-model.md:38`). It does not fit in an ICD. XCP chooses the frame
  layout when a task starts, from the values the task reads, and A2L conversions include
  formulas and tables that ICD fields cannot hold.
- **Reads**: an XCP read task names an A2L record, the values, and a rate for each. At
  task start, the Driver connects, allocates DAQ lists, writes their entries, and starts
  them. It builds the decode layout in memory from that allocation and stores none of
  it. ECU timestamps align to the host clock as in §4.5.
- **Writes**: an XCP write task sets a calibration value at its address, checked against
  the A2L limits.
- **CCP**: the older CAN-only protocol on the same A2L model, for ECUs without XCP.

XCP runs through the CAN session like any task, in `driver/xcp`. No mature open-source
XCP master in C or C++ exists; pyxcp (LGPL) is the reference for the setup sequence.

### 4.14 Security access

UDS security access and XCP resource unlock compute a key from the ECU's seed with the
ECU maker's library. The Driver's own config on its host lists the libraries that it may
load, and a task names one of them; a task never names a path. A task config comes from
the Core, so a path in it would let anyone who can edit a task load code on the Driver
host. File secrets already split this way: a task names one, and its file stays in the
host's secrets folder (`driver/secret/secret.h:24-27`). The Driver loads the library at
run time (principle 6). Synnax never ships one.

### 4.15 Tests

Each backend passes a shared contract suite on a loopback model in CI, as both EtherCAT
masters pass `driver/ethercat/master/contract.h`, and on a real adapter in the nightly
hardware suite (`integration/tests/hitl`). The station already holds a Kvaser Leaf v3
and a CANable 2 with candleLight firmware on one bus. Phase 6 tests the Kvaser and
gs_usb backends against each other in both directions, plus bus-off from a wrong
bitrate. Both adapters must send for that, because a node that only listens at the wrong
bitrate goes error passive and never bus-off. The CANable refuses CAN FD, so CAN FD
between two adapters waits for another CAN FD adapter. Until then, two ports on one
virtual interface of the Kvaser driver test CAN FD through the real CANlib, on a host
that has that driver. Each later backend adds its adapter to that bus. The bar for each
backend: no lost frames at 1 Mbit/s with 8-byte frames (9,009 frames/s) for 60 s where
the adapter is rated for it, and a status change within 1 s of bus-off. Each protocol
phase tests against an open-source peer on the station's second adapter: the iso14229
server for UDS, and CANopenNode for CANopen.

## 5 Implementation phases

The 24 phases fall into five levels, one PR each. Level 3 serves the users we have, and
Level 4 opens the sectors we do not serve yet.

- **Level 1, before 0.63**: Phase 1. The stored shape, and Console text that names the
  Drivers that can reach CAN.
- **Level 2, Windows and robust**: Phases 2 to 8. The session, health, recovery, time,
  adapter lists, the Kvaser, gs_usb, PCAN, and NI-XNET backends, and the nightly test.
- **Level 3, broad**: Phases 9 to 14. J1939 and NMEA 2000, Linux setup, Vector, Ixxat,
  NI-XNET on cRIO, raw capture, and the trace.
- **Level 4, sectors**: Phases 15 to 22. Polls, UDS and OBD-II over ISO-TP, J1939 as a
  node, CANopen, XCP, CCP, and security access.
- **Level 5, beyond**: Phases 23 and 24. macOS through gs_usb, and slcan adapters.

A phase holds more than one piece only when the pieces ship one change for users: the
bus shape with the Console text that must also land before 0.63, the backend port with
the session that uses it, the clock with the status that names it, each nightly test
with the backend it first proves, the trace with its capture, ISO-TP with UDS, EDS
import with the CANopen master, and XCP writes with XCP reads.

Each phase that changes what users see also updates the CAN pages of the docs site in
the same PR. Open PR #11138 adds those pages and shows the `interface` and `backend`
fields that Phase 1 replaces, so the PR that merges second updates them. The adapter
picker of Phase 4 and the trace of Phase 14 are new Console views, so each starts with a
references note and a live option (the `ux-work` skill) before the build.

| Phase | Scope                                                  | Touches                                                                                                                                                                                                                                                                                                                | Depends on |
| ----- | ------------------------------------------------------ | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Store the CAN bus adapter as a backend union           | `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `core/pkg/service/can`, `client/ts/src/can`, `client/py/synnax/can`, `client/py/examples`, `client/cpp/can`, `console/src/feature/can`, `console/src/platform/rack`, `driver/can`, `integration/tests/driver`                                      | -          |
| 2     | Share one session per CAN bus over a backend port      | `driver/can`                                                                                                                                                                                                                                                                                                           | 1          |
| 3     | Report CAN bus health and align adapter clocks         | `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `driver/can`, `console/src/feature/can`, `site/docs`                                                                                                                                                                                               | 2          |
| 4     | List the CAN interfaces that a Driver finds            | `driver/can`, `driver/rack`, `client/ts/src/can`, `console/src/feature/can`, `site/docs`                                                                                                                                                                                                                               | 2          |
| 5     | Add the Kvaser CANlib backend on Windows               | `driver/can`, `driver/rack`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `console/src/feature/can`, `site/docs`                                                                                                                                                                                | 3, 4       |
| 6     | Add the gs_usb backend and a nightly CAN station test  | `driver/can`, `driver/rack`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `client/ts/src/can`, `client/py/synnax/can`, `console/src/feature/can`, `integration/tests/hitl`, `site/docs`, `.github/workflows/test.hitl.yaml`                                                                     | 5          |
| 7     | Add the PCAN-Basic backend on Windows                  | `driver/can`, `driver/rack`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `console/src/feature/can`, `integration/tests/hitl`, `site/docs`                                                                                                                                                      | 6          |
| 8     | Add the NI-XNET backend on Windows                     | `driver/can`, `driver/rack`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `console/src/feature/can`, `integration/tests/hitl`, `site/docs`                                                                                                                                                      | 6          |
| 9     | Receive J1939 and NMEA 2000 multi-frame messages       | `schemas/synnax/icd.oracle`, `schemas/synnax/versions/icd`, `core/pkg/service/icd`, `core/pkg/service/can`, `client/py/synnax/icd`, `driver/can`, `driver/codec`, `console/src/platform/icd`, `site/docs`                                                                                                              | 2          |
| 10    | Set up Linux CAN interfaces and test SocketCAN nightly | `driver/can`, `integration/tests/hitl`, `site/docs`                                                                                                                                                                                                                                                                    | 3, 6       |
| 11    | Add the Vector XL backend on Windows                   | `driver/can`, `driver/rack`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `console/src/feature/can`, `integration/tests/hitl`, `site/docs`                                                                                                                                                      | 6          |
| 12    | Add the Ixxat VCI backend on Windows                   | `driver/can`, `driver/rack`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `console/src/feature/can`, `integration/tests/hitl`, `site/docs`                                                                                                                                                      | 6          |
| 13    | Add the NI-XNET backend on NI Linux Real-Time          | `driver/can`, `driver/rack`, `integration/tests/hitl`, `site/docs`                                                                                                                                                                                                                                                     | 8          |
| 14    | Capture raw CAN frames and show them in a trace        | `schemas/synnax/can.oracle`, `schemas/synnax/versions/can`, `core/pkg/service/can`, `driver/can`, `client/ts/src/can`, `client/py/synnax/can`, `console/src/feature/can`, `site/docs`                                                                                                                                  | 2          |
| 15    | Poll CAN devices with single-frame requests            | `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `core/pkg/service/can`, `core/pkg/service/icd`, `driver/can`, `console/src/platform/icd`, `console/src/platform/bus`, `console/src/feature/can`, `client/py/tests`, `client/py/examples`, `integration/tests/driver`, `site/docs`                  | 9          |
| 16    | Read and write UDS and OBD-II data over ISO-TP         | `schemas/synnax/icd.oracle`, `schemas/synnax/versions/icd`, `core/pkg/service/icd`, `driver/can`, `console/src/feature/can`, `console/src/feature/icd`, `integration/tests/hitl`, `site/docs`                                                                                                                          | 15         |
| 17    | Claim a J1939 address and send J1939 requests          | `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `core/pkg/service/can`, `driver/can`, `console/src/feature/can`, `site/docs`                                                                                                                                                                       | 9, 15      |
| 18    | Import CANopen EDS files and start CANopen nodes       | `schemas/synnax/icd.oracle`, `schemas/synnax/versions/icd`, `schemas/synnax/can.oracle`, `schemas/synnax/versions/can`, `core/pkg/service/icd`, `core/pkg/service/can`, `driver/can`, `driver/canopen`, `driver/ethercat`, `console/src/feature/icd`, `console/src/feature/can`, `integration/tests/hitl`, `site/docs` | 9, 15      |
| 19    | Import A2L files as ECU descriptions                   | `schemas/synnax/a2l.oracle`, `schemas/synnax/versions/a2l`, `core/pkg/service/a2l`, `client/ts/src/a2l`, `client/py/synnax/a2l`, `console/src/feature/a2l`, `site/docs`                                                                                                                                                | -          |
| 20    | Read and write XCP values on CAN with DAQ lists        | `schemas/synnax/xcp.oracle`, `schemas/synnax/versions/xcp`, `core/pkg/service/xcp`, `driver/xcp`, `driver/rack`, `client/ts/src/xcp`, `client/py/synnax/xcp`, `console/src/feature/xcp`, `site/docs`                                                                                                                   | 3, 19      |
| 21    | Read CCP measurements on CAN                           | `schemas/synnax/xcp.oracle`, `schemas/synnax/versions/xcp`, `driver/xcp`, `console/src/feature/xcp`, `site/docs`                                                                                                                                                                                                       | 20         |
| 22    | Unlock ECUs with a vendor seed and key library         | `schemas/synnax/can.oracle`, `schemas/synnax/versions/can`, `schemas/synnax/xcp.oracle`, `schemas/synnax/versions/xcp`, `driver/can`, `driver/xcp`, `driver/rack`, `console/src/feature/can`, `console/src/feature/xcp`, `site/docs`                                                                                   | 16, 20     |
| 23    | Add the gs_usb backend on macOS                        | `driver/can`, `driver/rack`, `site/docs`                                                                                                                                                                                                                                                                               | 6          |
| 24    | Add the slcan backend                                  | `driver/can`, `driver/rack`, `schemas/synnax/can_bus.oracle`, `schemas/synnax/versions/can_bus`, `console/src/feature/can`, `site/docs`                                                                                                                                                                                | 2          |

Upgrade: each phase follows the Oracle change workflow (`oracle/AGENTS.md`, "Change
workflow"). A phase edits a version that no stable release shipped in place. It mints
the next version, with a migration, only when its change makes stored bytes differ from
what a stable release wrote. `core/v0.62.0` ships `icd` v0 and no `can` or `can_bus`
version, so Phase 1 edits `can_bus` v0 in place. The ICD's CAN identifier shipped in
`icd` v0, so Phase 9 migrates each stored identifier to `frame`: in the migration of the
unshipped `icd` v1 when Phase 9 lands before 0.63.0 ships, or in a new `icd` v2 when it
lands after. Phases 3, 14, 15, 16, 17, 18, and 22 change the bus, the ICD, or a task
config by the same rule. Phases 19 and 20 add new record types, which need no migration.

## 6 Resolved decisions

1. **A union over one interface string**: one string per backend ("PCAN_USBBUS1",
   "EAN:serial:channel") is the rejected option. Plug-order handles bind the wrong
   adapter after a replug, and a three-part identity in one string breaks principle
   10.4. The union costs one variant per backend.
2. **One session per bus over one open per task**: one open per task cannot work on
   PCAN, gs_usb, or slcan, and leaves no single writer for the bus status. The session
   costs a copy of each frame per task, small at 9,009 frames/s.
3. **Health in the status over health channels**: the domain model puts health in
   statuses. The trade is real: users cannot plot bus load over time.
4. **J1939 in the Driver over the kernel socket**: the kernel misses transfers between
   two other ECUs, and runs only on Linux. The Driver carries about 500 to 900 lines of
   reassembly.
5. **Run-time loading over shipped libraries**: users install the vendor driver package
   for the adapter anyway, and the runtime comes with it. Synnax carries no vendor
   license terms.
6. **`listen_only` stays a bool**: a bus with no write task already acknowledges frames
   and never sends, which is the "restricted" mode of the CANedge. A lock against sends
   can come later as its own field.
7. **The Driver restarts after bus-off**: vendor defaults are off, so a bus would stay
   dead after one fault. A restart can disturb a bus when our bitrate is wrong, so the
   backoff grows to 5 s and the status is an error.
8. **No Intrepid, ETAS, or ZLG backends**: no user asked. libicsneo forbids other
   vendors' hardware and needs its own daemon. slcan covers low-cost serial adapters.
9. **Kvaser and gs_usb first**: the station's bus tests both nightly with no purchase.
10. **Sector protocols as later phases in this RFC**: UDS, OBD-II, J1939 as a node,
    CANopen, XCP, and CCP each get phases here, after the adapters and health that every
    protocol needs. The trade is real: those sectors wait for Levels 2 and 3.
11. **ISO-TP in the Driver over the kernel socket**: the same reasons as J1939, and the
    Driver must speak it on Windows. The cost is ISO-TP timing in user space, which
    Phase 16 measures.
12. **A small CANopen master over Lely**: Lely brings 140,623 lines and its own I/O
    loop, which would compete with the session. We own about 1,500 to 3,000 lines.
13. **An A2L record beside the ICD**: an XCP layout is made at task start, and A2L
    conversions do not fit ICD fields. The trade is real: CAN gets two kinds of message
    description, and a user learns which one a protocol uses.
14. **J1939 address claim off by default**: a claim can push another ECU off its
    address. A user turns it on per bus.
15. **A request's identifier lives on the ICD** (2026-12-21): a CAN request is an ICD
    message with its own identifier, by RFC 0115 decision 17. A request in the task's
    poll was rejected: it copies the identifier fields of the ICD, and each rig types
    the same request again. Phase 15 builds on RFC 0115 Phase 35, with one poller per
    entry where RFC 0115 has one per task: CAN arbitrates each frame, so the replies of
    two devices cannot collide, and a device that does not answer holds back only its
    own requests.

## 7 Open questions

1. **Raw capture channels**: one set of channels per bus or per task, and how the trace
   decodes them. Reviewed before Phase 14.
2. **Adapters for the nightly suite**: a PEAK, NI-XNET, Vector, and Ixxat adapter on the
   station bus, and two USB adapters on a Linux host. Priced before each phase.
3. **NI-XNET on NI Linux Real-Time**: the library name, whether it installs without
   LabVIEW, and whether NI Linux Real-Time also shows its CAN ports as SocketCAN
   interfaces. If it does, Phase 13 may only test the SocketCAN backend on a cRIO. Not
   confirmed; settled before Phase 13.
4. **ISO-TP timing in user space**: whether the session meets a separation time under 1
   ms. Not confirmed; Phase 16 measures it on the station.
5. **CANopen identifiers relative to the node ID**: the ICD shape that §4.12 sketches,
   and where a task names its nodes. Reviewed before Phase 18.
6. **The A2L record and the XCP task**: a new record type and a new task model. They
   come to you as a finished case before Phase 19.
7. **An XCP on CAN test peer**: we found no open-source XCP slave on CAN for a PC.
   Settled before Phase 20.
8. **The seed and key library interface**: the calls that vendor libraries export. Not
   confirmed; settled before Phase 22.

## 8 Out of scope

- **DeviceNet**: a legacy industrial protocol. A scanner is over 5,000 lines with no
  open-source reference, and CANopen covers industrial CAN.
- **UDS routine control and flashing**: Phase 16 reads and writes data identifiers. ECU
  flashing belongs in its own design.
- **CDD and ODX import**: UDS identifiers come from a DBC with multiplexing. ODX is a
  large format of its own.
- **CANopen LSS**: setting node IDs and bitrates over the bus.
- **XCP over Ethernet**: the XCP master's transport is a seam. Ethernet belongs with the
  UDP and TCP buses.
- **ARINC 825 and CANaerospace**: their normal traffic is single frames that the ICD
  model reads today. They need docs, not code.
- **Vendor backends on macOS**: no vendor in §4.2 ships a macOS library. MacCAN builds
  are third-party.
