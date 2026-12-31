# 150 Sample import

- **Author**: Patrick Dotson
- **Date**: 2026-12-31
- **Related**: [RFC 0120 - Channel storage and time](0120-channel-storage-and-time.md),
  [RFC 0134 - Project time zone](0134-project-time-zone.md),
  [RFC 0146 - Units](0146-units.md)

## 0 Summary

A user drops a CSV file on the Console, checks which column is the time and which
channel each other column goes to, and imports the samples. TDMS comes later, through
the same dialog. The Console reads the file in a worker and writes through the client's
writer, so the Core gets no new route, stored shape, or access right. The Console reads
the whole file once before it writes, so a bad row, a wrong time format, or an overlap
with stored data shows before the first sample is stored.

## 1 Motivation

- **Who has the problem**: A test engineer with a file from a data logger, a simulation,
  or another Core, who wants that data beside the channels that Synnax recorded.
- **What they do today**: They write a script. The Console downloads CSV and TDMS, but
  its import takes JSON files and project bundles only. The Python client and `sy` have
  no file import either.
- **What goes wrong in a script**: The time zone, the unit of an epoch number, and blank
  cells. Each can store data at the wrong time with no error.

## 2 Vocabulary

- **Source**: One open file, as named columns that give batches of cells (§4.7).
- **Check**: The first full read of the file. It writes nothing.

## 3 Principles

This design relies on principles 1, 2, 6, 9, 11, and 12 of `docs/agents`, and adds:

1. **Nothing is stored until the whole file is known**: The check finds what the Core
   would refuse in the middle of an import.
2. **Never guess a time in silence**: The dialog shows the format and the zone that it
   found. When two readings of a time are possible, the user picks.
3. **Imported data is history**: It never reaches a live stream, so it starts no Arc
   automation.

## 4 Design

### 4.0 The user flow

**Step 1: pick the file.** "Import data" in the command palette or in the menu of a
channel folder opens the dialog. So does a `.csv` file dropped on the Console.

**Step 2: check the settings.** One dialog of cards, as Download data. The preview shows
at once from the first 1 MiB. The check runs behind it, and its results fill in.

```
Data.Import                                            [x]
+- Columns ---------------+ +- Time ---------------------+
| 11 columns, 2 new       | | Column  [time           v] |
| [x] pressure -> tank.pt1| | Format  [Unix, ns       v] |
|     psi, float32        | | Zone    UTC, from the file |
| [x] temp  -> New channel| | Dec 30 14:02 -> 14:32 CST  |
|     degC, float64       | +- Preview ------------------+
| [ ] notes    Left out   | | 14:02:00.000   101.32    21|
| New channels go in      | | 14:02:00.001   101.35    21|
| [Test stand 2        v] | +- Result -------------------+
|                         | | 1,800,000 rows, 3 problems |
|                         | | [x] Leave out 3 cells      |
|                         | | [x] Create range "run-42"  |
+-------------------------+ +----------------------------+
 Checked 100%                          Cancel   [Import]
```

**Step 3: watch it.** Import closes the dialog, and a status shows the progress:
"Importing samples, 62%, 1,118,000 rows", with Cancel. At the end, a button opens the
range (§4.5).

### 4.1 Where the file is read

In the Console, in a web worker of its own, for the browser and the desktop app.

- **Why**: The file is on the user's computer, and the preview and the check need it
  before anything is sent. The Core keeps one path and one set of rules for samples.
- **Memory**: The worker reads the file in parts and never holds it whole. A `File` from
  the browser, or from a drop in either app, reads this way. The picker of the desktop
  app reads a whole file today (`console/src/platform/runtime/files.ts`), so it gains a
  read by position, which needs four more file permissions of Tauri.
- **Cost**: The import stops when its window closes. The user can continue it (§4.5).

### 4.2 The time column

