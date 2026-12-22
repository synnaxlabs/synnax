# ICDs stored by a `core/v0.62.0` Core

Each `.hex` file is the value that a `core/v0.62.0` Core stored for one ICD, as hex in
lines of 88 characters. The ICDs are v0. Each `.json` file is an ICD that the same Core
exported.

To make them, the `core/v0.62.0` Python client created the ICDs on a `core/v0.62.0` Core
with its data on disk. After the Core stopped, a read-only Pebble iterator read each
value under `gorp.ICD`.

| File                          | Holds                                                           |
| ----------------------------- | --------------------------------------------------------------- |
| `plant_a.hex`, `plant_a.json` | JSON fields with enum values of each kind, and their edge cases |
| `plant_b.hex`, `plant_b.json` | The same float enum values as `plant_a` in a second ICD         |
| `enum_kinds.hex`              | The messages of `../../decode/enum_kinds.json`                  |
| `scaled_enum.hex`             | The messages of `../../decode/scaled_enum.json`                 |
| `can.hex`, `can.json`         | A classic, a masked extended, and a bitrate switched CAN FD ID  |

The `status` message of `plant_a` holds these fields:

- `temp`: float, with a repeated value (`LOW` and `LO`) and a NaN value (`BAD`).
- `mode`: integer, with a repeated label (`OFF`), a value past 2^53 (`BIG`), and a
  default.
- `level`: unsigned.
- `on`: boolean, with a repeated value and a default.
- `count`: integer, scale 2 and offset 1, with a default whose scaled value is whole.
- `ratio`: integer, scale 0.5, with a default whose scaled value is a fraction.
- `pressure`: float, scale 0.5 and offset -10, with a default.
- `valve`: boolean, scale 2, with a default.
- `state`: string.

Do not regenerate these files. They are proof of what a stable Core stored.
