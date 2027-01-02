# 146 Units

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-29
- **Related**: [RFC 0120 - Channel storage and time](0120-channel-storage-and-time.md),
  [RFC 0121 - Cesium](0121-cesium-segments-and-pointer-log.md),
  [RFC 0143 - Scales](0143-scales.md)

Plan review: 2026-12-29, twice. The stored shape stands. No writer stays open across a
unit that a person changes, no automation gets a sample that it cannot convert, and psi
never turns into psia.

## 0 Summary

A channel gets a unit, such as psi. It works like the data type: the task that feeds the
channel sets it at a deploy, and it can change. Each stretch of data keeps the unit it
was recorded in, and every read gives all of the data in the channel's current unit.

A number that a person wrote keeps the unit it was written in. When a channel goes from
psi to bar, an abort at 50 still trips at 50 psi, and a redline at 800 still means 800
psi, until a person changes them.

The work is eight phases in nine pull requests. Phase 2 takes two: the list of units,
then the unit of a channel.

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

- **Key 0**: The data from before units. It has no text until a person labels it (§3.4).
  A channel created with a unit has no such data, so its unit is the text of key 0.
  `unit` never moves back to key 0 while it has no text, so a later label of the old
  data never covers newer data.
- **Key 65535**: The unit is not known, because a repair lost it (§3.1). It never has an
  entry in `units`: two repairs can lose two units, and one label would cover both. It
  is not the same as no unit: it never converts (§3.3). The one exception is a channel
  whose entries, key 0 included, all have one text, since the lost data can have had no
  other.
- **Entries stay**: The Core never deletes an entry and never uses a key again, since
  stored data points at it. Key 0 counts even when `units` is empty, so the old data of
  a channel from v0.62 stays unlabeled when the channel gets its first unit. Each path
  that adds an entry reads and writes the channel in one Gorp transaction, which holds
  the write lock, so no two get one key.
- **A new key comes from the text**: It is the 32-bit FNV-1a hash of the text, within 1
  to 32767 for the first unit of a channel, and within 32768 to 65533 for each later
  one, above the lowest key with text. When an entry has the key, the new unit takes the
  next free one. So an older copy of a channel, from a backup, does not give the key of
  stored data to another unit, and a new unit never becomes the lowest one with text.
  The first unit keeps its place when it loses its text, but the keys of the later ones
  show no order. The Core refuses a unit when no key is left. Key 65534 stands for a
  unit that a reader names by text and the channel never had (§3.3).
- **Text**: The Core trims it and stores the symbol of a unit that the list knows
  (§3.2), so `PSI ` and `psi` are one unit. Empty text is no unit. The Core takes one
  line of at most 128 characters, because each read of the channel sends the text.
- **Two entries with one text are one unit**, such as psi and old data that a person
  labels psi. Every compare is by unit, never by key, so a read joins them and a plot
  draws one line. A text that a client names means the current entry when that has the
  text, else the highest one that does. A label never moves `unit`, so a person can undo
  it: after a move, new data would sit under the wrong entry.
- **Size**: A channel that never had a unit stores one empty map.
- **Clients**: `APIChannel` gets `unit` as text, and `units` and `unit_key`, the entry
  of new samples, for the channel page. A client writes the two fields only with
  `set_unit` and `label_unit` (§3.4), never with a patch action. The Core alone picks
  the entry: after a `set_unit` it sends both fields to each client as `set` actions.
  Until then, the client that sent the change shows the new text beside the old entry. A
  writer that names a new unit adds its entry with a `label_unit` action (§3.3).
- **Numbers only**: A unit on a channel that holds no numbers, such as text, does
  nothing. The Core accepts it, a change of the data type leaves both fields alone, and
  `APIChannel` gives the text as stored. Every reader ignores the unit of a series with
  no numbers. So the order of a change of the unit and one of the type does not matter,
  and a change back to numbers brings the unit back.

A dated list of units on the channel, with no change to Cesium, was the other option. It
gives late writes and copies the unit of their time, not the one that they came with.
One unit for all of the data of a channel was another, and a change of it would give the
old numbers a new meaning. AVEVA Historian keeps a unit with each version of a tag, the
same shape as this one.

### 3.1 Cesium

A segment stores a `uint16` unit beside its data type. Cesium never reads its meaning.

- **Records**: It takes 2 of the 5 zero bytes after the type code in the log's Create
  record (`cesium/internal/log/record.go`), and bytes 30 and 31 of the checkpoint's
  segment record (`cesium/internal/checkpoint/head.go`, RFC 0121 §5.3). No size changes.
  Both decoders refuse a byte there that is not zero, so a Core without the field cannot
  open a store that uses it. An older store has zeros there, which is key 0, and the
  upgrade from v0.62 writes key 0. So phase 1 can land before or after the first stable
  release of these records.
