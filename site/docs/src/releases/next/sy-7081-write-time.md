---
section: minor
---

- In the Python and TypeScript clients, `time` in a write holds the time of the samples,
  whatever the index channels are named:
  `writer.write({"time": now, "temperature": 20})`. A one-call write needs no index
  channel in its data.
