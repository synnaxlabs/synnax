# 134 Project time zone

- **Author**: Patrick Dotson
- **Date**: 2026-12-16
- **Related**: [RFC 0058 - Release workflow](0058-release-workflow.md),
  [PR #8380 - [lyra] Give the date and time input a time zone](https://github.com/synnaxlabs/synnax/pull/8380)

## 0 Summary

A project gets an optional time zone, such as `America/Chicago`. While a project with a
zone is open, every time the Console shows or reads uses that zone: plot axes, tooltips,
logs, ranges, date inputs, toasts, and task statuses. A project with no zone keeps
today's behavior, where each person sees the zone of their own computer.

The zone is the project's alone. A log or a line plot cannot override it, so the log's
own `local` or `UTC` setting goes away, and a migration moves it to the project. The top
bar shows a live site clock, and each place that shows a time names the zone where a
reader could mistake it.

## 1 Motivation

An engineer in California watches a test at a site in Texas. Today:

- A line plot uses the zone of each computer, with no setting
  (`pluto/src/vis/axis/ticks.ts:97`, d3 `scaleTime`). The engineer sees a spike at
  12:05, and the site sees it at 14:05.
- A log offers only `local` or `UTC` (`schemas/synnax/log.oracle:98`), and so does each
  timestamp channel in it (`log.oracle:31`).
- Date inputs, the range timeline, and task statuses read and show times in the zone of
  the computer (`lyra/src/input/time/grammar.ts:230`,
  `console/src/feature/range/tree/Timeline.tsx:125`,
  `console/src/platform/task/controls/Status.tsx:122`).
- No screen says which zone a time is in.

So "look at 14:05" means two moments on one call. During an incident, a person who turns
one into the other in their head reads the wrong data, and nothing warns them.

## 2 Vocabulary

- **Project zone**: The IANA time zone that a project stores, or none.
- **Display zone**: The zone the Console uses for a time: the project zone of the open
  project, or the zone of the computer when there is none.
- **Zone label**: The short name of the display zone at a given time, such as `CDT`.
  Daylight saving time changes it, so it is computed per time, not per zone.

## 3 Principles

1. **One zone per open project**: Everything in a window agrees. A time copied from a
   plot and typed into a range, the "go to" box, or a chat message means the same
   moment.
2. **Optional**: A project has no zone until someone sets one. With none, nothing
   changes for anyone.
3. **No overrides**: A log or a line plot never picks its own zone. Two plots side by
   side in different zones is the confusion this design removes.
4. **Name the zone where a reader could mistake it**: A screenshot of a plot, a log day,
   a toast that differs from the computer's clock, and a time field say which zone they
   use.
5. **The Core stores and checks the zone**: It owns the project record, so it rejects an
   unknown zone name once, for every client.

## 4 Design

### 4.0 The project field

`schemas/synnax/project.oracle` gains `time_zone string?`, an IANA name. A new project
has none. The Core checks the name with `x/go/tz` (`Database.Load`, `x/go/tz/tz.go:61`)
on every create and set, and rejects an unknown name with a validation error. `Load`
ignores case, so the Core also rejects a name that differs from its canonical form
(`loc.String()`): `america/chicago` is an error, and `America/Chicago` is stored. A
rejection is simpler than a rewrite, because `Writer.Apply` broadcasts the client's own
actions (`core/pkg/service/project/writer.go:95`), so a rewritten value would differ
from what every client cache reduces. A blank or whitespace-only name is an error.
Clearing the zone is a Remove that sets it to nil, and the Core skips the check for it.
A `tz.Database` is not safe for concurrent use, so each check opens its own (`tz.Open`,
`x/go/tz/tz.go:55`); all of them share one decoded index.

The zone is a plain string, not an Oracle enum: the IANA list changes with each release
of the zone database, and the Core already embeds that list. Project v4 adds the field
with the generated `autoMigrateProject`, following v3
(`core/pkg/service/project/versions/v3/migrate.go`).

The Python and TypeScript clients gain the field through generation. Their project
clients set it with the generic `patch.Set` action that renames use. Path actions edit a
hand-written document that holds only `name` and `group`
(`core/pkg/service/project/actions.go:45`, `client/ts/src/project/actions.ts:23`), so
Phase 2 adds `time_zone` to both. The field stays optional, so a Remove clears it. The
`Writer` checks the zone after `Reduce`, in `Create` and `Apply`
(`core/pkg/service/project/writer.go:39`, `:67`).

A project bundle carries its zone in its manifest, which today holds only the name
(`core/pkg/service/project/bundle/bundle.go:188`, `:625`). Export writes the zone, and
import sets it on the new project.

### 4.1 Who can change it

Anyone with update access to the project: the same check as a rename
(`Access.useUpdateGranted`, `console/src/feature/project/Selector.tsx:40`). A viewer
cannot change it, so an operator who watches a run cannot shift the times of the team.

A change reaches every open window through the project's existing change stream. Each
window that has the project open shows a toast: name "Project", message "Time zone
changed", and a description that names the new zone and who changed it. The times on
screen shift, and the toast says why.

### 4.2 The migration from logs

Logs stored `time_zone` since a stable release, so their choice moves to the project:

- The vote writes only to a project whose `time_zone` is unset. It never clears or
  replaces a zone that someone set before Phase 9.
- A project with no zone whose logs mostly use `UTC` gets `UTC`. A tie or a majority of
  `local` writes nothing.
- A log with no project changes nothing.
- The per-channel `timestamp_config.time_zone` is dropped without a vote. It formats the
  values of a timestamp channel, which now follow the project zone like every other
  time.

The vote runs as a `migrate.New` entry (`gorp/migrate/migrate.go:46`) in the log chain,
before the log v7 entry that drops the fields. It reads each log in its v6 shape, counts
the zones per project, and writes the projects with no zone in the same transaction. The
project table opens and migrates first (`core/pkg/service/layer.go:1111` and `:1148`),
which is the same order that `OwnersMigration` relies on
(`core/pkg/service/log/versions/v3`). A single imported log file migrates through
`versions/imex` with no vote: it joins a project that already has a zone or none. A
project bundle from an older Core has no zone in its manifest, and `imp.Decode` drops
the log fields before `Import` runs (`core/pkg/service/project/bundle/bundle.go:581`).
So the bundle code counts the zones from the raw log envelopes (`m.env`) before
`imp.Decode`, with the same rule as the upgrade vote, and gives the result to `Create`.
A log at v0 to v2 has no `time_zone`, and a v5 export can carry `""`; both count as
`local`, as the v3 lift sets (`core/pkg/service/log/versions/v3/migrate.go:39`). So the
count matches the upgrade vote. Every log in a legacy bundle counts as `local`, so its
vote never writes a zone.

In a project whose logs used both zones, the logs on the losing side show different
clock times after the upgrade. The stored data does not change. The release notes say
so.

### 4.3 The zone in the Console

Lyra owns the display zone context, because toasts, `TelemText.TimeStamp`, and
`Input.DateTime` live in Lyra, which cannot import Pluto. The Pluto provider wraps it,
as `pluto/src/color/Provider.tsx` wraps the Lyra color provider, and pushes the zone
into the Aether worker with `Aether.useUnidirectional`, because ticks, tooltips, and the
log layout run in the worker.

The Console's zone source mounts below `Pluto.Provider`, which creates the client
(`console/src/app/pluto/Context.tsx`). The session selector
(`console/src/session/project/selectors.ts:21`) gives only the open project's key. The
source retrieves that project with a Flux retrieve that watches project changes, as
`pluto/src/project/queries.ts` does, so a change reaches every window. With no open
project, the display zone is the computer's.

If `Intl` rejects the stored name, for example because the webview's zone data is older
than the Core's, the Console uses the computer's zone and shows a status: message
"Unknown time zone", with a description that names the zone.

Every component that shows or reads a time takes the display zone from the Lyra context.
None takes a zone prop of its own from a stored setting; that is the "no overrides"
principle in code.

### 4.4 Times in `x`

`TimeZone` today is `"local" | "UTC"` (`schemas/x/telem.oracle:365`), and every
zone-aware method of `TimeStamp` branches on `"UTC"` (`x/ts/src/telem/time.ts:139`,
`:154`, `:447`, `:480`). These methods take a hand-written `telem.DisplayZone` instead,
defined in `x/ts/src/telem/time.ts`: `"local"`, `"UTC"`, or an IANA name. The generated
`TimeZone` stays unchanged until Phase 9, so the Core does not accept IANA names in
`log.time_zone`, and Phase 1 changes no schema. Formatting uses `Intl.DateTimeFormat`
with `timeZone`, which every supported browser and the Tauri webviews resolve against
their own zone database. Formatters are made once per zone and format, never per call,
since a new formatter costs 22 to 35 µs (SY-7699, SY-7700).

Offsets come from the same formatters, not from `getTimezoneOffset`, which knows only
the computer's zone. No new library is added: no zone library is installed today, and
`Intl` covers both formatting and offsets.

### 4.5 Line plots

d3 offers only local and UTC intervals (`d3-time` 3.1, `d3-scale` 4.0). The time axis
shifts each instant by the display zone's offset at that instant, ticks the shifted
times with the `utc*` intervals, and shifts each tick back. Labels format in the display
zone. Across a daylight saving change the offset changes inside the domain, so the shift
is per instant, and `gapOf` (`ticks.ts`) measures gaps in zone time, not computer time.
The segmented and multi-day paths change the same way: `segmentTicks`, `anchorLabel`,
`evenlySpaceTwoDayTicks`, and `normalTickLabel` stop using the computer's calendar.

When the project has a zone and the time axis has no title of its own
(`schemas/synnax/lineplot.oracle:156`, `label = ""`), the axis shows the title
`Time (CDT)`. The label comes from the plotted domain, not the current date. A domain
that crosses a daylight saving change shows both labels: `Time (CST/CDT)`. The DOM draws
it in `pluto/src/lineplot/Axis.tsx` and the worker measures it in
`pluto/src/lineplot/aether/axis.ts:224`, so both get the same string. A plot
screenshotted into a test report keeps its zone.

The tooltip, the range strip, and the legend format in the display zone
(`pluto/src/lineplot/tooltip/aether/tooltip.ts:228`,
`pluto/src/lineplot/range/aether/strip.ts:508`, `pluto/src/lineplot/Legend.tsx:77`).
Measurements show spans, which have no zone.

### 4.6 Logs

Line times and day rows use the display zone (`pluto/src/log/aether/layout.ts:105` to
`:128`). When the project has a zone, each day row ends with the zone label:
`Tue, Dec 15, 2026 · CDT`. The zone selects leave the log toolbar
(`console/src/feature/log/toolbar/Properties.tsx`, `Channels.tsx`).

### 4.7 Toasts and statuses

Toasts and expanded task statuses show the arrival time in the display zone
(`lyra/src/status/Notification.tsx:94`,
`console/src/platform/task/controls/Status.tsx:122`). When the display zone differs from
the computer's, the time carries the zone label: `14:05:32 CDT`. The check compares
resolved offsets, not raw names, so `US/Central` on a Chicago computer shows no label. A
toast is about now, so without the label it would look wrong next to the computer's
clock. With no project open, the time uses the computer's zone with no label.

Times that the Core already wrote into error text, such as a time range in a storage
error, stay as they are.

### 4.8 Typed times

A time typed into any time field reads in the display zone: range start and end, the
range filter, the line plot range picker, the t0 field, interface control document
values, and the log's "go to" box.

- A date with no time means the start of that day in the display zone.
- A relative entry such as `5 min ago` has no zone and does not change.
- A typed `UTC`, `Z`, offset such as `-05:00`, or IANA name wins for that entry.
- A short name such as `CST` counts only when it is the display zone's own. Other short
  names are refused with an error, since `CST` is also China Standard Time.
- Each field shows the zone label beside it. When the entry names another zone, the
  suggestion shows the result in the display zone, so `20:05 UTC` shows `14:05 CDT`.
- On the night clocks go back, an ambiguous time takes the first of its two moments, and
  the suggestion shows its label. On the night clocks go forward, a time in the gap is
  an error.

PR #8380 gives `Input.DateTime` a `local` or `UTC` prop with `"UTC"` branches in
`lyra/src/input/time` (`grammar.ts`, `suggest.ts`, `format.ts`). It is rebuilt on §4.4:
one path that takes the display zone from the provider. compromise-dates already accepts
an IANA `timezone`.

### 4.9 Where the zone shows

| Place               | Shows                     | When                                             |
| ------------------- | ------------------------- | ------------------------------------------------ |
| Top bar             | Live clock: `14:07 CDT`   | The project has a zone                           |
| Line plot time axis | Title: `Time (CDT)`       | The project has a zone and the axis has no title |
| Log day row         | `Tue, Dec 15, 2026 · CDT` | The project has a zone                           |
| Toast, task status  | `14:05:32 CDT`            | The display zone differs from the computer's     |
| Time field          | `CDT` beside the field    | The project has a zone                           |

The clock sits in the top bar before the version badge
(`console/src/app/nav/bar/Top.tsx:86`). It answers "what time is it at the site?", which
a person needs before they type a time. Its tooltip gives the full zone name and the
computer's own time. A click opens the zone setting for a person who may change it.

The setting is a "Time zone" item in the project's context menu
(`console/src/feature/project/ContextMenu.tsx`), shown to people with update access. It
opens a searchable list of IANA names, with a "None" entry that clears the zone. The
Console has no project settings page today, and this RFC does not add one.

### 4.10 Client changes

Removing the log fields removes `Log.time_zone`, `TimestampConfig.time_zone`, and the
`set_time_zone` and `set_channel_timestamp_time_zone` actions from the Python and
TypeScript clients (`client/py/synnax/log/types_gen.py:46`, `:186`;
`client/ts/src/log/types.gen.ts:31`, `:130`). The clients release with the Core's minor,
so they ship together with the migration. The release notes name the removed members.

## 5 Prior art

Grafana sets the zone per dashboard, with a default from the organization or the user,
and shows it in the time range settings, not on each chart. Ignition sets it per
project: a named zone, the gateway's, or the client's. Datadog switches a dashboard
between the browser's zone and UTC. We align with Ignition: the project owns the zone,
since a project here is what one team watches together. We differ from all three in two
ways. There is no per-user override, since two people on one call must read the same
clock. And the plot axis names the zone, since engineering report figures do ("Time
(UTC)") and a screenshot loses any dashboard setting.

## 6 What this RFC does not cover

- **Arc**: Arc programs run in the Core, outside any project. Arc's time formatting
  already takes an IANA zone and defaults to UTC (`arc/go/stl/time/time.go:72`).
- **CSV and TDMS exports**: The `time` column holds nanoseconds since the epoch
  (`core/pkg/transport/http/framer/csv.go:167`), with no zone.
- **Times inside Core error text**: They are fixed strings.
- **A project settings page**: The setting lives in the project's context menu.

## 7 Implementation phases

Phases 3 to 7 build the provider and feed it the computer's zone. The Console reads the
project zone only from Phase 8, so every display path is in before any zone shows. A
zone that a script sets after Phase 2 has no effect in the Console before Phase 8. So
Phases 1 to 7 merge dark without a flag. Phase 9 moves the logs and runs the migration,
so it lands after the setting exists.

- **Phase 1: Zones in `x`.** `TimeStamp` formats, offsets, and compares days in any IANA
  zone, with cached formatters.
- **Phase 2: The project field.** Project v4, the Core check, the path action documents,
  the bundle manifest, and generated clients.
- **Phase 3: The display zone provider.** The Lyra context, the Pluto provider, and the
  Aether binding, fed the computer's zone.
- **Phase 4: Line plots.** Zone-shifted ticks, segmented and multi-day ticks, the axis
  title, the tooltip, the range strip, and the legend.
- **Phase 5: Text times and statuses.** Lyra's time text, toasts, task statuses, the
  range timeline, and the other Console sites that format a time.
- **Phase 6: Typed times.** Rebuild PR #8380 on the display zone. PRs #5108, #5109, and
  #5115 rebase onto it.
- **Phase 7: The site clock.** The top bar clock, hidden while no zone is set.
- **Phase 8: The setting.** The watched project retrieve that feeds the provider, the
  `Intl` fallback status, the context menu item, the zone list, and the change toast.
- **Phase 9: Logs move to the project.** The vote on upgrade and on bundle import, log
  v7 without the zone fields, the day row label, the toolbar without its selects, and
  the client changes.
- **Phase 10: Docs.** A page on project time zones in `site/docs`.

| Phase | Scope                                            | Touches                                                                                                                                                                         | Depends on       |
| ----- | ------------------------------------------------ | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------------- |
| 1     | Format times in any IANA zone in `x`             | `x/ts/src/telem`                                                                                                                                                                | -                |
| 2     | Add an optional time zone to projects            | `schemas/synnax/project.oracle`, `core/pkg/service/project`, `core/pkg/service/imex`, `client/ts/src/project`, `client/py/synnax/project`                                       | -                |
| 3     | Add a display zone provider to Lyra and Pluto    | `lyra/src`, `pluto/src/telem`, `console/src/app/pluto`                                                                                                                          | 1                |
| 4     | Draw line plot times in the display zone         | `pluto/src/vis/axis`, `pluto/src/lineplot`                                                                                                                                      | 3                |
| 5     | Show text times and statuses in the display zone | `lyra/src/telem/text`, `lyra/src/status`, `console/src/platform`, `console/src/feature/range`                                                                                   | 3                |
| 6     | Read typed times in the display zone             | `lyra/src/input/time`                                                                                                                                                           | 3                |
| 7     | Show a site clock in the top bar                 | `console/src/app/nav/bar`                                                                                                                                                       | 3                |
| 8     | Set the project time zone in the Console         | `console/src/feature/project`, `console/src/app/pluto`                                                                                                                          | 2, 3, 4, 5, 6, 7 |
| 9     | Move the log time zone to its project            | `schemas/synnax/log.oracle`, `core/pkg/service/log`, `core/pkg/service/project/bundle`, `pluto/src/log`, `console/src/feature/log`, `client/ts/src/log`, `client/py/synnax/log` | 2, 3, 8          |
| 10    | Document project time zones                      | `site/docs`                                                                                                                                                                     | 9                |

Compatibility: the migration in Phase 9 keeps each project's dominant log zone. Phase 9
is the one release where the Python and TypeScript log members disappear.

## 8 Resolved decisions

1. **The project owns the zone**: Not the user, the Core, or each visualization. A user
   setting would let two people on one call read different clocks. A Core-wide setting
   would force one zone on teams that watch sites in different zones. The trade is real:
   one project can no longer show two sites in their own zones, and a team that needs
   that splits the project.
2. **No overrides on logs or plots**: An override is easy to add later and hard to take
   back. Rejected: keeping the log's `local` or `UTC` setting as an override. It would
   keep two zones on one screen.
3. **Migration by majority**: A project gets `UTC` when most of its logs use it;
   otherwise none. Rejected: always none, which would silently move every `UTC` log to
   local time.
4. **Every time follows the zone, statuses included**: A toast's time matches the plot
   the operator checks next. Rejected: toasts in the computer's zone, which match the
   wall clock but force a conversion during an incident.
5. **Name the zone in context**: The top bar clock, the axis title, the log day row, the
   field label, and a toast that differs from the computer. Rejected: a label only on
   the project, which a screenshot of a plot loses; and a tag at the axis end, which
   reads as a tick and crowds the last one.
6. **A typed zone wins for one entry**: Pasted ISO times end in `Z`, and ignoring it
   lands five hours off. Short names other than the project's own are refused, since
   they are ambiguous.
7. **Optional, and none for a new project**: Defaulting to the creator's zone guesses
   wrong when the creator is not at the site, and the label then looks official.
8. **Update access sets it**: The same check as a rename. Rejected: locking it during a
   run, which needs a notion of a run in progress that does not exist.
9. **No zone library**: `Intl` formats and resolves offsets in every IANA zone. The
   trade is that ticks and offsets are our code, not a library's.

## 9 Open questions

1. **The zone list**: Every name `Intl.supportedValuesOf("timeZone")` returns, or a list
   that puts the zones of existing projects first.
2. **The toast text on a change**: Whether it names who changed the zone, which needs
   the user in the change stream.
