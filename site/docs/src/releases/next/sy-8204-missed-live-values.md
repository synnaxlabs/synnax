---
section: minor
---

- A live calculation could miss values, or use an older value of an input, when a
  channel that it reads sent several separate stretches of samples at once. This
  happened when it read another calculation, or data whose times were written in several
  sessions with gaps. Live results now have all of these values. Values read from
  history were right before.
