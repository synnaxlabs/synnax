---
section: breaking
topic: Driver
---

- The C interface, which LabVIEW calls, connects with TLS by default.
  `synnax_options_set_insecure` replaces `synnax_options_set_secure`: set it to `1` to
  connect to a Core that runs with `--insecure`. When you set neither it nor a CA
  certificate, the open reads `SYNNAX_CLIENT_INSECURE`, as the C++ client does.
