# 146 Units

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-29
- **Related**: [RFC 0120 - Channel storage and time](0120-channel-storage-and-time.md),
  [RFC 0121 - Cesium](0121-cesium-segments-and-pointer-log.md),
  [RFC 0143 - Scales](0143-scales.md)

## 0 Summary

A channel gets a unit, such as psi. It works like the data type: the task that feeds the
channel sets it at a deploy, and it can change. Each stretch of data keeps the unit it
was recorded in, and every read gives all of the data in the channel's current unit.

A number that a person wrote keeps the unit it was written in. When a channel goes from
psi to bar, an abort at 50 still trips at 50 psi, and a redline at 800 still means 800
psi, until a person changes them.

The work is seven pull requests. The first one changes the segment records of Cesium,
and lands before a stable release writes them.

## 1 Motivation

- **Synnax does not know what a number means**: A scale names psi (`scale.oracle`), but
  its channel holds a bare number. Each readout, gauge, and axis has the unit typed by
  hand.
- **A change of unit is silent**: A sensor swap that brings bar in place of psi changes
  the numbers of a channel, and no plot, abort, or script can tell.
- **Nobody can read data in the unit they think in**: A person who wants bar makes a
  calculation for it.

## 2 Principles

It relies on principles 1, 9, 10, 11, and 12 of `docs/agents`, and adds four rules:

1. **History is never rewritten**: A stored sample keeps its number and its unit. A
   conversion happens on the way out.
2. **A number keeps the unit it was written in**: This holds for a sample, an abort, a
   redline, an axis limit, and a constant in a calculation.
3. **An empty unit works as today**: Synnax never asks a person to type one, and a
   number with no unit is never converted.
4. **Units cost nothing until one changes**: The write path never converts, and a read
   converts only the stretches in another unit.

## 3 Design

### 3.0 Stored shapes

```oracle
// schemas/synnax/channel.oracle
UnitKey uint16                          // NEW

Channel struct {
    unit  UnitKey = 0                   // NEW, the unit of new samples and of reads
    units map<UnitKey, string> = {}     // NEW, the text of each unit it ever had
}
```

- **Key 0**: No unit. It has an entry in `units` only after a person labels it (§3.4).
- **Key 65535**: The unit is not known, because a repair lost it (§3.1).
- **Entries stay**: The Core makes each key as the highest one plus one. It never
  deletes an entry and never uses a key again, since stored data points at it.
- **Size**: A channel that never had a unit stores one empty map.

A dated list of units on the channel, with no change to Cesium, was the other option. It
gives late writes and copies the unit of their time, not the one that they came with.

### 3.1 Cesium

A segment stores a `uint16` unit beside its data type. Cesium never reads its meaning.

- **Records**: It takes 2 of the 5 zero bytes after the type code in the log's Create
  record (`cesium/internal/log/record.go`), and bytes 30 and 31 of the checkpoint's
  segment record (`cesium/internal/checkpoint/head.go`, RFC 0121 table 5). No size
  changes. Both decoders refuse a byte there that is not zero, so a Core without the
  field cannot open a store that uses it. No stable release writes these records.
- **A new unit starts a new segment**, by the rule of the data type. The places that
  compare data types compare units too: the takeover of an open segment
  (`cesium/internal/state/writer.go:589`), `state/apply.go:268`, `state/replace.go:329`,
  and `state/view.go:513`.
- **Rewrites carry it**: `state/rewrite.go:156` copies it from the old segment, as it
  copies the data type.
- **Repair can lose it**: A repair finds the data type and clock of a segment that lost
  both records from the checksum of its blocks (`cesium/internal/place/place.go`). The
  unit stays out of the checksum, since a search over it would be 65,536 times longer.
  `recovery/repair_apply.go:158` writes 65535, and the repair report names the channel.
- **API**: `WriterConfig` gets `Units`, beside `Types`. `telem.Series` in Go gets
  `Unit`, beside `Clock`. `DB.Units` returns each unit of a channel in a time range with
  the range it covers, and reads no samples, as `DB.Types` does (`cesium/channel.go`).
- **Old data**: The upgrade from v0.62 gives every segment key 0.

### 3.2 The unit list

