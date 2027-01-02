# Confirms and changes to links

The UI side of design principle 12 (`principles.md`) for a change that touches links
between records (`../stored-data.md`, principle 11).

<!-- R-d14e66 ruled Q2017 Q2016 -->

**A change that touches links SHOULD show its plan, and ask only where the user must
choose**

- Default:
  1. Plan every change that touches links before it runs: rename, move, delete, and
     edits to part of a record.
  2. Fix and count a dependent that only describes the target. Ask about a dependent
     with value of its own, or one that runs hardware.
  3. Keep "Are you sure?" on delete as a general rule, and say what the delete affects.
  4. Show every blocker at once, one choice per group, with safe defaults, not one error
     per try.
  5. Stopping a running task is a named step. A failed stop changes nothing.
  6. Every record has "where used", from the same index the plan uses.
  7. Scripts get the same plan as a dry run.
- Why: a user who deletes a task and gets a pile of errors to untangle cannot go on.
- Deviate when: you MAY add a confirm when users have made a mistake that it would have
  stopped. Show the evidence.
- Generalizes to: every rename, move, and delete in the Console, the clients, and the
  CLI.
- Checked by: the `ux-work` skill and the PR review; the plan review in the clients and
  the CLI.

## Delete saved data

- The Delete data dialog is its own confirm: one screen with no name to type. It shows
  what goes, in numbers, while the user chooses: the size, the disk space that comes
  back, and each range that loses data.
- A press of the button reads the numbers again, then deletes with no second question.
  It asks once more, at the bottom left, only when another range loses data, a kept
  range no longer keeps its data, or the size grew by more than 10%. The size asks only
  once for the same choice, so live data never makes it ask forever.
- The button names the loss ("Delete 268 GB"). It stays disabled until the size belongs
  to the current choice.
- "Keep ranges" keeps the data in every range. It is off at the start.
- From a part of the saved data on the page of a channel, the dialog opens on that time,
  up close.
- Red marks only what goes: the bars and the span on the timeline, and the button.
- "Delete data" is its own item in the menus of channels, folders, and one range, apart
  from "Delete", which deletes the record. A user who may not delete data does not see
  it.

## Retention rules

- "Retention rule" opens one dialog for a channel, a folder, or a project, and "Set
  retention rule for all channels" opens it for the whole Core. It opens in a dialog,
  never in place on a page.
- The form asks two things: "Delete data older than", and "Except data in" with a time
  for each exception. A new rule starts with the exception "Any range", "Keep forever".
- An item with no rule of its own shows the rule that it follows: "Same as stand_1: 90
  days". Without a rule above it, it shows "Never".
- While an item follows a rule, a link names its owner: "Open the rule of stand_1 →". It
  shows that rule in the same dialog. It goes away once the user changes something.
- The timeline colors the saved data by what the rule does to it: red goes, the primary
  color is newer than the limit, green is in any range, and a label keeps its own color.
  The line under each exception carries the same color and the size that it keeps.
- A person drags the limit on the timeline. The time in the form follows, on whole days,
  or on whole hours when the timeline is zoomed in.
- The result says how much goes and when: "232 MB will be deleted tomorrow at 14:44".
  Each range that loses data is in the list beside it.
- The button says "Create rule", "Save", or "Remove rule". It stays disabled until the
  rule is changed, each exception has its ranges, and the preview fits the rule.
- A user who may not change rules sees the same dialog with one "Close" button. A user
  who may only change the rule, or only remove it, finds the button for the other
  disabled, and its tooltip says why.
