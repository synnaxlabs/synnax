Plan review: 2026-12-07, the shape holds. Moved the composition from the impact API to a
service package, `icd/edit` (§3.1, §5.6). The plan runs as a `bind` rehearsal, because
no transaction can open under the snapshot of the plan route. Every planned edit applies
with its token, also when the plan names no task (§3.3). Also named the words of the
plan dialog per change kind, fixed the claim on which entries "where used" reads (§3.2),
added the `v1.oracle` edit to phase 2, and fixed two cites.

# 127 Plans for ICD edits

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-07
- **Related**: [RFC 0100 - Gorp references](0100-gorp-references.md),
  [RFC 0115 - Integrations on ICDs](0115-integrations-on-icds.md),
  [RFC 0119 - Channel names, references, and records](0119-channel-names-references-and-records.md)

## 0 Summary

An edit to an ICD can change every task that uses it. The Core now plans each ICD edit
and import: it runs the real write in a transaction that it never commits, and reports
what the write does to each task. The Console shows that plan in the dialog that channel
deletes already use, and asks only when the plan names a task. The Core also tells which
tasks use each message and each field. Scripts get the same plan as a dry run.

## 1 Motivation

Paths and lines are as of `ee028f28c8c`. A demo built from that commit showed four gaps:

1. **A field removal is silent**: The editor removes a field at once
   (`docs/agents/ux/shared-items.md:40-41`). In the same write, each task that binds the
   field loses that binding (`core/pkg/service/task/writer.go:343`,
   `core/pkg/service/mqtt/read_config.go:146`). Nothing tells the user. A running task
   keeps the old ICD, but a Driver start deploys every task from the stored config
   (`driver/task/manager.cpp:131-160`). So after the next restart, the stand stops
   reading that field, and nobody was asked.
2. **The message confirm lists the wrong tasks**: A message delete lists every task that
   uses the ICD (`console/src/platform/icd/Confirm.tsx:30`), because the Core lists
   users only per ICD (`core/pkg/service/icd/resource.go:32`,
   `console/src/platform/icd/MessageFormatField.tsx:108`).
3. **A field type change asks nothing**: Each task that the change breaks shows "Task
   cannot start" after the edit (`core/pkg/service/task/writer.go:401`). The user learns
   it only from each task.
4. **An import drops bindings with no warning**: An import matches messages and fields
   by name (`core/pkg/service/icd/merge.go:15-30`). A renamed field gets a new key, so
   each task loses its bindings to it.

`docs/agents/ux/confirms.md` asks for a plan of every edit to part of a record (item 1),
an ask before a change to a dependent that runs hardware (item 2), "where used" from the
index the plan uses (item 6), and a dry run for scripts (item 7). ICD edits meet none of
them.

## 2 Principles

1. **The Core never refuses an ICD save** (ruled 2026-11-27): Task forms send ICD edits
   before the task save. A removal updates each task, and a break that the Core cannot
   fix shows as an error on the task.
2. **A removed message stays in the task** (ruled 2026-11-29): Only a removed field
   drops its bindings. A task that reads or writes a removed message shows "Task cannot
   start" until someone changes it.
3. **Ask only where the user must choose** (`confirms.md` item 2): A task runs hardware,
   so the Console asks before an edit that changes a task. An edit that changes no task
   applies at once.
4. **The plan comes from the write path**: A plan that copies the rules of the write
   drifts from them (root `AGENTS.md`, "Fix the cause, in one place").
5. **"Where used" comes from the store's index** (stored-data principle 11.2): No second
   stored field.

## 3 Design

### 3.0 What the user sees

| Edit                          | Tasks it reaches                  | What the Core does to them               | The Console                          |
| ----------------------------- | --------------------------------- | ---------------------------------------- | ------------------------------------ |
| Delete a field                | Tasks that bind the field         | Drops their bindings to the field        | Asks, and lists only them            |
| Delete a message              | Tasks that read or write it       | Keeps the message; the task cannot start | Asks, and lists only them            |
| Change a message format       | Tasks that use the message        | Drops the bindings of the removed fields | Asks, as today, and lists them       |
| Change a field type           | Tasks whose binding stops fitting | Keeps the binding; the task cannot start | Asks, and lists only them            |
| Add a field                   | Tasks whose config stops fitting  | Keeps the config; the task cannot start  | Asks only when the plan names a task |
| Import into an ICD            | Each task that the import changes | As above, per field and message          | Asks, and lists them                 |
| Any edit that reaches no task | None                              | Nothing                                  | Applies at once                      |