`x/go/unit` (NEW) holds one table: symbol, name, kind, factor, offset, and the other
ways people type it. A generator writes the same table for TypeScript, and a spec fails
while it is stale, as for the static theme of Lyra. Python and C++ hold text only, since
the Core converts.

- **Conversion**: `to = factor * from + offset`, between two units of one kind. Every
  factor is above zero, so a minimum stays a minimum.
- **Kinds**: Gauge and absolute pressure are two kinds, and so are force and mass. psi
  and psig never convert into each other.
- **Own text**: A unit that is not in the table is kept and shown, and never converts.
- **Data type**: A converted `float32` series stays `float32`. Any other number type
  becomes `float64`, so a conversion never drops a fraction. Every reader handles mixed
  types today (RFC 0120 §4.6).

### 3.3 Reads and streams

The Core converts, in the distribution layer, so four clients do not each hold the math:
history where `iterator/storage.go:44` reads Cesium, and live samples where the relay
sends a frame to a reader. Conversion of 1 million `float64` samples takes about 0.5 ms.

- **The unit of a reader is fixed when it opens**: It is the channel's unit at that
  time, or one that the reader names. A stream that is open while the channel changes
  keeps its unit, so its numbers never change meaning.
- **A writer names its unit when it opens**, or takes the channel's. The Driver names
  the unit of each input, so a restart cannot label psi as bar. A unit that the channel
  never had gets an entry. It does not change the channel's unit.
- **A unit that cannot convert**: After a person adds a scale, a channel holds volts and
  then psi. A series that cannot convert comes back as stored, with its unit. A read of
  the whole array is an error that names both units, as for text against numbers. A plot
  breaks its line there.
- **No unit against a unit**: The numbers come back as stored, with no error, as today.
- **Wire**: The open requests of the iterator, streamer, and writer (`framer.proto:33`,
  `:52`, `:135`) get a map from channel to unit. The codec sends the unit of a series
  only when it is not the reader's, with an extension flag, as it does for the data
  type.

```python
client.read(tr, "ox_tank_pressure")                # all in the channel's unit, bar
client.read(tr, "ox_tank_pressure", unit="psi")    # all in psi
client.read(tr, "ox_tank_pressure", unit="stored") # the numbers as recorded
client.channels.create(name="pt_1", data_type="float32", unit="psi")
```

### 3.4 Two changes: a new unit, and a wrong label

- **A new unit** (`set_unit`): New data comes in another unit. It moves `unit` to the
  entry with that text, or adds one. Old stretches keep their entry.
- **A wrong label** (`label_unit`): The text was wrong, and the numbers were right. It
  changes the text of one entry, so every stretch that points at it is right at once. No
  segment changes. It also labels key 0, for data from before units.

A first unit on a channel with none converts nothing. The old data stays unlabeled, and
the channel page offers to label it.

### 3.5 What happens to the numbers people wrote

When `unit` changes from one unit to another, the Core writes the old unit into each
record that reads the channel and names no unit for it, in the same transaction:

| Record                    | Where the unit goes                 | Then                                       |
| ------------------------- | ----------------------------------- | ------------------------------------------ |
| Automation                | `units` of the Arc task config, NEW | Its stream opens in psi, also on a restart |
| Calculation               | `units` of the calculation, NEW     | It reads psi, so its results do not change |
| Schematic symbol and cell | `units`, which they have today      | It shows psi, and its redline means psi    |
| Plot axis                 | `units` of the axis, NEW            | It shows psi, with its limits              |

- **Nothing is written before a unit changes**, so most records never hold one.
- **A person moves a record to the new unit**: Its editor says that it reads psi from a
  channel in bar, and offers bar. On a symbol, cell, or axis, a new unit converts the
  numbers of that item in the same edit. In an automation or calculation, the person
  checks each number, since Synnax cannot tell which ones are pressures.
- **The dialog**: `impact` gets a `set_channel_unit` change and a `keep_unit` effect.
  The dialog lists the records that keep psi. It shows only when there is one.
- **An automation that writes the channel**: Its writer opens in the old unit too.
- **Scripts**: The Core cannot see a number in a Python script. An open stream keeps its
  unit, and the next open gets the new one unless the script names a unit. The dialog
  and the docs say this.

### 3.6 Who sets the unit

