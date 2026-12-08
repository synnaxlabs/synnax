# 127 Table cells by column key

- **Author**: Patrick Dotson
- **Date**: 2026-12-08
- **Related**: [RFC 0041 - Action-based undo and redo](0041-action-based-undo-redo.md),
  [PR #5627 - SY-6023: Store each table cell config in its row](https://github.com/synnaxlabs/synnax/pull/5627),
  [PR #10395 - Fix undo of a row or column added to an empty table](https://github.com/synnaxlabs/synnax/pull/10395),
  [PR #10454 - SY-7416: Fix undo skipping a table add after a remote edit](https://github.com/synnaxlabs/synnax/pull/10454)

## 0 Summary

A table row stores its cells in a map from column key to cell. A column with no entry
shows an empty text cell. Inserts, removes, and moves of a row or column then move no
cell, so undo and redo put each cell back under its own column after any edit from
another session. The change edits the unshipped table v7 in place, and v6 tables from
v0.62 upgrade at Core start.

### 0.0 Open question

**Do rows and columns also get sortable positions in this change?** The domain model
says "Order is a sortable position value" (`docs/agents/domain-model.md`). Tables keep
`rows` and `columns` as ordered lists. With lists, the undo of a remove puts a row back
at its old index, so after another session inserts above it, the row lands one place
off. No cell goes to a wrong column, and no data is lost. Positions would fix this, and
v7 is unshipped, so they cost no extra migration now. They also change every axis action
and the Pluto layout code, which doubles the size of this work.

Recommendation: keep lists here, and record the break of the ruling (§5.4). A later v8
that adds positions costs one small migration.

## 1 Motivation

A cell has no column key today, so its column is its index in `Row.cells`
(`schemas/synnax/table.oracle`, `Row.cells`). The Core writer checks that each row holds
one cell per column for this reason (`core/pkg/service/table/writer.go:143`). Each undo
or redo that puts cells back by index is wrong after another session changes the other
axis:

- **Undo of a remove**: `removeCol` stores the removed cells as a list
  (`client/ts/src/table/actions.ts:183`). After another session adds a row at index 0,
  the undo puts each cell one row too high. This is on `main` today.
- **Redo of an add**: `addRow` and `addCol` replay cells by index, so a redo after a
  remote insert, remove, or move fills the wrong columns.
- **Bootstrap**: `addRow` on an empty table creates columns, and its undo leaves them
  behind (`client/ts/src/table/actions.ts:131`).

PR #10395 and PR #10454 tried to keep the list and make the undo stack see the layout.
They added `reads` and `dependencies` keys, `layout:rows` marks, and drop propagation.
Each review round found a new edge case (eight threads), so both closed. The cause is
the shape, not the undo stack.

## 2 Principles

1. **Stored shape first** (principle 10): store the shape that makes a wrong placement
   impossible, then write the code.
2. **Point at entries by key, never by position** (10.7): a cell names its column.
3. **A map when there is one entry per key and readers look up by key** (10.6).
4. **Store only what the user set** (10.1): no copied default cells.
5. **Migrate from frozen versions, owed to stable releases only** (10.11, root
   `AGENTS.md` release model).
6. **No parallel collections; references name keys, undo data included**
   (`domain-model.md`, Console documents).
7. **One owner per cell** (PR #5627): the row owns its cells, so no cell exists without
   a row.

## 3 Design

### 3.0 Stored shape

```
Cell struct {
    config CellConfig { @patch }
}

Row struct {
    key   string = create
    size  float64 = 36
    cells map<string, Cell> = {} {
        @doc value "are the cells of the row, keyed by the key of their column."
        @patch
    }
}
```

`Cell.key` goes away: a cell's identity is its row key and its column key. `Column` and
`Table` do not change. The map is sparse: a column with no entry in a row shows an empty
text cell (`Cell.defaultConfig("text")`). The writer checks that every map key names a
column. This replaces the row length check and the cell key check
(`core/pkg/service/table/writer.go:126-158`).

`map<K, Struct>` with `@patch` exists (`schemas/synnax/ni_device.oracle:103`, with
`action Set = patch.Set`). Phase 3 pins a spec for a path into a map entry of structs;
if the generated `Patch` cannot walk one, Phase 3 extends Oracle (10.8).

### 3.1 Shapes compared

- **A**: `Row.cells: map<columnKey, Cell>`, sparse.
- **B**: `Table.cells: Cell[]`, each cell with a `row` key and a `column` key.
- **C**: `Column.cells: map<rowKey, Cell>`, sparse.

| Criterion         | A                                      | B                                                    | C                                         |
| ----------------- | -------------------------------------- | ---------------------------------------------------- | ----------------------------------------- |
| Undo and redo     | Correct: placement is by key           | Correct: placement is by key                         | Correct: placement is by key              |
| Invalid states    | Orphan column key only                 | Orphan row or column key, and two cells at one place | Orphan row key only                       |
| Action payload    | Remove inverse: non-empty cells        | Same                                                 | Same                                      |
| Core reducer cost | Remove row O(1), remove column O(rows) | Both O(cells), and each cell lookup O(cells)         | Remove column O(1), remove row O(columns) |
| Upgrade from v6   | Zip each row with the columns          | Flatten and zip                                      | Transpose and zip                         |
| Console rendering | Row by row, as today                   | Needs an index by row and column                     | Row by row needs a lookup per column      |
| Ragged rows       | Not possible: a gap is empty           | Not possible                                         | Not possible                              |

A wins. It keeps the row as the owner (PR #5627), so a cell cannot outlive its row, and
only one orphan case needs a check. B brings back a flat collection that PR #5627
removed, with two new invalid states. C costs O(columns) for a row remove, the most
common gesture. Tables hold tens to hundreds of cells, so no cost in the table above
matters at its real size.

Prior art, at the primary source:

- **Fluid Framework `TableSchema`** (`packages/dds/tree/src/tableSchema.ts`): A. "The
  cells of the table row, keyed by column ID", sparse, rows and columns in ordered
  arrays. It guards orphan cells with transaction constraints; the Core applies actions
  one at a time, so the writer check is enough here. Matches.
- **Fluid Framework `SharedMatrix`** (`packages/dds/matrix`): B, a flat sparse store
  keyed by row and column handles. The handles need its merge-tree runtime. Differs on
  purpose.
- **Notion and Airtable APIs**: a record's fields are keyed by a stable field ID, and
  empty fields are left out. Matches.
- **Grist** (`sandbox/grist/column.py`): C, columnar. Differs on purpose: rows are the
  render unit here.
- **SpreadsheetML and the Google Sheets API**: cells by position. This is the shape this
  RFC leaves.

### 3.2 Actions

Each action has the same effect in any state, so the inverse stored at apply time stays
correct at redo. Today `addRow` bootstraps columns only when the table has none, so a
redo after another session removes every column creates columns that the stored inverse
does not remove (PR #10454 review).

| Action                             | Effect                                                                                        | Inverse                                                 |
| ---------------------------------- | --------------------------------------------------------------------------------------------- | ------------------------------------------------------- |
| `addRow {index, key, size, cells}` | Inserts the row. Drops cells whose column does not exist                                      | `removeRow`                                             |
| `removeRow {key}`                  | Removes the row and its cells                                                                 | `addRow` with the row's index, size, cells              |
| `addCol {index, key, size, cells}` | Inserts the column. `cells` is keyed by row; drops missing rows                               | `removeCol`                                             |
| `removeCol {key}`                  | Removes the column and its entry in every row                                                 | `addCol` with the column's cells by row                 |
| `resizeRow`, `resizeCol`           | As today                                                                                      | As today                                                |
| `moveRow`, `moveCol`               | Reorders the list only. `moveCol` touches no cell                                             | As today                                                |
| `setCell {row, column, config}`    | Writes the cell. No-op when the row or column does not exist                                  | `setCell` with the old config, or `remove` of the entry |
| `eraseCells {cells: CellRef[]}`    | Removes the entries                                                                           | `setCell` for each removed cell                         |
| `set`, `remove`, `insert`, `move`  | Paths `rows.<row>.cells.<column>.config...`, or `remove` of `rows.<row>.cells` key `<column>` | From `patch`                                            |

`CellRef` is a new struct `{row string, column string}`. `cell_template` and
`EraseCells.template` go away: a new row or column has no entries, and an erased cell
has none. `deriveKey` and `expandTemplate` go away in both reducers. An `addRow` or
`addCol` whose key exists does nothing.

Two gestures move out of the reducer into the Pluto table, because each depends on the
state:

- **Add to an empty axis**: an add of a row to a table with no columns dispatches
  `[addCol, addRow]` in one batch, and the reverse for a column. The undo of that batch
  removes both, so an undo of an add to an empty table leaves it empty. Bootstrap is
  still needed for the user, but not by the shape: a row with no columns is valid.
- **Erase**: the erase gesture dispatches `removeRow` and `removeCol` for the rows and
  columns that the selection fills, then `eraseCells` for the rest. Pluto already finds
  those rows and columns (`pluto/src/table/Table.tsx:63-80`).

### 3.3 Undo staleness

One stale rule stays, for the one real conflict: the undo of an add removes the whole
row or column, so it must not run after another session puts a cell in it. Each handler
returns `targets` (checked and marked, as today) and a new `dependencies` list (marked
on a remote apply, never checked). PR #10454 built this list in
`client/ts/src/actions/controller.ts`; Phase 1 ports only it, without `reads` or drop
marks.

| Action                          | Targets                          | Dependencies                         |
| ------------------------------- | -------------------------------- | ------------------------------------ |
| `addRow r`                      | `r`, `cells:r`                   | `cells:c` for each cell it puts back |
| `addCol c`                      | `c`, `cells:c`                   | `cells:r` for each cell it puts back |
| `removeRow r`, `removeCol c`    | `r`, `cells:r` or `c`, `cells:c` | -                                    |
| resize or move of `r` or `c`    | `r` or `c`                       | -                                    |
| `setCell`, `eraseCells`, a path | `r/c` of each cell               | `cells:r` and `cells:c` of each cell |

A remote cell write marks `cells:r` and `cells:c`, so a local add of that row or column
goes stale, and a local resize or cell edit does not. A remote insert, remove, or move
marks no `cells:` key, so the undo and redo of an add still run, and keys put each cell
in place. A remove targets `cells:r` or `cells:c` too, so its redo skips when another
session wrote a cell in the restored row or column after the undo.

No drop marks are needed. A cell in an added row or column comes from a later local
entry, which undo reverts first, or from a remote write, which marks the `cells:` key. A
local cell edit goes stale only through a remote write to the same cell, which marks it
too.

### 3.4 Readers

- **Pluto**: `Row.tsx` renders `columns.map((c) => row.cells[c.key])`, with an empty
  text cell for a gap. Selection, navigation, the indicator, the context menu, and moves
  address a cell by row key and column key. `client/ts` gives a string form,
  `table.cellAddress(row, column)`, for the session selection.
- **Clipboard** (`pluto/src/table/clipboard.ts`): copy keeps relative positions. Paste
  grows the table with `addRow` and `addCol` without cells, then sends `setCell` by row
  and column.
- **Console**: `Toolbar.tsx` swaps variants with `setCell` by row and column. The
  session `selectedCells` holds addresses. Session state does not migrate, so an old
  selection matches nothing and clears.
- **Python**: generated types only; `client/py/tests/test_table.py` reads the map.
- **Studio**: `studio/scripts/still-table-hero.ts` builds the map.

### 3.5 Upgrade

| Release        | Table version | Shape                                              |
| -------------- | ------------- | -------------------------------------------------- |
| v0.56 to v0.58 | v0, v1        | Top-level `cells` map; `Row.cells` holds cell keys |
| v0.59 to v0.61 | v2 to v4      | Same; rows and columns get keys at v3              |
| v0.62          | v6            | `Row.cells: Cell[]`, one cell per column           |
| v0.63          | v7            | `Row.cells: map<string, Cell>`                     |

v7 is unshipped: no stable tag holds `schemas/synnax/versions/table/v7.oracle`. Oracle's
change workflow edits an unshipped version in place (`oracle/AGENTS.md`, "Change
workflow"), so no v8 is minted. `MigrateRow` in
`core/pkg/service/table/versions/v7/migrate.go` maps `cells[i]` to `columns[i].key` and
drops the cell key. The v6 writer check guarantees one cell per column, so the zip is
exact; a cell past the last column is dropped, as Pluto never drew it. The migration
keeps every cell, defaults included. The chain from v0 runs as today, so each stable
release upgrades. Import uses the same ladder (`versions/imex.gen.go`); `import_v6.json`
gets the new expected shape.

A Core built from `main` after PR #6399 holds v7 rows in the list shape. No stable
release wrote them, so nothing upgrades them (root `AGENTS.md`, release model).

## 4 Implementation phases

Four PRs. Phase 3 is about 650 hand-written lines, over the 200-line aim. The generated
types change in Go, TypeScript, and Python at once, and "a type changes shape all at
once" (`domain-model.md`), so the reducers, Pluto, and the Console must change in the
same PR. Phase 2 moves every positional read in Pluto behind accessors first, so Phase 3
changes only their bodies.

- **Phase 1**: port `dependencies` from PR #10454, with its controller specs.
- **Phase 2**: on the list shape, Pluto and the Console address cells by row and column
  through accessors in `pluto/src/table/queries.ts`. The erase gesture removes filled
  rows and columns itself.
- **Phase 3**: the v7 shape, the migration and its specs, both reducers, the writer
  check, the add gestures, clipboard, Python, and Studio.
- **Phase 4**: the targets and dependencies of §3.3, and the 14 two-session specs of PR
  #10395 (`client/ts/src/table/actions.spec.ts`). A remote cell write in the added row
  or column makes the undo skip. A remote insert, remove, or move now lets the undo and
  the redo run, with each cell under its column. Before, those cases skipped.

| Phase | Scope                                          | Touches                                                                                                                                          | Depends on |
| ----- | ---------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Add dependency keys to undo handler results    | `client/ts/src/actions`                                                                                                                          | -          |
| 2     | Address table cells by row and column in Pluto | `pluto/src/table`, `console/src/feature/table`, `console/src/session/table`                                                                      | -          |
| 3     | Store table cells by column key                | `schemas/synnax`, `core/pkg/service/table`, `client/ts/src/table`, `client/py`, `pluto/src/table`, `console/src/feature/table`, `studio/scripts` | 2          |
| 4     | Keep table undo safe across sessions           | `client/ts/src/table`                                                                                                                            | 1, 3       |

Compatibility: tables from each stable release upgrade at Core start and on import. A
Console or client of v0.62 does not work with a v0.63 Core, as for every minor.

## 5 Resolved decisions

### 5.0 Sparse, not dense

A dense map would hold an entry for every column in every row. Each `addCol` would then
carry one default cell per row, and a remote add would put cells in a local add's
column, so the stale rule would need to tell defaults from content. Sparse stores only
what the user set (10.1), as Fluid `TableSchema`, Notion, and Airtable do. The cost: an
empty cell follows the current default, not the default at the time of the add.

### 5.1 No cell key

A cell key would be a second identity for one place in the grid, and keeping both in
step is the class of bug this RFC removes. The row and column keys name the cell.

### 5.2 Explicit gestures over reducer bootstrap

The ruling "logic stays in the reducer" favors bootstrap in the reducer. But an action
whose effect depends on the state gets a stored inverse that is wrong at redo (§3.2).
The gesture is one line in Pluto. The trade is real: a client other than Pluto that adds
a row to an empty table must also add a column.

### 5.3 Undo keys, not layout reads

PR #10395 made each positional edit read `layout:rows` or `layout:columns`. With cells
keyed, no edit reads the layout, so only `dependencies` stays.

### 5.4 Lists for order

See §0.0. This breaks the domain ruling on sortable positions. The evidence: the only
effect is a restored row or column one slot off after a remote insert, with no data
loss, against twice the work in this change.

## 6 Out of scope

- Sortable positions for rows and columns (§0.0), a separate Linear issue.
- Merged cells and spans.
