---
section: breaking
topic: HTTP
---

- Read tasks in code take an ICD: `http.ReadField` is removed, and an endpoint drops
  `fields` and `index`. Python `http.ReadEndpoint` drops them with no error, so the
  endpoint reads no messages and the task fails when it is configured. In TypeScript,
  `fields` and `index` are type errors. The update converts stored tasks.
