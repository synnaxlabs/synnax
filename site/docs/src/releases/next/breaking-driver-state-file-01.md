---
section: breaking
topic: Driver state file
---

- The Driver writes its state file atomically, so a crash or power loss while it saves
  an API key never leaves a damaged file. Each save now needs write access to the
  directory of the state file. A `--state-file` in a directory that the Driver cannot
  write, or a state file mounted alone in a container, fails at the first save. Mount
  the directory instead.
