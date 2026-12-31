---
section: breaking
topic: Channels
---

- Change the expression and the operations of a calculated channel through the
  calculation that writes it. A channel dispatch that sets `expression` or `operations`
  fails. Python: `channels.set_expression` is removed, so use
  `calculations.set_expression` with the key of the calculation, from
  `calculations.retrieve(output=ch.key, one=True)`. TypeScript: use
  `calculations.setExpression` with the key in `ch.payload.calculation`.
