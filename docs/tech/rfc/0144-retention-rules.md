# 144 Retention rules

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-27
- **Related**: [RFC 0120 - Channel storage and time](0120-channel-storage-and-time.md),
  [RFC 0121 - Cesium segments and pointer log](0121-cesium-segments-and-pointer-log.md)

## 0 Summary

A retention rule tells the Core how long to keep telemetry. It has a target, one base
time, and a list of what to keep longer: data inside any range, or inside ranges with a
label. The Core applies the rules each hour through the same delete that a person uses.
A person has 24 hours to correct a mistake before any data goes.

## 1 Motivation

A Core that records all day fills its disk, and most of what fills it is the time
between tests. Today a person must find that time and delete it by hand. People already
mark their tests with ranges, so the Core can tell the two apart.

## 2 Principles

It relies on principles 1, 2, 4, 10, 11, and 12 of `docs/agents`, and on "Standing
rules" in `docs/agents/domain-model.md`, which this work adds. It adds three rules:

1. **Off by default**: No update deletes data. A Core with no rule deletes nothing.
2. **The list only keeps longer**: Order never matters, since the longest time wins.
3. **Time is the only thing that deletes at once**: A pass deletes a sample only when
   the rules, ranges, labels, and folders of the last 24 hours all let it go.

## 3 Design

### 3.0 Stored shape

```oracle
Rule struct {
    key         Key = create  { @key }
    target      resource.ID?  {
        // The project, channel folder, or channel. Absent for the whole Core.
        @ref kind      place
        @ref on_delete cascade
        @ref types     project group channel
        @ref unique
    }
    keep        telem.TimeSpan?  // Absent keeps the data forever.
    keep_longer Protection[]
}

Protection struct {
    label label.Key?  {          // Absent for data in any range.
        @ref kind      use
        @ref on_delete restrict
    }
    keep  telem.TimeSpan?        // Absent keeps the data forever.
}
```

- `target` has the shape of the `owner` of a status (`schemas/synnax/status.oracle`).
  `@ref unique` compares only targets that exist, so the writer refuses a second rule
  with no target. It also refuses a folder of another type than channels.
- A rule goes with its target. The Core refuses to delete a folder that still holds a
  record, so the `DeleteMembers` hook of channel folders deletes the rule first, as it
  does tombstones. The plan of a folder delete or an ungroup lists the rule.
- The label of a rule cannot be deleted. The refusal names the rule by its target.
- Each `keep` is at least 1 hour. An entry with a shorter time than the base is allowed
  and does nothing, so a person can raise the base alone. A label has one entry.

A second record holds the facts about the past that the next pass needs and cannot work
out again. The Core alone writes it. It has no API, as `channel_tombstone` has none. Its
other keys are not links, since each pass drops the ones that are gone.

```oracle
Coverage struct {
    rule     Key              { @key }  // It goes with its rule.
    starts   telem.TimeStamp  // No delete comes before it.
    channels map<channel.Key, telem.TimeStamp>  // When a pass found each.
    kept     Kept[]
    held     telem.TimeStamp? // When a pass first found too much to delete.
}

Kept struct {
    label      label.Key?         // The entry of `keep_longer`.
    time_range telem.TimeRange
    lost       telem.TimeStamp?   // When a pass found that the entry lost this time.
}
```

- The save of a rule sets `starts` to 24 hours from now in the same transaction when the
  rule is new, shortens a time, or loses an entry that did something. A rule that only
  keeps more keeps its `starts`.
- A pass that finds no record for a rule makes one that starts in 24 hours. A lost
  record so delays a delete and never causes one.

### 3.1 Which rule applies

The nearest rule wins: that of the channel, then of its folder, of each folder above, of
the project, and of the Core. A channel sits in one folder or directly in one project,
and a folder in one parent, so two rules never tie. The other common answer, the
shortest time wins (VictoriaMetrics, S3), cannot say "keep this one channel longer".

`client.retention_rules.applied(channels)` returns the rule of each channel. The target
of the rule says where it comes from. A channel with no rule and a virtual channel,
which stores no data, are absent.

A range covers time, not channels, so "any range" also keeps the data of other rigs from
that time. A label on the ranges of one rig, on the rule of its folder, separates them.

