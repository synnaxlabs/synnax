# 127 Table cells by column key

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**: [RFC 0041 - Action-based undo and redo](0041-action-based-undo-redo.md),
  [PR #5627 - SY-6023: Store each table cell config in its row](https://github.com/synnaxlabs/synnax/pull/5627),
  [PR #10395 - SY-7416: Fix table undo of an add, with or without remote edits](https://github.com/synnaxlabs/synnax/pull/10395)

## 0 Summary

A table row stores its cells in a sparse map from column key to cell, and rows and
columns are maps ordered by a fractional index position. Inserts, removes, and moves
then move no cell, and undo puts a row or column back at its own position, so undo and
redo stay correct after any edit from another session. The change edits the unshipped
table v7 in place, and v6 tables from v0.62 upgrade at Core start.

## 1 Motivation

A cell has no column key, so its column is its index in `Row.cells`
(`schemas/synnax/table.oracle`). Each undo or redo that puts cells back by index is
wrong after another session changes the other axis:

- **Undo of a remove**: after another session adds a row at index 0, the undo of
  `removeCol` puts each cell one row too high. This is on `main` today.
- **Redo of an add**: `addRow` and `addCol` replay cells by index into the wrong columns
  after a remote insert, remove, or move.
- **Bootstrap**: `addRow` on an empty table creates columns, and its undo leaves them
  behind.
- **Order by index**: the undo of a remove puts a row back at its old index, so after a
  remote insert above it, the row lands one place off.

PR #10395 kept the list and taught the undo stack about the layout. Each review round
found a new edge case, so it closed. The cause is the shape, not the undo stack.

## 2 Principles

1. **Stored shape first** (principle 10): store the shape that makes a wrong placement
   impossible.
2. **Point at entries by key, never by position** (10.7): a cell names its column.
3. **Store only what the user set** (10.1): no default cells.
4. **One owner per cell** (PR #5627): the row owns its cells.
5. **Order is a sortable position value** (`docs/agents/domain-model.md`, Console
   documents).
6. **Upgrades are owed to stable releases only** (10.11, root `AGENTS.md`).

## 3 Design

### 3.0 Stored shape

```
Row struct {
    position string
    size     float64 = 36
    cells    map<string, Cell> = {} {
        @doc value "are the cells of the row, keyed by the key of their column."
        @patch
    }
}

Column struct {
    position string
    size     float64 = 72
}

Table struct {
    rows    map<string, Row> = {} { @patch }
    columns map<string, Column> = {}
    ...
}
```

`Cell.key` goes away: the row key and the column key name a cell, and a second key would
be one more identity to keep in step.

The map is sparse. A column with no entry in a row shows an empty text cell. A dense map
would make each `addCol` carry a default cell per row, and the stale rule (§3.3) would
then need to tell defaults from content. The cost: an empty cell follows the current
default, not the default at the time of the add.

The writer checks that each map key names a column. This replaces the row length and
cell key checks (`core/pkg/service/table/writer.go:126-158`). `map<K, Struct>` with
`@patch` exists (`schemas/synnax/ni_device.oracle:103`); Phase 4 adds a spec for a patch
path into one map entry, and extends Oracle if it fails. The writer also checks that
each position is a valid fractional index.

`position` reuses the one sortable position in Synnax, `color.Named.position`
(`schemas/synnax/color.oracle:51`): a base-62 fractional index string, made by
`fractional.keyBetween` (`x/ts/src/fractional/fractional.ts:82`) and checked by
`validatePosition` (`core/pkg/service/color/position.go:24`). Readers sort by position
by code point, then by key (`core/pkg/service/color/builtin.go:60`). Phase 2 moves the
check and a Go port of `keysBetween` to `x/go/fractional`, as the table and the colors
both need them. Unlike a color, a row always has a position, so the field is required.
Grist orders rows and columns the same way, by a position number apart from the cells.

Rows and columns become maps keyed by their key, and `Row.key` and `Column.key` go away.
A list sorted by position would hold the order twice, by index and by position, and the
reducer and writer would have to keep the two in step. A map holds it once, and stored
data rule 10.6 asks for a map when each key has one entry and readers look entries up by
key. Every action and patch path already finds a row by key. The cost: each reader
sorts, which for tens of rows is nothing.

### 3.1 Shapes compared

| Shape                                       | Invalid states                     | Remove cost                 | Rendering                 |
| ------------------------------------------- | ---------------------------------- | --------------------------- | ------------------------- |
| **A** `Row.cells: map<columnKey, Cell>`     | Orphan column key                  | Row O(1), column O(rows)    | Row by row, as today      |
| **B** `Table.cells: Cell[]` with row/column | Orphan keys, two cells at one spot | O(cells)                    | Needs an index            |
| **C** `Column.cells: map<rowKey, Cell>`     | Orphan row key                     | Column O(1), row O(columns) | Lookup per column per row |

All three place cells correctly. A keeps the row as owner and has one invalid state. B
brings back the flat collection that PR #5627 removed. C makes the common row remove
cost O(columns). Fluid Framework's `TableSchema` uses A ("cells of the table row, keyed
by column ID", sparse), and Notion and Airtable key fields by a stable ID the same way.

### 3.2 Actions

Each action has the same effect in any state, so the inverse stored at apply time stays
correct at redo.

| Action                                | Effect                                                     | Inverse                                     |
| ------------------------------------- | ---------------------------------------------------------- | ------------------------------------------- |
| `addRow {key, position, size, cells}` | Adds the row; drops cells whose column does not exist      | `removeRow`                                 |
| `removeRow {key}`                     | Removes the row and its cells                              | `addRow` with its position, size, and cells |
| `addCol {key, position, size, cells}` | Adds the column; `cells` is keyed by row                   | `removeCol`                                 |
| `removeCol {key}`                     | Removes the column and its entry in each row               | `addCol` with its position and cells by row |
| `moveRow`, `moveCol {key, position}`  | Sets the position only                                     | Move to the old position                    |
| `setCell {row, column, config}`       | Writes the cell; no-op if the row or column does not exist | `setCell` with the old config, or `remove`  |
| `eraseCells {cells: CellRef[]}`       | Removes the entries                                        | `setCell` for each removed cell             |

Resizes and the `patch` actions work as today; a cell path is
`rows.<row>.cells.<column>.config`. `CellRef` is `{row, column}`. `cell_template`,
`deriveKey`, `expandTemplate`, and index clamps go away. An add whose key exists does
nothing.

A client picks a position with `fractional.keyBetween(before, after)` from the positions
of the two neighbors in sorted order, and `keysBetween` for an add of several. The undo
of a remove puts the row back at its own position, between the same neighbors that still
exist. Two sessions that insert between the same neighbors at once get the same
position. The Core accepts the tie: the order is then by key, the same in every reader,
and nothing is rewritten. An insert between two tied neighbors first moves the later one
to `keyBetween(its position, next)` in the same batch.

Bootstrap leaves the reducer, because an action whose effect depends on the state stores
an inverse that is wrong at redo. An add of a row to a table with no columns dispatches
`[addCol, addRow]` in one batch, so its undo leaves the table empty. The erase gesture
dispatches `removeRow` and `removeCol` for the rows and columns the selection fills.
Both gestures live in Pluto. A client other than Pluto that adds a row to an empty table
must also add a column.

### 3.3 Undo staleness

One conflict stays: the undo of an add removes the whole row or column, so it must not
run after another session puts a cell in it. Each handler returns `targets` (checked and
marked, as today) and a new `dependencies` list (marked on a remote apply, never
checked).

| Action                          | Targets                          | Dependencies                         |
| ------------------------------- | -------------------------------- | ------------------------------------ |
| `addRow r`                      | `r`, `cells:r`                   | `cells:c` for each cell it puts back |
| `addCol c`                      | `c`, `cells:c`                   | `cells:r` for each cell it puts back |
| `removeRow r`, `removeCol c`    | `r`, `cells:r` or `c`, `cells:c` | -                                    |
| resize or move of `r` or `c`    | `r` or `c`                       | -                                    |
| `setCell`, `eraseCells`, a path | `r/c` of each cell               | `cells:r` and `cells:c` of each cell |

A remote cell write marks `cells:r` and `cells:c`, so a local add of that row or column
goes stale. A remote insert, remove, or move marks no `cells:` key, so undo and redo of
an add still run, and keys put each cell in place. Positions change nothing here: a move
and its inverse name one key and one position, and no action reads the layout, so no
layout keys or drop marks are needed.

### 3.4 Readers

- **Order**: `client/ts` gives `table.sortedRows` and `table.sortedColumns`, by position
  then key. Pluto, the clipboard, and the Console read order only through them.
- **Pluto**: `Row.tsx` renders `columns.map((c) => row.cells[c.key])`. Selection,
  navigation, menus, and moves address a cell by row and column key. A drag move sends
  `keyBetween` of the new neighbors.
- **Clipboard**: paste grows the table with `addRow` and `addCol` at `keysBetween` after
  the last row or column, then sends `setCell` by row and column.
- **Console**: `Toolbar.tsx` and the session selection use row and column keys. Session
  state does not migrate, so an old selection clears.
- **Python and Studio**: generated types; `client/py/tests/test_table.py` sorts by
  position, and `studio/scripts/still-table-hero.ts` builds the maps.

### 3.5 Upgrade

v0.62 shipped table v6 (lists of rows and columns, `Row.cells: Cell[]`, one cell per
column). v7 is in no stable tag, so v7 is edited in place (`oracle/AGENTS.md`, "Change
workflow"). `MigrateTable` in `core/pkg/service/table/versions/v7/migrate.go` keys rows
and columns by their key, gives them `keysBetween(null, null, n)` in list order, and
maps `cells[i]` to `columns[i].key`. The v6 writer guarantees unique keys and one cell
per column, so the mapping is exact and keeps the order. Older versions upgrade through
the existing chain, and import uses the same chain. v7 rows that Cores built from `main`
wrote are not upgraded, because no stable release wrote them.

## 4 Implementation phases

Phase 4 is about 650 lines and Phase 5 about 400, over the 200-line aim. The generated
types change in Go, TypeScript, and Python at once, so the reducers, Pluto, and the
Console change in one PR per shape change. Phase 3 first moves each positional read in
Pluto behind accessors, so Phases 4 and 5 change only their bodies. Phases 4 and 5 both
edit v7 in place, so both must land before v0.63 ships; if not, Phase 5 mints v8. Phase
6 ports the 14 two-session specs of PR #10395: a remote insert, remove, or move now lets
the undo and redo run, where before they skipped.

| Phase | Scope                                              | Touches                                                                                                                                          | Depends on |
| ----- | -------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Add dependency keys to undo handler results        | `client/ts/src/actions`                                                                                                                          | -          |
| 2     | Move fractional index helpers to `x/go/fractional` | `x/go/fractional`, `core/pkg/service/color`                                                                                                      | -          |
| 3     | Address table cells and order through accessors    | `pluto/src/table`, `console/src/feature/table`, `console/src/session/table`                                                                      | -          |
| 4     | Store table cells by column key                    | `schemas/synnax`, `core/pkg/service/table`, `client/ts/src/table`, `client/py`, `pluto/src/table`, `console/src/feature/table`, `studio/scripts` | 3          |
| 5     | Order table rows and columns by position           | `schemas/synnax`, `core/pkg/service/table`, `client/ts/src/table`, `client/py`, `pluto/src/table`, `studio/scripts`                              | 2, 4       |
| 6     | Keep table undo safe across sessions               | `client/ts/src/table`                                                                                                                            | 1, 5       |

## 5 Out of scope

- Merged cells and spans.
