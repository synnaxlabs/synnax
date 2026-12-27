# LabJack configs stored by a `core/v0.62.1` Core

Each `.hex` file is the value that a `core/v0.62.1` Core stored for one task config, as
hex in lines of 88 characters. Read configs are v3, and write configs are v2.

To make them, the `core/v0.62.1` Python client created a T7, its channels, and the two
tasks on a `core/v0.62.1` Core with its data on disk. After the Core stopped, a
read-only Pebble iterator read each value under `gorp.labjack_read_config` and
`gorp.labjack_write_config`.

| File               | Holds                                                     |
| ------------------ | --------------------------------------------------------- |
| `read_config.hex`  | A read task with one analog channel on `AIN1`             |
| `write_config.hex` | A write task with one digital output on `DIO1`, its state |

Do not regenerate these files. They are proof of what a stable Core stored.
