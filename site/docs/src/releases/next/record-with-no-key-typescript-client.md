---
section: breaking
topic: TypeScript client
---

- A project or a channel that you pass to name a record must have a key. The type
  `project.Lookup` now requires the `key` of a project. A project or a channel with no
  key throws a `ValidationError`, or a `ParseError` when it is the `project` of an
  iterator, a streamer, or a writer. Before, a project with no key named a project that
  does not exist. Use the record that `create` returns.
