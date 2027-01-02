---
section: breaking
topic: TypeScript client
---

- `schemas` of a `task.Task` is now optional. A task that you retrieve or create without
  schemas has `schemas` undefined, not a set of default schemas. Check that it is
  defined before you read it.
