# 134 Project time zone

- **Author**: Patrick Dotson
- **Date**: 2026-12-16
- **Related**: [RFC 0058 - Release workflow](0058-release-workflow.md),
  [PR #8380 - [lyra] Give the date and time input a time zone](https://github.com/synnaxlabs/synnax/pull/8380)

## 0 Summary

A project gets an optional time zone, such as `America/Chicago`. While a project with a
zone is open, every time the Console shows or reads uses that zone: plot axes, tooltips,
logs, ranges, date inputs, toasts, and task statuses. A project with no zone keeps
today's behavior: each person sees the zone of their own computer. A log or a line plot
cannot override the zone, so the log's own `local` or `UTC` setting moves to the
project. The top bar shows a live site clock.

## 1 Motivation

An engineer in California watches a test at a site in Texas. A line plot uses the zone
of each computer (`pluto/src/vis/axis/ticks.ts:97`), so the engineer sees a spike at
12:05 and the site sees it at 14:05. A log offers only `local` or `UTC`
(`schemas/synnax/log.oracle:98`). Date inputs, the range timeline, and task statuses use
the computer's zone, and no screen says which zone a time is in. So "look at 14:05"
means two moments on one call, and a person who converts in their head during an
incident reads the wrong data.

## 2 Vocabulary

- **Project zone**: The IANA time zone that a project stores, or none.
- **Display zone**: The project zone of the open project, or the computer's zone when
  there is none.
- **Zone label**: The short name of the display zone at a given time, such as `CDT`.
  Daylight saving time changes it, so it is computed per time.

## 3 Principles

1. **One zone per open project**: A time copied from a plot and typed into a range or a
   chat message means the same moment.
2. **No overrides**: A log or a line plot never picks its own zone.
3. **Name the zone where a reader could mistake it**: Screenshots, log days, toasts, and
   time fields say which zone they use.

## 4 Design

### 4.0 The project field

`schemas/synnax/project.oracle` gains `time_zone telem.TimeZone?` (§4.4). The project
owns the zone, because a user setting lets two people on one call read different clocks
and a Core-wide setting forces one zone on teams that watch different sites. A team that
watches two sites in their own zones splits the project. A new project has no zone,
because the creator's zone is wrong when the creator is not at the site.

The `Writer` calls the zone's `Validate` (§4.4) after `Reduce` in `Create` and `Apply`,
and skips it for a Remove. It rejects instead of a rewrite, because `Writer.Apply`
broadcasts the client's own actions and a rewrite would differ from what client caches
reduce.

Project v4 adds the field with the generated `autoMigrateProject`. The clients set it
with `patch.Set`, and Phase 2 adds `time_zone` to the hand-written path action documents
(`core/pkg/service/project/actions.go:45`, `client/ts/src/project/actions.ts:23`). A
project bundle's manifest carries the zone on export and import.

### 4.1 Who can change it

Anyone with update access to the project, the same check as a rename. Locking it during
a run was rejected: no notion of a run in progress exists. As with a rename, a change
shows no toast; other windows update through the project's change stream.

### 4.2 The migration from logs

Logs stored `time_zone` since a stable release, so their choice moves to the project by
majority. A project with no zone whose logs mostly use `UTC` gets `UTC`; a tie or a
majority of `local` writes nothing. Writing nothing in all cases would silently move
every `UTC` log to local time. The vote never replaces a zone that someone already set,
and a log with no project changes nothing. The per-channel `timestamp_config.time_zone`
is dropped without a vote.

The vote is a `migrate.New` entry in the log chain, before the log v7 entry that drops
the fields. It reads each log in its v6 shape and writes the projects in the same
transaction; the project table migrates first (`core/pkg/service/layer.go:1111`). A
single imported log file joins its project with no vote. A project bundle from an older
Core runs the same vote on the raw log envelopes before `imp.Decode` drops the fields. A
log at v0 to v2 and a v5 `""` count as `local`, as the v3 lift sets.

Logs on the losing side of a vote show different clock times after the upgrade. The
stored data does not change, and the release notes say so.

### 4.3 The zone in the Console

Lyra owns the display zone context, because toasts, `TelemText.TimeStamp`, and
`Input.DateTime` live in Lyra, which cannot import Pluto. The Pluto provider wraps it
and pushes the zone into the Aether worker with `Aether.useUnidirectional`, for ticks,
tooltips, and the log layout.

The Console's zone source mounts below `Pluto.Provider` and retrieves the open project
with a Flux retrieve that watches project changes. Every component that shows or reads a
time takes the zone from the Lyra context, never from a prop. If `Intl` rejects the
stored name, the Console uses the computer's zone and shows a status: message "Unknown
time zone", with a description that names the zone.

### 4.4 Times in `x`

`telem.TimeZone` (`schemas/x/telem.oracle:365`) becomes the one zone type: an Oracle
named string, like `Name` in `schemas/synnax/channel.oracle:45`, that holds an IANA
name. Unset means the computer's zone, so `"local"` is not a value. The zone-aware
methods of `TimeStamp` take it. Oracle rules cannot call a function, so the check is
hand-written beside the type. In Go, `TimeZone.Validate` opens its own `tz.Database`,
which is not safe for concurrent use, and rejects a blank, unknown, or non-canonical
name (`america/chicago`), because `Load` ignores case. In TypeScript, the type parses as
a plain string, and a `TimeZone` helper checks it with `Intl` in the zone source and the
picker, so a zone that only newer tzdata knows reaches the §4.3 fallback instead of
failing the project parse.

The enum-to-string change alters a shipped shape, so Phase 1 mints telem v1 with
`oracle migrate telem` and re-pins every current version file that imports telem v0. The
log's current version file keeps the enum as its own `log.TimeZone`, with the same
shape, until Phase 9 drops the fields. Log v2 to v5 keep their telem v0 pin, and Phase 1
re-pins to telem v0 each hand-written file under `log/versions` that pairs the live
`x/telem` with those versions (the v2 migration and the v2 and v3 tests). Phase 1 moves
every other user of the enum, in the Core, Lyra, Pluto, the Console log toolbar, and
task statuses, to `log.TimeZone` or to an unset zone, since `Intl` throws on `"local"`.
Formatting and offsets use `Intl.DateTimeFormat` with `timeZone`, cached per zone and
format, because a new formatter costs 22 to 35 µs. No zone library is added: `Intl`
covers all IANA zones, and the cost is that ticks and offsets are our code.

### 4.5 Line plots

d3 offers only local and UTC intervals. The time axis shifts each instant by the display
zone's offset at that instant, ticks with the `utc*` intervals, and shifts each tick
back. The shift is per instant, because the offset changes across a daylight saving
change. `gapOf`, `segmentTicks`, `anchorLabel`, `evenlySpaceTwoDayTicks`, and
`normalTickLabel` stop using the computer's calendar.

When the project has a zone and the axis has no title, the axis shows `Time (CDT)`, or
`Time (CST/CDT)` for a domain that crosses a change. The label comes from the plotted
domain. A tag at the axis end was rejected, because it reads as a tick. The DOM
(`pluto/src/lineplot/Axis.tsx`) and the worker (`pluto/src/lineplot/aether/axis.ts`) use
the same string. A tick adds the zone label only when its text would repeat an earlier
tick's, as in the repeated hour at fine zoom; day and week ticks never do. The tooltip,
range strip, and legend format in the display zone.

### 4.6 Logs

Line times and day rows use the display zone. When the project has a zone, each day row
ends with the zone label: `Tue, Dec 15, 2026 · CDT`. The zone selects leave the log
toolbar; keeping them as an override would put two zones on one screen.

On the night clocks go back, only the rows in the repeated hour carry the zone label, on
both passes: `01:30:12 CDT`. There is no divider row. Copy and export write RFC 3339
times with the offset. No checked tool (Grafana, Kibana, Windows Event Viewer) marks the
hour, so `journalctl`'s offset formats are the model.

### 4.7 Toasts and statuses

Toasts and task statuses show times in the display zone, so a toast matches the plot the
operator checks next. When the display zone's offset differs from the computer's, the
time carries the zone label: `14:05:32 CDT`. Times inside Core error text stay as they
are.

### 4.8 Typed times

Every time field reads in the display zone: range start and end, range filter, plot
range picker, t0, interface control document values, and the log's "go to" box. A date
with no time means the start of that day. A typed `UTC`, `Z`, offset, or IANA name wins
for that entry, because pasted ISO times end in `Z`. A short name such as `CST` counts
only when it is the display zone's own, because short names are ambiguous. The
suggestion shows the result in the display zone. As in Temporal's `compatible`, an
ambiguous time takes the earlier instant and a time in the forward gap moves forward.
The field then shows the zone label beside the value.

PR #8380's `local` or `UTC` branches in `lyra/src/input/time` become one path that takes
the display zone from the provider.

### 4.9 Where the zone shows

| Place               | Shows                     | When                                             |
| ------------------- | ------------------------- | ------------------------------------------------ |
| Top bar             | Live clock: `14:07 CDT`   | The project has a zone                           |
| Line plot time axis | Title: `Time (CDT)`       | The project has a zone and the axis has no title |
| Log day row         | `Tue, Dec 15, 2026 · CDT` | The project has a zone                           |
| Toast, task status  | `14:05:32 CDT`            | The display zone differs from the computer's     |
| Time field          | `CDT` beside the field    | The project has a zone                           |

A label only on the project was rejected, because a screenshot loses it. The clock sits
before the version badge (`console/src/app/nav/bar/Top.tsx`). Its tooltip gives the full
zone name and the computer's time, and a click opens the setting.

The setting is a "Time zone" item in the project's context menu, shown with update
access. It opens a searchable list with a "None" entry. Each row shows the IANA name,
with the current label and offset dimmed beside it (`America/Chicago  CDT · UTC−5`), and
search matches all three. The zones of other projects come first, then the computer's
zone, then the rest from A to Z. Only the IANA name is stored.

### 4.10 Client changes

Phase 9 removes `Log.time_zone`, `TimestampConfig.time_zone`, `set_time_zone`, and
`set_channel_timestamp_time_zone` from the Python and TypeScript clients. They release
with the Core's minor, so they ship with the migration, and the release notes name the
removed members.

## 5 Prior art

Grafana sets the zone per dashboard, Ignition per project, and Datadog switches between
browser and UTC. We follow Ignition, because a project is what one team watches. Unlike
all three, there is no per-user override, and the plot axis names the zone, as
engineering report figures do.

## 6 Out of scope

- **Arc**: Arc runs in the Core and already takes an IANA zone, default UTC.
- **CSV and TDMS exports**: The `time` column holds nanoseconds, with no zone.
- **A project settings page**: The setting lives in the context menu.

## 7 Implementation phases

Phases 3 to 7 feed the provider the computer's zone. The Console reads the project zone
only from Phase 8, so Phases 1 to 7 merge dark without a flag. Phase 9 moves the logs
after the setting exists.

| Phase | Scope                                    | Touches                                                                                                                                                                                                                                                                                                | Depends on       |
| ----- | ---------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------------- |
| 1     | Format times in any IANA zone in `x`     | `schemas/x`, `schemas/synnax/versions`, `schemas/synnax/log.oracle`, `x/go/telem`, `x/ts/src/telem`, `core/pkg/service/log`, `lyra/src/telem`, `pluto/src/log`, `pluto/src/telem`, `console/src/platform/task`, `console/src/feature/log`, `client/ts/src/log`, `client/py/synnax/log`, `x/py/x/telem` | -                |
| 2     | Add an optional time zone to projects    | `schemas/synnax/project.oracle`, `core/pkg/service/project`, `core/pkg/service/imex`, `client/ts/src/project`, `client/py/synnax/project`                                                                                                                                                              | -                |
| 3     | Add a display zone provider              | `lyra/src`, `pluto/src/telem`, `console/src/app/pluto`                                                                                                                                                                                                                                                 | 1                |
| 4     | Draw line plot times in the display zone | `pluto/src/vis/axis`, `pluto/src/lineplot`                                                                                                                                                                                                                                                             | 3                |
| 5     | Show text times in the display zone      | `lyra/src/telem/text`, `lyra/src/status`, `console/src/platform`, `console/src/feature/range`                                                                                                                                                                                                          | 3                |
| 6     | Read typed times in the display zone     | `lyra/src/input/time`                                                                                                                                                                                                                                                                                  | 3                |
| 7     | Show a site clock in the top bar         | `console/src/app/nav/bar`                                                                                                                                                                                                                                                                              | 3                |
| 8     | Set the project time zone in the Console | `console/src/feature/project`, `console/src/app/pluto`                                                                                                                                                                                                                                                 | 2, 3, 4, 5, 6, 7 |
| 9     | Move the log time zone to its project    | `schemas/synnax/log.oracle`, `core/pkg/service/log`, `core/pkg/service/project/bundle`, `pluto/src/log`, `console/src/feature/log`, `client/ts/src/log`, `client/py/synnax/log`                                                                                                                        | 2, 3, 8          |
| 10    | Document project time zones              | `site/docs`                                                                                                                                                                                                                                                                                            | 9                |
