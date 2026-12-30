# 143 Scales

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-27
- **Related**: [RFC 0094 - NI physical channels](0094-ni-physical-channels.md),
  [RFC 0110 - NI device limits](0110-ni-device-limits.md),
  [RFC 0135 - Configuration as code](0135-configuration-as-code.md)

Plan review: 2026-12-27, the scale record stands, and phases 6 and 7 wait for phase 3.

## 0 Summary

A scale turns the raw reading of a sensor, such as 2.5 V, into a scaled value, such as
250 psi. It becomes a record in the Library that also serves as the calibration sheet of
the sensor. Every numeric input of a read task can use one. Synnax does the math itself,
so a scale gives the same value on every device, and NI-DAQmx does it no more. An input
can also save its raw reading, and a tare stays until someone clears it.

`raw` and `scaled` name the two sides of a scale everywhere: in the record, the clients,
the form, and the docs.

The work is seven pull requests.

## 1 Motivation

- **Four settings do one job**: NI has a custom scale, and also calibration numbers in
  nine bridge types. LabJack and EtherCAT share `task.Scale`. An ICD field has a scale
  and an offset. Modbus, OPC UA, and Logix inputs have none.
- **The same scale gives two answers**: A map from 0.5 to 2.5 V onto 0 to 500 psi reads
  500 psi at 3.41 V on NI, because DAQmx stops at the ends of a map. The same map on a
  LabJack reads 728 psi.
- **A calibration has no home**: The numbers sit in a task, with no serial number and no
  date. A new calibration means a search through the tasks that use the sensor.
- **The raw reading is lost**: Synnax stores only the scaled value. A wrong scale that
  clips, or that gives one value for two readings, cannot be undone later.
- **A tare is lost**: The Driver holds it in memory (`driver/common/tare.h`), so a
  deploy or a restart of the Driver removes it with no word.

## 2 Principles

It relies on principles 2, 4, 10, 11, and 12 of `docs/agents`, and adds four rules:

1. **Three questions, three places**: An ICD field says what number the device sent. A
   scale says what the calibration sheet of the sensor says. A calculation says what
   follows from channels that exist.
2. **One raw reading in, one scaled value out**: A scale never reads a second channel.
   That is a calculation.
3. **A value never hides a fault**: A straight line goes on past its two points, so an
   overpressure shows as one, and a dead sensor does not read a healthy zero.
4. **The raw reading is never changed**: A raw channel has no scale and no tare.

## 3 Design

### 3.0 Stored shapes

```oracle
// schemas/synnax/scale.oracle, NEW
Scale struct {
    key           Key = create
    name          string
    raw_unit      string = ""     // the unit of the raw reading, such as "V"
    scaled_unit   string = ""     // the unit of the scaled value, such as "psi"
    curve         curve.Curve     // schemas/x/curve.oracle
    serial_number string = ""     // @search
    calibrated    telem.TimeStamp?
    due           telem.TimeStamp?
    uses          resource.ID[]?  // filled on request, as on an enumeration
    project       project.Key?
}

// each numeric channel, field, and tag that a task reads, and each output of §3.7
scale scale.Key?                  // @ref kind use, on_delete restrict
raw   scale.RawReadings?          // inputs only, §3.5
RawReadings struct { channel channel.Key = 0 }

// schemas/synnax/task.oracle
Task struct { ..., tares Tare[] = [] }                    // §3.6
Tare struct { channel channel.Key, offset float64, input string, time telem.TimeStamp }
```

- **The record follows `enumeration`**: It has the same project, name rule, permissions,
  `uses`, and file form (`schemas/synnax/enumeration.oracle`). A configuration file for
  it sits in `scales/`, and a task file names it by path, as RFC 0135 §4.0 does for an
  enumeration.
- **The curve exists**: `schemas/x/scale.oracle` holds the union of `linear`, `map`,
  `table`, and `polynomial`. Only a spec calls the one function that takes it, and no
  stable release holds it, so it becomes `Curve` in `schemas/x/curve.oracle`. The name
  `scale` would clash in Go with the package of the record, and in TypeScript with the
  transform of pixels in `x/ts/src/spatial/scale`. Its TypeScript output moves out of
  that folder, and `Transform.fromScale`, which only its spec calls, goes away. It gains
  C++ and Python output.