The dialog groups the tasks by what happens to them:

```
Delete field "rpm" from Engine ICD?

Drop the field (2)
  Each task stays, without the channels bound to the field.
    Engine read         Running. Keeps the old ICD until it restarts.
    Stand log

Cannot start (1)
  Each task keeps the message and shows an error until you change it.
    Engine command

                                   [Cancel]  [Delete field]
```

A plan that changes a task the user cannot see fails with a denial that names no task,
as every plan does (`core/pkg/api/impact/impact.go:201-204`, `:261-264`). The apply
fails the same way, so the plan and the apply give one answer. The ICD dispatch route
already needs update on each task that its write changes
(`core/pkg/api/bind/write.go:40-46`, `core/pkg/api/layer.go:1039`), so the plan refuses
no edit that the route allows today. When the plan fails to load for another reason, the
dialog shows the error and keeps the confirm enabled, because the Core never refuses the
save (`shared-items.md:38-40`).

### 3.1 The plan

`schemas/synnax/impact_api.oracle` gets two change kinds in its `Change` union, and an
arm for each in its `Response` union, which has one arm per change kind:

- **`edit_icd`**: The ICD key and the path actions of the edit.
- **`import_icd`**: The ICD key, the import format, and the file data.

A new service package, `core/pkg/service/icd/edit`, composes the ICD writer, the task
service, and `impact`, as `core/pkg/service/channel/tree` composes channels, groups, and
`impact`. The impact API only sends each kind to it. The core placement rule puts this
logic in the service layer (`core/AGENTS.md`). Neither `icd` nor `task` imports the
other today, and either one as the home would make it import the other.

The composer writes the change with the ICD writer, as the ICD routes do
(`core/pkg/api/icd/icd.go:116-126`, `:250-268`). The task hooks run in that transaction:
each task that uses the ICD drops the parts that the ICD no longer holds and reports
whether it still fits (`core/pkg/service/task/service.go:200-206`, `writer.go:343-378`).
The composer then asks the task service what the write did to each task.

To plan, the Core runs the change as a rehearsal: `bind` runs the write and its access
checks in one transaction, then rolls it back (`core/pkg/api/bind/write.go:81-116`). The
plan route binds with `bind.Read` today (`core/pkg/api/layer.go:955`), and no
transaction can open under its snapshot (`gorp/gorp.go:86-91`). So the plan route gets a
handler that sends the two ICD kinds to the rehearsal and the other kinds to the read,
as the apply route builds its handler from `bind` parts
(`core/pkg/api/impact/impact.go:332`). Both routes then run `refuse` on the plan, as the
other kinds do (`impact.go:205`). `bind.RehearseRetrievable` returns the response of the
write too, not only its error. Signals and statuses go out only on a commit
(`gorp/gorp.go:477-484`), so a plan changes nothing that anyone sees. The channel delete
already relies on this for its stop rehearsal (`core/pkg/api/bind/write.go:171-185`).
The rehearsal runs the access checks, so a plan also shows an edit that the role of the
user cannot make.

To apply, the same steps run in the request's transaction through
`bind.WriteRetrievable`, the composer checks the token, and the request commits.
`impact.Token` hashes the change kind, the ICD, the entries, and the hash of the actions
or the file (`core/pkg/service/impact/delete.go:277`).

`task.Writer.Effects` takes the records that use the target and the write. It reads and
checks the config of each before and after the write, and returns one entry per task
that changed. The composer passes the records from `icd.Service.Uses`, so the task
service needs no lookup per record type:

- **`keep`**: The config fails its reference check after the write
  (`config.Store.Check`, `core/pkg/service/task/config/config.go:84`) with an error that
  it did not have before. The task keeps the part and cannot start. This wins over
  `drop`.
- **`drop`**: The stored config differs after the write. The task lost parts.
- No entry: Neither.

