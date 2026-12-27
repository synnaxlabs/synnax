# 143 Scales

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-27
- **Related**: [RFC 0094 - NI physical channels](0094-ni-physical-channels.md),
  [RFC 0110 - NI device limits](0110-ni-device-limits.md),
  [RFC 0135 - Configuration as code](0135-configuration-as-code.md)

## 0 Summary

A scale turns the reading of a sensor, such as 2.5 V, into a value, such as 250 psi. It
becomes a record in the Library that also serves as the calibration sheet of the sensor.
Every input of every read task can use one. Synnax does the math itself, so a scale
gives the same value on every device, and NI-DAQmx does it no more. An input can also
save its raw reading, and a tare stays until someone clears it.

The work is seven pull requests.

## 1 Motivation

- **Five settings do one job**: NI has a custom scale and calibration numbers in nine
  bridge types. LabJack and EtherCAT share a second type, `task.Scale`. An ICD field has
  a third. Modbus, OPC UA, HTTP, MQTT, Kafka, CAN, and Logix inputs have none.
- **The same scale gives two answers**: A map from 0.5 to 2.5 V onto 0 to 500 psi reads
  500 psi at 3.41 V on NI, because DAQmx stops at the ends of a map. The same map on a
  LabJack reads 729 psi.
- **A calibration has no home**: The numbers sit in a task, with no serial number and no
  date. A new calibration means a search through the tasks that use the sensor.
- **The reading is lost**: Synnax stores only the scaled value. A wrong scale that
  clips, or that gives one value for two readings, cannot be undone later.
- **A tare is lost**: The Driver holds it in memory (`driver/transform/transform.h`), so
  a deploy or a restart of the Driver removes it with no word.

## 2 Principles

It relies on principles 2, 4, 10, 11, and 12 of `docs/agents`, and adds four rules:

1. **Three questions, three places**: An ICD field says what number the device sent. A
   scale says what the calibration sheet of the sensor says. A calculation says what
   follows from channels that exist.
2. **One reading in, one value out**: A scale never reads a second channel. That is a
   calculation.
3. **A value never hides a fault**: A straight line goes on past its two points, so an
   overpressure shows as one, and a dead sensor does not read a healthy zero.
4. **The reading is never changed**: A raw channel has no scale and no tare.

## 3 Design

### 3.0 Stored shapes

```oracle
// core/pkg/service/scale, NEW
Scale struct {
    key           Key = create
    name          string
    input_unit    string = ""     // the unit of the reading, such as "V"
    output_unit   string = ""     // the unit of the value, such as "psi"
    curve         scale.Curve     // schemas/x/scale.oracle
    serial_number string = ""     // @search
    calibrated    telem.TimeStamp?
    due           telem.TimeStamp?
    uses          resource.ID[]?  // filled on request, as on an enumeration
    project       project.Key?
}

// each read channel, field, and tag of a task
scale scale.Key?                  // @ref kind use, on_delete restrict
raw   channel.Key = 0             // §3.5

// schemas/synnax/task.oracle
Task struct { ..., tares Tare[] = [] }                    // §3.6
Tare struct { channel, offset float64, curve scale.Curve?, time telem.TimeStamp }
```

- **The record follows `enumeration`**: It has the same project, name rule, permissions,
  `uses`, and file form (`schemas/synnax/enumeration.oracle`). A configuration file for
  it sits in `scales/`, and a task file names it by path, as RFC 0135 §4.0 does for an
  enumeration.
- **The curve exists**: `schemas/x/scale.oracle` holds the union of `linear`, `map`,
  `table`, and `polynomial`. Nothing uses it, and no stable release holds it, so it is
  renamed from `Scale` to `Curve`. It gains C++ and Python output.
- **Every scale is a record**: An input holds no typed numbers of its own. Two ways to
  scale an input would make each user ask which one to use.
- **Units are text**: §4 names the design that gives them meaning. Until then, a deploy
  refuses an input whose unit is known and differs from the `input_unit` of its scale.
- **No history**: A new calibration edits the record. Git holds past versions of a
  project that uses RFC 0135.

A script reads as:

```python
pt_104 = client.scales.create(
    name="PT-104",
    serial_number="88213",
    input_unit="V",
    output_unit="psi",
    curve=sy.scale.Map(pre_scaled=(0.5, 4.5), scaled=(0, 500)),
)
sy.ni.AIVoltageChannel(port=0, channel=chamber.key, scale=pt_104.key)
```

### 3.1 The math

