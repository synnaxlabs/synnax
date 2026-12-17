---
section: breaking
topic: C library
---

- `synnax_client_open` takes one options handle in place of its list of parameters. Make
  the options with `synnax_options_new`, set each one with its own setter, such as
  `synnax_options_set_host`, and free them with `synnax_options_free`. Build your code
  again with the new header, and update the call nodes in LabVIEW.