- **A deploy**: Each input states the unit it sends, on its slot beside its data type
  (PR #14221). That is the `scaled_unit` of its scale, else the unit of its sensor type
  or ICD field, else empty. An empty unit changes nothing. A raw channel takes the raw
  unit, never the one of the slot it copies.
- **A person**, on the channel page, when no task states one. When a task does, the page
  names the task, since its next deploy sets the unit again.
- **A calculation output** has the unit a person gives it.
- **Permission**: Both changes need the right to edit the channel.
- **Files and copies**: A channel file holds the text of the current unit. A copy to a
  linked Core sends `units` before the data.

### 3.7 Screens

A unit shown on a screen is part of the schematic, table, or plot, and only a person who
can edit it can change it. A pick changes only that readout, cell, or axis.

- **Schematics and tables**: The unit changes in edit mode, in the properties or the
  context menu. In view mode it is plain text. A setpoint follows the same rule, and
  sends its command in the channel's unit.
- **Plots**: A plot has no edit mode, so a person who can edit it clicks the unit on the
  axis.
- **Two units on one axis**: The lines draw in the axis unit, which starts as the unit
  of its first channel. A line of another kind or with no unit draws its own number, and
  the axis says so.

Open: A symbol whose hand-typed unit differs from the first unit of its channel. The
default keeps its number as it is today and marks the unit as wrong.

### 3.8 Arc

The compiler gets the unit of each channel in `resolver.toSymbol`, and takes its units
from `x/go/unit`. `ox_tank_pressure > 50psi` then converts, and a unit of another kind
is an error. A bare 50 means the unit that the automation reads in.

An automation that compiled before must not change its meaning. Phase 7 compiles each
Arc in the docs, specs, and examples with and without units, and lists each difference.
Open: An automation whose meaning would change. The default keeps the old meaning until
a person deploys it, and the deploy lists each comparison that changes.

## 4 Not in this design

Units that follow from math, such as a distance over a time, get their own RFC. So do
limits. Unit conversion inside a scale stays in the scale.

## 5 Implementation phases

Each phase lands alone, and `main` works after each one. Until phase 4, the Core refuses
a change from one unit to another, so no reader sees a change that nothing guards. A
first unit and a label fix work from phase 2.

- **Upgrade**: A channel, calculation, and plot from v0.62 get empty units. Migration
  specs start from v0.62.2 data. An older client gets converted numbers and needs no
  change.
- **Specs**: Phase 1 reopens, rewrites, and repairs a store with three units. Phase 3
  switches a unit under an open reader and an open writer, reads across a boundary, and
  reads volts then psi. Phase 4 switches psi to bar under a live abort at 50, restarts
  the Core and the Driver, and shows that it trips at 50 psi and not at 50 bar.
- **Performance**: Phases 1 and 3 measure writes, reads, and streams against `main`,
  with no unit, with one, and with a change in the range.

| Phase | Scope                                     | Touches                                                                                                                                                             | Depends on |
| ----- | ----------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Store a unit number with each segment     | `cesium`, `x/go/telem`                                                                                                                                              | -          |
| 2     | Give a channel a unit                     | `schemas/synnax`, `x/go/unit`, `x/ts/src/unit`, `core/pkg/service/channel`, `core/pkg/distribution/framer`, `core/pkg/api`, `client`, `console/src/feature/channel` | 1          |
| 3     | Read and stream a channel in one unit     | `core/pkg/distribution/framer`, `core/pkg/service/framer`, `core/pkg/transport`, `client`, `pluto/src/telem`, `site/docs`                                           | 2          |
| 4     | Change a unit and keep what people wrote  | `schemas/synnax`, `core/pkg/service`, `core/pkg/api/impact`, `driver/arc`, `client`, `console/src/platform/impact`, `docs/agents`, `site/docs`                      | 3          |
| 5     | Set the unit of a channel at a deploy     | `core/pkg/service`, `driver`, `console/src/platform/task`, `site/docs`                                                                                              | 4          |
| 6     | Pick the unit of a readout, cell, or axis | `schemas/synnax`, `core/pkg/service`, `client`, `pluto/src`, `console/src/feature`, `docs/agents/ux`, `site/docs`                                                   | 4          |
| 7     | Check units in Arc automations            | `arc`, `core/pkg/service/arc`, `core/pkg/service/channel/resolver`, `site/docs`                                                                                     | 4          |
