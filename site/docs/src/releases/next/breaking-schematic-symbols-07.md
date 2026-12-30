---
section: breaking
topic: Schematic symbols
---

- Schematic symbols and table cells now count as stale after 30 seconds with no new
  sample, not 5, so a channel that sends every 10 seconds no longer looks stale between
  samples. The update changes each saved timeout of 5 seconds, the old default, to 30
  seconds, and keeps every other timeout. It cannot tell a 5 that you typed from the
  default. To see a loss sooner, set a shorter **Timeout** on the symbol or the cell
  after the update. Python and TypeScript: a config with no timeout gets 30 seconds.
