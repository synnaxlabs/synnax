---
section: breaking
topic: Driver
---

- The Driver's `start` and `login` commands ignore the OpenSSL settings of the computer,
  which are the file `/etc/ssl/openssl.cnf` and the file that `OPENSSL_CONF` names.
  Before, limits in such a file, such as a minimum TLS version, also applied to the
  Driver.
