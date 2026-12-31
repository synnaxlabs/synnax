---
section: minor
---

- The Python client adds `client.ranges.get_metadata(key)`. It gives the metadata of a
  range from its key, without a retrieve of the range first.
- Read the parent of a range from Python with `Range.retrieve_parent()` or
  `client.ranges.retrieve_parent(key)`. Each returns `None` when the range has no
  parent. See [find ranges](/reference/ranges/find#parent).
- Arc reads a channel path in single quotes. An automation or a calculated channel can
  now use a channel or a folder whose name has a space, a dash, or any other character,
  such as `'Stand A.pt-01'`. A rename, a move, and the update write the quotes for you.
  See [channels in Arc](/reference/control/arc/reference/types#channels).
