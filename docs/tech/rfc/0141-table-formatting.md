# 141 Table formatting and editing

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-25
- **Related**:
  [RFC 0131 - Schematic design language](0131-schematic-design-language.md),
  [RFC 0138 - Sparklines](0138-sparklines.md)

Plan review: 2026-12-25, the stored shape stands, and seven pull requests became six.

## 0 Summary

A table becomes a spreadsheet for instrumentation. A person can draw a line on any edge
of any cell, fill any cell, size many rows or columns at once, drag cell types and
channels onto the table, and fill cells down a series of channels. A finished table
shows no letters or numbers and sits in the center of its tab.

## 1 Motivation

Every cell on `main` has the same thin line, which no one can change or hide. Three
selected columns resize one at a time. An operator who never edits a table sees its
letters and numbers. To show 40 channels, a person sets 40 cells by hand.

There are no fixed looks and no modes: a person builds the look from cells. The panel,
the menu, and the way cell types change follow the schematic.

## 2 Principles

It relies on principles 2, 10, 11, and 12 of `docs/agents`, and adds three rules:

1. **Format belongs to the cell**: It moves, copies, and pastes with the cell, and a
   change of type keeps it.
2. **One edge, one line**: Two cells that share an edge never draw two lines.
3. **A guess is never written**: The fill handle and a channel drop show every name
   first, and leave a cell empty when no single channel fits.

## 3 Design

### 3.0 Stored shape

Table version 7 has not shipped (`core/v0.62.1` holds versions 0 to 6), so these edits
go into `schemas/synnax/versions/table/v7.oracle` in place. A trial sync on `main`
generates them in Go, TypeScript, and Python.

```oracle
LineStyle enum { solid, dashed, dotted, none }

Line struct {
    style LineStyle = LineStyleSolid
    width uint8 = 1        // 1 to 8 px
    color color.Ref?       // absent takes the theme's color
}

Borders struct { top Line?, right Line?, bottom Line?, left Line? }

Gridlines enum { always, editing, never }

Cell struct  {
    key, config, fill_color color.Ref?, borders Borders = {}, align spatial.LocationXY?,
    merge string?
}
Table struct {
    ..., gridlines Gridlines = GridlinesAlways, frozen_row string?, frozen_column string?
}
```

- **An edge has three states**: No line set, which shows the gridline; `none`, which
  hides it; and a drawn line.
- **The fill moves to the cell**: A fill means the same behind all six types, so it has
  one home. It leaves the text config and `vis.ReadoutConfig`, and becomes the first
  field of the schematic's own `readout`, so a stored schematic keeps its bytes. The
  `fill_color` of a control stays in its config, because it colors the control.
- **The alignment moves to the cell**: `align` has a horizontal and a vertical part, and
  replaces the `align` of the text config and `sparkline.value_location`. Text and
  readouts then line up in one column with one setting. Absent means the left center for
  a number beside a visible sparkline, and the center for all other content, as in 0.62.
  A choice of the center is stored, so it also centers a number beside a sparkline. A
  control fills its cell and ignores the field.
- **Links**: Each color is a `color.Ref`. The generated reference check covers the fill
  and all four edges, so a deleted named color becomes its fixed value.
- **Edits**: `fill_color`, `borders`, `align`, and `gridlines` take path actions
  (`@patch`), with one path for each edge, so edits of different edges both stay. The
  TypeScript handler refuses a path into a cell outside `config`
  (`client/ts/src/table/actions.ts`), so it widens, as do the cell queries in Pluto.
  There is no new action.

Three other shapes are rejected. A line on the row or the column gives one edge three
owners. With only top and left lines on a cell, a row that moves leaves its bottom line
behind. A list of edges by position must be renumbered on each insert.

### 3.1 One line for each edge