Both effects exist (`schemas/synnax/impact.oracle`), with the same meaning as for a
channel delete: `drop` removes the part of the holder that held the target, and `keep`
keeps a link to a target that is gone. `Effects` takes any record, not only an ICD, so a
later plan for an enumeration or a device edit can reuse it.

The precedent is the channel tree: `rename_channel` and `move_channels` are edits that
the impact API plans and applies through `channel/tree`
(`core/pkg/api/impact/impact.go:305-313`). The tree computes its plans from references.
An ICD plan runs the write instead, because four integrations own what a removed part
does to their configs (bus, HTTP, Kafka, and MQTT, each with `DetachReferences` and
`CheckReferences`). A copy of their rules in the plan would drift.

**Cost**: One plan is one ICD write plus, for each task that uses the ICD, two config
reads and two reference checks. It holds the write lock of the DB, as every write does,
so a planned edit takes that lock twice: once to plan and once to apply. The Console
plans only the discrete edits of §3.3, not each keystroke. No streamed frame or task
loop pays anything.

### 3.2 Where used per message and field

`schemas/synnax/icd.oracle` gets `uses resource.ID[]?` on `Message` and on `BaseField`,
filled only when a retrieve asks for uses, as `ICD.uses` is (`icd.oracle:623-631`). Both
are `@go marshal omit`, so no stored shape changes and no version is minted
(`oracle/AGENTS.md:87-90`).

The Core fills them in two steps:

1. The ICD index gives the tasks that use the ICD (`icd.Service.Uses`,
   `core/pkg/service/icd/resource.go:32`).
2. For each task, its config store lists the message and field keys that the config
   holds for that ICD. This is a fourth optional reference hook on
   `config.ServiceConfig`, `PartReferences`, beside `HashReferences`, `CheckReferences`,
   and `DetachReferences` (`config.go:173-200`). It returns, for each record that the
   config references, the keys of the parts that it holds as text: a message key, or a
   message key and a field key. So `task/config` needs no ICD type, as for the other
   three hooks.

Each integration already passes one accessor per config to `read.DetachEach` and
`write.DetachEach` (`core/pkg/service/icd/read/detach.go:68`,
`core/pkg/service/icd/write/detach.go:52`). New helpers `read.PartsEach` and
`write.PartsEach` take the same accessor. So "where used" lists the parts that a delete
detaches, disabled entries included. The fit check reads only the enabled entries
(`readsOf` and `writesOf`, such as `core/pkg/service/mqtt/read_config.go:218`), so a
disabled entry counts as a use but never stops a task from starting.

**Cost**: A retrieve with uses reads the config of each task that uses the ICD. It runs
when the editor or a task form opens, not on any frame path.

On screen:

- Each message in the ICD editor shows "Used by N", as the editor header does for the
  ICD.
- A field shows its tasks in its menu, above "Delete".
- The message format field of a task names the message and counts its tasks, not the
  ICD's (`MessageFormatField.tsx:108` and `shared-items.md:45-49` change).

### 3.3 The Console

- The ICD editor plans these edits before it sends them: delete a field, delete a
  message, change a message format, change a field type, add a field, and import into
  the ICD. Each is one discrete step: a menu item, a select, or a file. Typed text and
  numbers apply at once, as today: the Core still updates the tasks, and each task shows
  its error.
- When the plan names a task, the plan dialog (`Impact.useDialog`,
  `console/src/platform/impact/Dialog.tsx:1153`) shows it. When it names none, no dialog
  opens. Either way, the edit applies through `impact.apply` with the token of the plan.
  If a task starts to use the part between the plan and the apply, the Core refuses the
  token (`impact.PlanChangedError`), and the dialog opens with the new plan.
- When the plan fails to load, the confirm stays enabled (§3.0) and sends the edit on
  the ICD dispatch route with no token, as today.
- The plan dialog is written for channel deletes: its header, title, status text, and
  effect words name a delete (`Dialog.tsx:81-120`, `:308-320`, `:417-428`). Phase 1
  takes each of them from the change kind, through a `const` map keyed by kind.
