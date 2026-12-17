---
section: breaking
topic: Client environment variables
---

- C++: the CA certificate variable of the client is now `SYNNAX_CLIENT_CA_CERT`, so it
  no longer collides with the `--ca-cert` flag of the Core. In 0.63, `SYNNAX_CA_CERT`
  still works when `SYNNAX_CLIENT_CA_CERT` is unset or empty, and logs a warning once.
