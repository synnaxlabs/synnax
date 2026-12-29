---
section: minor
---

- The TypeScript client exports `Unreachable`, `Timeout`, `NoTLS`, `RequiresTLS`,
  `UntrustedCertificate`, and `KeyExchangeRefused`, so you can catch them with no import
  from `@synnaxlabs/freighter`. In Node.js, Bun, and Deno, a Core certificate that
  expired, is not valid yet, or is for a different host now throws
  `UntrustedCertificate`, and its `problem` names the cause. Before, it threw the
  `TypeError` of the runtime.
