---
section: breaking
topic: LabJack
---

- A LabJack write task accepts only the output ports of its device: `DAC0` and `DAC1`
  for an analog channel, and the digital lines of the model for a digital channel.
  Before, the Core also saved the name of any other register. A stored task keeps such a
  port and runs as before. A client that creates or replaces a task with one gets an
  error on `port`.
