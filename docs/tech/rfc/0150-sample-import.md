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

Status: a proposal for review. No product code exists.

## 1 Motivation

- **Who has the problem**: A test engineer with a file from a data logger, a bench
  instrument, a simulation, or another Core, who wants that data beside the channels
  that Synnax recorded.
- **What they do today**: They write a script. The Console downloads CSV and TDMS
  (`console/src/platform/framer/useDownloadModal.tsx`), but its import takes JSON files
  and project bundles only (`console/src/platform/import/useFileDrop.ts`), and the docs
  say "The Console cannot import samples". The Python client and `sy` have no file
  import either.
- **What goes wrong in a script**: The time zone, the unit of an epoch number, and blank
  cells. Each can store data at the wrong time with no error.

## 2 Vocabulary

- **Source**: One open file as the Console sees it: named columns that give batches of
  cells. CSV and TDMS are two sources (§4.7).
- **Check**: The first full read of the file. It writes nothing.
- **Problem**: A cell or a row that the check cannot import, with its line number.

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

**Step 1: pick the file.** The dialog opens from "Import data" in the command palette
and the menu of a channel folder, or from a `.csv` file dropped on the Console.

```
Data.Import                                            [x]
+--------------------------------------------------------+
|                 Drop a CSV file here                   |
|                  or click to browse                    |
+--------------------------------------------------------+
```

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
| [ ] notes    Left out   | | Time           pressure  te|
|                         | | 14:02:00.000   101.32    21|
| New channels go in      | | 14:02:00.001   101.35    21|
| [Test stand 2        v] | +- Result -------------------+
|                         | | 1,800,000 rows, 3 problems |
|                         | | line 812: "ERR" in temp ...|
|                         | | [x] Leave out 3 cells      |
|                         | | [x] Create range "run-42"  |
+-------------------------+ +----------------------------+
 Checked 100%                          Cancel   [Import]
```

**Step 3: watch it.** Import closes the dialog. A status shows the progress, with
Cancel. It ends as "Imported samples", with the times and a button that opens the range
(§4.5).

```
(o) run-42.csv   Importing samples   62%, 1,118,000 rows   [Cancel]
```

### 4.1 Where the file is read

In the Console, in a web worker of its own, for the browser and the desktop app.

- **Why**: The file is on the user's computer, and the preview and the check need it
  before anything is sent. The writer exists, so the Core keeps one path for samples and
  one set of rules. The binary frames are also smaller than the text (§6).
- **Memory**: The worker reads the file in parts of a few MiB and never holds it whole.
  A `File` from the browser, or from a drop in either app, already reads this way. The
  picker of the desktop app reads a whole file today
  (`console/src/platform/runtime/files.ts`), so it gains a read by position through the
  file handle of Tauri, which needs four more file permissions.
- **Cost**: The import stops when its window closes. The user can continue it (§4.5).

### 4.2 The time column

**Finding it**: The first column whose name is `time`, `timestamp`, `date`, or
`datetime`, in any case. Without one, the first column whose cells all parse as a time
that rises. Without that, the user picks. A logger that writes a date column and a clock
column gets both joined.

| Format        | Example                     | Found by                                |
| ------------- | --------------------------- | --------------------------------------- |
| Unix time     | `1797965163576972001`       | Its size: s, ms, µs, or ns              |
| ISO 8601      | `2026-12-30T14:02:00.001Z`  | Its shape                               |
| Date and time | `12/30/2026 2:02:00.001 PM` | Its shape; the user can type a pattern  |
| Elapsed       | `0.001`                     | Starts near 0; the user types the start |
| None          | A row number, or no time    | The user types the start and the rate   |

- **Precision**: The digits convert as text to integer nanoseconds. A `number` in
  TypeScript loses the last digits of a present-day time in nanoseconds.
- **Day or month first**: A cell with a part above 12 settles it. If the whole file
  leaves both open, the format field stays empty with an error, and Import waits.
- **Zone**: `Z`, an offset, or Unix time settles it, and the field shows why. Otherwise
  the field starts at the display zone of RFC 0134: the project's zone, or that of the
  computer when the project has none or RFC 0134 Phase 8 has not landed. The user can
  change it for this file. It is an input about the file, not a display override.
- **When clocks go back**: One hour of clock times occurs twice. The import takes the
  first instant that is after the row before, so a file that covers the change stays in
  order. A time in the skipped hour of spring moves forward, as RFC 0134 §4.8 sets.

### 4.3 Columns to channels

- **An existing channel**: A header that is the name of exactly one channel of the
  project picks it. When several channels have the name, none is picked, and the field
  lists them with their folders. A video or calculated channel cannot be a target.
- **A new channel**: A header with no match makes a data channel in the folder that the
  user picks. The Core checks its name. All new channels are made in one request when
  Import is pressed, so none exists after a cancel in the dialog.
- **Data type**: An existing channel keeps its type, and a cell that does not fit it,
  such as `300` for `uint8`, is a problem. For a new channel the check proposes
  `float64` for numbers, `int64` when a whole number is too large for `float64` to hold
  exactly, `uint8` for `true` and `false`, and `string` for the rest. The user can
  change it.
- **Unit**: `pressure (psi)` or `pressure [psi]` gives the name `pressure` and the unit
  `psi`. A new channel takes the unit. For an existing channel in another unit, the
  writer names the unit of the file, and reads convert (RFC 0146). A text in brackets
  that is no known unit stays part of the name.
- **Files from Synnax**: A CSV download imports with no change: it has one `time` column
  in nanoseconds, and the import removes the `'` that the download puts in front of
  formula text (`removeFormulaGuard` in `x/ts/src/csv`).

