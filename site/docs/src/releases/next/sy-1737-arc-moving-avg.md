---
section: minor
---

- `math.moving_avg` in Arc gives the average of the last values of a channel, such as
  `tank_pt -> math.moving_avg(count=10) -> tank_pt_smooth`. Set `count` for a number of
  values, or `duration` for a span of time.
