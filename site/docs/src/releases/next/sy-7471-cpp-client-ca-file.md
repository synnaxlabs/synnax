---
section: breaking
topic: C++ client
---

- The CA certificate must be a regular file of at most 16 MiB. A CA certificate from a
  FIFO, such as a shell process substitution (`<(...)`), worked before, and now gives an
  error. Save it to a file, and set `ca_cert` or `SYNNAX_CLIENT_CA_CERT` to its path.
- `GRPC_DEFAULT_SSL_ROOTS_FILE_PATH` follows the same rule. A FIFO, a device, or a file
  over 16 MiB there now gives an error. On Linux and macOS, a folder also gives an
  error. Before, the client ignored the folder and used the system trust store. Set the
  variable to a certificate file, or unset it. A missing file still means the system
  trust store.