An edit, a paste, or the fill handle writes the line on its own cell and removes the one
that the cell beside it holds there, so the newest line shows. Both cells can still hold
one after a move, or after two people edit at once. Then a drawn line beats `none`, a
thicker line beats a thinner one, and else the cell above or to the left wins. One
function applies the rule, for the drawing and for the panel.

A gridline does not show beside a filled cell, as in a spreadsheet. A fully transparent
fill counts as no fill.

### 3.2 What an edit does to the format

| Edit                        | Fill, lines, and alignment                                |
| --------------------------- | --------------------------------------------------------- |
| Move a row or column        | Go with their cells                                       |
| Add a row or column         | Copied from the one beside it, as below                   |
| Change a cell's type        | Kept                                                      |
| Delete the content of cells | Kept. Version 6 lost the fill, because the config held it |
| Copy and paste              | Copied with the cell                                      |
| Paste properties            | With **All** or **Style**                                 |

A new row takes the types, the fills, the alignment, and the left and right lines of the
row beside it, so the line under a header does not repeat. A new column takes the top
and bottom lines. At an edge of the table, the outer line moves to the new row or
column. The line after the only row or column stays, because it sits under or beside a
header. The client sends these cells in `AddRow` and `AddCol`, each under the key of its
column or row, with a template that fills a column or row that someone else adds first.
So an undo puts each cell back in its own column and row, whatever moved in between.
`SetCell` and `EraseCells` replace only `config`, so they keep the format.

### 3.3 Drawing

One overlay draws every line over the cells (`pluto/src/table/borders`), centered on its
edge. A thick CSS border would move the content of its cell. An outer line sits inside
the table, so the tab never cuts it, and a redline bar moves up to stay clear of a line.
The overlay redraws on a change to the layout or the format, never on a sample.

### 3.4 Migration

- `MigrateCell` moves the fill of a version 6 text or value cell to the cell. A value
  cell with redline bands still loses its fill, as `migrateValue` decided.
- `MigrateCell` also moves the alignment of a version 6 text cell to the cell. The start
  becomes the left and the end becomes the right. A stretched text becomes the left,
  where it drew. The center becomes absent, which draws the same. A value cell had no
  alignment, so it stays absent.
- `MigrateTable` sets `gridlines` to `always` by hand. The generated step leaves it
  empty, which is not a valid value, and nothing fails to compile. Lines start empty.
- A table from 0.62 looks as it did, but for the gridlines beside its filled cells
  (§3.1) and its automatic text (§3.6). Imports of version 6 files take the same path.
- A Core does not start on a development store that holds a table in an earlier shape of
  version 7. Export the tables with the older Core first, correct their fills and
  alignment in the files, and import them into a new store.

### 3.5 What a table shows by default

Letters and numbers show in edit mode only, and a table sits in the center. Both stay
settings of one person's view. The session stores `hideIndicators` and `centered` today,
with `false` written for each table that has session state, so a new default alone would
not reach it. The slice drops both names for `indicatorsVisible = false` and
`position = "center" | "top_left"`. A person who had chosen the old look sets it again.

The cells alone set the center, so the letters and numbers never move the table. The
offset holds during a drag, as on `main`. A click on the blank space round the table
clears the selection, as on a schematic. The add controls take the outlined style.

When a tab opens, a centered table on `main` draws one frame at the top left before it
moves to the center. The table measures its container before the first paint instead.

### 3.6 Automatic text on a fill

Text with no color of its own takes the light or the dark text color, whichever reads
better on the fill behind it. A picked color never changes, except that a number still
turns gray under a contrast of 1.5, as today. The rule covers cells and the number,
text, and name readouts of a schematic (`pluto/src/vis/readout/aether/numeric.ts` and
`pluto/src/schematic/node/general/readout`).

### 3.7 Sizes and selection

- A drag on the edge of one of several selected columns or rows scales all of them in
  proportion, from their sizes at the start of the drag, down to 32 px.