| Curve      | Inside its points    | Outside its points          |
| ---------- | -------------------- | --------------------------- |
| linear     | `slope * x + offset` | The same line               |
| map        | The line between two | The same line               |
| table      | Interpolates         | Stops at the first and last |
| polynomial | Evaluates            | Evaluates                   |

- A table stops because nothing says which way its curve goes on.
- `x/cpp/scale` serves the Driver. `x/go/scale` serves the MQTT and Kafka tasks, which
  the Core runs (`core/pkg/service/driver/read_task.go`). Both pass one shared file of
  test values.
- The math uses `float64`, then converts to the data type of the channel. On `main`, a
  linear scale on an integer channel first converts its slope to an integer. An integer
  channel still loses the fraction, so the deploy warns, on every device. EtherCAT
  refuses it today.

On an NI station, 5,000 samples of each curve went through DAQmx and through this math.
The largest difference was 4e-12, and every sample was equal as `float32`. Only a map
past its ends differs, by rule 3.

### 3.2 One path for every read task

All nine Driver read tasks go through `common::ReadTask` (`driver/common/read_task.h`),
which already applies the tare. It takes the channel, the raw channel, and the curve of
each input, and does three steps on each frame: copy the reading to the raw channel,
apply the curve, subtract the tare. The Go `ReadTask` does the first two for MQTT and
Kafka, which have no tare today and gain none here. The copies in
`driver/labjack/read_task.h` and `driver/ethercat/read_task.h` go away. The gain and
offset that an EtherCAT module holds stay in its source, because they say what the
device sent.

The Driver reads the records when it configures the task, as it reads ICDs
(`driver/icd/retrieve.cpp`). A deleted or unreadable scale fails the deploy.

**An edit waits for a deploy.** The hash of a task config covers the shared items that
the task uses (`HashReferences`, `HashedTables`). It gains the curve and the input unit
of each scale. So an edit marks each task that uses the scale as changed, and a running
test keeps its numbers until someone deploys. The name, the output unit, the serial
number, and the dates are not in the hash.

### 3.3 The form

The **Scaling** section of an input holds a scale picker, and under it the fields of the
scale that is picked. These fields edit the record, as the ICD fields of a task do. The
section shows "Used by N tasks" when others use it, and the live reading and value when
the channels of the task carry them. It is in every read form.

- **New scale** makes a record in place, named after the channel. The Console deletes it
  again when the user picks another before an edit.
- The Library lists scales with their unit, serial number, and due date. Search finds a
  scale by its serial number.
- A date past due shows a warning in the Library and in the form. It never blocks a
  deploy.
- The Core refuses to delete a scale that a task uses, and lists the tasks.

`docs/agents/ux/shared-items.md` gains the rule that a scale is edited inline.

### 3.4 NI

**What moves.** `custom_scale` leaves every NI input. The nine force, pressure, and
torque bridge types become `ai_bridge` with a scale, so the picker calls that type
"Bridge (load cell, pressure, torque)". `driver/ni/channel/scale.h` is deleted in phase
5, with its last user.

**What stays in DAQmx.** Thermocouples, RTDs, thermistors, strain gauges, and IEPE
sensors need the wiring, the excitation, or a cold junction, not only a curve. They can
still take a scale, which runs on the value that DAQmx gives. So a thermocouple probe
has a place for its correction and its dates too.

**Ranges.** `MinMaxVal.range` is "in scaled units" today, so its meaning changes when a
user adds a scale. It becomes a range in the unit of the reading, such as volts. On a
PXIe-4303, both forms picked the same hardware range for each curve and signal size that
was tried. The limits of RFC 0110 then apply to scaled inputs too.

**Before phase 3 merges**: A cRIO runs 32 inputs at 10 kHz with a polynomial of degree
5, and the math takes at most 2% of one core.

**Before phase 4 merges**: The nine bridge types give the same values as `ai_bridge`
with a scale, on a real or simulated bridge module. The station has none today. If a
type differs, it stays in DAQmx.

### 3.5 Raw readings

An input can save its reading to a second channel. It is off by default. The reading is
the first number with a physical unit, such as V, mA, or mV/V, and not the counts of the
converter. The raw channel has the data type of the input's channel and shares its time.
To repair data after a bad calibration, a user makes a calculation from the raw channel.
The recorded value stays as it was.

Open: SY-8070 decides the name and the folder of the channels that a deploy creates. The
default is the name of the input's channel with `_raw`, in the same folder.

### 3.6 Tare

A tare is the lasting result of a command, so the task holds it outside its config. A
deploy, a copy, and a config file do not carry it, and it never marks a task as changed.

- The Driver averages one frame, as today, applies the offset, and writes the entry
  through a new route of the task service. The Core ignores `tares` on any other write,
  as it does `config_hash`. When the write fails, the tare still applies, and the task
  warns that a restart will lose it.