- **Every scale is a record**: An input holds no typed numbers of its own. Two ways to
  scale an input would make each user ask which one to use.
- **Units are text**: §4 names the design that gives them meaning. Until then, a deploy
  refuses an input only when Synnax knows its unit and the `raw_unit` of its scale, and
  they differ. An empty unit, or text that Synnax does not know, passes.
- **Dates are days**: `calibrated` and `due` hold midnight UTC of a day, so a date reads
  the same in every time zone. A scale is overdue once its due day has ended where the
  user is.
- **No history**: A new calibration edits the record. Git holds past versions of a
  project that uses RFC 0135.

A script reads as:

```python
pt_104 = client.scales.create(
    name="PT-104",
    serial_number="88213",
    raw_unit="V",
    scaled_unit="psi",
    curve=sy.curve.map((0.5, 4.5), (0, 500)),
)
sy.ni.AIVoltageChannel(port=0, channel=chamber.key, scale=pt_104.key)
```

`sy.curve` has one short function for each kind of curve, over the generated types.

### 3.1 The math

| Curve      | Inside its points    | Outside its points          |
| ---------- | -------------------- | --------------------------- |
| linear     | `slope * x + offset` | The same line               |
| map        | The line between two | The same line               |
| table      | Interpolates         | Stops at the first and last |
| polynomial | Evaluates            | Evaluates                   |

- A table stops because nothing says which way its curve goes on.
- Every write of a record refuses a curve with no defined result: a map with two equal
  raw readings, a table with fewer than two points or with readings that do not
  increase, a polynomial with no coefficients, and a number that is not finite. The
  schema holds these rules, so the Core and each client apply the same ones.
- `x/cpp/curve` serves the Driver. `x/go/curve` serves the MQTT and Kafka tasks, which
  the Core runs. Both pass one shared file of test values.
- The math and the tare use `float64`, then convert to the data type of the channel. On
  `main`, a linear scale on an integer channel first converts its slope to an integer
  (`x/cpp/telem/series.h`). An integer channel still loses the fraction, so the deploy
  warns, on every device. EtherCAT refuses it today.

On an NI station, 5,000 samples of each curve, from simulated modules, went through
DAQmx and through this math. The largest difference was 4e-12, and every sample was
equal as `float32`. Only a map past its ends differs, by rule 3.

### 3.2 One path for every read task

Every read task that the Driver runs goes through `common::ReadTask`
(`driver/common/read_task.h`), which already applies the tare. It takes the channel, the
raw channel, and the curve of each input, and does four steps on each frame: copy the
raw reading to its channel, apply the curve, subtract the tare, and convert to the data
type of the channel. The copies in `driver/labjack/read_task.h` and
`driver/ethercat/read_task.h` go away. The gain and offset that an EtherCAT module holds
stay in its source, because they say what the device sent.

A source fills a scaled input as `float64`. Today each source writes the data type of
the channel (`initialize_frame` in `driver/common/sample_clock.h`), so an integer
channel would cut 2.5 V to 2 before the curve sees it. The cost is one more pass over
the samples of a scaled input. An input with no scale costs nothing new.

In the Core, MQTT uses the Go `ReadTask` (`core/pkg/service/driver/read_task.go`), but
Kafka builds its own columns (`core/pkg/service/kafka/column.go`). Both read each field
through one ICD reader (`core/pkg/service/icd/read`), which applies the curve. For an
input that saves its raw reading, it reads the field a second time with no curve, so the
Core needs no copy step. A Sparkplug B tag has no ICD, so MQTT decodes its value a
second time itself. They have no tare today and gain none here.

The Driver reads the records when it configures the task, as it reads ICDs
(`driver/icd/retrieve.cpp`). A deleted or unreadable scale fails the deploy.

**An edit waits for a deploy.** The Core hashes a task config with the shared items that
it uses (`HashReferences` and `HashedTables` in `core/pkg/service/task/config`). Each
integration adds the curve and the raw unit of its scales, through one helper, as
`device.Hash` does for devices. So an edit marks each task that uses the scale as
changed, and a running test keeps its numbers until someone deploys. The name, the
scaled unit, the serial number, and the dates are not in the hash. A restart of the
Driver configures each task from what is saved, as it does today for every setting, so
it counts as a deploy.

### 3.3 The form

