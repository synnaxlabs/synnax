---
section: breaking
topic: TypeScript client
---

- `insecure` replaces `secure`, and `SYNNAX_CLIENT_INSECURE` replaces `SYNNAX_SECURE`.
  The old names still work in 0.63 as the inverse, with a warning, and go in 0.64. To
  serve older and newer clients at once, give both names. `secure` and `insecure` with
  values that disagree throw `ValidationError`. When `SYNNAX_CLIENT_INSECURE` is set,
  the client does not read `SYNNAX_SECURE`, because the Core reads `SYNNAX_` variables
  as its own flags. Synnax Desktop writes `secure` to its file, and the client reads it.