- **A new unit starts a new segment**, by the rule of the data type. The places that
  compare data types compare units too: `takeOverKey`, `core.create`,
  `core.checkReplace`, and `sameRecord` in `cesium/internal/state`, and `sameSource` in
  `cesium/internal/unary`, so one minimum or average never mixes psi and bar.
- **Rewrites carry it**: `replaceRequest.run` in `cesium/internal/state` copies it from
  the old segment, as it copies the data type.
- **Repair can lose it**: A repair finds the data type and clock of a segment that lost
  both records from the checksum of its blocks (`cesium/internal/place`). The unit stays
  out of the checksum, since a search over it would be 65,536 times longer.
  `repairer.apply` takes the unit from a later rewrite of the segment, if the log holds
  one. Otherwise it writes 65535, and `synnax repair` lists the channel.
- **API**: `WriterConfig` gets `Units`, beside `Types`. `telem.Series` in Go gets
  `Unit`, beside `Clock`. `DB.Units` returns each unit of a channel in a time range with
  the range it covers, and reads no samples, as `DB.Types` does (`cesium/channel.go`).

### 3.2 The unit list

One list holds the units that Synnax knows, for every language: symbol, name, kind,
size, and the other ways people type it. It is an Oracle schema, `schemas/x/unit.oracle`
(NEW):

```oracle
Units const Unit[] = [
    { symbol = "psi", name = "Pounds per square inch", kind = pressure,
      factor = 44482216152605.0, divisor = 6451600000.0, aliases = ["lbf/in²"] },
    { symbol = "°F", name = "Degrees Fahrenheit", kind = temperature,
      factor = 5.0, divisor = 9.0, zero = 32.0, aliases = ["degF"] },
]
```

- **A typed constant in Oracle** (NEW): Oracle generates types today, but no data. A
  constant gives Go and TypeScript the same list, and Oracle checks each value against
  its type. C++ gets it in phase 4, for the local bus of the Driver (§3.3). Apache
  Thrift and Cap'n Proto have typed constants too. A generator for this one list was the
  other option, and each later list would then need one more. Members of an enum with
  the sizes as annotations was a third, but Oracle does not check an annotation, and a
  channel can hold a unit that is not in the list. Python holds text only.
- **Conversion**:
  `(x - from.zero) * (from.factor * to.divisor) / (from.divisor * to.factor) + to.zero`,
  between two units of one kind. The size of a unit is `factor / divisor`, two whole
  numbers, which a float holds exactly. Only the units with π have others. The division
  comes after the product, so 12 °C gives 53.6 °F and not 53.599999999999994. Two units
  whose zeros are one temperature, such as nK and K, convert by the ratio alone, because
  273.15 taken off and added again would swallow a number that small. Two units with one
  size and one zero, such as hPa and mbar, skip the conversion. A spec works out each
  size again from the legal definitions, such as the inch of 25.4 mm.
- **Reductions**: Every size is above zero, so a conversion is a rising line. The
  minimum, the maximum, and the average of the converted samples are the converted
  minimum, maximum, and average of the stored ones.
- **Kinds**: Two units convert only when they measure the same thing. Gauge pressure,
  absolute pressure, and a pressure that does not say which are three kinds, so a gauge
  that reads 50 psi never shows as 50 psia. Two kinds each are force and mass, torque
  and energy, and a temperature and a difference of temperatures. 10 °C is 50 °F, but a
  rise of 10 °C is a rise of 18 °F.
- **Own text**: A unit that is not in the list is kept and shown, and never converts. So
  a missing unit is cheap to add later, and a wrong one is not: a text names one unit or
  none.
- **Text with two meanings** stays out: `C` and `F`, `fps`, `ton`, and `KB`, `MB`, and
  `GB`. The last three are powers of 1,000 in `telem.Size` and of 1,024 in Arc.
- **Text that people use loosely**: A unit names the others that people write for it,
  such as `psi` for psig and psia, `lb` for lbf, and `g` for g₀. Only the check of a
  deploy reads this (RFC 0143), so an input in psi takes a scale in psig. A conversion
  never does.
- **How text is matched**: The exact symbol or alias wins. Else, text of three or more
  characters matches a symbol, an alias, or a name in any case when only one unit fits,
  so `Psi`, `KPA`, and `Millivolt` work. The first `m` or `M` of a symbol counts as
  typed unless the text is all in capitals, because it tells milli from mega: `Mpa` and
  `Mbar` match nothing.