### 4.4 Time groups

RFC 0120 ends index channels, so the import makes none and shows none. It writes
`"time"` and names `timeGroups` at open.

A file with no blank cells is one group. A blank cell means that the channel has no
sample at that time, never 0 or `NaN`. A download of channels with different rates has
many. A declared group is whole, so columns can share a group only when they are blank
on the same rows. The check keeps one hash of the blank rows per column, and columns
with equal hashes form a group. Each batch then holds one write per group, with the
times of the rows that the group has. Storage picks the clocks.

### 4.5 Writing, progress, and failure

The writer opens in `persist` mode with the first time of the file as `start`:

- `persist` sends nothing to streamers, which is principle 3 of §3.
- It claims only the time it has committed, so it can fill the time before the session
  of a task that writes the same channel now. It never takes control from another
  writer.

The import commits every 16 MiB of frames and waits for the answer. This bounds the
memory on both sides, because a WebSocket send does not wait. What is stored is always
the file up to one row, for all its groups, since one commit holds them all.

| Case                         | What happens                                                                                                       |
| ---------------------------- | ------------------------------------------------------------------------------------------------------------------ |
| Cancel                       | The committed rows stay. The status offers "Delete data", which opens that dialog on these channels and times      |
| Connection lost              | It waits, reads the newest stored time of the channels in the time of the file, and goes on with the rows after it |
| Window closed, Core stopped  | The committed rows stay. The same file imports the rest (§4.6)                                                     |
| Disk full, access removed    | It stops with the error of the Core, and the rows stay                                                             |
| File changed since the check | Its size or change date differs: it stops                                                                          |

When it ends, the import makes a range with the name of the file over its times, unless
the user cleared its checkbox. Data from last year is on no live plot, and a range is
how a user finds it.

### 4.6 Bad rows and stored data

| Problem                                                              | Choice in the dialog                                                       |
| -------------------------------------------------------------------- | -------------------------------------------------------------------------- |
| A cell does not parse                                                | "Leave out N cells": the channel has no sample there                       |
| A row has no time, a time that goes back, or a wrong number of cells | "Leave out N rows"                                                         |
| A time repeats                                                       | "Keep the first of N rows", since stored times must rise                   |
| A gap in the times                                                   | None needed. The dialog names the longest gap                              |
| Stored data in the time of the file                                  | "Import only the rows after <newest stored time>", or pick another channel |

- Import starts only when each problem has its choice. A press before that shows the
  error at each one. The dialog lists the first 100 problems, and the counts are exact.
- **Stored data**: Cesium refuses a write that overlaps stored samples, and names the
  channel. The check asks first, with one read per channel for the newest sample in the
  time of the file. "Only the rows after" serves two needs with one rule: a file that
  grows each day, and an import that stopped halfway. The import never replaces data. A
  user who wants that deletes the old data first, in the dialog that asks for it.
- A sample that another writer stores between the check and the write makes the Core
  refuse the commit, and the import stops as in §4.5.

### 4.7 Sources

A source gives the names and hints (type, unit, time) of its columns, and then batches
of cells. The check, the mapping, and the writer know only this model, and each format
is an adapter.

- **CSV**: UTF-8, with or without a byte order mark. It finds the delimiter (comma, tab,
  semicolon), the header line, and the decimal comma, and the user can change each. The
  parser that exists, `parseBlock` in `x/ts/src/csv`, takes one string, so it gains a
  form that takes parts and keeps a quoted field that crosses two of them.
- **TDMS**: Our own reader in TypeScript, for contiguous and interleaved data. Types are
  in the file. The time is a timestamp channel of the group, or `wf_start_time` and
  `wf_increment`. TDMS times are UTC, so the zone needs no choice. Each TDMS group with
  its own time is a time group. A file with raw DAQmx data gets a clear error at first.

### 4.8 Access

Only rights that exist, each checked by the Core as today:

- `create` on the samples (`framer`) of each target channel, as every write needs.
- `create` on `channel`, only when the import makes channels, and on `range` for the
  range. Without the second, the import makes no range and does not fail.
