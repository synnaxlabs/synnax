---
section: fix
topic: Arc
---

- A function that writes a channel through a variable, such as `out := target`, no
  longer counts as a reader of that channel. A stage that called it could fail to
  compile with a flow loop error.
