---
section: breaking
topic: Scales
---

- The two-point scale of an NI read channel, **Map** in 0.62, goes on in a straight line
  past its two points, as it does on each other device. Before, NI-DAQmx stopped the
  value at the points, so a sensor that read past its range looked as if it sat at the
  end of it. To stop the value at the points, use a table.