- **Data type**: A conversion works in `float64`. A `float32` series stays `float32`,
  and any other number type becomes `float64`, so a conversion never drops a fraction.
- **Arc** has a list of its own (`arc/go/analyzer/units/registry.go`), with the same
  sizes except `ton`, `KB`, `MB`, and `GB`. A spec compares every other unit of the two.
  Phase 6 makes Arc read its sizes from this list.

### 3.3 Reads and streams

The Core converts for every client, in the distribution layer, because calculations read
below the service layer. One function takes a series and the unit of its reader.

- **History**: It converts where `newStorage` reads Cesium (`iterator/storage.go`).
- **Live samples**: The relay puts one frame in the buffer of every streamer, under one
  mutex. So each streamer converts on its own goroutine, after its filter
  (`relay/streamer.go`), and into a new buffer. A conversion in place would change the
  numbers of every other reader. The relay gets the channel resolver for this.
- **Calculations**: The calculations of a group share one stream (`openStreams`) or one
  read (`openClocks`), and two of them can read one channel in two units. So that stream
  opens as stored, and each calculation converts its own inputs. The history of a
  calculated channel never passes `newStorage`, so that iterator converts after its
  calculations and before its reducer. The reducer joins the two parts of a group that a
  chunk cuts (`reducer.wait`), so it also compares their units. Without both, one
  average could hold volts and psi.
- **The Driver**: Tasks of one Driver pass samples on a local bus, with no Core between
  them (`driver/bypass`). An abort in psi would get bar there. So each writer on the bus
  states its units, with the first unit of each channel, and `Streamer::poll` converts,
  also into a new buffer, since the readers of the bus share one. A spooled segment
  stores the units of its writer beside the data types (`driver/spool`).
- **Cost**: A frame of 1,000 channels in the unit of its reader costs 6 µs, and 1 µs
  when no channel has a unit. A conversion costs 0.1 µs for each series and 1.4 ns for
  each sample, and readers that want the same one each do it. So 50 readers of 1,000
  channels at 1 kHz, with every sample in another unit, take 12% of one core in frames
  of 100 samples.

These rules hold for every reader and writer:

- **The unit of a reader is fixed when it opens**: It is the channel's unit at that
  time, or one that the reader names by text or by key. The Core answers with its key,
  in the ack of the open or, when the reader asks, in the first record of a one-shot
  read, and a reader that opens again by itself names that key. The Driver opens again
  after a restart of the Core, and would get bar without this. A key also survives a
  label fix (§3.4): the reader keeps the numbers that it had. A reader from before the
  channel had a unit reads in the first one that the channel gets, which says what its
  numbers already were. So a later unit converts to that one. A reader in a unit that
  the channel never had names its text, and gets key 65534.
- **The Console follows the channel**: When a unit or its label changes, the Core sends
  a `HistoryChange` for the whole channel, which drops its cached samples today. Its
  `unit_changed` tells it from the change of a recomputed calculation, which moves no
  unit and must not interrupt a stream. The feed then opens its stream of the channel
  again. Until the new stream answers, it drops the frames of the old one, which are
  still in psi, and the next read of the history fills that gap. After a dropped stream,
  the feed reads each channel again before it opens the next one, so it takes a unit
  that changed in the outage. A unit picked on a screen converts at draw time, so the
  cache holds each channel once.
- **A writer names its unit when it opens**, or takes the channel's. It keeps that unit
  until it closes, as it keeps its data types (§3.4). A missing unit never takes the
  unit off a channel: a device can fail to give it for a moment. The Driver names its
  key on each open, beside the data type (`driver/common/data_types.h`), so a restart
  cannot label psi as bar, and a label fix cannot bring the wrong text back. A unit that
  the channel never had gets an entry from `core/pkg/service/framer/writer`. It does not
  change the channel's unit.
- **An integer channel in another unit gives `float64`**: The codec sends the type of a
  series that differs from its channel's, also on a live stream, and every client reads
  it. An automation or calculation reads the channel in the type of its record, so it
  drops the fractions, and an automation warns once, as after a type change (RFC 0120
  §4.6). From phase 7 on, the one whose unit is not the channel's own compiles the
  channel as `float64`. One that runs during the change does so at its next deploy.
