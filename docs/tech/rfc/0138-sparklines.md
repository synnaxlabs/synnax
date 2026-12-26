# 138 Sparklines

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-23
- **Related**:
  [RFC 0124 - Search palette results and actions](0124-search-palette-results-and-actions.md),
  [RFC 0131 - Schematic design language](0131-schematic-design-language.md)

Plan review: 2026-12-23, the shape holds. Its findings on the read order and the public
shape are in §3.2, which was rewritten after it.

## 0 Summary

A table's value cell can draw the last two minutes of its channel beside its number, and
the search palette shows the same small plot for the channel it highlights. Both ask the
client's feed for about one hundred points of a window, with the `points` limit. That
limit now keeps its promise for a short live window: the Core reduces the history, and
the client folds live samples in as they stream. The work ships in two pull requests:
tables, then the palette.

## 1 Motivation

A number alone does not say if a pressure is steady, climbing, or noisy. Today an
operator opens a line plot to learn that, and a person who searches for a channel picks
it by name alone.

The samples a small plot needs are few, but no read gives them cheaply. The `points`
limit drew a dynamic window of up to 131 s from raw samples only (`Plot.rawFrom`,
`client/ts/src/framer/cache/plot/plot.ts`), whatever point count it was asked for.

These are the costs on a local Core that keeps its data in memory, on 2026-12-23. Bytes
hold on any machine. Times are a best case, because the Core used no disk and no
network.

| Case                                   | `points` limit                   | Reduced read     |
| -------------------------------------- | -------------------------------- | ---------------- |
| 100 channels at 1 kHz, 2 min           | 43 MB, and more after first draw | 0.2 MB           |
| The same, with a window over 131 s     | 23 MB                            | 0.2 MB           |
| One channel at 10 kHz, 2 min           | 22 MB                            | 3 kB, 5 ms       |
| A calculated channel, 2 min            | not measured                     | 3 kB, 8 to 16 ms |
| Palette: arrow held through 90 results | 5.4 MB                           | 26 kB, one read  |
| Palette: 15 results, one each 200 ms   | 12.2 MB                          | 0.3 MB, 15 reads |

Scripts measured the reduced read with the public client calls, at 100 to 200 points for
each channel, because the build does not exist yet. The palette figures include the
value's stream and the wait of §3.4. The script held the arrow key with no delay before
the first repeat, so a real keyboard opens one more preview. A value cell already
streams every live sample of its channel, 0.42 MB/s for 100 channels at 1 kHz, so a
sparkline on that channel adds no live traffic. Each extra channel (§3.0) adds a stream
of raw samples and reads of its own.

## 2 Principles

1. **Cost follows pixels, not sample rate**: No raw history leaves the Core for a
   sparkline, and the client keeps spans, not samples.
2. **The number comes first**: The line never hides or delays the number. The number
   moves only when a person shows the sparkline or picks another position.
3. **A key press never waits**: The palette shows a result's facts at once, and reads
   samples only for a result that a person stops on.
4. **A quiet signal looks quiet**: Noise never fills the height of the cell.
5. **Nothing changes until it is asked for**: A saved table draws as before, and a
   window with no sparkline does no new work.

## 3 Design

### 3.0 The value cell

The sparkline is a setting of the value cell, not a new cell type. The Style tab of the
cell gets a "Sparkline" section. While the sparkline is visible, it also gets a "Value"
section, with a picker of nine places for the number.

| Setting        | Choices                                                 | Default     |
| -------------- | ------------------------------------------------------- | ----------- |
| Visible        | on, off                                                 | off         |
| Position       | nine places: left, center, right by top, center, bottom | left center |
| Overlay        | on, off                                                 | off         |
| Style          | line, line and fill                                     | line        |
| Redline        | on, off                                                 | off         |
| Time span      | 1 s to 1 h                                              | 2 min       |
| Extra channels | up to four numeric channels, drawn as gray lines        | none        |

