# Status and toasts

Follow the status text rule in `../status.md`. The name holds the object. The
description says why in a sentence, then gives the raw error.

<!-- R-cd360b ruled Q2149 -->

**A status SHOULD show where it happened, and toast by what it is for**

- Default: a message shows where it happened, and toasts only when that place is off
  screen. Toast by what a status is for, not by its variant:
  - a reply to the user toasts;
  - an alarm toasts;
  - a state shows on its own item, and toasts only when the item is in use and goes bad;
  - an offer toasts once.

  Warnings on tasks and devices wait 5 s before they toast. A problem on a rack covers
  the toasts of its children. The task footer rule in `tasks.md` is one case of this
  rule. The window lengths, the text, and the look of the stale-data sign on a
  visualization are still open; the rest of RFC 0092 is settled.

- Why: boot toasts on Synnax Desktop (the NI scanner, an EtherCAT raw socket) flooded
  the screen with warnings that nobody could act on.
- Deviate when: the founder rules otherwise for one status.
- Generalizes to: every status surface in the Console. Not to the text of a status,
  which `../status.md` sets.
- Checked by: the PR review.
