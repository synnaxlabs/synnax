---
section: breaking
topic: Core
---

- `--debug` now changes only the log level, for the Core and its embedded Driver. It no
  longer serves Go profiles under `/debug/pprof/`, which every network could read with
  no login. To get profiles, start the Core with `--profiler-port 6060` and read
  `http://127.0.0.1:6060/debug/pprof/` on the same computer.
