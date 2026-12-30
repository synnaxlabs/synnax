---
section: minor
---

- The Arc editor shows an error on `-` for a series of an unsigned type, such as a
  `series u8`. Before, the code passed the checks in the editor, and then the Arc failed
  to compile with no position.
