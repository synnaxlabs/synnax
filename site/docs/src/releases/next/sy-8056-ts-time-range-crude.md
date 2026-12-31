---
section: minor
---

- In the TypeScript client, `equals`, `overlapsWith`, `contains`, and `boundBy` of
  `TimeRange` take any object with a `start` and an `end`, such as
  `{ start: 0, end: TimeSpan.seconds(5) }`. `truncate`, `remainder`, and `formatBySpan`
  take any time span form.