- A double click on an edge fits the column to its content.
- The **Arrange** tab has number fields for width and height, a fit button, equal
  widths, and equal heights. A drag on a field moves 0.5 px for each pixel sideways and
  0.25 px up or down.
- Shift with an arrow extends the selection, Cmd+A selects every cell, and a drag across
  cells selects them.

### 3.8 Panel and menu

The panel uses the schematic's tabs: **Arrange**, **Style**, **Telemetry**, **Redline**,
and **Control**, with its "2 of 5" and "Mixed" for several cells. **Borders** has one
button for each set of edges, with **None** first, then type, width, and color. With
nothing selected, the panel shows the table's own settings. No format control sits in
the toolbar header.

The menu uses the schematic's order, its **Copy properties** and **Paste properties**,
and **Cut** (Cmd+X). Cmd+B sets the weight of text cells, as the **Style** tab does.

### 3.9 Cell types

A **Cells** tab beside **Properties** lists the six types. A person drags a type onto a
cell or a selection, or clicks to change the selected cells, with the schematic's
highlight. The change keeps every field that both types have and the format of the cell,
and asks first when it loses content.

### 3.10 Channels dropped on a table

A drop fills one cell for each channel, down from the cell under the pointer. In a
selection of one row it fills to the right, and beside or below the table it adds rows
at the end. In an empty row, the channel's name goes in the first column. A new cell
takes the type that its channel makes and the look of the one beside it, but not its
units, redline, or enumeration, which describe another channel. A cell whose type fits
the channel keeps its type and look, and takes the channel with no question, as a symbol
does. The table draws every result before the release, and asks when a cell would lose
text or other content that the new type lacks.

A command and its state make one control. `<base>_cmd` pairs with `<base>_state`, and
with `<base>` when there is no `<base>_state`. The rule moves from
`pluto/src/schematic/drop` to `pluto/src/channel`, so both use one copy.

### 3.11 Fill handle

A drag of the handle continues the cells: format, type, channel, and text. It counts up
the number in a name (`ht_1` to `ht_2`), or keeps the step of several cells (`ht_1` and
`ht_3` to `ht_5`). It uses a name only when exactly one channel with the same kind of
values fits. The preview shows each name. A cell with no match, or with two, stays
empty, and a warning lists it. A fill replaces content with no question, as in a
spreadsheet.

### 3.12 Frozen rows and columns

The first rows and columns can stay in view while the rest scrolls, for every person who
opens the table. `frozen_row` and `frozen_column` hold the key of the last one that
stays. A key that no row has freezes nothing.

| Edit                           | Frozen rows after |
| ------------------------------ | ----------------- |
| Add among them                 | One more          |
| Add after them                 | The same          |
| Remove one of them             | One less          |
| Move one of them out           | One less          |
| Move another one in among them | One more          |
| Any other move                 | The same          |

The key then names the last of them, and with none left it is cleared. Columns follow
the same rule. The reducers apply it in Go and in TypeScript, and both suites read one
list of cases, `core/testdata/table_reduce/vectors.json`. A count in place of a key is
rejected: two people who edit at once would each move the edge.

The letters and the numbers stay in view too. A line of 2 px marks the edge while cells
are hidden under it, unless a person set a line there. An axis freezes only while 78 px
beside the frozen part can scroll. In a smaller tab the table scrolls as one, and
nothing stored changes.

### 3.13 Merged cells

A person can merge a block of cells into one, such as a title over three columns. Each
cell of the block holds the same mark in `merge`, a key that means nothing else. The
cells show as one only when they fill a whole rectangle and only the first has content.
Otherwise each one shows on its own, so an edit from any client can split a merged cell
but never hide content.

- **Rejected shapes**: A list of blocks on the table, with a start and a size, goes
  stale when a client that knows nothing of it adds a row. A column span on the first
  cell has the same fault. A mark that names the first cell needs a new value in each
  cell when the first one goes.
