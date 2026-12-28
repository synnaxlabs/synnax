---
section: minor
---

- A Core now serves the Driver release that belongs to it. It downloads the file from
  the Synnax releases when a Driver first asks, and checks both signatures. Start the
  Core with `--no-driver-download` to turn this off. For a Core with no internet access,
  `synnax driver add` takes the files that you download on another computer.
