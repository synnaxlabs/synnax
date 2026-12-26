---
section: minor
---

- In the Python and TypeScript clients, `time` in a write holds the time of the samples:
  `writer.write({"time": now, "temperature": 20})`. Before, a write gave the times under
  the name of the index channel.
