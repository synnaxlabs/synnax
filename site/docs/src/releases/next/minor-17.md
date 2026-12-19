---
section: minor
---

- In TypeScript, a `write` no longer loses its frame without an error when the Core has
  ended the writer's stream. It throws the Core's error, or `framer.WriterClosedError`
  when the Core gave none. See [write errors](/reference/client/write-data#errors).
