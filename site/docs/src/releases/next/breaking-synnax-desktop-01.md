---
section: breaking
topic: Synnax Desktop
---

- On Linux, Synnax Desktop writes its logs to `$XDG_STATE_HOME/synnax`, or to
  `~/.local/state/synnax` when the variable is unset. An existing install keeps its
  older logs in `~/.local/share/com.synnaxlabs.desktop/logs`, and Synnax Desktop does
  not move or delete them.