### 3.2 What is due

For a rule at time `now`, data is due when it is older than `now - keep` and no entry
keeps it. An entry keeps its time in `kept`, lost or not, that is newer than `now` minus
its own time. Each limit moves in steps of 1/30 of its time, in full hours from 1 to 24,
so a file is not rewritten each hour. Data stays for its time plus at most one step and
one pass.

### 3.3 The pass

`retention.Service` stores the rules. `retention/runtime` works out what they delete and
makes a pass each hour, as `framer/calculation` executes the records of `calculation`.
It takes its clock as an input. A pass reads the rules, channels, folders, and ranges in
one snapshot. Then, for each rule, also one that has not started:

1. **It updates the record.** A channel that is new to the rule gets the time now. Time
   that an entry no longer matches gets `lost`, and leaves after 24 hours. Time that
   matches again is no longer lost. The record is saved before any delete, and only when
   it changed.
2. **It asks `PreviewDelete`** for the size of each due stretch and of the lost time.
   Stretches with no data join the times to keep, so the delete skips them.
3. **It holds a delete that is too large.** When all rules together would take more than
   half of all stored data, each of them sets `held`, raises a warning, and waits for 24
   hours. A rule that has not started counts, so both waits pass together. `held` goes
   after the delete, or when the total falls to half. A pass that fails to size a rule
   does not know the total, so it ends no wait early.
4. **It asks who still needs the time.** A Sift stream that fell behind reads what it
   has not sent from storage. The pass leaves out that time of the channels that the
   stream sends, and names the task in the status. The hold ends when the stream has
   sent it, when the task is deleted, or when the disk is full. A pass that cannot tell
   who needs the time deletes nothing, and each status says why.
5. **It deletes** the due time in one call of `DeleteTimeRange` for each group of 500
   channels, once the rule has started. Before each group it reads the rule, its
   channels, and the ranges again, so an edit, a nearer rule, or a move stops a long
   pass. A channel under the rule for less than 24 hours is left out, and the status
   says so.

The first step finds each way to lose protection with no hook in another service: a
range that is deleted or shortened, a label taken off a range, a channel that moves, a
folder that is ungrouped, and a nearer rule that is deleted. No step stores how far the
deletes came. What a failed pass, a channel that refuses, or a video keyframe leaves is
due again in the next pass. In memory, the service skips a rule whose due time and
channels are those of its last full delete.

The pass asks through a function that `core/pkg/service/layer.go` passes in, as channel
folders get `DeleteMembers`. So `retention/runtime` knows no task type, and a link to
another Core joins through the same door. A stream that was deleted and made again owes
nothing from before.

- **A clock that goes back**: A stored time after now counts as now.
- **A channel that refuses**: A refusal names its channel, such as one that a persist
  only writer holds. The pass leaves that channel out, asks again for the rest of the
  group, and names it in the status.
- **An error with no channel**: It ends the work of the pass for that rule, whose status
  says why. The other rules go on. When the Core cannot size all stored data, the pass
  deletes nothing, and the Core logs why.
- **Recording channels**: A delete keeps the newest sample of a recording channel, and
  the recording goes on.
- **Time channels**: The delete takes the stamps that no channel uses any more. No rule
  names a time channel.
- **Cost of a pass**: On a laptop, the first delete of a rule on 1,000 channels with 100
  ranges takes 0.4 s, and 85 % of 1.7 GB returns within 2 minutes. Each later pass takes
  0.01 s. With 10,000 channels, 1,000 ranges, and 20 rules, the first delete takes 96 s
  and writes 6 GB of log and heads, once. Each later pass takes 0.6 s and writes 0.4 MB.
  During that first delete, a commit of 1,000 live channels takes 33 ms at the median
  and 240 ms at the p99, against 19 ms and 158 ms before it.
- **Cost on the disk**: Under a rule of 1 day, a channel that records at 10 Hz writes
  2.7 bytes for each byte that it records. Its files hold 0.9 of the size of a day of
  raw samples on average, and 1.3 at most.

### 3.4 What a person sees

- **Console**: One dialog, from the menu of a channel, folder, or project, and from a
  command for the whole Core. It shows the saved data on a timeline, colored by what the
  rule does to it, and each range that loses data. A target with no rule of its own
  shows the rule that it follows. A person who may not edit rules can open the dialog,
  and changes nothing in it.