The **Scaling** section of an input holds a scale picker, and under it the fields of the
scale that is picked. These fields edit the record, as the ICD fields of a task do. The
section says how many other inputs and tasks share the scale, and shows the live raw
reading and scaled value when the channels of the task carry them. It is in every read
form. The reference is the channel list of HBK's test software, which shows the sensor
and the zero value beside each reading.

- **New scale** makes a record in place, named after the channel. The form saves as the
  user types, so the input uses the record at once. When the user picks another scale or
  none before an edit to the new one, the Console deletes it. A new scale stays in the
  Library when its input is removed.
- The Library lists scales with their unit, serial number, and due date. Search finds a
  scale by its serial number.
- A date past due shows a warning in the Library and in the form. It never blocks a
  deploy.
- The Core refuses to delete a scale that a task uses, and lists the tasks.

This breaks a rule of `docs/agents/ux/shared-items.md`: a create in a field that needs
more than a name is a draft until **Create**. A scale mostly belongs to one sensor, and
its numbers sit in the input today, so a draft would put a dialog between the user and
four numbers. The cost is the cleanup above. The file gains the exception and its
reason.

### 3.4 NI

**What moves.** `custom_scale` leaves every NI input, counters included. The nine force,
pressure, and torque bridge types become `ai_bridge` with a scale, so the picker calls
that type "Bridge (load cell, pressure, torque)". `driver/ni/channel/scale.h` is deleted
in phase 5, with its last user.

**What stays in DAQmx.** Thermocouples, RTDs, thermistors, strain gauges, and IEPE
sensors need the wiring, the excitation, or a cold junction, not only a curve. They can
still take a scale, which runs on the value that DAQmx gives. So a thermocouple probe
has a place for its correction and its dates too.

**Ranges.** `MinMaxVal.range` is "in scaled units" today, so its meaning changes when a
user adds a scale. It becomes a range in the raw unit, such as volts. On a simulated
PXIe-4303, both forms picked the same hardware range for each curve and signal size that
was tried. The limits of RFC 0110 then apply to scaled inputs too. Outputs share the
struct, but DAQmx still scales them until phase 5. So the range of a scaled output stays
in the unit of its command until then, and phase 5 moves it to volts or amperes.

**Before phase 3 merges**: A cRIO runs 32 inputs at 10 kHz with a polynomial of degree
5, and the math takes at most 2% of one core.

**Before phase 4 merges**: The nine bridge types give the same values as `ai_bridge`
with a scale, on a real or simulated bridge module. The station has none today. If a
type differs, it stays in DAQmx.

### 3.5 Raw readings

An input can save its raw reading to a second channel. It is off by default. The raw
reading is the number that goes into the scale: volts or mV/V from an analog input, a
register from Modbus, or a decoded field of an ICD. It is not the counts of an NI or
LabJack converter. The raw channel shares the time of the input's channel. It has the
same data type, or `float64` when that type is an integer, because volts need the
fraction. To repair data after a bad calibration, a user makes a calculation from the
raw channel. The recorded value stays as it was.

`raw` is a struct and not a bare key, because a link of zero cannot say "on, with no
channel yet". An absent `raw` is off, and a zero in it is a channel that the next deploy
makes. A start with a zero fails.

The Core makes the raw channel in the same transaction as the other channels of the
deploy, so a deploy that fails leaves none. The name is that of the input's channel with
`_raw`, which replaces a `_scaled` at the end. The channel takes the folder of the
input's channel, and is virtual when that channel is. A deploy never takes over an
existing channel by its name: a taken name gets a number, such as `_raw_2`. An input
whose channel holds no numbers gets no raw channel.

### 3.6 Tare

A tare is the lasting result of a command, so the task holds it outside its config. A
deploy, a copy, and a config file do not carry it, and it never marks a task as changed.

- The Driver averages one frame, as today, and writes the entry through a new route of
  the task service. It applies the offset only after the write succeeds, and off the
  read loop, so a slow Core never delays a sample. When the write fails, the command
  answers with the error and the old tare stays, so the Core always holds the tare that
  runs.
- Only the tare commands change `tares`. A new task starts with none, and the Core
  refuses an action that sets them. Every write of a task reads and writes it in one
  Gorp transaction. Gorp runs one of those at a time (`OpenTx` in `gorp/gorp.go`), so an
  edit of a scale or a name cannot write old entries back.