**Finding it**: The first column that holds dates, or Unix times between 1990 and 2100.
A column named `time`, `timestamp`, `date`, or `datetime` goes first. An elapsed time
looks like a row number, so the user always picks that format. A date column and a clock
column get joined.

| Format        | Example                     | Found by                               |
| ------------- | --------------------------- | -------------------------------------- |
| Unix time     | `1797965163576972001`       | Its size: s, ms, µs, or ns             |
| ISO 8601      | `2026-12-30T14:02:00.001Z`  | Its shape                              |
| Date and time | `12/30/2026 2:02:00.001 PM` | Its shape; the user can type a pattern |
| Elapsed       | `0.001`                     | The user picks it and types the start  |
| None          | A row number, or no time    | The user types the start and the rate  |

- **Precision**: The digits convert as text to integer nanoseconds, since a `number` in
  TypeScript cannot hold them all.
- **Day or month first**: A cell with a part above 12 settles it. If the whole file
  leaves both open, the format field stays empty with an error, and Import waits.
- **Zone**: `Z`, an offset, or Unix time settles it, and the field shows why. Otherwise
  the field starts at the display zone of RFC 0134, or at that of the computer before
  its Phase 8 lands. The user can change it for this file.
- **When clocks go back**: One hour of clock times occurs twice. For the first row in
  that hour, the user picks one of its two readings. Each later row takes the first
  instant after the row before. A time in the skipped hour of spring moves forward.

### 4.3 Columns to channels

- **An existing channel**: A header that is the name of exactly one channel of the
  project picks it. When several channels have the name, the field lists them with their
  folders. A column that names a calculated or video channel starts as left out.
- **One column per channel**: Two columns with one target, or two new channels with one
  name, show an error at both until the user changes one or leaves it out.
- **A new channel**: A header with no match makes a data channel in the folder that the
  user picks. The Core checks its name. All new channels are made in one request when
  Import is pressed, so none exists after a cancel in the dialog.
- **Data type**: An existing channel keeps its type, and a cell that does not fit it,
  such as `300` for `uint8`, is a problem. For a new channel the check proposes
  `float64` for numbers, `int64` when a whole number is too large for `float64` to hold
  exactly, `uint8` for `true` and `false`, and `string` for the rest. The user can
  change it.
- **Unit**: `pressure (psi)` or `pressure [psi]` gives the name `pressure` and the unit
  `psi`. Text in brackets that is no known unit stays in the name. A new channel takes
  the unit. For an existing channel, the writer names the unit of the file, and reads
  convert (RFC 0146). With no unit in the header, the row says "psi, from the channel",
  and the user can change it.
- **Files from Synnax**: The import removes the `'` that a CSV download puts in front of
  formula text, and `temp (1048577)` picks the channel with that key if its name is
  `temp`. A download names no units, so the unit in the row above matters.

### 4.4 Samples and time groups

RFC 0120 ends index channels, so the import makes none and shows none. It writes
`"time"` and names `timeGroups` at open.

**One rule says which cells are samples.** A cell is a sample when it is not blank, it
parses, its row stays in, and its time is after the newest stored time of its channel in
the time of the file. The dialog counts the other cells, which are left out.

- **Blank**: An empty cell with no quotes is blank, never 0 or `NaN`. A quoted `""` is
  an empty string, as in a CSV download.
- **`NaN`**: A TDMS download fills a gap in a float channel with `NaN`, and nothing
  tells it from a stored one. A checkbox, "Leave out NaN", starts on for TDMS and off
  for CSV.
- **Groups**: A declared group is whole, so columns share a group only when they have
  samples on the same rows. The check keeps one hash of those rows per column, and equal
  hashes form a group. Each batch holds one write per group.

### 4.5 Writing, progress, and failure

The writer opens in `persist` mode, with auto-commit off and with no `start`:

- `persist` sends nothing to streamers, which is principle 3 of §3.
- It claims only the time that it writes, from the first write of each group. So it can
  fill the time before the session of a task that writes the same channel now, and it
  never takes control from another writer.

