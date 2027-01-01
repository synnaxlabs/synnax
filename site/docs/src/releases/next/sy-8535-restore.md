---
section: minor
---

- `synnax restore` rebuilds a lost Core from its backup and its `secrets.key`, in an
  empty data folder. The new Core has the records, the users, and the identity of the
  old one. Its first start turns off the auto start of every task. Without
  `secrets.key`, the first start clears the secret values and the passwords, unless the
  settings of the Core give that key. It keeps the rest. See
  [Restore](/reference/enterprise/cli-reference#restore).
