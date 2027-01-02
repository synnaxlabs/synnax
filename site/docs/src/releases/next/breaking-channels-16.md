---
section: breaking
topic: Channels
---

- The clients read a string as the path of a channel, never as a key. A script must pass
  a key as a number: `client.channels.retrieve(1048580)`, not
  `client.channels.retrieve("1048580")`. In a record or a table that you write, a label
  of digits, such as `{"1048580": 1.0}`, is still a key, because no handle starts with a
  digit.
- `Writer.setAuthority` in TypeScript also takes a `Map` of channel to authority, so a
  key can stay a number.
