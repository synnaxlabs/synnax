---
section: minor
---

- A Sift stream task also sends data that arrives late. When the Driver loses its
  connection to the Core and stores the samples of the outage afterward, they reach Sift
  within about 10 seconds. In 0.62, they never did. See
  [Stream live data](/reference/ranges/sift#stream-live-data).
