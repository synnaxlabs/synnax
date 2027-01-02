---
section: breaking
topic: Core settings
---

- `synnax cert ca`, `synnax cert node`, and `synnax service install` stop when a config
  file or a `SYNNAX_*` environment variable gives a setting a value of the wrong type.
  Before, `key-size: big` made a key of the default size, and `SYNNAX_ENCRYPT=yes`
  installed a Core with no encryption, with no message.