The import commits after each 16 MiB of samples and waits for the answer, which bounds
the memory on both sides. Cesium commits the groups one by one, so a failed commit can
leave some groups ahead of others. The rule of §4.4 covers this, because it looks at
each channel alone. So there is one way to go on: **Continue** runs the check again and
imports what is left.

| Case                                                            | What happens                                                                                                                                 |
| --------------------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------- |
| Cancel                                                          | The committed samples stay. Once the writer has closed, the status offers "Delete data", which opens that dialog on these channels and times |
| Connection lost, disk full, access removed, or a refused commit | It stops with the error, the committed samples stay, and the status offers Continue                                                          |
| Window closed                                                   | The committed samples stay. The same file imports the rest                                                                                   |
| File changed since the check                                    | Its size or change date differs: it stops                                                                                                    |

A Core can still finish the last commit of a lost connection when the user continues. It
then refuses the overlap, and the next Continue finds those samples stored.

When it ends, the import makes a range with the name of the file over its times, unless
the user cleared its checkbox. Old data is on no live plot, but a range shows it.

### 4.6 Bad rows and stored data

| Problem                                                              | Choice in the dialog                                                      |
| -------------------------------------------------------------------- | ------------------------------------------------------------------------- |
| A cell does not parse                                                | "Leave out N cells": the channel has no sample there                      |
| A row has no time, a time that goes back, or a wrong number of cells | "Leave out N rows"                                                        |
| A time repeats                                                       | "Keep the first of N rows", since stored times must rise                  |
| A gap in the times                                                   | None needed. The dialog names the longest gap                             |
| Stored samples in the time of the file                               | "Leave out N cells up to the newest stored time", or pick another channel |

- Import starts only when each problem has its choice. A press before that shows the
  error at each one. The dialog lists the first 100 problems, and the counts are exact.
- **Stored data**: The check reads the newest sample of each target in the time of the
  file, since Cesium refuses an overlap. The import never replaces data. A user who
  wants that deletes the old data first.

### 4.7 Sources

A source gives the names and hints (type, unit, time) of its columns, and then batches
of cells. The check, the mapping, and the writer know only this model, and each format
is an adapter.

- **CSV**: UTF-8. It finds the delimiter, the header line, and the decimal comma, and
  the user can change each. `parseBlock` in `x/ts/src/csv` takes one string and gives
  `""` and a blank as one value. It gains a form that tells them apart and takes parts,
  where a quoted field, a `\r\n`, or a character of several bytes can cross two parts.
- **TDMS**: Our own reader in TypeScript. Types are in the file. The time is a timestamp
  channel of the group, or `wf_start_time` and `wf_increment`, always in UTC. Columns
  share a time group only inside one TDMS group. Raw DAQmx data gets a clear error.

### 4.8 Access

Only rights that exist, each checked by the Core as today:

- `create` on the samples (`framer`) of each target channel, as every write needs.
- `create` on `channel` and on `range`, only when the import makes one. Without the
  right on `range`, it makes none and does not fail.
- `retrieve` on the samples of each target, since the check and Continue need the newest
  stored sample. Without it, the channel shows an error, and Import waits.

## 5 Prior art