- A table cell centers its number today. While the sparkline is visible, the number sits
  at its position, so the default moves it from the center to the left. Hiding the
  sparkline puts it back.
- With overlay on, the line fills the cell behind the number and is lighter.
- With overlay off, the line takes the free space beside a left or right number, or
  above or below a top or bottom one. With no free space, as with a centered number or a
  small cell, it draws behind.
- The vertical scale is automatic. It has no setting. A move smaller than one step of
  the number's last digit never fills the height, and noise fills at most a quarter.
- Redline tints the zones of the cell's existing redline where the scale reaches them.
  The cell shows the same redline in a bar under the number and the line, so its color
  never sits behind either.
- The line ends at the newest sample, not at the clock, so a stopped signal keeps its
  last picture and dims with the stale number.
- A stretch with no samples breaks the line when it is longer than three spans (§3.2).
  When most points of the channel lie further apart than a span, the limit is eight
  times their usual distance instead. A slow channel then draws one line, not a break at
  each sample.
- Extra channels share one vertical scale with the cell's channel, so they suit channels
  of one unit.

### 3.1 The stored shape

The value cell gets one group in `schemas/synnax/versions/table/v7.oracle`:

```text
Sparkline struct {
    visible         bool                = false
    value_location  spatial.LocationXY  = { x = left, y = center }
    overlaid        bool                = false
    style           SparklineStyle      = line      // line | area
    redline_visible bool                = false
    time_span       telem.TimeSpan      = 2m        // 1s to 1h
    channels        channel.Key[]       = []        // read, use, weak
}

value { ...  sparkline Sparkline = {} }
```

- The group is never absent, as `redline` is on the same cell. A person who hides the
  sparkline and shows it again finds the same settings.
- `value_location` applies only while the sparkline is visible. Version 7 imports
  `schemas/x/versions/spatial/v0` for its type, and writes the default with the enum
  members, as `schemas/synnax/versions/schematic/v9.oracle` does.
- A stable release has shipped table versions 0 to 6, not 7, so version 7 takes the
  group in place, with no new version. The upgrade from version 6 sets the defaults of
  the group (`core/pkg/service/table/versions/v7/migrate.go`). If a release ships
  version 7 first, the group goes into version 8.
- `time_span` stops at 1 h because the Core reads every sample of the span to reduce it:
  100 channels at 1 kHz hold 360 million samples in 1 h. §3.5 sets a time limit for that
  case, and the build meets it. A cap is easy to raise later and hard to lower.
- Oracle refuses a length rule on a list (`oracle/analyzer/validate_domains.go`), so the
  form takes at most four extra channels, and a cell that holds more draws the first
  four.
- A deleted extra channel leaves its weak key and draws no line, as other cell links do.

### 3.2 The `points` limit

A sparkline asks for its channel with the request that `feed.subscribe` has today
(`client/ts/src/framer/subscription.ts`):

```ts
feed.subscribe({
  keys: [pressure],
  window: { variant: "dynamic", timeSpan: TimeSpan.minutes(2) },
  limit: { variant: "points", count: 128, aggregation: "min_max" },
});
```

**The contract**: `points` promises "about `count` points", and today it breaks that
promise for a live window of up to 131 s (§1). It now holds for every window. The words
are those of a one-time read, `client.read` with a `limit` reduction, in TypeScript and
in Python. The result is the `Snapshot` of today: `series`, `time`, `status`, and `end`.

**The line plot** needs more than points: every raw sample at the live end, and a view
that moves. It gets a limit of its own, `plot`, which takes the four options that only a
line plot uses:

```ts
interface PointsLimit {
  variant: "points";
  count: number;
  aggregation: Aggregation;
}

interface PlotLimit {
  variant: "plot";
  count: number;
  aggregation: Aggregation;
  view?: TimeRange;
  bound?: TimeRange;
  extremesKept?: boolean;
  settling?: boolean;
}
```

