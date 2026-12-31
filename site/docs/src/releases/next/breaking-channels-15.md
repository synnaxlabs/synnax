---
section: breaking
topic: Channels
---

- The `--disable-channel-name-validation` flag is gone, because a channel name can now
  be any text. A Core that sets it to `true` does not start, so remove it from your
  command, your environment, and your config file.
- In Arc and in calculated channels, a handle that is not an identifier, such as one
  with a dash, goes in single quotes: `'PT-01'`. The upgrade adds the quotes to the Arc
  automations and the calculated channels that you have. A variable, function,
  parameter, or stage can no longer hold a dash, so the upgrade writes `_` in its place:
  `my-fn` becomes `my_fn`. A warning status names each place to check.
