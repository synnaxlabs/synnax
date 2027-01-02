---
section: breaking
topic: Python client
---

- A project, a channel, or a range that you pass to name a record must have a key.
  Before, a `sy.Project` that nobody created named a project that does not exist, so a
  call could return nothing. Now such a record raises `sy.ValidationError`. This applies
  to `project=`, to the channels of a call, to the `parent` of a range, and to the
  target of a retention rule. Create the record first. A project that you pass to
  `client.projects.create` has its key after the call. For a channel or a range, use the
  one that `create` returns.