- **A unit that cannot convert**: After a person adds a scale, a channel holds volts and
  then psi. A series that cannot convert comes back as stored, with its unit, and the
  codec never joins it to one in another unit (`mergeable`). A read of the whole array
  is an error that names both units, as for text against numbers, and so are an array of
  the stored numbers over two units and a CSV or TDMS file of such samples. From phase 5
  on, a plot breaks its line there, and a readout shows the number in its own unit, with
  no redline. An automation or calculation never gets the sample: its node fails with a
  warning that names both units, and the automation goes on, as it does for text in a
  channel that it reads as a number. An abort at 50 psi then watches nothing, so the
  list of §3.5 lists it before the change.
- **No unit against a unit**: The numbers come back as stored, with no error, as today.
  Two known units still never mix. A channel that went from psi to bar and then to no
  unit has both under a reader with none, and that is the case above. A reader in a unit
  gets samples from after the channel lost its unit with key 65535, since a program that
  loaded the channel before cannot know their key, and would drop them.
- **Wire**: `IteratorRequest` and `StreamerRequest` in `framer.proto` get the units of
  the reader: a text or a key for each channel. Over HTTP, a reader can also ask for all
  as stored, and the Core answers with the keys. gRPC has neither, because its only
  client, in C++, names each unit itself. `WriterConfig` gets a map from channel to
  text, and one to key. The codec sends the unit of a series as it sends its clock:
  once, and again only when it changes. A client from before this phase refuses a frame
  that holds a unit.

```python
client.read(tr, "ox_tank_pressure")                # all in the channel's unit, bar
client.read(tr, "ox_tank_pressure", unit="psi")    # all in psi
client.read(tr, "ox_tank_pressure", unit="stored") # the numbers as recorded
client.channels.create(name="pt_1", data_type="float32", unit="psi")
```

A `create` that finds the channel by its name returns it with its own unit, as it does
with its own data type.

### 3.4 A new unit, no unit, and a wrong label

- **A new unit** (`set_unit`): New data comes in another unit. It moves `unit` to the
  highest entry with that text, or adds one. When the current entry has the text, it
  changes nothing. Old stretches keep their entry.
- **No unit** (`set_unit` with empty text): New data comes in a unit that nobody knows.
  It always adds an entry, so a person can label each such stretch alone. It is a change
  of unit like any other, so each number that a person wrote keeps psi (§3.5), and a
  later change to bar does not move an abort at 50 psi. On a channel with no unit it
  changes nothing.
- **A wrong label** (`label_unit`): The text was wrong, and the numbers were right. It
  names an entry by its key and changes its text, so every stretch that points at it is
  right at once. No segment changes, and a bare number of an automation or a
  calculation, which hold the key (§3.5), goes with its data. A symbol, cell, or axis
  holds text, so a fix of the current unit gives it the new one where it named the old
  one. It also labels key 0, for data from before units, but never key 65535 (§3.0).
  Empty text is a label too: it says that the unit of those numbers was never known.
- **A label fix and a number with a unit**: `ox_tank_pressure > 50psi` compares in the
  unit of the channel, so a fix from psi to bar moves that limit from 50 to 3.45. That
  is the limit that the person wrote, but they must not learn of it at a restart. So a
  label fix makes the list of §3.5 too. It lists each such comparison, and each
  automation or calculation that will not compile, as after a fix from psi to psig. It
  also lists each automation and calculation that kept an earlier unit, when the fix
  changes how its new samples convert. It does not light Redeploy for those, since their
  program stays the same. It leaves out symbols, cells, and axes: each shows its new
  unit itself. A fix back is one more fix, so it also changes a symbol that named the
  other unit on purpose. It lists each output task whose commands now convert in another
  way, and each one that does not take the unit, for which the Core refuses the change.

**Open writers**: A person who sets a new unit says what the next samples are in. A
writer that named no unit would store them under the old one, so the Core refuses the
change of a stored channel while such a writer has it open, as it refuses a delete
(`core/pkg/distribution/framer/writer/claims.go`). It also refuses it while a task that
feeds the channel and states no unit runs by its last status, because the Driver of that
task can be offline. A change to no unit goes on, since it converts no sample. The error
names the writer or the task, and the person stops it, sets the unit, and starts it.
Phase 2 checks the open writers, and phase 7 adds the running tasks. A virtual channel
stores nothing, and no person can stop the writer of a calculated one, so an open writer
never blocks its unit. A label has no such limit, because it changes no key. Neither has
a deploy: until the task restarts, its old writer does send the old unit. Besides, a
channel keeps the unit that a task states (§3.6).

