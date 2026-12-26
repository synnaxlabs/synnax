---
section: breaking
topic: Users
---

- A new password must have at least 15 and at most 256 characters, for the root user
  too. A password that you set before this release still logs in. A Core does not start
  when `--password` gives a new root password outside these limits. With `--fips`, this
  includes a short root password that an earlier version stored with Argon2id or bcrypt:
  start once without `--fips`, or set a longer one. See
  [Password rules](/reference/enterprise/users#password-rules).
