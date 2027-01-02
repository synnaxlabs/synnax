---
section: feature
---

### Move a sensor to another port and keep everything else

A port goes bad an hour before the test, so the sensor moves to the next one.
Right-click its channel, select **Change source**, and pick where it went. The name, the
history, the plots, and the schematics stay. If another channel holds that port, the two
swap in one step.

It works for one channel or for all the channels of a DAQ. Select them and drag them
onto the other device: Synnax finds the free ports and shows what changes before you
save. From a script, it is one line:

```python
client.tasks.change_source("engine.ox_pt_1", 9, device="DAQ right", deploy=True)
```

See
[Change the source of a channel](/reference/hardware/devices#change-the-source-of-a-channel).