**A calculation**: A new unit on its output says that the calculation now gives that
unit. When the expression has a unit of its own, such as psi from its inputs, the result
converts to the one of the output, and a unit that does not convert is an error. Synnax
works the data out at each read, so all of it is in the current unit, and each
automation of the output keeps the old one (§3.5). The first unit of an output converts
nothing: it says what the results already are, so the calculation gets 65535 for its
output, as an automation does for a channel that it writes (§3.8). A calculation made
for a channel that has a unit converts to it. A later unit of the output changes no
result either: the calculation keeps writing the unit that it was written in, as every
program does (§3.5), and each reader converts. The Core refuses a unit that the results
do not convert to. It also refuses one that gives a calculation of whole numbers a
fraction, since its channel does not hold it, until the expression gives an `f64`.

**A first unit** on a channel with none converts nothing. The old data stays unlabeled,
and the channel page offers to label it. It makes the list of §3.5 too, which names each
output task that states another unit, since its commands had no unit before and would
now convert.

### 3.5 What happens to the numbers people wrote

When `unit` leaves an entry that has text, for another unit or for none, the Core writes
the old unit into each record of this table that uses the channel and names no unit for
it, in the same transaction. It finds a symbol, a cell, and an axis by its link to the
channel, and an automation, module, or calculation by the channels of its last good
compile. An Arc with an error in it keeps that list. A change from no unit that anyone
named is no such change: it gives the channel its first unit (§3.4).

| Record                          | Where the unit goes             | Then                                                       |
| ------------------------------- | ------------------------------- | ---------------------------------------------------------- |
| Automation and Arc module       | `units` of the Arc, NEW         | Its stream opens in psi, also on a restart                 |
| Calculation                     | `units` of the calculation, NEW | It reads psi, so its results do not change                 |
| Schematic symbol and table cell | `units`, which they have today  | It shows psi, and its redline, range, and default mean psi |
| Plot axis with a limit or rule  | `units` of the axis, NEW        | It shows psi, with its limits and rules                    |

- **A plot axis** gets the unit that it draws in, which is that of its first channel
  (§3.7). A change of another channel of the axis writes nothing, and that line
  converts. An axis also gets its unit when a person types a limit or adds a rule, so
  the limit means the same after its first channel is removed. For the same reason, an
  axis with a limit from before its channel had a unit gets the first one of the
  channel.
- **`units` of an Arc and a calculation** is a list of a channel and a `UnitKey`. It is
  not a map, because a map key cannot carry the link to its channel (RFC 0143 §3.6). It
  is on the Arc, not in its task config, because the numbers are in the Arc: a copy, a
  file, and an Arc with no task need it too. The hash of a program holds what the
  program does, and not the units that only guide the compiler. So a label fix marks an
  automation as out of date only when a number in its program changes. From phase 7 the
  hash also holds each unit of the program that is not the first one of its channel. So
  neither a first label nor a change that keeps psi marks it. An automation from before
  its channel had a unit holds key 65535 for it (§3.8), and keeps it: such a program
  reads and writes the channel in its first unit, also after a later change. An Arc that
  imports a name for a channel from a module reads the channel in its own unit, not in
  the one of the module. An automation takes each channel in one unit, so one whose
  module takes a channel in another unit does not compile, and the error names both
  units. The Core sends the units of the program, and of each calculation that it reads,
  beside them. The Driver opens one stream for all of them, and each program converts
  its own samples. A channel of whole numbers streams in the unit that it has now, since
  a whole number that goes to another unit and back can come out one too low.
- **Outputs**: An output task reads its command channel, so bar in place of psi moves
  hardware. It names the unit that it states (§3.6) on each open. The Core refuses the
  change while the config of an output task names the channel and states no unit that
  the new one converts to, whether or not the task runs, and it names the task. It
  refuses a first unit and a label fix too when the task states a unit that they do not
  convert to. It checks this in the transaction of the change. The Driver skips a
  command whose unit does not convert, with a warning.
- **Records that come in later**: A file, a commit of a project, and a copy on a linked
  Core can hold numbers from before the change. An export writes the text of the unit
  that each number is in, and an import writes it into `units` when the channel is in
  another one. It adds the entry when the channel never had that unit. An export names
  each number channel of the program, with empty text when the channel has no unit or
  when its entry is 65535 (§3.8). An import of empty text writes 65535 when the channel
  has a unit by then. A new channel that the file does not name has the unit that it has
  now, since a person can add a line to the program by hand. A file of v0.62 names no
  units, so its import writes 65535 for each channel that the program names and that has
  one.
- **A new channel at the path of a deleted one**: It takes over the links of the old
  one, and its keys can name other units. So the Core matches each entry by its text,
  and adds a unit that the new channel never had. When the new channel has no unit, the
  numbers are taken as they come.
