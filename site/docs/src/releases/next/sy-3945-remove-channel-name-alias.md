---
section: breaking
topic: Client type names
---

- The clients have no type for a channel name, which is a plain string. Use `string` for
  `channel.Name` in TypeScript, `str` for `Name` in Python, and `std::string` for
  `synnax::channel::Name` in C++. In TypeScript, use `channel.payloadZ.shape.name` for
  `channel.nameZ`.
