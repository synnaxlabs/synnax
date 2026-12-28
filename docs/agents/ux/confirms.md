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

- The Delete data dialog is its own confirm: one screen with no second question and no
  name to type. It shows what goes, in numbers, while the user chooses: the size, the
  disk space that comes back, and each range that loses data.
- The button names the loss ("Delete 268 GB"). It stays disabled until the size belongs
  to the current choice.
- "Keep ranges" keeps the data in every range. It is off at the start.
- Red marks only what goes: the bars and the span on the timeline, and the button.
- "Delete data" is its own item in the menus of channels, folders, and one range, apart
  from "Delete", which deletes the record. A user who may not delete data does not see
  it.
