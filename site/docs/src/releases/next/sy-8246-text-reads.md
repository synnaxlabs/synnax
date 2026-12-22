---
section: minor
---

- Reads of text and JSON channels are faster. The first read of a short span in a long
  recording no longer goes through the whole recording to find it. Large reads of these
  channels arrive in parts of at most 64 MiB, so the Core needs less memory for them.
