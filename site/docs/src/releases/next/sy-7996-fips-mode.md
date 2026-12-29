---
section: breaking
topic: FIPS mode
---

- On Linux and macOS, `--fips` now runs the Core in FIPS mode, with the validated Go
  Cryptographic Module. The Core then refuses a license key that is bound with Argon2id
  fingerprints, and logs a link to get a new key. It also refuses TLS clients and
  certificates that need an algorithm that NIST does not approve. Before, `--fips` only
  refused Argon2id and bcrypt password hashes. See
  [`--fips`](/reference/enterprise/cli-reference).
