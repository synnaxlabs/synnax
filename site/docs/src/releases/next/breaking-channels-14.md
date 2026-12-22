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
- A one-shot `client.write` of a record or a table reads a label of digits as a key. It
  fails when no channel has that key, or when the label is also the name of a channel
  outside a group with another key. A `Frame` in Python fails for such a name too. A
  user who may not see the named channel gets no error for the name. To write to a
  channel with a name of digits, give the name in a list:
  `client.write(start, ["1048580"], [data])`. The check adds one request to a one-shot
  write that has a label from 1048576 to 4294967295.
- A writer that holds both channels also refuses a `Frame` with such a column. Give the
  key as a number, in a list or a map in TypeScript, or as an integer key in Python.
