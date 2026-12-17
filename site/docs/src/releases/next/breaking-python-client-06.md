---
section: breaking
topic: Python client
---

- With no `ca_cert`, the client trusts the certificate store of the operating system. A
  CA in the macOS Keychain needs no setup, and a python.org Python on macOS connects
  with no "Install Certificates" step. On macOS and Windows, the client no longer reads
  `SSL_CERT_FILE` or the CA files of the OpenSSL of Python. Install the CA in the
  operating system store, or give it in `ca_cert`. See
  [Install certificates](/reference/enterprise/certificates).
