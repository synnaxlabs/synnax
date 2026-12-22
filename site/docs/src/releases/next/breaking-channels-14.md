---
section: breaking
topic: Channels
---

- The clients read a string that holds only digits as a channel name, not as a key. A
  script must pass a key as a number: `client.channels.retrieve(1048580)`, not
  `client.channels.retrieve("1048580")`. In a record or a table that you write, a label
  of digits, such as `{"1048580": 1.0}`, names a channel of the writer first, and is a
  key otherwise. A label that is the name of one channel of the writer and the key of
  another fails.
- Two kinds of write have no writer to check such a label against. A one-shot
  `client.write` reads a label of digits as a key. A `Frame` that you build from a
  record reads it as a key in TypeScript, and as a channel name in Python. There, name
  each channel by its key as a number, or by a path that holds more than digits.