- **Preview**: `client.retention_rules.preview` takes what `create` takes, so the rule
  need not be saved. It takes the place of the rule that its target has. The preview
  returns when the rule starts, the size that it deletes at that time, the space that
  returns, and the size and count of the ranges that it keeps. It deletes nothing. For a
  rule that has started, the size includes the data that a pass still holds for its last
  24 hours, because that data goes too.
- **Retrieve**: `targets` finds the rules of given projects, folders, and channels, and
  `has_target=False` finds that of the whole Core.
- **Status**: One for each rule, which the rule owns. It says what the last delete took
  and when, what waits, for whom, and until when, and each channel that refused. Before
  `starts`, it says what the rule will take. The Core never reads it back, so the first
  pass after a restart no longer tells of a delete before it. The log does.
- **Log**: One line for each delete by a rule, with the rule, the count of channels, the
  times, and the size. One line for each delete by a person, with the user, the count of
  channels, and the times.

```python
client.retention_rules.create(
    target=rig,
    keep=30 * sy.TimeSpan.DAY,
    keep_longer=[
        sy.retention.Protection(keep=365 * sy.TimeSpan.DAY),  # Any range.
        sy.retention.Protection(label=qualification),  # Forever.
    ],
)
```

`target` takes the project, folder, or channel itself. It has no default: `None` is the
whole Core, so a forgotten target is an error. With no `keep_longer`, the clients send
"any range, forever". An empty list keeps no range.

### 3.5 Access

A rule has its own resource type, `retention_rule`. Owners and Engineers edit rules, and
Operators and Viewers see them. The save, delete, or preview of a rule also needs the
right to delete samples: those of the channel, or, for a wider target, those of every
channel, since channels join it later. A delete needs it because a wider rule can take
over and delete the data sooner.

The type goes in the lists of `rbac/builtin/builtin.go`. The upgrade from v0.62 replaces
each built-in role with its shipped values, so that is enough before v0.63.0 ships. A
later release needs a migration, because the Core never changes a role that exists.

## 4 Compatibility

The records are new, so nothing migrates. A Core that goes back to v0.62 does not know
the rules and deletes nothing.

## 5 Limits

- On an updated Core, files from before v0.63 give their space back only once the Core
  can rewrite them (RFC 0121 §5.1).
- The 24 hours are hours of the clock. A Core that is off, or a clock that jumps ahead,
  uses them up. Only the check for half of all data covers a jump.
- Old data that arrives in a channel already under a rule goes within a step. An import
  warns about it.
- A pass sees only what is there when it starts. A range, a label, or a move of a
  channel that comes and goes between two passes gets no 24 hours.
- A rule that a person shortens deletes nothing for 24 hours, also what was due before.
- An ungroup of a folder deletes its rule, and a move puts a channel under another one.
  Neither asks for the right to delete samples (§3.5). The 24 hours of §3.3 cover both.
- An export of a project leaves its rules out.

## 6 Checks

- Specs on a real in-memory Core with a clock that the spec sets: each level of §3.1;
  each cause in §3.3 before and after its 24 hours, also just before the data is due and
  just before `starts`; a restart in each wait; a clock that jumps ahead and back; a
  hold across three rules; a stream that is behind, that catches up, and that is
  deleted; a full disk during a hold; a channel that refuses beside one that does not; a
  record that is lost; the delete and the ungroup of a folder with a rule; video; and a
  recording that goes on.
- An upgrade from v0.62.1, after which an Engineer can save a rule and an Operator
  cannot.
- The measurements of §3.3, before the merge.

## 7 Implementation phases

Phase 1 is one pull request, since rules with no pass do nothing. Both land before
v0.63.0.

| Phase | Scope                                        | Touches                                                                                                    | Depends on |
| ----- | -------------------------------------------- | ---------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add retention rules to the Core and clients  | `schemas`, `core/pkg/service`, `core/pkg/api`, `core/pkg/transport`, `client/py`, `client/ts`, `site/docs` | -          |
| 2     | Add the retention rule dialog to the Console | `console/src`, `pluto/src/retention`, `docs/agents/ux`, `site/docs`                                        | 1          |