- **The rest follow the channel**: A plot axis with no limit from a person, a log, and a
  video hold no such number. A new scale already drops a tare (RFC 0143 §3.6). A Sift
  stream starts a new config at its next start, as for a type change, and states the
  unit in it. The first unit of a channel states nothing, so its data goes on in the
  channel that Sift has.
- **An automation that writes the channel**: Its writer opens in the old unit too.
- **A person moves a record to the new unit**: Its editor says that it reads psi from a
  channel in bar, and offers bar. On a symbol, cell, or axis, a new unit converts the
  numbers of that item in the same edit. In an automation or calculation, the person
  checks each number, since Synnax cannot tell which ones are pressures. That edit
  (`follow_unit`) only drops the entry of one channel, so a client cannot write a wrong
  key. It has no undo, because an undo would change what each number means with nothing
  on screen.
- **The list**: The unit field of the channel page shows, before the person saves, each
  automation and calculation that needs attention: one that will skip the new samples,
  since they do not convert, one whose own samples do not convert to the new unit, one
  that will not compile, because converted whole numbers become an `f64`, and one that
  cuts the fraction of each converted sample until its next deploy. It also names the
  calculation for which the Core refuses the change. The clients read the same list
  (`/arc/affected-programs`). It uses the check of §3.7, and no dialog opens.
- **Access**: The person needs update on the channel and on each record that gets a
  unit, as for every write (`core/pkg/api/bind/write.go`). Else the Core refuses the
  change and names the record. A label (§3.7) follows the same rule. A writer that names
  the first unit of a channel needs only the right to write, since a screen must never
  stop data, and the Core then changes only the text beside each number.
- **Scripts**: The Core cannot see a number in a Python script. An open stream keeps its
  unit, and the next open gets the new one unless the script names a unit. The docs say
  this.

### 3.6 Who sets the unit

- **A deploy**: Each input and output states its unit, on its slot beside its data type.
  That is the `scaled_unit` of its scale, else the unit of its sensor type or ICD field,
  else empty. The Core works it out each time that it reads the slots, and stores none.
  An output converts its commands, so a deploy gives a command channel only its first
  unit, and refuses one whose unit does not convert. Two inputs of one task that write
  one channel in two units state none. An empty unit changes nothing, because a person
  can have labeled the channel by hand. So when a person removes a scale and the input
  has no unit of its own, such as a Modbus register, the form offers to take the unit
  off the channel. A script takes it off itself, and the docs say so. A raw channel
  takes the unit of its port, else the raw unit of the scale, and never the scaled one.
  The form and the task menu ask for the list of §3.5 before the deploy, once for all
  the tasks of it, and only when a channel gets another unit or the list is not empty.
  The scaled unit joins the hash of the task config (`core/pkg/service/scale/use.go`),
  and so does the unit of each channel after its first. So a change of either shows the
  task as changed, and a first unit or a label fix does not.
- **Another unit at a deploy**: The sensor is another one, or the old text was wrong.
  The question before the deploy offers both: new samples are in bar, which is the
  default, or all of them were, which is a label fix. One choice covers all the channels
  of the deploy. It goes with the deploy, so the list, the units, and the config are one
  transaction. A script gets the default, and can fix the label first.
- **A person**, on the channel page, when no task states one. When a task does, the page
  shows the unit read-only and links to the scale that states it, or to the task when
  its input does. The Core refuses a change away from the stated unit, from a script
  too, and names each such task. It still takes a change or a label fix to the stated
  unit. So one place sets the unit, and the next deploy never undoes an edit. A deploy
  of another task that writes the channel goes through, and the last deploy decides.
- **A calculation output** has the unit a person gives it.
- **Files and copies**: A channel file holds the text of the current unit. A copy to a
  linked Core sends `units` before the data, and reads the numbers as stored.

### 3.7 Screens

A unit shown on a screen is part of the schematic, table, or plot, and only a person who
can edit it can change it. A pick changes only that readout, cell, or axis.

- **Schematics and tables**: The unit changes in edit mode, in the properties or the
  context menu. In view mode it is plain text. A setpoint follows the same rule, and
  sends its command in the unit that its writer named at its open. When its own unit
  cannot convert to that one, it shows and sends in that one. A readout in another unit
  than its channel always shows its unit, also in a cell or beside a sparkline, where a
  narrow readout leaves it out (`docs/agents/ux/symbols.md`).
- **Plots**: A plot has no edit mode, so a person who can edit it clicks the unit on the
  axis.
- **Two units on one axis**: The lines draw in the axis unit, which starts as the unit
  of its first channel. A line of another kind or with no unit draws its own number, and
  the axis says so.
