---
section: breaking
topic: C library
---

- `synnax_interface_version` returns the version of the C interface. Compare it with
  `SYNNAX_INTERFACE_VERSION` in `synnax.h`. The header also names the return codes:
  `SYNNAX_CODE_OK`, `SYNNAX_CODE_ERROR`, `SYNNAX_CODE_INTERNAL`, and
  `SYNNAX_CODE_VALIDATION`. A call with an argument that is not valid returns
  `SYNNAX_CODE_VALIDATION`, so you can tell your own mistake from a fault in the
  library.
