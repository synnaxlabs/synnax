---
section: feature
---

### Move the data of the Core to another disk

- When the disk of a Core gets full, move its data to a larger one with a few clicks. In
  Synnax Core Manager on Windows or macOS, open **Settings** and click **Move…** beside
  **Folder**.
- Your recordings go on while the data is copied, also when that takes hours. The Core
  stops only for the last part, which takes seconds for most Cores, and longer for one
  that records many fast channels.
- The tool shows how far the move is and about how long it still takes. You can cancel
  it while it copies. When the Core cannot use the new folder, it goes back to the old
  one by itself.
- A Core whose data disk is not connected now says so and starts once the disk is back.
  Before, it started with an empty store.
- In a terminal, run `synnax service move`. See
  [Move the data](/reference/enterprise/service#move-the-data).
