---
section: minor
---

- Read the parent of a range from Python with `Range.retrieve_parent()` or
  `client.ranges.retrieve_parent(key)`. Each returns `None` when the range has no
  parent. See [find ranges](/reference/ranges/find#parent).
- Arc reads a channel path in single quotes. An automation or a calculated channel can
  now use a channel or a group whose name has a space, a dash, or any other character,
  such as `'Stand A.pt-01'`. A rename, a move, and the update write the quotes for you.
  See [channels in Arc](/reference/control/arc/reference/types#channels).
