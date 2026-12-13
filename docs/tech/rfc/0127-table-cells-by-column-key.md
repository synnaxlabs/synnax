# 127 Table cells by column key

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**: [RFC 0041 - Action-based undo and redo](0041-action-based-undo-redo.md),
  [PR #5627 - SY-6023: Store each table cell config in its row](https://github.com/synnaxlabs/synnax/pull/5627),
  [PR #10395 - SY-7416: Fix table undo of an add, with or without remote edits](https://github.com/synnaxlabs/synnax/pull/10395)

## 0 Summary

A table row stores its cells in a sparse map from column key to cell, and rows and
columns are maps ordered by a fractional index position. Inserts, removes, and moves
then move no cell, and undo puts a row or column back at its own position. Undo and redo
always run, as in Google Sheets, and stay correct after layout edits from another
session. The change edits the unshipped table v7 in place, and v6 tables from v0.62
upgrade at Core start.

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
would make each `addCol` and its inverse carry a default cell per row. The cost: an
empty cell follows the current default, not the default at the time of the add.

A path writes only into an entry that exists, as today. `table.setChanged`, which the
cell form, `Row.tsx`, and the Console toolbar use, sends `setCell` with the default
config plus the change when the entry is absent, and paths after that.

The writer checks that each map key names a column. This replaces the row length and
cell key checks (`core/pkg/service/table/writer.go:126-158`). `map<K, Struct>` with
`@patch` exists (`schemas/synnax/ni_device.oracle:103`); Phase 3 adds a spec for a patch
path into one map entry, and extends Oracle if it fails. The writer also checks that
each position is a valid fractional index.

`position` reuses the one sortable position in Synnax, `color.Named.position`
(`schemas/synnax/color.oracle:51`): a base-62 fractional index string, made by
`fractional.keyBetween` (`x/ts/src/fractional/fractional.ts:82`) and checked by
`validatePosition` (`core/pkg/service/color/position.go:24`). Readers sort by position
by code point, then by key (`core/pkg/service/color/builtin.go:60`). No Go port of
`keyBetween` exists, so Phase 1 writes one with `keysBetween` in `x/go/fractional`,
moves the check there, and checks against shared cases that the Go and TypeScript keys
match byte for byte. Unlike a color, a row always has a position, so the field is
required. Grist orders rows and columns the same way, by a position number apart from
the cells.

Rows and columns become maps keyed by their key, and `Row.key` and `Column.key` go away.
This breaks the first half of stored data rule 10.6, "a list when order matters". The
domain model puts the order of a Console document in a sortable position value, and a
list sorted by position would hold the order twice, by index and by position, for the
reducer and the writer to keep in step. The order by index is the §1 bug. The second
half of 10.6 holds: each key has one entry, and every action and patch path finds a row
by key. The cost: each reader sorts, which for tens of rows is nothing, and a reader
that skips the sort shows a wrong order, so readers get order only from the §3.4
accessors.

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

Each action except `eraseCells` reads only the rows and columns it names. Each inverse
is built at apply time from what the action changed, so it names the right keys at redo.
An add skips each cell whose row or column is gone (§3.3).

| Action                                | Effect                                                      | Inverse                                               |
| ------------------------------------- | ----------------------------------------------------------- | ----------------------------------------------------- |
| `addRow {key, position, size, cells}` | Adds the row; drops cells whose column does not exist       | `removeRow`                                           |
| `removeRow {key}`                     | Removes the row and its cells                               | `addRow` with its position, size, and cells           |
| `addCol {key, position, size, cells}` | Adds the column; `cells` is keyed by row                    | `removeCol`                                           |
| `removeCol {key}`                     | Removes the column and its entry in each row                | `addCol` with its position and cells by row           |
| `moveRow`, `moveCol {key, position}`  | Sets the position only                                      | Move to the old position                              |
| `setCell {row, column, config}`       | Writes the cell; no-op if the row or column does not exist  | `setCell` with the old config, or erase               |
| `eraseCells {cells: CellRef[]}`       | Removes the entries, and each row or column it fully covers | `addRow`, `addCol`, and `setCell` for what it removed |

Resizes and the `patch` actions work as today; a cell path is
`rows.<row>.cells.<column>.config`. `CellRef` is `{row, column}`. `cell_template`,
`deriveKey`, `expandTemplate`, and index clamps go away. An add whose key exists does
nothing.

For an insert, a move, and a paste, a client gets positions from `table.positionBetween`
in `client/ts`. It calls `fractional.keyBetween` on the positions of the two neighbors
in sorted order, or `keysBetween` for several. The undo of a remove puts the row back at
its own position, between the same neighbors that still exist. Ties occur: two sessions
that insert in one gap at once get the same position, and so does the undo of a remove
after another session inserts in the gap. The Core accepts a tie, and the order is then
by key in every reader. `keyBetween` throws on equal bounds, so when the neighbors tie,
`positionBetween` first moves each row of the tied run after the first to
`keysBetween(P, next greater position, n)` in the same batch.

Bootstrap leaves the reducer, because its inverse is wrong at redo. To add a row to a
table with no columns, Pluto dispatches `[addCol, addRow]` in one batch, and to add a
column to a table with no rows, `[addRow, addCol]`, so one undo leaves the table empty.
Other clients must do the same. `eraseCells` keeps today's rule, decided at apply time:
it removes a row only when the selection covers every column of the current table, so a
cell that another session wrote in a new column stays.

### 3.3 Undo across sessions

An undo or redo always runs, as in Google Sheets. It applies the inverse of the user's
own action to the current table, even when another session changed the same row, column,
or cell since. The table controller sets `runsStale`, a new `ControllerParams` boolean
(default `false`), so it skips no entry; other documents keep their stale checks. Today
an undo or redo replays the actions the entry recorded at its first apply. With stale
checks off, that inverse can be wrong after a remote edit: a redo of an `eraseCells`
that removed row r keeps r once another session adds a column, and the next undo replays
`addRow r`, a no-op. So each undo or redo stores the inverse that its own `reduce`
returns as the entry's opposite side, and the remake after a failed send keeps the same
entry. Keys put each cell back in its column, and positions put each row and column back
in its place, so a remote insert, move, or resize does not shift an undo.

The cost is the same as in Google Sheets. An undo can overwrite a later edit from
another session, and the undo of an add removes cells that another session wrote in that
row or column. Crossing removes lose the shared cell with no warning: if session A
removes row r and session B removes column c, A's `addRow` skips the cell r/c because c
is gone, and B's `addCol` holds no cell for r. A test of Google Sheets with two sessions
on 2026-12-08 showed both: A wrote B2, B overwrote it, and A's undo left B2 empty; after
crossing removes of row 5 and column B and both undos, the row and column came back
without the cell at B5.

### 3.4 Readers

- **Order**: `client/ts` gives `table.sortedRows` and `table.sortedColumns`, by position
  then key. Pluto, the clipboard, and the Console read order only through them.
- **Pluto**: `Row.tsx` renders `columns.map((c) => row.cells[c.key])`. Selection,
  navigation, menus, and moves address a cell by row and column key. A drag move sends
  `positionBetween` of the new neighbors.
- **Clipboard**: paste grows the table with `addRow` and `addCol` at `positionBetween`
  after the last row or column, then sends `setCell` by row and column.
- **Console**: `Toolbar.tsx` and the session selection use row and column keys. Session
  state does not migrate, so an old selection clears.
- **Python and scripts**: generated types; `client/py/tests/test_table.py` sorts by
  position, and the table scripts in `studio/scripts` and
  `console/scripts/create_preview_workspace.ts` build the maps.

### 3.5 Upgrade

v0.62 shipped table v6 (lists of rows and columns, `Row.cells: Cell[]`, one cell per
column). v7 is in no stable tag, so v7 is edited in place (`oracle/AGENTS.md`, "Change
workflow"). `MigrateTable` in `core/pkg/service/table/versions/v7/migrate.go` keys rows
and columns by their key and gives them `keysBetween(null, null, n)` in list order. It
maps `cells[i]` to `columns[i].key` for each `i` below `min(len(cells), len(columns))`
and drops the rest, as the v6 step does (`versions/v6/migrate.go:43`), because import
runs the chain before the writer checks the table (`imex.go:43`). A duplicate key in an
imported file keeps its first entry. For stored v6 tables the mapping is exact. Older
versions upgrade through the existing chain, and import uses the same chain. v7 rows
that Cores built from `main` wrote are not upgraded, because no stable release wrote
them.

## 4 Implementation phases

Phase 3 is about 650 lines and Phase 4 about 400, over the 200-line aim. The generated
types change in Go, TypeScript, and Python at once, so the reducers, Pluto, and the
Console change in one PR per shape change. Phase 2 first moves each positional read in
Pluto behind accessors, so Phases 3 and 4 change only their bodies. Phases 3 and 4 both
edit v7 in place, so both must land before v0.63 ships; if not, Phase 4 mints v8. Phase
5 turns off stale skips only after keys and positions place each cell, makes undo and
redo store their own inverse, and replaces the 14 two-session specs of PR #10395 with
specs that undo and redo run after remote edits: the two Google Sheets cases and an
undo, redo, and undo of `eraseCells` around a remote column add and remove.

| Phase | Scope                                             | Touches                                                                                                                                                             | Depends on |
| ----- | ------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add fractional index helpers to `x/go/fractional` | `x/go/fractional`, `core/pkg/service/color`                                                                                                                         | -          |
| 2     | Address table cells and order through accessors   | `pluto/src/table`, `console/src/feature/table`, `console/src/session/table`                                                                                         | -          |
| 3     | Store table cells by column key                   | `schemas/synnax`, `core/pkg/service/table`, `client/ts/src/table`, `client/py`, `pluto/src/table`, `console/src/feature/table`, `console/scripts`, `studio/scripts` | 2          |
| 4     | Order table rows and columns by position          | `schemas/synnax`, `core/pkg/service/table`, `client/ts/src/table`, `client/py`, `pluto/src/table`, `console/scripts`, `studio/scripts`                              | 1, 3       |
| 5     | Run table undo after edits from other sessions    | `client/ts/src/actions`, `client/ts/src/table`                                                                                                                      | 4          |

## 5 Out of scope

- Merged cells and spans.