- A task applies the entries from its first sample, also when it starts on its own after
  a restart of the Driver. When it replaces a live instance, which can store a tare
  during the build, it reads the task again. If that read fails, the task shows a
  warning.
- The Driver refuses a tare while the task is stopped, because no value comes. While it
  runs, a tare waits two minutes for the values, then fails and names the channels that
  sent none. The Core gets 20 seconds more to store the tare. The Console waits longer
  than both, so it always shows the answer of the Driver. When the Core does not answer
  the Driver, the error says that the change may or may not be saved.
- `tares` is a list with one entry for each channel, and not a map, because a map key
  cannot carry the link to its channel.
- `input` is a hash of all that makes the value before the tare: the settings of the
  input, such as its port, type, and units, the ICD field that it reads, the requests
  that ask for it, and its curve. The names, the raw channel, the rate of a request, and
  the settings of other inputs are not in it. When a deploy or a restart finds another
  hash, the offset has no meaning. The new instance does not apply the entry, and
  removes it once it is in place (`installed` in `driver/task/task.h`), so a build that
  fails removes nothing. While the task runs, it warns which channels lost their tare.
  An upgrade that adds a setting to an input can do this too.
- `clear_tare` removes entries, also while the task is stopped. A second tare replaces
  the first.
- A tare that names no channel takes the float channels only, because a digital input
  that is on would read as off. An integer channel must be named.
- The input shows the offset, its time, and **Clear** for as long as the entry exists. A
  schematic does not show it.
- A deleted channel drops its entry (`on_delete detach`). A deploy drops the entry of a
  channel that the task no longer reads.

### 3.7 Outputs

NI and LabJack analog outputs take the same scale, used backwards: the command is in
psi, and the device gets volts. The state channel still echoes the command.

The deploy refuses a curve that does not only rise or only fall over the range of the
output, because one command would then match two voltages, or none. That covers each
kind: a slope of zero, a map onto one value, a table that turns back, and a polynomial
with a peak in the range. The other `linear`, `map`, and `table` curves invert exactly,
and a `polynomial` inverts by bisection inside the range. NI keeps a second list of
coefficients for the reverse direction today, which nothing checks against the first
list. It goes away.

### 3.8 Migration

No stable release holds the version of any task schema that is on `main`, so each phase
changes its schemas in place. A phase that lands after a stable release adds the next
version instead. The steps lift what `core/v0.62.1` stored. The step of each task store
sets the old numbers aside, and a second step, after every service is open, makes the
records. `config.StagedMigration` does this for ICDs today
(`core/pkg/service/kafka/migrate.go`). An import of an old task file makes its records
too.

- **One record for each scaled input**: It takes the name of the input's channel, or of
  the task when the input has no channel, with a number when the name is taken. It is in
  no project, as each task of 0.62 is. Two inputs with equal numbers get two records,
  because nothing says that they share a sensor.
- **Units**: `raw_unit` is the unit that the input reads in. An NI scale names that unit
  again, and DAQmx uses the one of the scale. So the input takes it, and the curve keeps
  the numbers that the user typed.
- **Ranges**: Each NI bound goes back through the curve, for inputs in phase 3 and for
  outputs in phase 5. A curve that falls swaps the two bounds, so the step sorts them.
  NI polynomials use their reverse coefficients, as DAQmx does. With a curve that has no
  inverse, a voltage input takes ±10 V (0 to 10 V for an RMS voltage, ±1 V/V for one
  that is divided by its excitation), since its default of 0 to 1 V would cut the
  signal, and any other input takes the default of its type.
- **Bridge types**: The calibration becomes the curve. A bridge type can give its value
  in another unit than its calibration, such as lb from N, so that factor goes into the
  curve too. It can also have a custom scale. The two become one curve. This is exact
  when one of them is a line, and else a table of 1,000 points across the points of the
  calibration, or across the range when the calibration is a polynomial.
- **Outputs**: DAQmx turns a command into volts with the reverse coefficients of a
  polynomial alone, and nothing checks them against the forward ones. So the curve of an
  output comes from the reverse coefficients: a line when they are one, and else a table
  of 1,000 points across the range. Each command in the range still gives the same
  volts.
