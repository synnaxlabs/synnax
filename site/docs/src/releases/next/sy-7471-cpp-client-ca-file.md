---
section: breaking
topic: C++ client
---

- The CA certificate must be a regular file of at most 16 MiB. A CA certificate from a
  FIFO, such as a shell process substitution (`<(...)`), worked before, and now gives an
  error. Save it to a file, and set `ca_cert` or `SYNNAX_CLIENT_CA_CERT` to its path.
