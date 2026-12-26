# 141 Table formatting and editing

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-25
- **Related**:
  [RFC 0131 - Schematic design language](0131-schematic-design-language.md),
  [RFC 0138 - Sparklines](0138-sparklines.md)

Seven pull requests. The stored shape is in §3.0.

## 0 Summary

A table becomes a spreadsheet for instrumentation. A person can draw a line on any edge
of any cell, fill any cell, size many rows or columns at once, drag cell types and
channels onto the table, and fill cells down a series of channels. A finished table
shows no column letters or row numbers and sits in the center of its tab. Each cell
stores its own fill and lines, and the table stores one setting: when its gridlines
show.

## 1 Motivation

Tables on `main` have one look. Every cell has the same thin line, which no one can
change or hide (`pluto/src/table/Table.css`). A control cell has no fill behind it.
Three selected columns resize one at a time. A table shows letters and numbers to an
operator who never edits it. To show 40 channels, a person sets 40 cells by hand.

There are no fixed looks and no modes: a person builds the look from cells, as in a
spreadsheet. The panel, the menu, and the way cell types change follow the schematic.

## 2 Principles

From `docs/agents`: a module hides much work behind a small interface (2), stored data
is designed first with one copy of each fact (10), the Core owns every link (11), and
friction is balanced against safety (12). This design adds three rules:

1. **Format belongs to the cell**: It moves, copies, and pastes with the cell, and a
   change of type keeps it.
2. **One edge, one line**: Two cells that share an edge never draw two lines.
3. **A guess is never written**: The fill handle and a channel drop show every name
   first, and leave a cell empty when no single channel fits.

## 3 Design

### 3.0 Stored shape

Table version 7 has not shipped (`core/v0.62.1` holds versions 0 to 6), so these edits
go into `schemas/synnax/versions/table/v7.oracle` in place.

```oracle
LineStyle enum { solid, dashed, dotted, none }

Line struct {
    style LineStyle = LineStyleSolid
    width uint8 = 1        // 1 to 8 px
    color color.Ref?       // absent takes the theme's color
}

Borders struct { top Line?, right Line?, bottom Line?, left Line? }

Gridlines enum { always, editing, never }

Cell struct  { key, config, fill_color color.Ref?, borders Borders = {} }
Table struct { ..., gridlines Gridlines = GridlinesAlways }
```

- **An edge has three states**: No line set, which shows the gridline; `none`, which
  hides the gridline too; and a drawn line.
- **The fill moves to the cell**: `fill_color` leaves the text and readout configs. A
  fill means the same behind all six types, so it has one home. The `fill_color` of a
  button, switch, setpoint, or select stays in its config, because it is the color of
  the control, not of the cell.
- **A readout has one place for its number**: `location spatial.LocationXY?` on the
  readout replaces `sparkline.value_location`. Absent keeps today's places: the center,
  or the left center beside a visible sparkline. A person can now align a number with no
  sparkline, and no second field holds the same fact.
- **Links**: Each color is a `color.Ref`. The generated reference check covers the fill
  and all four edges, so a deleted named color becomes its fixed value there too.
- **Edits**: `fill_color`, `borders`, and `gridlines` take path actions (`@patch`), with
  undo from the path handlers that exist. There is no new action.

A trial sync on `main` generates this shape in Go, TypeScript, and Python, and only
`v7/migrate.go` stops compiling, at the two lines that write a fill.

A border on the row or the column, as some spreadsheets store it, is rejected: a cell
would then have three owners for one edge. A separate list of edges by position is
rejected, because an insert would have to renumber it.

### 3.1 One line for each edge

Setting an edge writes the line on the selected cell and removes the line that the cell
beside it holds on the same edge. Both cells can still hold one after a move, a paste,
or two people editing at once. Then one rule picks the line: a drawn line beats `none`,
a thicker line beats a thinner one, and else the cell above or to the left wins. One
function applies the rule, for the drawing and for the panel's fields.

A gridline does not show beside a filled cell, as in a spreadsheet.

### 3.2 What an edit does to the format

| Edit                        | Fill and lines                                            |
| --------------------------- | --------------------------------------------------------- |
| Move a row or column        | Go with their cells                                       |
| Add a row or column         | Copied from the row or column beside it                   |
| Change a cell's type        | Kept                                                      |
| Delete the content of cells | Kept. Version 6 lost the fill, because the config held it |
| Copy and paste              | Copied with the cell                                      |
| Paste properties            | Only the fields of the tab a person picks                 |

`SetCell` and `EraseCells` replace only `config`, so they need no change. The Go and
TypeScript `expandTemplate` copy only the key and the config today, and must copy the
fill and the lines too.

### 3.3 Drawing

One overlay draws every line over the cells (`pluto/src/table/borders`). Each line is
centered on its edge, so a thick line moves no content. CSS borders on each cell cannot
do this: they push the content and show a seam where two cells meet. The overlay redraws
on a change to the layout or the format, never on a sample.

### 3.4 Migration

- `MigrateCell` moves the fill of a version 6 text or value cell to the cell. A value
  cell with redline bands still loses its fill, as `migrateValue` decided.
- Lines start empty and gridlines start as `always`, so a table from 0.62 looks as it
  did.
- Imports of version 6 files take the same path. A version 7 file from a development
  build loses its fills.
