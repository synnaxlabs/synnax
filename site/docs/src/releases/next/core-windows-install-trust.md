---
section: breaking
topic: Core config file
---

- On Windows, the Core no longer reads `\usr\local\synnax\config.yaml` by default,
  because other users of the computer can change that file. When it exists,
  `synnax start`, `synnax cert`, and `synnax service install` now stop. Check what is in
  the file. To use it, pass its path with `--config`. If you do not need it, delete it.
  An installed service does not change: it reads `C:\ProgramData\Synnax\config.yaml`.
