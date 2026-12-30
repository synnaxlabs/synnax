---
section: breaking
topic: Driver
---

- The Driver reads certificates, secret files, and its env file only from a regular file
  of at most 16 MiB. A CA certificate or an env file from a FIFO, such as a shell
  process substitution (`<(...)`), worked before, and now gives an error. Save it to a
  regular file. A link to a file still works.