- **Unfinished curves**: 0.62.1 stores a curve that gives no value, because the task
  form saves each edit: a table with fewer than two points or with more raw readings
  than scaled values, a polynomial with no coefficients, a map with two equal raw
  readings, or an output polynomial with no reverse coefficients. The step puts the
  points of a table in order of raw reading. If its two lists differ in length, or the
  curve still breaks the rules in 3.1, the step makes no record, disables the input or
  output, and logs the task and the channel. So the upgrade never fails on such a curve,
  and no channel of scaled values gets a raw reading.
- **What a user can see**: An NI map no longer stops at its ends, and a scaled integer
  channel on a LabJack no longer cuts its slope. Any other change is a rounding error,
  or the step of a table of 1,000 points. The release notes say so.

## 4 Outside this design

- **Units**: The unit of a channel and of stored data, one unit list for all of Synnax,
  conversions, and units in calculations get their own RFC. Scales ship first.
- **Device preview**: A live reading from a port that no task has deployed.
- **Limits**: They stay a record of their own.
- **Curves in ICD fields**: A field keeps its slope and offset.

## 5 Implementation phases

Each phase lands alone, and `main` works after each one. Phase 2 also moves the scales
that LabJack and EtherCAT store. NI inputs keep `custom_scale` until phase 3, and NI
outputs until phase 5, so no input ever has two settings. Phases 6 and 7 wait for phase
3: while DAQmx scales an input, the Driver never sees its reading, and a change of its
scale would not clear a tare.

- **Specs**: Shared test values for each curve cover its ends, NaN, an inverse, and a
  curve that falls. The migration specs start from data of 0.62.1: each curve on NI,
  LabJack, and EtherCAT, each unfinished curve, a table out of order, a curve that falls
  with a range, each bridge type, two scales on one input, an output whose two lists of
  coefficients disagree, and an old task file. Phase 2 scales a reading of 2.5 V into an
  integer channel. Phase 7 restarts a Driver in the middle of a tare, fails the write of
  a second tare, moves a tared channel to another port, and fails a deploy that brings a
  new curve.
- **Hardware**: Phases 3, 4, and 5 pass on the NI station first. Phase 5 also shows that
  a command past the range never gives more volts than it does on `main`, since a map no
  longer stops at its ends.

| Phase | Scope                                        | Touches                                                                                                                                                                                                                                                | Depends on |
| ----- | -------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Add scales to the Library                    | `schemas`, `x/go/curve`, `x/ts/src`, `x/cpp/curve`, `x/py/x/curve`, `lyra/src`, `core/pkg/service/scale`, `core/pkg/api/scale`, `core/pkg/transport`, `client`, `pluto/src/scale`, `console/src/feature/scale`, `console/src/app/library`, `site/docs` | -          |
| 2     | Use a Library scale on every input but NI    | `schemas/synnax`, `x/cpp/curve`, `x/go/curve`, `driver/common`, `driver/transform`, `driver`, `core/pkg/service`, `client`, `console/src/platform/scale`, `console/src/feature`, `docs/agents`, `site/docs`                                            | 1          |
| 3     | Scale NI inputs in the Driver, not in DAQmx  | `schemas/synnax`, `driver/ni`, `core/pkg/service/ni`, `client`, `console/src/feature/ni`, `site/docs`                                                                                                                                                  | 2          |
| 4     | Read NI bridge sensors as a bridge and scale | `schemas/synnax`, `driver/ni`, `core/pkg/service/ni`, `client`, `console/src/feature/ni`, `site/docs`                                                                                                                                                  | 3          |
| 5     | Scale NI and LabJack analog outputs          | `schemas/synnax`, `x/cpp/curve`, `driver/ni`, `driver/labjack`, `core/pkg/service`, `client`, `console/src/feature`, `site/docs`                                                                                                                       | 3          |
| 6     | Save the raw reading of an input             | `schemas/synnax`, `driver/common`, `core/pkg/service`, `client`, `console/src/platform/scale`, `console/src/feature`, `site/docs`                                                                                                                      | 3          |
| 7     | Keep a tare after a deploy or a restart      | `schemas/synnax`, `core/pkg/service/task`, `core/pkg/api/task`, `core/pkg/transport`, `client`, `pluto/src/task`, `driver`, `console/src/platform`, `console/src/feature`, `docs/agents`, `site/docs`                                                  | 3          |
