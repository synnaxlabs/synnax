# 147 Text styles

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-29
- **Related**:
  [RFC 0112 - Named colors and enumerations](0112-named-colors-and-enums.md),
  [RFC 0131 - Schematic design language](0131-schematic-design-language.md),
  [RFC 0141 - Table formatting and editing](0141-table-formatting.md)

## 0 Summary

A text style is a size, a weight, and an optional color with a name, such as "Heading".
It is a record in the Library, as a named color is. Text in a table, a schematic, a line
plot, or a log points at one style, so an edit to the style changes every place that
uses it. Text can also hold its own size and weight, in pixels.

Five styles ship with Synnax, and new text starts on one of them. Text that exists today
keeps its exact look.

The work is four pull requests.

## 1 Motivation

- **A team sets the same look again and again**: To make every heading 18 px, a person
  opens each table and schematic and changes each heading by hand.
- **One idea has two controls**: Tables, plots, and labels show five sizes, XS to XL. A
  schematic readout shows its own copy of the same five.
- **The steps are too few**: The stored `text.Level` has eight sizes, the controls offer
  five, and nothing sits between 16 and 21 px.
- **Most text has no weight**: Only a text cell of a table stores one. A reading that
  matters cannot be bold.

## 2 Principles

It relies on principles 2, 10, 11, and 12 of `docs/agents`, and adds three rules:

1. **One field holds the look**: Text is on a style, or it has its own size and weight.
   No text is on a style with changes, so nothing has to show or clear a change.
2. **A color never leaves the style**: The color of one item sits beside its style, so a
   red number in a column of readouts still follows "Readout".
3. **An upgrade changes nothing on screen**: Only new text takes a built-in style.

## 3 Design

### 3.0 Stored shape

```oracle
// schemas/synnax/text.oracle, NEW
Style struct {
    key     Key = create
    name    string           // unique in its project, or among the global styles
    size    uint8            // 8 to 120 px
    weight  uint16           // 1 to 1000, as in CSS
    color   color.Ref?       // absent takes the theme's color
    uses    resource.ID[]?   // filled on request, as on an enumeration
    project project.Key?     // absent when global
}

Ref union on type {
    named { key Key }        // @ref kind use, on_delete inline
    fixed { size uint8, weight uint16 }
}
```

The record and its service follow `enumeration.Enumeration`, and `text.Ref` follows
`color.Ref`. A style has no palette and no position, unlike a named color: a team has
about ten styles, so one list sorted by size, largest first, is enough.

Each place that stores a `text.Level` for its text stores a `text.Ref` instead, with a
built-in style as its default:

| Document  | Text                               | Field today           | Default |
| --------- | ---------------------------------- | --------------------- | ------- |
| Table     | Text cell                          | `level`, `weight`     | Label   |
| Table     | Readout cell                       | `level`               | Readout |
| Schematic | Name of a node                     | `label.level`         | Label   |
| Schematic | Text box                           | `level`               | Label   |
| Schematic | Readout                            | `level`               | Readout |
| Schematic | Name of a line, numbers of a scale | `label.level`,`level` | Note    |
| Line plot | Title                              | `title.level`         | Heading |
| Line plot | Axis label                         | `label_level`         | Note    |
| Log       | Every line                         | None, always 13 px    | Label   |

The field is `text_style`, beside `text_color`. Text with no color field today gets one.
On an axis they are `label_style` and `label_color`.

- **A default is stored, not absent**: An absent field that means "Label" would be a
  second way to store the same look, and the Core could not count it as a use.
- **A setpoint and a gauge keep `level`**: There it sets the size of the control, not of
  its text. Buttons, inputs, and selects keep their size steps for the same reason.
- **Versions**: Table 7, schematic 14, line plot 11, and log 6 have not shipped
  (`core/v0.62.2` holds 6, 13, 10, and 5), so they change in place.

A trial sync on `main` generates the shape in Go, TypeScript, and Python. It shows two
gaps in Oracle, which phase 2 closes. A UUID in a union's default is a plain string in
Go, which does not compile. A required union with an `inline` key gets no `Detach`, so
an import that names an unknown style is refused. It gets one that writes the default.

### 3.1 Built-in styles

| Style   | Size  | Weight | New text that starts on it                          |
| ------- | ----- | ------ | --------------------------------------------------- |
| Title   | 27 px | 600    | None                                                |
| Heading | 16 px | 600    | Plot titles                                         |
| Label   | 14 px | 400    | Table text, node names, text boxes, logs            |
| Readout | 16 px | 500    | Readouts in tables and schematics                   |
| Note    | 12 px | 400    | Axis labels, line names, and the numbers of a scale |

They follow the rules of the built-in named colors
(`core/pkg/service/color/builtin.go`): fixed keys, created at start when missing, never
changed at start, open to edits, with "Restore default", and never deleted. So the
default of a field always exists.

A new table readout grows from 14 to 16 px, and a new text box and a new log from 13 to
14 px.

### 3.2 What draws

- **Color**: A live state, such as a redline band, wins. Then comes the item's own
  color, then the color of its style, then the theme. Automatic text on a fill (RFC 0141
  §3.6) applies only when neither the item nor its style has a color.
