---
section: breaking
topic: Arc
---

- The update stops some Arc automations that name a time channel, such as `daq_time`,
  until you edit them. The whole automation stops, also a part that controls a valve.
  Look for these automations before you update. In v0.62, open each automation in the
  text editor, press `Ctrl+F` (`Cmd+F` on macOS), and search for the name of each time
  channel. In a graph, look at the channel of each node. An automation that names no
  time channel does not stop for this reason. The update converts most of the others,
  and they go on as before. These can stop:
  - **It writes `daq_time` and a data channel that it timed**, such as
    `stamps -> daq_time` beside `trigger -> ai_0`. Remove the line that writes
    `daq_time`. Each sample then has the time of the value that caused it, or of the
    write. An automation can no longer choose the times of its samples.
  - **It sets the control authority of `daq_time` and of `ai_0` in different places**,
    such as in two flows, in two stages, or in the `authority` line and in a flow. In
    the place that names `daq_time`, set the authority that you want for `ai_0`.
  - **It sets the authority of `daq_time`, and a call of `set_authority` comes after a
    function**, such as `cmd -> check() -> control.set_authority(...)`. Set the
    authority of each data channel in a call of its own.
  - **It sets the authority of `daq_time` from a variable or an expression**. Set the
    authority of `ai_0` in its place.
  - **It gives `daq_time` to a function**, such as `f(c=daq_time)`, and the function
    also writes that channel, gives it to another function, or is in a module. Give the
    function `ai_0`, and read `time.of(c)` in it.

  After the update, the status of the automation says "Stopped until you change the
  text". It names the line and what to write there. For a graph, it says "Stopped until
  you change the Arc" and names the node. You can no longer edit a graph, so write the
  automation as text in a new Arc.

- The status "Check a control authority" on an Arc automation means that it can start
  with a higher authority than in v0.62. Before, the default authority of the automation
  also limited a data channel with its own authority, such as `ai_0` in
  `authority (50 ai_0 200)`, until the first call of `set_authority`. Now `ai_0` starts
  at 200. The status names the line. Set the authority that you want there.