- After the confirm, each task that cannot start also shows its own error notice, as
  every task error does (`console/src/platform/notifications/useForward.ts`). The
  Console keeps it. To hide it would need a way to skip one notice and keep the task's
  later ones, because `silence` mutes a status key for the rest of the session
  (`Aggregator.tsx:199-213`).
- "Delete from ICD" in a task's ICD tree (`shared-items.md:50-53`) uses the same plan.
- `console/src/platform/icd/Confirm.tsx` goes. One dialog shows every plan.
- `shared-items.md:33-41` changes to say this.

### 3.4 Scripts

`client.impact.plan` in TypeScript and Python takes the two new change kinds and returns
the plan with no change (`confirms.md` item 7). A direct ICD edit from a script applies
as today, with no ask.

### 3.5 What exists and what is new

| Symbol                                                   | State  | Where                                                                     |
| -------------------------------------------------------- | ------ | ------------------------------------------------------------------------- |
| `impact.Plan`, `impact.Entry`, effects `drop` and `keep` | exists | `schemas/synnax/impact.oracle`                                            |
| `impact.Token`                                           | exists | `core/pkg/service/impact/delete.go:277`                                   |
| Impact API `Plan`, `ApplyHandler`, and `refuse`          | exists | `core/pkg/api/impact/impact.go:265`, `:332`, `:205`                       |
| Plan and apply composer for channel edits                | exists | `core/pkg/service/channel/tree`                                           |
| `bind.RehearseRetrievable`                               | exists | `core/pkg/api/bind/write.go:175`; returns only the error today            |
| ICD writer `Apply` and `Import`                          | exists | called at `core/pkg/api/icd/icd.go:122-124`, `:256-266`                   |
| `icd.Service.Uses`                                       | exists | `core/pkg/service/icd/resource.go:32`                                     |
| `config.Store.Read`, `Check`, `Detach`                   | exists | `core/pkg/service/task/config/config.go:72-88`                            |
| Task hooks on a target write                             | exists | `core/pkg/service/task/service.go:200-206`                                |
| `read.DetachEach`, `write.DetachEach`                    | exists | `core/pkg/service/icd/read/detach.go:68`, `icd/write/detach.go:52`        |
| `Impact.useDialog`                                       | exists | `console/src/platform/impact/Dialog.tsx:1153`                             |
| `edit_icd`, `import_icd` change and response kinds       | NEW    | `impact_api.oracle`; its seven kinds cover only channels, groups, deletes |
| ICD edit composer                                        | NEW    | `core/pkg/service/icd/edit`; the precedent is `channel/tree`              |
| `task.Writer.Effects`                                    | NEW    | `core/pkg/service/task`; `targetSet` and `reportFit` write, none compares |
| `PartReferences` hook and store method                   | NEW    | `task/config`; the three reference hooks hash, check, and detach          |
| `read.PartsEach`, `write.PartsEach`                      | NEW    | `icd/read`, `icd/write`, beside `DetachEach`                              |
| `Message.uses`, `BaseField.uses`                         | NEW    | `icd.oracle`; the precedent is `ICD.uses`                                 |

## 4 Implementation phases

Two pieces land alone, in either order. Each carries its Core, client, and Console code,
with no flag.

- **Phase 1: Plans.** Change kinds, `task.Writer.Effects`, the composer, the rehearsal
  on the plan route, the impact API, the clients, the words of the plan dialog per
  change kind, the Console ask points, and the `shared-items.md` change. Specs:
  `Effects` per effect and with none; a plan leaves no signal, status, or config change
  behind; a plan of an edit that the role cannot make shows the denial; a plan that
  changes a task the user cannot see fails with a denial that names no task, and so does
  its apply; a stale token is refused; each Console ask point against a live Core.
- **Phase 2: Where used per part.** The schema fields, in `icd.oracle` and in the
  current version file `versions/icd/v1.oracle`, which redeclares `ICD.uses` the same
  way. Then the hook, the helpers, the four integrations, the retrieve, and the Console
  counts. Specs: the helpers per accessor shape, disabled entries included; a retrieve
  that fills message and field uses and hides tasks that the caller cannot see.

**Compatibility**: No stored shape changes. The wire gains two change kinds and two
`uses` fields that are never stored. An older client on a newer Core is owed nothing.

