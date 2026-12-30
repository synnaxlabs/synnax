---
section: breaking
topic: TypeScript client
---

- An object that you write to a `json` channel is one sample. Before, the writer sent no
  samples and no error. An array still holds many samples, so write back a `json` value
  that can be an array, such as one from `at`, as `[value]`. An object for a channel
  with another data type, or a frame as the data of one channel, throws a
  `ValidationError`.