- `plot` is the `points` code of today under a new name, with no change in behavior.
  `cache/points` moves to `cache/plot`. Its callers are the three requests in
  `pluto/src/telem/aether/remote.ts`. The XY request passes none of the four options, so
  its return type, `PlotRequest`, is what keeps it on `plot`.
- `stretches`, `streaming`, and `timeStatus` of the `Snapshot` belong to `plot`.
- The feed exists only in TypeScript, and no client docs show it.

A sparkline subscribes twice: `average` for its line and `min_max` for its band. It
draws once both have landed, and keeps the average inside the band. An extra channel
subscribes once, for its average.

**How `points` works** (`client/ts/src/framer/cache/points`): the window splits into
equal spans with edges fixed in time, one for each point of an `average` and one for
each two points of a `min_max` (`client/ts/src/framer/cache/spans`). Fixed edges keep
the shape of a span while the line moves, and let cells that open together ask for the
same range.

1. **Stream, then read.** It opens the stream, waits for the Core's ack, reads the
   window reduced, and draws. Once the channel's commit point (`store.commitPoint`)
   passes the end of that read, it reads the part that was not committed again, for
   samples that were written before the ack and committed after the read.
2. **One operation.** The first read, the late read, and every repair do the same thing:
   read a range, and replace what earlier reads gave its spans. A minimum or maximum can
   then go away after a history change.
3. **Fold.** Each streamed sample goes into its span, and no raw sample stays. A span
   keeps what it read apart from what it streamed. The minimum and maximum use both. The
   average uses the side with more samples, so a sample that arrives twice does not bias
   it.
4. **Repair.** The store reports each history change, the frames the stream missed, and
   a stream that opens again (`store.onInvalidate`). It names a range, and only that
   range reads again. A change that lands during a read reads after it.

- The Core groups by sample count, not by time (`x/go/telem/reduce.go`). The read asks
  for two groups for each span, and each group goes into the span that holds its middle.
- Reads of one range, count, and aggregation share one request, in a batch of 50 ms like
  the one of `tile.Reader`. When a shared request fails, each channel reads alone, so
  one refused channel does not blank the others.
- A dynamic window ends at the newest sample. The first read covers a tenth of the
  window more, and when the newest sample is older than that, the missing start reads
  too. A window with no samples reads the newest stored sample, then the window that
  ends there.
- The spans are flat columns, not an object for each span, which holds a third of the
  memory.
- The Core refuses to read a calculation over virtual channels. Its line fills from the
  stream only, as `latest` does.
- No signal names a history change of a calculated channel, so an old value stays in its
  line until the span slides out.

Rejected: a new `summary` limit is a second way to ask for about `count` points, with a
result format of its own. A flag on `points` for raw samples leaves the four options of
the line plot on a request that cannot use them. A reduced stream from the Core would
serve every language, but it changes the wire and saves nothing here, because the number
beside the line streams every sample.

### 3.3 Drawing

- `pluto/src/vis/sparkline` draws on the Aether worker, on the 2D canvas the table
  already has. It opens no WebGL context. Browsers allow only a few.
- `Value` (`pluto/src/vis/value/aether/value.ts`) owns the sparkline, as it owns its
  fade. It knows the width of the number, so it can place the line beside it, and it
  draws the line, then the number. A separate Aether component was rejected: the main
  thread would then have to guess the size of the number.
- The telemetry source is `ChannelPoints` in `pluto/src/telem/aether`, beside
  `ChannelData`. It subscribes when the cell first lays out. A cell that has not been on
  screen reads nothing. A cell that was shown and then hidden keeps its stream, as its
  number does.
- The number of spans is the plot's width over 1.5 px, rounded up to 64, 128, 256, or
  512, so dragging a column edge reads again at most once per step.
- `Value` placed a number at the left or center of its box, at middle height only. It
  gains the right, the top, and the bottom.