| Phase | Scope                                              | Touches                                                                                                                                                                                                                                                                                                                                    | Depends on |
| ----- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Plan ICD edits and imports before they apply       | `schemas/synnax/impact_api.oracle`, `core/pkg/service/task`, `core/pkg/service/icd/edit`, `core/pkg/service/layer.go`, `core/pkg/api/bind`, `core/pkg/api/impact`, `core/pkg/api/layer.go`, `client/ts/src/impact`, `client/py/synnax/impact`, `console/src/platform/icd`, `console/src/platform/impact`, `docs/agents/ux/shared-items.md` | -          |
| 2     | Show the tasks that use each ICD message and field | `schemas/synnax/icd.oracle`, `schemas/synnax/versions/icd/v1.oracle`, `core/pkg/service/task/config`, `core/pkg/service/icd`, `core/pkg/service/bus`, `core/pkg/service/http`, `core/pkg/service/kafka`, `core/pkg/service/mqtt`, `core/pkg/api/icd`, `console/src/platform/icd`                                                           | -          |

## 5 Resolved decisions

1. **Plan by running the write**: The rejected option computes the plan from the parts
   that each task holds, through the hook of §3.2. Its downsides: a second copy of what
   detach and the fit check decide; it misses a type change and a new field with no
   default; it drifts each time an integration adds a rule. The trade is real: a plan
   costs one full ICD write and N reference checks, where a parts walk costs N config
   reads.
2. **"Where used" from configs, not from Gorp links to parts**: The rejected option
   gives Gorp a link to a part of a record, with a part key in its index. Its downsides:
   a new Gorp pattern, a new index, and new Oracle tags for the one link to a part that
   the census of 2026-11-27 confirmed. The trade is real: a retrieve reads N configs,
   where an index answers at once.
3. **Ask before an edit that reaches a task**: The rejected option applies the edit at
   once, then shows a notice that names the changed tasks and offers Undo, as
   `shared-items.md:40-41` says today for a field delete. A prototype of both flows on a
   local Core (2026-12-08) found its downsides. `confirms.md` item 2 asks before a
   change to a dependent that runs hardware, and the next Driver start deploys the edit.
   A notice closes after 7 s (`lyra/src/status/core/Aggregator.tsx:134`) and hover does
   not hold it, so the Undo is often gone before the user reads it. An Undo that lasts
   needs a history of ICDs and task configs, which the Git work owns (ruled 2026-11-27).
   The Undo writes back a copy of the messages and of each task config, so it erases an
   edit made after the first. The trade is real: one more click on each edit that
   reaches a task, with the dialog open about 60 ms after the click. An edit that
   reaches no task still applies at once.
4. **No new effect values**: `drop` and `keep` already mean "loses the part" and "keeps
   a link to what is gone". A new value would add a wire enum and Console text for the
   same meaning.
5. **Planned edits go through `impact.apply`**: The rejected option puts a token on the
   ICD dispatch route. Its downside: a second plan and apply path beside impact. The
   trade: the editor sends planned edits on a second route, and its form takes the
   result from the Core like a remote edit, so the change carries no dispatch key. An
   edit whose plan names no task goes there too, so its token still guards it.
6. **A service package composes the plan**: The rejected option composes the ICD write
   and the task effects in the impact API. Its downside: an API handler stays thin, and
   logic that needs business concepts goes in the service layer (`core/AGENTS.md`). The
   `icd` and `task` services cannot hold it, because each would then import the other.

## 6 What this RFC does not cover

- **What a running task runs after an edit**: A running task keeps the old ICD until it
  deploys again, and a Driver start deploys every task from the stored config. A fixed
  deployed copy belongs to the Git work (ruled 2026-11-27).
- **Plans for edits of other records that tasks use**: Enumerations, devices, and
  certificates. `task.Writer.Effects` takes any record, so each can add a change kind.

## 7 Open questions

1. The words of the two groups in the dialog, set in phase 1 with screenshots. The
   groups carry the words: the status text of the Core reads as code ("kind string",
   "data type float64"), as the prototype showed.
2. Whether the ICD clients get a short form of the dry run, such as
   `client.icds.plan_import`, in phase 1.
