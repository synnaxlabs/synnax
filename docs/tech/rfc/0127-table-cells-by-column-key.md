# 127 Table cells by column key

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**: [RFC 0041 - Action-based undo and redo](0041-action-based-undo-redo.md),
  [PR #5627 - SY-6023: Store each table cell config in its row](https://github.com/synnaxlabs/synnax/pull/5627),
  [PR #10395 - SY-7416: Fix table undo of an add, with or without remote edits](https://github.com/synnaxlabs/synnax/pull/10395)

## 0 Summary

A table row stores its cells in a sparse map from column key to cell. Inserts, removes,
and moves of a row or column then move no cell, so undo and redo put each cell back
under its own column after any edit from another session. The change edits the unshipped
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

PR #10395 kept the list and taught the undo stack about the layout. Each review round
found a new edge case, so it closed. The cause is the shape, not the undo stack.

## 2 Principles

1. **Stored shape first** (principle 10): store the shape that makes a wrong placement
   impossible.
2. **Point at entries by key, never by position** (10.7): a cell names its column.
3. **Store only what the user set** (10.1): no default cells.
4. **One owner per cell** (PR #5627): the row owns its cells.
5. **Upgrades are owed to stable releases only** (10.11, root `AGENTS.md`).

## 3 Design

### 3.0 Stored shape

```
Row struct {
    key   string = create
    size  float64 = 36
    cells map<string, Cell> = {} {
        @doc value "are the cells of the row, keyed by the key of their column."
        @patch
    }
}
```

`Cell.key` goes away: the row key and the column key name a cell, and a second key would
be one more identity to keep in step. `Column` and `Table` do not change.

The map is sparse. A column with no entry in a row shows an empty text cell. A dense map
would make each `addCol` carry a default cell per row, and the stale rule (§3.3) would
then need to tell defaults from content. The cost: an empty cell follows the current
default, not the default at the time of the add.

The writer checks that each map key names a column. This replaces the row length and
cell key checks (`core/pkg/service/table/writer.go:126-158`). `map<K, Struct>` with
`@patch` exists (`schemas/synnax/ni_device.oracle:103`); Phase 3 adds a spec for a patch
path into one map entry, and extends Oracle if it fails.

Rows and columns stay ordered lists. This breaks the domain ruling that order is a
sortable position (`docs/agents/domain-model.md`). The only effect: after another
session inserts above a removed row, the undo puts the row back one place off. No cell
goes to a wrong column, and no data is lost. Positions would double this change, and a
later version can add them with one small migration.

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

| Action                             | Effect                                                     | Inverse                                    |
| ---------------------------------- | ---------------------------------------------------------- | ------------------------------------------ |
| `addRow {index, key, size, cells}` | Inserts the row; drops cells whose column does not exist   | `removeRow`                                |
| `removeRow {key}`                  | Removes the row and its cells                              | `addRow` with its index, size, and cells   |
| `addCol {index, key, size, cells}` | Inserts the column; `cells` is keyed by row                | `removeCol`                                |
| `removeCol {key}`                  | Removes the column and its entry in each row               | `addCol` with its cells by row             |
| `moveRow`, `moveCol`               | Reorders the list only                                     | As today                                   |
| `setCell {row, column, config}`    | Writes the cell; no-op if the row or column does not exist | `setCell` with the old config, or `remove` |
| `eraseCells {cells: CellRef[]}`    | Removes the entries                                        | `setCell` for each removed cell            |

Resizes and the `patch` actions work as today; a cell path is
`rows.<row>.cells.<column>.config`. `CellRef` is `{row, column}`. `cell_template`,
`deriveKey`, and `expandTemplate` go away.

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
an add still run, and keys put each cell in place. No layout keys or drop marks are
needed.

### 3.4 Readers

- **Pluto**: `Row.tsx` renders `columns.map((c) => row.cells[c.key])`. Selection,
  navigation, menus, and moves address a cell by row and column key.
- **Clipboard**: paste grows the table with `addRow` and `addCol` without cells, then
  sends `setCell` by row and column.
- **Console**: `Toolbar.tsx` and the session selection use row and column keys. Session
  state does not migrate, so an old selection clears.
- **Python and Studio**: generated types, `client/py/tests/test_table.py`, and
  `studio/scripts/still-table-hero.ts`.

### 3.5 Upgrade

v0.62 shipped table v6 (`Row.cells: Cell[]`, one cell per column). v7 is in no stable
tag, so v7 is edited in place (`oracle/AGENTS.md`, "Change workflow"). `MigrateRow` in
`core/pkg/service/table/versions/v7/migrate.go` maps `cells[i]` to `columns[i].key`. The
v6 writer guarantees one cell per column, so the mapping is exact. Older versions
upgrade through the existing chain, and import uses the same chain. v7 rows that Cores
built from `main` wrote are not upgraded, because no stable release wrote them.

## 4 Implementation phases

Phase 3 is about 650 lines, over the 200-line aim. The generated types change in Go,
TypeScript, and Python at once, so the reducers, Pluto, and the Console change in one
PR. Phase 2 first moves each positional read in Pluto behind accessors, so Phase 3
changes only their bodies. Phase 4 ports the 14 two-session specs of PR #10395: a remote
insert, remove, or move now lets the undo and redo run, where before they skipped.

| Phase | Scope                                          | Touches                                                                                                                                          | Depends on |
| ----- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Add dependency keys to undo handler results    | `client/ts/src/actions`                                                                                                                          | -          |
| 2     | Address table cells by row and column in Pluto | `pluto/src/table`, `console/src/feature/table`, `console/src/session/table`                                                                      | -          |
| 3     | Store table cells by column key                | `schemas/synnax`, `core/pkg/service/table`, `client/ts/src/table`, `client/py`, `pluto/src/table`, `console/src/feature/table`, `studio/scripts` | 2          |
| 4     | Keep table undo safe across sessions           | `client/ts/src/table`                                                                                                                            | 1, 3       |

## 5 Out of scope

- Sortable positions for rows and columns.
- Merged cells and spans.