- `retrieve` on the samples of the targets, for the check of stored data. Without it,
  the dialog says that it could not check, and the Core refuses an overlap at the write.

## 5 Prior art

- **PostgreSQL**: [`COPY FROM`](https://www.postgresql.org/docs/current/sql-copy.html)
  stops at the first bad value by default; `ON_ERROR ignore` drops the row and
  `set_null` drops the cell. We take the same default and both choices, but show all
  problems at once.
- **InfluxDB**:
  [`influx write`](https://docs.influxdata.com/influxdb/v2/reference/cli/influx/write/)
  has a `dryrun` command and `--skipRowOnError`. The check is our dry run, and it always
  runs.
- **NI DIAdem**: Its
  [text wizard](https://www.ni.com/en/support/downloads/dataplugins/using-the-text-and-excel-dataplugin-wizards.html)
  has five steps, and the user picks or types the time format. We find the format and
  fit the settings in one dialog. Its saved settings per file type are a later addition
  (§9).
- **TDMS**: The
  [file format](https://www.ni.com/en/support/documentation/supplemental/07/tdms-file-format-internal-structure.html)
  is public, so a reader needs no NI library.

## 6 Measurement

**Not measured yet**: how fast a browser worker parses a CSV file, and how fast the Core
stores the result. The computer was too busy for a fair run, and no Core was at hand.
The claim that §4.1 and open question 3 rest on is therefore open. Phase 4 does not
start before these numbers are here:

- **The test**: A file of 200 MB with a time in nanoseconds and 10 number columns at 1
  kHz (1,916,283 rows), and one with ISO 8601 times (1,828,683 rows). A worker parses
  each in Chromium and WebKit, then writes it with the TypeScript client to a Core with
  in-memory storage, with a commit each 16 frames.
- **What changes the design**: Under 10 MB/s for the parse, a file of 5 GB takes over 8
  minutes for the check alone. Then the parser moves to WebAssembly, or the Core reads
  the file (§7).

Known from the file: a row is 104 bytes as text, and 48 bytes as a frame of `float32`
samples with their time.

## 7 Alternatives

- **The Core reads an uploaded file**: It would survive a closed window. It needs an
  upload route, room for a temporary copy of several GB, a stored job with progress and
  cancel, and a text parser in the process that must stay up. The preview would wait for
  the upload. The source model leaves this open.
- **The Driver or a task reads the file**: The file is seldom on the Driver's computer,
  and a task is for work that repeats. A watched folder is a different feature.
- **Import only in Python**: `pandas.read_csv` and `client.write` already do it in a few
  lines. That is the script this RFC wants to spare the user. The docs will show it for
  jobs that repeat.
- **One commit at the end**: All or nothing is simple to explain. But a connection lost
  at 95% of a file of several GB would lose all of it, and there is nothing to continue.
- **Write while checking**: It saves one read of the file. But it finds row 900,000 bad
  after 899,999 rows are stored, and the blank rows that set the groups are not known at
  open.
- **Replace stored data**: An import that deletes is costly to get wrong and needs the
  `delete` right. The Delete data dialog does it with a clear question.

## 8 Implementation phases

Each phase aims at 200 lines without its specs. Phases 1 to 5 are not visible. The entry
points come in Phase 8, so no user meets an unfinished dialog. Expected tiers: Phases 1
to 5, 9, and 10 are `review/bot`; Phases 6 to 8 and 11 are `review/human`.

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
| 9     | Document sample import                     | `site/docs`                                                       | 8          |
| 10    | Read TDMS files as a sample source         | `console/src/platform/sample-import`                              | 4          |
| 11    | Import TDMS samples from the Console       | `console/src/platform/sample-import`, `site/docs`                 | 8, 10      |

## 9 Out of scope

- **Saved settings per file type**: They would be a new stored shape. The source and the
  settings are plain data, so they can be stored later.
- **Several files at once, and watched folders**.
- **Excel, Parquet, and MATLAB files**: Each is one more source.
- **Bytes and video columns**.

## 10 Open questions

The most important comes first.

1. **Does an import that stops keep the rows it stored?** Recommendation: yes, with a
   button to delete them and a way to continue. All or nothing is the alternative (§7).
2. **Is it right that an import never replaces stored data?** Recommendation: yes for
   the first version. The choices are "only the rows after", or delete first.
3. **Is the browser the right reader for files of several GB?** Recommendation: yes. The
   cost is that the window must stay open.
4. **Does an import make a range by default?** Recommendation: yes, with a checkbox in
   the dialog, on at the start.
5. **Is `float64` the right default for a new number column?** Recommendation: yes. It
   takes twice the disk of `float32`, and it loses nothing that the file holds.
6. **Do repeated times deserve more than "keep the first"?** A logger that prints whole
   seconds at 10 Hz repeats each time 10 times. Recommendation: not now. To spread the
   rows over the second makes up times. The user can import with a start and a rate.