- The line moves by whole device pixels, so a line at rest does not shimmer.
- The line is the average, over a band from the minimum to the maximum, so a spike of
  one sample shows in the band and does not bend the line.

### 3.4 The palette

- The pane of a channel that opens in a plot shows its newest value and a plot of its
  last 2 min of data, edge to edge above the facts. A channel that opens in a log or a
  video view shows no plot. That leaves out a numeric virtual channel that no
  calculation writes: it stores no samples, so it has no last 2 min to show. A user who
  may not read the data of the channel sees no plot either. The two are one `Value` with
  a sparkline, as in a table, in a worker view of its own (`value.View`), because the
  pane has no table to draw it.
- Labels name the ends of the line: "2 min ago" and "Now". The plot of a channel that
  stopped ends at its newest sample, so it shows clock times there, and the age of that
  sample at the top right. Its number takes the warning color and its line dims, as in a
  table. Hairlines name the highest and the lowest value on the line.
- The plot and its number take 44% of the pane between the name and the actions, at
  least 156 px, whatever the channel holds. A long calculation wraps and fades below
  them. In the pane under the list, they take the left half and the facts take the
  right.
- **Wait for a stop**: The name, folder, and facts show at once. The plot's space is
  held open, so nothing shifts. The plot mounts once the same result has been
  highlighted for 150 ms. A result that a person passes creates no canvas, no read, and
  no stream change. The system waits before it repeats a held key, so a hold can open
  two previews: one of the second result, and one of the last.
- **Typing opens few previews**: A person can pause for longer than 150 ms between
  letters, so a letter that changes the top result can open one preview. A result that
  stays highlighted keeps its plot. A longer wait after a letter was rejected: it saves
  about 35 kB, and the pane would have to know what moved the highlight.
- **One preview for each stop**: A preview reads the channel's newest value and the
  window of §3.2, at most about 35 kB in all at 512 spans. A read that comes back for a
  result no longer shown is dropped. Reads are not cancelled, and earlier previews are
  not kept: a second look reads again. The feed holds a closed stream for 5 s, so going
  back and forth does not change the stream.
- **No spinner**: The line appears when it arrives, inside the limit of §3.5. A channel
  with no samples says "No data yet", and one that writes only NaN says so.
- The dialog sits above the window's canvases, so it needs a surface of its own.
  `Canvas` gets a 2D-only form: its context lists only the two 2D canvases, never asks
  for WebGL, and fails loudly if a line plot is put in it. That context is a type of its
  own with no `gl`, not a stub, and it works in both ways that `Canvas` hands its
  surfaces to the worker. Opening WebGL on first use was rejected, because each surface
  compiles its line programs and reports a missing GPU when it opens.
- `Canvas.useRegion` measured from the first canvas on the page
  (`pluto/src/vis/canvas/Canvas.tsx`), so a part in a second canvas got the wrong
  origin. Phase 2 makes it measure from the canvas that holds the part, and throw when
  there is none.

For channels only, this replaces principle 5 and §5.4 of RFC 0124, the live values line
of its §3, and the "no live data" line of `docs/agents/ux/shell.md`.

### 3.5 Limits the build must meet

| Measure                                                            | Limit                                |
| ------------------------------------------------------------------ | ------------------------------------ |
| Open a table with 100 sparklines on 1 kHz channels, 128 spans each | 1 MB read, gap reads included        |
| First lines of 100 sparklines at 1 kHz over 1 h, read from disk    | 2 s, or the cap drops to 10 min      |
| Client memory kept for each line of 128 spans                      | 50 kB                                |
| Lay out and draw 100 sparklines                                    | 2 ms a frame on an M-series Mac      |
| From a stop on a result to its line, on a local Core               | 300 ms, the 150 ms wait included     |
| Hold an arrow key through 90 results                               | at most two previews, no extra WebGL |
| Type a name of ten letters                                         | at most ten previews, about 350 kB   |
| Time a key press waits on a preview                                | none                                 |
| A table with no sparkline against `main`                           | no change past noise                 |

