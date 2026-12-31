---
section: minor
---

- In the TypeScript client, `client.timesWithData` accepts a `Channel` object, as `read`
  does, so you no longer pass `channel.key`. The type hints of `times_with_data` in the
  Python client accept one too.