- **What a screen converts from**: The unit that its stream or read opened in, never the
  current one of the channel. The record can change first, and 50 psi would show as 50
  bar until the new stream answers. The key of that unit comes with the samples, and its
  text comes from the record. So a corrected label (§3.4) converts nothing, also on a
  virtual channel, whose samples no read brings again.

A symbol can say bar today on a channel that a person then labels psi. Its typed unit is
only a suffix, so its number, its redline, and the command of a setpoint are all in psi.
A conversion to bar would move the redline and the command, and a typed V would refuse
both, because V does not convert to psi. So when a channel gets a unit while no entry of
`units` has text, the Core writes that unit into each symbol and cell whose typed unit
would convert or refuse the numbers. It keeps a typed unit in which each number stays
the same, such as psi for psig or hPa for mbar, and text that names no unit. A control
follows its command channel before its state channel, since a wrong command is worse
than a wrong number. After psi, no unit, and then bar, the Core writes nothing: the psi
of a symbol is then a unit, and its redline at 800 stays 800 psi. No number, redline, or
command changes, and a label fix (§3.4) corrects both when the channel had the wrong
label. Phase 5 does this once for each channel that has a unit by then, and an import
does it for a file from before phase 5. `Rule.units` of a plot is the same kind of
suffix, beside a position that is in the unit of its axis. The Core writes nothing
there: a plot shows the unit of the axis in place of that text while the axis has one.

### 3.8 Arc

The compiler gets the unit of each channel in `resolver.toSymbol`.
`ox_tank_pressure > 50psi` then converts, and a unit of another kind is an error. Before
phase 6 a channel has no unit, so that 50 is a bare 50. A bare 50 means the unit that
the automation reads in.

Every unit of the list reaches the compiler. The unit of Arc
(`schemas/arc/types.oracle`) is dimensions and one factor, so it holds each unit of a
kind that Arc has. inHg converts, though Arc text has no name for it. That shape cannot
hold the offset of °C, or tell psig from psi, and it does not change here. Such a unit,
and one of a kind that Arc does not have, such as kg/s, is a name with no factor. It
equals only itself. An exponent can be any number with no unit, since `dp ^ 0.5` must
still compile when `dp` gets psi.

One reading converts between °C, °F, and K, as on a screen, so a channel in °C compares
with `300K`. The list gives the zero of each. The result of math does not convert,
because nothing tells a temperature from a difference: 10 °C is 50 °F, and a rise of 10
°C is a rise of 18 °F.

A write in text converts to the unit of the channel, as a write to a variable does:
`p_psi -> p_bar` writes bar. When one of them has no unit, the number goes in as it is.
A graph refuses an edge between two units, and names both, and so does a write of a
whole series.

An automation that compiled before must not change its meaning. The Core compiles it
again when its Driver restarts, so a rule that waits for a deploy is not enough. So the
entry for a channel in `units` of the Arc or calculation sets what the compiler sees:

| Entry | The compiler sees                                                 |
| ----- | ----------------------------------------------------------------- |
| None  | The unit that the channel has now                                 |
| A key | The unit with that key                                            |
| 65535 | No unit: the numbers in the program are from before the first one |

- A save or a deploy writes no entry. The Core writes them in the transaction of the
  change: the first unit of a channel writes 65535 into each program that uses the
  channel and names no unit for it, and a later change writes the old key (§3.5).
- An entry stays when its channel is deleted, so a channel that takes the path does not
  change the program. It goes when the program no longer uses the channel.
- The Core drops the entries of 65535 of a program on its own when the program does the
  same without them. It checks that after a save and after a label. So a calculation
  whose output got the wrong first label converts to its unit once a person corrects the
  label to the unit that the results are in, and then sets the unit to show. A module
  also keeps its entries when a value that it exports would get another unit, because an
  automation that imports the value then converts other numbers.
- Otherwise **Redeploy** asks. It lists each channel that the program then takes in
  another unit, and each number that changes, with its line. The person uses the units
  or keeps the numbers. The entries of a program go together or not at all. A program
  that does not compile with the units keeps them, and the question names each error. A
  deploy by a script keeps them unless it asks for the units (`use_units`), and so does
  a person who may not edit the automation.
- The editor warns at each line that would change, with a fix that keeps the number and
  one that keeps the limit.
- Phase 6 compiles each Arc in the docs, specs, and examples both ways, and lists each
  difference.

## 4 Not in this design

Units that follow from math, such as a distance over a time, get their own design, and
so do limits. Unit conversion inside a scale stays in the scale.

