---
section: breaking
topic: Channels
---

- A channel name can now hold any visible text, such as `PT-01` or `Tank pressure`, but
  no `.` and no invisible character, and it cannot start or end with a space. The Core
  refuses such a name when you create or rename a channel. In Arc and in calculated
  channels, a name that is not an identifier, such as one with a dash, a space, or a
  leading digit, goes in single quotes: `'PT-01'`. The
  `--disable-channel-name-validation` flag is gone: a Core that sets it to `true` does
  not start, so remove it from your command, your environment, and your config file. The
  upgrade adds the quotes to the Arc automations and the calculated channels that you
  have. A variable, function, parameter, or stage can no longer hold a dash, so the
  upgrade writes `_` in its place: `my-fn` becomes `my_fn`. A warning status names each
  place to check.
