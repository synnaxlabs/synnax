---
section: feature
---

### Change the settings of the Core in a window

- On Windows and macOS, Synnax Core Manager now has a **Settings** page. Change who can
  connect, the port, the security, the free space to keep on the disk, the built-in
  Driver, and the detail of the log, with no terminal and no config file.
- Limit the Core to one network of its computer. A Core that sits on the network of the
  test stand and the network of the office can now answer only the stand. In a config
  file, a listener takes `networks`.
- One restart applies all of your changes, and the tool first lists the recordings that
  it interrupts. When the Core does not start with the new settings, the old ones come
  back by themselves.
- Synnax Core Manager now also shows how much data the Core holds and how much space the
  disk has left, and shows you the folder of the data.
- In a terminal, `synnax service set` takes several settings at once. See
  [Change the settings of the Core](/reference/enterprise/service#change-the-settings-of-the-core).
