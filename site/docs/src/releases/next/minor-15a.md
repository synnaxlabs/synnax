---
section: minor
---

- To find the channels that calculations write, use `channels.retrieve(calculated=True)`
  in Python or `channels.retrieve({ calculated: true })` in TypeScript. Set the filter
  to `False` or `false` to exclude them.
