---
section: minor
---

- A Sift stream task also sends data that arrives late, which it skipped in 0.62. When
  the Driver loses its connection to the Core and stores the samples of the outage
  afterward, the task starts to send them to Sift within about 10 seconds. See
  [Stream live data](/reference/ranges/sift#stream-live-data).
