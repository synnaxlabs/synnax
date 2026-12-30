---
section: breaking
topic: Python client
---

- A write of a pandas `DataFrame` with a blank or `NaN` cell raises a `ValueError` that
  names the column, and so does `sy.Frame(df)`. In 0.62, a float column stored `NaN`. To
  store `NaN`, write a dictionary of channels to samples.
