---
section: breaking
topic: TypeScript client
---

- `arrivalTimed` replaces the writer option `autoIndex`. The Core stamps each write when
  it arrives, and refuses a write that holds timestamps. With `autoIndex`, it used the
  timestamps that a write held. To do both, open two writers.
