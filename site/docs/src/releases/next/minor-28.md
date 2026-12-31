---
section: minor
---

- In the TypeScript client, `status.toError`, `status.detailsOf`, and `status.toString`
  take a status before `status.create` stamps it, so you do not need to stamp it first.