- **One undo step**: Pluto adds the changes that keep the marks right to the same list
  of actions as the edit. The Core applies them and holds no rule for merged cells.

| Edit under a title                                | Result                                     |
| ------------------------------------------------- | ------------------------------------------ |
| Add a column between its columns                  | It gets one column longer                  |
| Delete a column of it                             | It gets shorter and keeps its content      |
| Move a column within it                           | It keeps its place and its content         |
| Move a column out of it                           | It gets shorter, and an empty cell leaves  |
| Move a column in whose cell there is empty        | It gets longer                             |
| Move a column in whose cell there has content     | The column lands at the nearest free place |
| Paste one cell on it                              | It stays merged and takes the content      |
| Paste a block of cells on it                      | It takes the cells as they were copied     |
| Paste text of a spreadsheet, a covered cell empty | It stays merged                            |

Rows follow the same rules. To be merged is a part of the format, as a fill is, so a
copy of cells brings it. Each cell of the block keeps its own lines, and those inside do
not show. When one of these edits changes which cells are at a side of the block, each
line of that side stays in its row or column, and a cell that leaves the block loses it.
A new row or column takes the line of a side that has only one.

"Merge cells" keeps the first content of the block and asks first when more than one
cell has content. A covered cell keeps its size and draws no content, so a merged cell
needs no span on the page. A merged cell across the frozen edge gets shorter as the
table scrolls, and its content stays in the middle of what shows.

## 4 Outside this design

- Text styles shared by every visualization (a name, a size, a weight, a color) get
  their own RFC. The weight of a readout comes with them.
- Formulas.

## 5 Implementation phases

Each phase lands alone and has a caller for all it adds. Phases 1 and 2 are independent.
Phases 2 to 6 are a stack, because each one edits the same panel, menu, and clipboard.

- **Specs**: Phase 2 tests a table from 0.62.1 and its export, each row of §3.2, each
  edge state and branch of the rule in §3.1, a deleted color on an edge, undo, and two
  people who edit one cell. Browser specs pin the lines in both themes. Phase 5 tests
  each pairing on a table and a schematic. Phase 6 tests a missing and a shared name.
- **Speed**: Phase 2 measures a table of 1,000 cells against `main`: the time to open
  it, and the time of a frame while 100 readouts update and while a column resizes.
- **Open pull requests**: Phase 3 builds on #12395 (thresholds of several cells). Phase
  5 replaces the drop rules of #12066, which adds a row for each channel after the first
  and never sets a command channel. #13047 (a strip for the view toolbar) fits, but
  phase 1 hides the letters that its read-only specs check.

| Phase | Scope                                          | Touches                                                                                                                                                                            | Depends on |
| ----- | ---------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Center tables and hide letters when not edited | `console/src/session/table`, `console/src/feature/table`, `pluto/src/table`, `integration/console`, `docs/agents/ux`, `site/docs`                                                  | -          |
| 2     | Give table cells borders and fills             | `schemas/synnax`, `core/pkg/service`, `client`, `pluto/src/table`, `pluto/src/vis/readout`, `pluto/src/schematic/node`, `console/src/feature/table`, `docs/agents/ux`, `site/docs` | -          |
| 3     | Size and style several table cells at once     | `pluto/src/table`, `console/src/feature/table`, `docs/agents/ux`, `site/docs`                                                                                                      | 1, 2       |
| 4     | Add a cell types tab and properties to paste   | `pluto/src/table`, `console/src/feature/table`, `console/src/session/table`, `docs/agents/ux`, `site/docs`                                                                         | 3          |
| 5     | Fill a table from dropped channels             | `pluto/src/channel`, `pluto/src/schematic/drop`, `pluto/src/table`, `console/src/feature/table`, `docs/agents/ux`, `site/docs`                                                     | 4          |
| 6     | Continue a series of channels with a handle    | `pluto/src/table`, `docs/agents/ux`, `site/docs`                                                                                                                                   | 5          |
