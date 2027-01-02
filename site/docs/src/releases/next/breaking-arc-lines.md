---
section: breaking
topic: Arc
---

- Each statement, step, and item of an Arc goes on its own line, and the end of the line
  ends it. A comma does not separate steps. A statement can take more than one line only
  inside `( )`, `[ ]`, or the `{ }` of a list, where each line ends with an operator, a
  comma, or the open bracket. A `{` and an `else` go on the line above. A line of a
  function or a stage that is only a value, such as `x * 2`, is an error. A line that
  starts with `-` or `[` is now a new statement: before, `f()` and then `-1 -> valve` in
  a stage wrote `f() - 1`. The editor has quick fixes, and the formatter makes the same
  changes. The Core changes stored Arcs, calculated channels, and imported Arc files
  from an older version, and keeps their meaning, with one exception: a value alone in a
  stage that can have an effect, such as a call or an integer division, and that reads a
  channel ran in each cycle, and now runs when the channel gets new samples. A warning
  names each such line. Change Arc text that you keep outside Synnax. See
  [lines](/reference/control/arc/reference/syntax#lines).
