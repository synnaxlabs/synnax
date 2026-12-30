---
section: minor
---

- The first read of a short span in a long recording of text or JSON is faster. For data
  recorded from this release on, the Core no longer goes through the whole recording to
  find the span. Large reads of these channels arrive in parts of about 64 MiB, so the
  Core needs less memory for them.
