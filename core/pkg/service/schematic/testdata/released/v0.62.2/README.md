# Schematics stored by `core/v0.62.2` code

Each `.hex` file is the value that the schematic service of `core/v0.62.2` stored for
one schematic, as hex in lines of 88 characters. The schematics are v13. Each `.json`
file is the same schematic, exported by that service and formatted by Prettier.

To make them, a Go test at that tag created the schematic through `Writer.Create` on an
in-memory database, read the stored value with an iterator, and exported it.

| File                            | Holds                                                                |
| ------------------------------- | -------------------------------------------------------------------- |
| `controls.hex`, `controls.json` | A button with default settings, a styled one, a held one, a setpoint |

Do not regenerate these files. They are proof of what a stable Core stored.
