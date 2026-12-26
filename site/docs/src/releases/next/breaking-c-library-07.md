---
section: breaking
topic: C library
---

- `synnax_channel_create` no longer takes `is_index` and `index`, and
  `synnax_channel_retrieve_keys` no longer takes `out_index_keys`. Make each channel
  with a name and a data type, and give its samples a time with a time group of the
  writer. Build your code again with the new header: a program built for the old calls
  passes its arguments in the wrong places.
