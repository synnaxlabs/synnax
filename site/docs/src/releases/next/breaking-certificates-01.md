---
section: breaking
topic: Certificates
---

- On Linux and macOS, the Core makes a new certificate folder with mode 0700 and new
  files in it, `ca.crt` and `node.crt` included, with mode 0600. Before, `synnax start`
  made them 0750, and `synnax cert` made them 0755. Only the user that runs the Core can
  read them now. To copy `ca.crt` as a different user, use `sudo`. Existing folders and
  files keep their modes. To make old keys private, run `chmod 700 <certs-dir>` and
  `chmod 600 <certs-dir>/*.key`.
