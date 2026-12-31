# Status text

The text of every status. Where the Console shows one, and when it toasts, is in
`ux/statuses.md`.

<!-- R-fa9df1 ruled Q2151 -->

**Every status SHOULD split its text into a name, a message, and a description**

- Default:
  - `name`: what it is about, such as a task, device, or rack. Empty if nothing named.
  - `message`: what happened, in one short line: "Failed to start task", "Started task".
    A status that reports a state names the state: "Driver not running".
  - `description`: why, and what to do now, in full sentences. Raw error text goes here.
    Put a command, flag, path, or variable in backticks; the Console shows it as code.
    It starts with a capital, or with a name in quotes. An error text starts with a word
    of ours or a quoted value, never a bare value, so that `fromException` can add the
    capital.

  If the message alone does not tell the outcome, or it says "because", split it. A
  status that repeats reuses its key, and a local status keeps changing numbers out of
  its description, because toasts group by variant, name, message, and description. You
  MAY summarize long content (lists, paths, compiler output) in the message and give it
  in full in the description, from `err.data()`, never with the `[type]` prefix.

- Why: a line that holds the cause and the fix cannot be read at a glance.
- Deviate when: the user writes the status text.
- Generalizes to: Core, Driver, Arc runtime, Console, and client statuses, and docs
  examples. Not to error values inside code that no status shows.
- Checked by: the PR review.
