---
section: feature
---

### Update the Core with one click, after the current recording

- On Windows and macOS, the Synnax Core tool now shows when a new version of the Core is
  out, and installs it with no terminal. You see each step, and when an update fails,
  the old Core comes back by itself.
- An update no longer has to interrupt a recording. Choose **After recording**, and the
  Core installs the update once no task and no client saves data for 30 seconds. In a
  terminal, use `synnax update <version> --when-idle`.
- A computer with no internet access can update from a file, and the tool checks that
  Synnax signed it.
- The tool can also go back to the version before the update. `synnax update undo` now
  stops and starts the Core service for you. See
  [Update the Core with no terminal](/reference/enterprise/service#update-the-core-with-no-terminal).