`client/ts/src/framer/cache/spans/spans.bench.ts` pins the fold beside the benches of
the other limits. Specs pin the read counts, because those do not depend on the machine.

The build of Phase 1 measured these on 2026-12-23, on a Mac busy with other work: 0.3 to
0.5 MB, 0.7 to 1.9 s with the file cache warm, 1.9 ms a frame, and 39 kB. The memory
limit was 10 kB before the build, which was too low: the points and their stamps alone
take 6 kB. The 1 h read was then measured with a cold cache. The file cache was dropped
before each of six reads: it held 0 MB of the data before a read and all 1.5 GB after
it. The lines took 0.65 to 0.73 s, against 0.50 to 0.56 s warm in the same session, so
the cap stays at 1 h. The first warm times are higher, probably because of the other
work on the Mac. A slower disk takes longer in proportion.

The build of Phase 2 measured these on the same day. A preview read 28 to 34 kB. The
limit for ten previews was 200 kB before the build, which counted 256 spans, but a wide
pane asks for 512. A name of ten letters opened one preview at 120 ms and at 260 ms a
letter. An arrow held through 31 results opened two previews and no WebGL context, with
no task over 50 ms. A stop took 233 to 264 ms to show the line of a live channel, and
349 to 381 ms for a stopped one, which is over the limit. The client finds the window
empty, then finds the newest sample, then reads the window that ends there, and each
read waits 50 ms to join others. That wait stays, because it makes one read of the 100
sparklines of a table.

## 4 What this RFC does not cover

- Sparklines on schematics: RFC 0131 phase 40 adds them with its own stored flag, and
  reuses the `points` limit and `pluto/src/vis/sparkline`.
- Sparklines in the results list, the channel explorer, or the Portal.
- Hover, zoom, or a time axis. A person who needs those opens a line plot.

## 5 Implementation phases

Two pull requests. Phase 1 is useful with no palette, and Phase 2 reuses it.

- **Specs**: Phase 1 tests the fold against a raw read of the same window, a sample that
  arrives twice, a sample written before the stream opened that commits after the first
  read, a dropped stream, missed frames, a history change before and during a read, a
  stopped channel, a calculated channel, a channel that only streams, a gap, a slow
  channel that draws one line and reads once, a shared read with one refused channel, a
  channel whose average holds a NaN, and that no window returns more than about `count`
  points. The specs of the line plot pass with only the name of the limit changed. It
  tests each place of the number, a cell too small for a line, and that a table from the
  last stable release draws as before. Phase 2 tests that a passed result creates no
  canvas and a stop creates one with no WebGL, that the facts do not wait, that the plot
  keeps its size above a long calculation, that a stopped, an empty, and a NaN channel
  each say so, that a canvas in a dialog measures from itself, and that the 2D-only form
  draws in both handoff modes.
- **Compatibility**: The upgrade from table version 6 gives the new group its defaults,
  for stored and imported tables. In the TypeScript client, a line plot's request
  changes from `points` to `plot`, which `docs/agents/client.md` allows with no old form
  kept.

| Phase | Scope                                   | Touches                                                                                                                                                                                                                                                                    | Depends on |
| ----- | --------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add a sparkline to the table value cell | `schemas/synnax`, `core/pkg/service/table`, `client/ts/src/framer`, `client/py`, `pluto/src/telem`, `pluto/src/vis/sparkline`, `pluto/src/vis/value`, `pluto/src/table`, `integration/console`, `docs/agents/ux`, `site/docs`                                              | -          |
| 2     | Show a live plot of a channel in search | `pluto/src/vis/render`, `pluto/src/vis/canvas`, `pluto/src/vis/sparkline`, `pluto/src/vis/value`, `console/src/platform/vis`, `console/src/platform/search`, `console/src/platform/palette`, `console/src/feature/channel`, `docs/agents/ux`, `docs/tech/rfc`, `site/docs` | 1          |