- **Sizes that follow the text**: The height of a readout's box, the size of its units,
  and the line height each follow the size in pixels, on a curve through today's values.
  So a converted size draws the same box as before.
- **Loading**: The provider that loads the named colors also loads the styles, so a
  document opens with its styles and no text jumps.

The React side resolves a reference to a size, a weight, and a color, and passes them to
the canvas in the state that holds the level today. Nothing changes for each sample.

An edit to a style reaches open documents live. A schematic readout or text box grows
from its top left corner, as it does after a size change by hand, so tight ones can
overlap. The editor says how many places use the style before a person changes it.

### 3.3 The picker

One picker replaces the size and weight controls in every place. It has the two tabs of
the color picker:

- **Library**: Each style by name, drawn in its own look, with its size. A right click
  opens **Edit**, and **Create style** opens a draft.
- **Custom**: A size in pixels and a weight. A change here takes the item off its style.
  **Save to library** makes a style from the two values. The way back is to pick the
  style again.

The Color field sits beside the picker. Its Auto shows the color of the style. The
editor of a style shows "Used by N", from `uses`. With several items selected, the
picker shows "Mixed" when they differ, and a pick changes all of them.

- **Bold**: Cmd+B in a table sets the weight, so it takes a cell off its style.
- **A change of type**: A cell that is on the starting style of its type moves to the
  starting style of the new one. Any other style or size stays.
- **Projects**: The list holds the global styles and the styles of the document's
  project, because the Core refuses a link into another project.

The Library gets a **Text styles** section for create, edit, and delete, for the users
who can change named colors.

### 3.4 Delete and import

A delete is never refused. The Core writes the size and the weight of the style into
each place that uses it. A place with no color of its own goes back to the theme's
color, because the reference holds no color. When the style has one, the delete dialog
says so.

An import with a style that the Core lacks takes the default of the field, as an import
with an unknown named color goes back to the theme.

### 3.5 Migration

A level becomes a `fixed` reference with the size it draws at today:

| Level  | `h1` | `h2` | `h3` | `h4` | `h5` | `p` | `small` | `tiny` |
| ------ | ---- | ---- | ---- | ---- | ---- | --- | ------- | ------ |
| Pixels | 33   | 27   | 21   | 16   | 14   | 13  | 12      | 11     |

The weight is the one that draws today, which depends on the place:

- **Text cells** keep their stored weight, rounded.
- **Text on the page** (node names, text boxes, plot titles) takes the weight that the
  theme gives the level: 500 for `h1` to `h4`, 450 for `h5`, and 400 below.
- **Text on the canvas** (readouts, scales, axis labels, line names, logs) takes 400.

An existing log becomes 13 px at 400. Imports of older files take the same path. No text
moves to a built-in style, even when the values match, because an edit to that style
would then change a document that nobody put on it.

A development store with these versions cannot be read after each change, as with
RFC 0141. Export the documents first, and convert the files.

## 4 Outside this design

- The font family, italics, and underline.
- A shared style for a whole table. Fill, lines, and spacing stay on the table.
- Text styles for the Console's own controls, which keep the Lyra theme.

## 5 Implementation phases

Each phase lands alone and has a caller for all it adds. Phase 2 starts after the
alignment of table cells (SY-8594), which edits the same fields. Phases 3 and 4 touch
different documents, so they can go at once.

- **Specs**: Phase 1 covers the built-ins, access, "Used by", and a link into another
  project. Phases 2 to 4 each open documents from 0.62.2 and check every level against
  the size, the weight, and the box that 0.62.2 draws. Each also covers a delete, an
  unknown style in an import, undo, and two people who edit one item.
- **Speed**: An edit to a style that 240 of 480 cells use draws in 42 ms at the median,
  with a floor of 21 ms, in a prototype on the dev server. Phase 2 measures the same on
  a production build, with the time to open 1,000 cells and to save one of them, against
  `main`. Phase 3 measures the largest example schematic.
- **Look**: Each phase shows light and dark captures. Phase 4 is the first place that
  Heading and Note show on a plot, so it goes to the author live.

| Phase | Scope                                       | Touches                                                                                                                                                                                         | Depends on |
| ----- | ------------------------------------------- | ----------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Add text styles to the Core and the Library | `schemas/synnax`, `core/pkg/service/text`, `core/pkg/service/access`, `core/pkg/api/text`, `client`, `pluto/src/text`, `console/src/feature/text`, `docs/agents`, `site/docs`                   | -          |
| 2     | Use text styles in tables                   | `oracle`, `schemas/synnax`, `core/pkg/service/table`, `client`, `lyra/src/theme`, `pluto/src/text`, `pluto/src/table`, `pluto/src/vis`, `console/src/feature/table`, `docs/agents`, `site/docs` | 1          |
| 3     | Use text styles in schematics               | `schemas/synnax`, `core/pkg/service/schematic`, `client`, `pluto/src/schematic`, `console/src/feature/schematic`, `site/docs`                                                                   | 2          |
| 4     | Use text styles in line plots and logs      | `schemas/synnax`, `core/pkg/service/lineplot`, `core/pkg/service/log`, `client`, `pluto/src/lineplot`, `pluto/src/log`, `console/src/feature/lineplot`, `console/src/feature/log`, `site/docs`  | 2          |
