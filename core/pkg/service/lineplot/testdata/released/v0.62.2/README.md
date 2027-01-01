# Line plots stored by `core/v0.62.2` code

Each `.hex` file is the value that the line plot service of `core/v0.62.2` stored for
one line plot, as hex in lines of 88 characters. The line plots are v10.

To make them, a Go test at that tag created the line plot through `Writer.Create` on an
in-memory database, then read the stored value with an iterator.

| File         | Holds                                                                 |
| ------------ | --------------------------------------------------------------------- |
| `limits.hex` | One rule on each of the first two Y axes, and one on the first X axis |

The test gave the `min` rule no color, so the service gave it the first series color.

Do not regenerate these files. They are proof of what a stable Core stored.
