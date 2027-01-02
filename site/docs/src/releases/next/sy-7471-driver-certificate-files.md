---
section: breaking
topic: Driver
---

- The Driver reads certificates, secret files, and its env file only from a regular file
  of at most 16 MiB. A CA certificate or an env file from a FIFO, such as a shell
  process substitution (`<(...)`), worked before, and now gives an error. Save it to a
  regular file. A link to a file still works.
- `GRPC_DEFAULT_SSL_ROOTS_FILE_PATH` follows the same rule. A FIFO, a device, or a file
  over 16 MiB there now gives an error. On Linux and macOS, a folder also gives an
  error. Before, the Driver ignored the folder and used the system trust store. Set the
  variable to a certificate file, or unset it. A missing file still means the system
  trust store.
