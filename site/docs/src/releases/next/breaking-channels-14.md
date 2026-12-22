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
- A one-shot `client.write` of a record or a table reads a label of digits, such as
  `2024`, as a key. It fails when no channel has that key, and writes to the key when
  another channel has the name `2024`. A `Frame` that you build from a record reads the
  label as a key in TypeScript, and as a channel name in Python. To write to a channel
  with a name of digits, give the name as a string in a list, not as a label:
  `client.write(start, ["2024"], [data])`.
