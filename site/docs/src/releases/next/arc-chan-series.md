---
section: minor
---

- An Arc function can read every new sample of a channel, not only the latest one. Give
  it a `chan series T` parameter, such as `sensor chan series f64`. A read gives each
  sample since the last run of the function, and a write of a series writes each of its
  samples. The function runs once for each batch of its trigger, not once for each
  value.
