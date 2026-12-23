---
section: breaking
topic: Users
---

- A new password must have at least 15 and at most 256 characters, for the root user
  too. A password that you set before this release still logs in. A Core does not start
  when `--password` gives a new root password outside these limits. See
  [Password rules](/reference/enterprise/users#password-rules).