- A store that holds version 7 from a development build cannot be read after this
  change, as with #13396 and #13400. Export the tables of the demo first and move their
  fills in the exported files.

### 3.5 What a table shows by default

Letters and numbers show in edit mode only, and a table sits in the center. Both stay
settings of one person's view, not of the table. The session stores `hideIndicators` and
`centered` today, with `false` written for each table that was opened, so a new default
alone would not reach it. The slice drops both names for `indicatorsVisible = false` and
`position = "center" | "top_left"`. A person who had chosen the old look sets it again.

When a tab opens, a table on `main` draws one frame at the top left before it moves to
the center. The table measures its container before the first paint instead.

The add controls for rows and columns take the outlined style.

### 3.6 Automatic text on a fill

Text with no color of its own takes the light or the dark text color, whichever reads
better on the fill behind it. A picked color never changes, except that a number still
turns gray under a contrast of 1.5, as today. The rule covers cells, and the names and
page text of a schematic (`pluto/src/vis/value/aether/value.ts`).

### 3.7 Sizes and selection

- Drag the edge of one of several selected columns, and all of them take that width.
- A double click on an edge fits the column to its content.
- The **Arrange** tab has number fields for width and height, a fit button, equal
  widths, and equal heights. A drag on a field moves 0.5 px sideways and 0.25 px up or
  down for each pixel.
- Shift with an arrow extends the selection, Cmd+A selects every cell, and a drag across
  cells selects them.

### 3.8 Panel and menu

The panel uses the schematic's tabs: **Arrange**, **Style**, **Telemetry**, **Redline**,
and **Control**. For several cells each section says "2 of 5" when it reaches only some,
and a field says "Mixed" when they differ. **Borders** has one button for each set of
edges, with **None** first, then type, width, and color. With nothing selected, the
panel shows the table's own settings. No format control sits in the toolbar header.

The menu uses the schematic's order and its **Copy properties** and **Paste
properties**. Cut (Cmd+X) and bold (Cmd+B) work on the selected cells.

### 3.9 Cell types

A **Cells** tab beside **Properties** lists the six types, as **Symbols** does on a
schematic. A person drags a type onto a cell or a selection, or clicks to change the
selected cells, with the schematic's highlight. The change keeps every field that both
types have, and asks first when it loses content.

### 3.10 Channels dropped on a table

A drop on a text cell or below the table writes each channel's name in the first column
and its value beside it, and fills down, with new rows as needed. A drop on a readout or
a control sets that cell and those below it. The table draws every result before the
release, and asks when a drop would replace content.

A command and its state make one control. `<base>_cmd` pairs with `<base>_state`, and
with `<base>` when there is no `<base>_state`. The rule moves from
`pluto/src/schematic/drop` to `pluto/src/channel`, so both use one copy.

### 3.11 Fill handle

A drag of the handle continues the cells: format, type, and channel. For a channel it
counts up the number in the name (`ht_1` to `ht_2`) and uses a name only when exactly
one channel has it. The preview shows each name. A cell with no match, or with two,
stays empty, and a warning lists it.

## 4 Outside this design

- Text styles shared by every visualization (a name, a size, a weight, a color) get
  their own RFC. The weight of a readout comes with them.
- Merged cells, frozen rows, and formulas.

## 5 Implementation phases

Each phase lands alone and has a caller for all it adds. Phases 1 and 2 are independent.
Phases 3 to 7 are a stack, because each one edits the same panel, menu, and clipboard.

- **Specs**: Phase 3 tests a table from 0.62.1 and its export, each row of §3.2, the
  three states of an edge, each branch of the rule in §3.1, a deleted color on an edge,
  undo, and two people who edit one cell. Browser specs pin the lines in light and dark.
  Phase 6 tests each pairing on a table and on a schematic. Phase 7 tests a missing name
  and a name that two channels share.
- **Speed**: Phase 3 measures a table of 1,000 cells against `main`: the time to open it
  and the time of one frame while 100 readouts update.
- **Open pull requests**: Phase 4 builds on #12395 (thresholds of several cells). Phase
  6 replaces the drop rules of #12066, which binds the first channel to the cell and
  adds a row at the end for each other one. #13047 (a strip for the view toolbar) fits
  as it is.

| Phase | Scope                                          | Touches                                                                                                                                  | Depends on |
| ----- | ---------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Measure a context menu at its full size        | `lyra/src/menu`                                                                                                                          | -          |
| 2     | Center tables and hide letters when not edited | `console/src/session/table`, `console/src/feature/table`, `pluto/src/table`, `integration/console`, `site/docs`                          | -          |
| 3     | Give table cells borders and fills             | `schemas/synnax`, `core/pkg/service/table`, `client`, `pluto/src/table`, `pluto/src/vis/value`, `console/src/feature/table`, `site/docs` | -          |
| 4     | Size and style several table cells at once     | `pluto/src/table`, `console/src/feature/table`, `site/docs`                                                                              | 2, 3       |
| 5     | Add a cell types tab and properties to paste   | `pluto/src/table`, `console/src/feature/table`, `console/src/session/table`, `site/docs`                                                 | 4          |
| 6     | Fill a table from dropped channels             | `pluto/src/channel`, `pluto/src/schematic/drop`, `pluto/src/table`, `docs/agents/ux`, `site/docs`                                        | 5          |
| 7     | Continue a series of channels with a handle    | `pluto/src/table`, `site/docs`                                                                                                           | 6          |