- An entry holds the curve that it was taken through. When a deploy brings another
  curve, the offset has no meaning, so the Driver removes the entry.
- `clear_tare` removes entries. A second tare replaces the first.
- The input shows the offset, its time, and **Clear** for as long as the entry exists. A
  schematic does not show it.
- A deleted channel drops its entry.

### 3.7 Outputs

NI and LabJack analog outputs take the same scale, used backwards: the command is in
psi, and the device gets volts. The state channel still echoes the command.

A `linear` curve, a `map`, and a `table` invert exactly. A `polynomial` inverts by
bisection inside the range of the output. The deploy refuses a curve that does not only
rise or only fall over that range, because one command would then match two voltages. NI
keeps a second list of coefficients for the reverse direction today, which nothing
checks against the first list. It goes away.

### 3.8 Migration

No stable release holds the version of any task schema that is on `main`, so each one
changes in place. The step lifts what `core/v0.62.1` stored, in one transaction at Core
start. An import of an old task file takes the same path.

- **One record for each scaled input**: It takes the name of the input's channel, with a
  number when the name is taken, and the project of the task. Two inputs with equal
  numbers get two records, because nothing says that they share a sensor.
- **Units**: `input_unit` is the unit that the input reads in. When an NI scale names
  another unit of the same kind, such as mV, the factor goes into the curve.
- **Ranges**: Each NI bound goes back through the curve. NI polynomials use their
  reverse coefficients, as DAQmx does. A bound that has no answer takes the end of the
  widest range of the device, or ±10 V when the device lists none.
- **Two scales on one input**: A bridge type can also have a custom scale. The two
  become one curve. This is exact for every pair but a table with a polynomial that is
  not a line, which becomes a table of 1,000 points across the range.
- **What a user can see**: An NI map no longer stops at its ends. No other value
  changes. The release notes say so.

## 4 Outside this design

- **Units**: The unit of a channel and of stored data, one unit list for all of Synnax,
  conversions, and units in calculations get their own RFC. Scales ship first.
- **Device preview**: A live reading from a port that no task has deployed.
- **Limits**: They stay a record of their own.
- **Curves in ICD fields**: A field keeps its slope and offset.

## 5 Implementation phases

Each phase lands alone. Phases 3 and 4 share one migration, so both land before the next
stable release, or phase 4 takes a new version. Phases 6 and 7 need only phase 2.

- **Specs**: Shared test values for each curve cover its ends, NaN, and an inverse. The
  migration specs start from data of 0.62.1: each curve on NI, LabJack, and EtherCAT,
  each bridge type, two scales on one input, and an old task file. Phase 7 restarts a
  Driver in the middle of a tare.
- **Hardware**: Phases 3, 4, and 5 pass on the NI station first.

| Phase | Scope                                        | Touches                                                                                                                                                                                           | Depends on |
| ----- | -------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add scales to the Library                    | `schemas`, `core/pkg/service/scale`, `core/pkg/api/scale`, `client`, `pluto/src/scale`, `console/src/feature/scale`, `site/docs`                                                                  | -          |
| 2     | Use a Library scale on every task input      | `schemas/synnax`, `x/cpp/scale`, `x/go/scale`, `driver/common`, `driver/transform`, `core/pkg/service`, `client`, `console/src/platform/scale`, `console/src/feature`, `docs/agents`, `site/docs` | 1          |
| 3     | Scale NI inputs in the Driver, not in DAQmx  | `schemas/synnax`, `driver/ni`, `core/pkg/service/ni`, `client`, `console/src/feature/ni`, `site/docs`                                                                                             | 2          |
| 4     | Read NI bridge sensors as a bridge and scale | `schemas/synnax`, `driver/ni`, `core/pkg/service/ni`, `client`, `console/src/feature/ni`, `site/docs`                                                                                             | 3          |
| 5     | Scale NI and LabJack analog outputs          | `schemas/synnax`, `x/cpp/scale`, `driver/ni`, `driver/labjack`, `core/pkg/service`, `client`, `console/src/feature`, `site/docs`                                                                  | 3          |
| 6     | Save the raw reading of an input             | `schemas/synnax`, `driver/common`, `core/pkg/service`, `client`, `console/src/platform/scale`, `console/src/feature`, `site/docs`                                                                 | 2          |
| 7     | Keep a tare after a deploy or a restart      | `schemas/synnax`, `core/pkg/service/task`, `core/pkg/api/task`, `client`, `driver/transform`, `driver/common`, `console/src/platform/task`, `site/docs`                                           | 2          |