- **PostgreSQL**: [`COPY FROM`](https://www.postgresql.org/docs/current/sql-copy.html)
  stops at the first bad value, unless `ON_ERROR` drops the row or the cell. We take
  both choices, but show all problems at once.
- **InfluxDB**:
  [`influx write`](https://docs.influxdata.com/influxdb/v2/reference/cli/influx/write/)
  can test a file without a write. Our check does this, and it always runs.
- **NI DIAdem**: Its
  [text wizard](https://www.ni.com/en/support/downloads/dataplugins/using-the-text-and-excel-dataplugin-wizards.html)
  has five steps, and the user sets the time format. We find it, in one dialog.

## 6 Measurement

A worker read a 200 MB file of one time and 10 number columns as §4.1 sets, and
converted it to nanoseconds and `float64`. A second run also wrote it with the writer of
§4.5 to a local Core that stores in memory. Medians of three runs on an Apple M3 Max:

| Browser  | Time in the file | Read             | Read and write   |
| -------- | ---------------- | ---------------- | ---------------- |
| Chromium | Unix nanoseconds | 1.04 s, 192 MB/s | 1.92 s, 104 MB/s |
| Chromium | ISO 8601         | 1.49 s, 134 MB/s | 2.37 s, 84 MB/s  |
| WebKit   | Unix nanoseconds | 1.03 s, 194 MB/s | 2.10 s, 95 MB/s  |
| WebKit   | ISO 8601         | 2.16 s, 93 MB/s  | 2.47 s, 81 MB/s  |

At these rates, a 5 GB file takes under a minute to check and about a minute to import.
A network or a disk can be slower. The parser stays in the worker.

## 7 Alternatives

- **The Core reads an uploaded file**: It would survive a closed window. It needs an
  upload route, room for a copy of several GB, a stored job, and a text parser in the
  process that must stay up. The source model leaves this open.
- **Import only in Python**: It is the script that this RFC spares the user.
- **One commit at the end**: A connection lost at 95% of a large file would lose it all.
- **Write while checking**: It saves one read, but finds a bad row late, after most rows
  are stored, and the time groups are not known at open.
- **Replace stored data**: A wrong delete is costly and needs the `delete` right.

## 8 Implementation phases

Each phase aims at 200 lines without its specs. The entry points come in Phase 8, so no
user meets an unfinished dialog. Expected tiers: Phases 6 to 8 and 10 are
`review/human`, and the others are `review/bot`.

| Phase | Scope                                      | Touches                                                           | Depends on |
| ----- | ------------------------------------------ | ----------------------------------------------------------------- | ---------- |
| 1     | Parse a CSV file in parts                  | `x/ts/src/csv`                                                    | -          |
| 2     | Find and parse time formats in text        | `x/ts/src/telem`                                                  | -          |
| 3     | Read a picked file by position             | `console/src/platform/runtime`, `console/src-tauri/capabilities`  | -          |
| 4     | Check a CSV file of samples in a worker    | `console/src/platform/sample-import`                              | 1, 2, 3    |
| 5     | Write a checked file and continue it       | `console/src/platform/sample-import`                              | 4          |
| 6     | Build the import dialog with time settings | `console/src/platform/sample-import`                              | 4          |
| 7     | Map file columns to channels and units     | `console/src/platform/sample-import`                              | 6          |
| 8     | Import CSV samples from the Console        | `console/src/platform/import`, `console/src/feature`, `site/docs` | 5, 7       |
| 9     | Read TDMS files as a sample source         | `console/src/platform/sample-import`                              | 4          |
| 10    | Import TDMS samples from the Console       | `console/src/platform/sample-import`, `site/docs`                 | 8, 9       |

## 9 Out of scope

Saved settings per file type (a new stored shape), several files at once, watched
folders, bytes and video columns, and Excel, Parquet, and MATLAB files.

## 10 Open questions

1. **Does an import that stops keep the samples it stored?** Recommendation: yes, with a
   button to delete them and one to continue.
2. **Is it right that an import never replaces stored data?** Recommendation: yes for
   the first version. The user leaves out those cells, or deletes the old data first.
3. **May the window have to stay open for the whole import?** Recommendation: yes. The
   browser is fast enough (§6), and Continue imports the rest after a closed window.
4. **Does an import make a range by default?** Recommendation: yes, with a checkbox.
5. **Is `float64` the right default for a new number column?** Recommendation: yes. It
   takes twice the disk of `float32`, and it loses nothing that the file holds.
6. **Do repeated times deserve more than "keep the first"?** A logger that prints whole
   seconds at 10 Hz repeats each time 10 times. Recommendation: not now. To spread the
   rows makes up times. The user can import with a start and a rate.