A label covers a whole entry. So a sensor that someone swaps on Monday and labels on
Wednesday leaves two days in the wrong unit, and nothing here corrects a part of an
entry. The stored shape allows it later: a rewrite of the segments of a time range would
give them another key.

## 5 Implementation phases

Each phase lands alone, and `main` works after each one. Until phase 7, the Core refuses
to move a channel that has a unit to another one or to none, so no reader sees a change
that nothing guards. A first unit and a label fix work from phase 2, and a person who
clears the unit on the channel page then empties the label of each entry with that text.
No automation reads a unit before phase 6. It lands in two PRs, for one release: the
second one adds the list that a redeploy and a label fix show. Phase 6 lists the
automations and calculations, and phase 8 the output tasks. Until phase 5, the Console
draws a sample that does not convert as if it did, so phases 3 and 5 ship in one
release. An automation on a Driver still reads such a sample until phase 6, which gives
it the warning of §3.3.

- **Upgrade**: A channel, calculation, Arc, and plot from v0.62 get empty units.
  Migration specs start from v0.62.2 data. The Core lists the channels of each Arc
  before it opens, so that a first unit finds the Arc. A v0.62 client cannot decode a
  frame of this Core, with or without a unit: the first one declares its data types,
  which that client refuses.
- **Specs**: Phase 1 reopens, rewrites, and repairs a store with three units. Phase 3
  switches a unit under an open reader and an open writer, reads across a boundary, and
  reads volts then psi. It fixes a label under an open reader, restarts the Core, and
  shows that the numbers of the reader stay the same. Phase 4 sends bar on the local bus
  to a reader in psi, with the Core up and down. Phase 5 labels a channel psi under a
  symbol that says bar, and shows that its number, redline, and command stay the same.
  Phase 7 switches psi to bar under a live abort at 50, whose input comes from a task of
  the same Driver and from another one. It does the same through a stretch with no unit,
  and from psi to volts, where the automation must warn and not compare. It restarts the
  Core and the Driver, and shows that the abort trips at 50 psi and not at 50 bar. It
  imports an automation from before the change. It stops an output task, tries the
  change, and shows that the Core refuses it, and it tries one under an open writer that
  named no unit.
- **Performance**: Phases 1, 3, and 4 measure writes, reads, and streams against `main`,
  with no unit, with one, and with a change in the range.
- **Rules**: `docs/agents/domain-model.md` says that units wait for a design. Phase 2
  changes that line.

| Phase | Scope                                              | Touches                                                                                                                                                                                                  | Depends on |
| ----- | -------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Store a unit number with each segment              | `cesium`, `x/go/telem`                                                                                                                                                                                   | -          |
| 2     | Give a channel a unit                              | `oracle`, `schemas`, `x/go/unit`, `x/ts/src/unit`, `core/pkg/service/channel`, `core/pkg/distribution/framer`, `core/pkg/api`, `core/cmd/repair`, `client`, `console/src/feature/channel`, `docs/agents` | 1          |
| 3     | Read and stream a channel in one unit              | `core/pkg/distribution`, `core/pkg/service/framer`, `core/pkg/service/sift`, `core/pkg/api`, `core/pkg/transport`, `arc/go`, `x/go/telem`, `client`, `site/docs`                                         | 2          |
| 4     | Keep units on the local bus of a Driver            | `oracle`, `schemas`, `x/cpp`, `client/cpp`, `driver`, `core/pkg/distribution/framer/writer`, `core/pkg/service/framer`, `core/pkg/api/framer`, `core/pkg/transport/grpc/framer`                          | 3          |
| 5     | Show and pick the unit of a readout, cell, or axis | `schemas/synnax`, `core/pkg/service`, `client`, `pluto/src`, `console/src/feature`, `docs/agents/ux`, `site/docs`                                                                                        | 3          |
| 6     | Check units in Arc automations                     | `schemas/synnax`, `arc`, `core/pkg/service/arc`, `core/pkg/service/channel/resolver`, `core/pkg/api/arc`, `driver/arc`, `client`, `console/src`, `site/docs`                                             | 4          |
| 7     | Change a unit and keep what people wrote           | `schemas/synnax`, `arc/cpp`, `core/pkg/distribution`, `core/pkg/service`, `core/pkg/api`, `driver`, `client`, `console/src`, `docs/agents`, `site/docs`                                                  | 5, 6       |
| 8     | Set the unit of a channel at a deploy              | `core/pkg/service`, `driver`, `console/src/platform/task`, `site/docs`                                                                                                                                   | 7          |
