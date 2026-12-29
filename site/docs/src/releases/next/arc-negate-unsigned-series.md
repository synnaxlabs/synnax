---
section: minor
---

- `-` works on an unsigned series in Arc, such as a `series u8`. Each element wraps, as
  a single unsigned value does. Before, the code passed the checks in the editor, and
  then the Arc failed to compile.
