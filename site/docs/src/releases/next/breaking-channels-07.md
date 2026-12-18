---
section: breaking
topic: Channels
---

- The `internal` field and filter of a channel is now `builtin` in Python, C++, and
  TypeScript. Only the Core sets it, so `sy.Channel` and `channels.create` no longer
  take it. In Python, `sy.Channel(internal=...)` raises `TypeError`, and
  `channels.retrieve(internal=...)` raises `pydantic.ValidationError`. In TypeScript, a
  `where` filter with `internal` fails validation. Rename it in your scripts.
