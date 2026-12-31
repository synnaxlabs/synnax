---
section: breaking
topic: Channels
---

- TypeScript: a channel no longer holds the status of the calculation that writes it,
  and `Channel.isCalculated` and the `isCalculated` function are removed. Use
  `ch.calculated` to tell whether a calculation writes the channel. Read the status from
  the calculation:
  `calculations.retrieve({ key: ch.payload.calculation, includeStatus: true })`.
