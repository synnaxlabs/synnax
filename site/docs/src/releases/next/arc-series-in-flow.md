---
section: breaking
topic: Arc
---

- A function or an expression that gives a series, such as `tank_pt -> window()`, is a
  compile error in a flow (`E5004`). Before, it compiled, and then the task failed to
  start on the Core. On a Driver, the next function read wrong data or stopped with an
  error. Use the series in the body of a function, and return one value.
