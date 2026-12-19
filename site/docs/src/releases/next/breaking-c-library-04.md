---
section: breaking
topic: C library
---

- `synnax_writer_open` takes one writer options handle in place of its list of
  parameters. Make the options with `synnax_writer_options_new`, set each one with its
  own setter, such as `synnax_writer_options_set_channels`, and free them with
  `synnax_writer_options_free`. An option that you do not set has the default of the C++
  client, so auto commit is on unless you set it to 0.
