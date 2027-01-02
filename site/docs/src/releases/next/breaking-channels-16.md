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
- A one-shot `client.write` of a record or a table reads a label from 1 to 1048575, such
  as `2024`, as a name, because no channel has such a key. It reads a label from 1048576
  to 4294967295 as a key. The write fails when no channel has that key, or when the
  label is also the name of a channel outside a folder with another key. A `Frame` in
  Python fails for such a name too. A user who may not see the named channel gets no
  error for the name. To write to a channel with such a name, give the name in a list:
  `client.write(start, ["1048580"], [data])`. The check adds one request to a one-shot
  write that has such a label.
- A writer that holds both channels also refuses a `Frame` with such a column. Give the
  key as a number, in a list or a map in TypeScript, or as an integer key in Python.
- `Writer.setAuthority` in TypeScript also takes a `Map` of channel to authority, so a
  key can stay a number.
