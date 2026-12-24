---
section: breaking
topic: Users
---

- The Core refuses a new password that is common, such as `1q2w3e4r5t6y7u8i`, in any
  letter case. This includes the root password, so a Core does not start when
  `--password` gives a common new one. A common password that you set before this
  release still logs in. See
  [Password rules](/reference/enterprise/users#password-rules).
