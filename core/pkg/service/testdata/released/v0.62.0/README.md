# Files exported by a `core/v0.62.0` Core

Each file is a record that a `core/v0.62.0` Core exported, one record of each type that
links a channel. `project` is a project bundle that the same Core exported, unzipped.
Every channel link holds the raw key `1048583`, because a `core/v0.62.0` Core writes
keys, not paths.

To make them, a `core/v0.62.0` Core started with empty in-memory storage. The
`core/v0.62.0` Python client created one virtual channel, which got the key `1048583`,
and a project named `Stand`. It imported one small file of each type that links the
channel: the log, the line plot, and the table into the project, and the graph Arc and
the symbol with no parent. The symbol file is
`core/pkg/service/schematic/symbol/versions/testdata/import_v2.json` at the same tag.
Then the Core exported each record and the project.

| File             | Holds                                                  |
| ---------------- | ------------------------------------------------------ |
| `log.json`       | A log with one entry                                   |
| `line_plot.json` | A line plot with one channel on the first Y axis       |
| `table.json`     | A table with one value cell                            |
| `arc_graph.json` | A graph Arc with one `on` node that reads the channel  |
| `symbol.json`    | A symbol, which links no channel                       |
| `project/`       | The project with the log, the line plot, and the table |

The schematics, the HTTP tasks, and the ICDs that the same Core exported are in the
`testdata/released/v0.62.0` folders of their own packages.

Do not regenerate these files. They are proof of what a stable Core exported.
