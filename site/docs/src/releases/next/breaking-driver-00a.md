---
section: breaking
topic: Driver
---

- The Driver and the C++ client connect to the Core with TLS by default. Before, they
  used TLS only with `secure: true` or a CA certificate. To connect to a Core that runs
  with `--insecure`, set `insecure: true` in the `connection` of the config file,
  `SYNNAX_DRIVER_INSECURE=true`, or `--insecure true`, or run `login` again and answer
  `Y` to "Connect without TLS?". A state file that `login` saved keeps its TLS setting.
  The C++ client also reads `SYNNAX_CLIENT_INSECURE`. `insecure` with a CA certificate
  is an error.
