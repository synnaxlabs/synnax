# Tables

The control cells of a table are in `symbols.md`.

## View

- The column letters and row numbers show while a person edits the table. Outside edit
  mode they stay hidden until that person turns them on.
- A table sits in the center of its tab, and a person can move it to the top left. Both
  settings belong to one person's view, never to the table.
- The cells alone set the center, so they stay still when the letters and numbers show
  or hide. The table also holds its place while a drag changes the size of a row or
  column.
- A click on the empty space around the table clears the selection, as on a schematic.
- The buttons that add rows and columns are outlined.

## Sizes and selection

- A drag on the edge of one of several selected rows or columns resizes all of them in
  proportion, from their sizes at the start of the drag. Together they grow as far as
  the pointer moves, so ten columns do not grow ten times as fast as one.
- Escape cancels a drag that resizes or moves rows or columns. The table goes back to
  how it was, and the selection stays. It ends a drag over cells, and the cells that the
  drag selected stay selected.
- A column that fits its content has room for a wide number in the format of each
  readout, so a new value never needs a new width.
- Several cells use the tabs of the schematic, with **Arrange** first. A field shows
  **Mixed** when the stored values differ. Text that is **Auto** in every cell shows
  **Auto**, even where the fills give it different colors.
- A touch drag scrolls the table, and a mouse drag across cells selects them.
- A drag that selects, fills, or moves a row or column scrolls the table while the
  pointer waits at the edge of the view.

## Frozen rows and columns

- The first rows and columns can stay in view while the rest scrolls. They belong to the
  table, so each person who opens it sees them. The column letters and row numbers
  always stay in view.
- A person sets them from the menu of a row number or a column letter, **Freeze up to
  row 2**, or in the settings of the table. Each menu item names the row or column that
  it freezes up to.
- A row that moves in among the frozen ones joins them, and one that moves out leaves
  them. A new row among them is frozen too.
- **A 2 px gray line marks the edge, only while cells are hidden under it.** A gridline
  there reads as any other line, so nothing would tell that rows are out of view. A line
  that a person set stays as it is.
- In a tab too small to scroll beside them, the whole table scrolls.

## Keys

These keys work while a person edits the table.

- The arrow keys move the selection, and Shift extends it. With Cmd, or Ctrl on Windows,
  they go to the edge of the table. The cell that a key selects scrolls into view.
- Enter or F2 edits the text of the selected cell. In the text, Enter commits and goes
  down, Shift+Enter goes up, Tab goes right, and Escape brings the old text back.
- Escape clears the selection, as on a schematic.
- When the selected cells are gone, after a delete, an undo, or an edit by another
  person, nothing is selected, as on a schematic. The next arrow key selects the cell
  now at their place, so the keys go on from there.

## Why data is lost

A table gives the reason, the count, and the list of a schematic. "Why data is lost" in
`symbols.md` has the rules that they share.

- A stale cell shows the clock in its top left corner, and a cell with no sample shows
  its dashes. The hover panel of either starts with the reason. Rejected: a "?" badge in
  a cell, because the dashes already say that there is no data.
- A cell whose channel was deleted says "Deleted channel", the words of the list, in
  place of its reading or its control. At the default size of a cell it takes two lines,
  so both words are whole. A row with room for one line says "Deleted". It has no clock
  and no bar. The control icon shows only while the command channel lives and someone
  has control of it.
- The clock never covers a reading. It moves to the top right corner in a cell whose
  reading starts at the left. Beside a sparkline, it moves only for a number at the top.
- The clock is 12 px, as everywhere else, in a 14 px box. A box of 18 px touches the
  minus sign of "-183.0 °C" in a column of 110 px.
- The count covers the whole table, so a cell out of view streams its channel too.
- The count always shows where it covers no cell. Where it covers one, it shows and
  hides with the toolbar, and it stays while its list is open. Rejected: a count that
  always covers a cell, because a person could never read that value.
- A line of the list fades every other reading and control. The labels and the fills
  stay, so a person still reads which value is lost.
- While a person edits, the clocks stay, and there is no count and no reason.
- A setpoint that is too narrow for its state does not show the state, so it reports no
  problem with it. Neither does a select with no bar.
- A button whose state channel was deleted shows an X in the corner of the clock,
  because it still works and so has no "Deleted channel" text.

## Cell types and the menu

Tables and schematics share these mechanics, so what a person learns on one works on the
other.

- The **Cells** tab sits beside **Properties**, as **Symbols** does. It shows a picture
  of each type, with no line of help text.
- A type lands on the cell under the pointer, or on the whole selection when that cell
  is a part of it. The drop selects the cells and opens their **Properties**.
- A click changes the selected cells, with the chip and the highlight of a symbol
  change.
- A change asks first only when a cell loses content, and it names the content.
- The right-click menu has the order of the schematic's menu and acts on every selected
  cell.
- **Paste properties** never changes text, a channel, units, or an enumeration. A pasted
  redline converts to the unit of the cell, so 800 psi pastes as 55.158 on a cell in
  bar.

## Channels dropped on a table

- A drop fills one cell for each channel, down from the cell under the pointer. On a
  selected block it starts at the first cell, and goes to the right when the block is
  one row. Beside or below the table it adds rows at the end, except that a table with
  no content is filled from its first row.
- A command and its state make one control, by the rule in `symbols.md`: a switch for
  uint8, else a setpoint. Every other channel makes a readout.
- In a row with no content, the first column takes the name.
- A cell of a type that the channel fits keeps its type and look, and takes the channel
  with no question. A drop asks first only when a cell loses other content.
- A new row takes the look of the last one, and its channel makes the type of the cell.
  It leaves out units, redline, and enumeration. They describe another channel, so a
  copy could show a wrong unit.
- The table draws each result, new rows included, before the release.

## Copy and paste with a spreadsheet

- A copy gives other programs what each cell shows: its text, its value, the name of its
  state, or the label of its button. In a table, a paste of it still brings the whole
  cell.
- Other programs give a table plain text. A table never reads their formats, so a paste
  keeps the look that a person gave the cells.
- A text cell takes the text. A readout or a control takes the channel that the text
  names, and one with no content becomes a text cell when the text names none.
- **A paste never guesses a channel.** A cell with a channel keeps it when the text
  names no channel, or several, and a warning lists the names.
- A list of one column in which each line names one channel can mean two things, so the
  table asks: **Channels** or **Text**. One name alone goes in as text.
- A list that goes in as channels goes down from the selected cell, as a drop does. Each
  line keeps its own row, so a command and its state make two readouts, not one control.
  An empty line leaves its row alone.
- A paste of text fills up to 5,000 cells.

## The fill handle

- A selected block has a handle at its lower right corner while a person edits the
  table. A drag repeats the block one way, the way the pointer is further from it, and
  adds rows or columns past the end.
- Names and texts continue with the step between the selected cells, and a lone one
  counts up. A lone plain number repeats, as in a spreadsheet.
- **It never guesses a channel.** A cell takes a channel only when exactly one with the
  same kind of values has a name that fits. A cell with none, or with several, stays
  empty: the preview shows it in the warning color, and a warning lists the names.
- The preview shows each cell before the release, and Escape cancels the drag.
- A fill replaces content with no question, as in a spreadsheet: the person sees each
  cell that it covers, and one undo brings the content back.
- An outer line of the table stays at the edge and does not repeat.

## Merged cells

- **Merge cells** and **Unmerge cells** are in the right-click menu and in the size
  settings of the panel. They have no key.
- A merge keeps the first content of the block, and asks first only when more than one
  cell has content. The rule is the one of a type change.
- A merged cell never locks its rows and columns. A person can add, delete, and move
  them under a title. A move that would cut a merged cell lands at the nearest place
  that cuts none, and the drag shows it there. When columns with a gap between them
  leave no such place, the move lands where it was asked to.
- The lines round a merged cell belong to it. They stay round it when a column or a row
  in it moves, goes, or comes, and the drag shows them there. A cell that moves out
  takes none of them, and shows again only a line that the merged cell hid. A side with
  no line stays open. A side with more than one line keeps each one in its row or
  column.
- Content is never hidden. When a covered cell gets content, the cells show on their own
  again.
- A merged cell is one stop for the arrows, Tab, and Enter. It is one cell in a count, a
  type change, and a paste. Delete clears it and never removes its row.
- A paste of one cell keeps a merged cell. A paste of a block brings its own merged
  cells, and splits the ones that it covers in part.
- Across the frozen edge it gets shorter while the table scrolls, and its content stays
  in the middle of what shows.

## Fills and lines

A table works like a spreadsheet made for instruments. A person can style every cell,
and there is no fixed set of looks.

- Each cell holds its own fill and four optional lines. The table holds its gridlines
  setting (always, while editing, or never) and its last frozen row and column.
- An edge shows one line. A drawn line beats no line, then the thicker line wins, then
  the line of the cell above or to the left.
- An edge with no line shows the gridline, except beside a filled cell. **None** hides
  the gridline too.
- A line is drawn over the edge, so it never moves the content of a cell.
- A fill, lines, and an alignment stay when the type of a cell changes or its content is
  deleted, and they move with their row or column. A new row or column copies them from
  the one beside it, but not the line between the two. At an edge of the table it takes
  the outer line. The line after the only row or column stays, as that one is the
  header.
- Text set to **Auto** takes the color of its text style. With none in the style either,
  it turns light or dark to suit the fill behind it, as on a schematic readout. A picked
  color never changes, except a number that would not be readable.
- The format controls sit in the component toolbar, as on a schematic. With no cell
  selected, it shows the settings of the table.
- A selection shows as one outline round the cells with a light tint over them.

## Text

- A text starts on the Label text style and a readout on Readout. A change of type moves
  a cell on the style that its old type starts with to the one of the new type. Any
  other style or size stays.
- Bold (Ctrl+B) sets the weight of a cell alone, so it takes the cell off its style. The
  size and the color stay as they were.
- A setpoint has a size step, not a text style. With several cells selected, it has its
  own Setpoint section.

## Alignment

- A text or a readout shows its content at one of nine places: left, center, or right,
  and top, middle, or bottom. A control fills its cell, so it has no alignment.
- With none set, the content is in the center. A number beside its sparkline is at the
  left.
- **Cells of a column line up at the right, and cells of a row are level.** Text,
  numbers, units, and names end 9 px from the right side, and their middles are at one
  height. So a heading stays over its numbers.
- A number at the left leaves room for its minus sign, so its first digit stays in place
  for any sign.
- A row keeps its stored height, whatever its cells hold. Text that does not fit is cut
  as other text is: one line fades at its end, more lines end with "…", and a tooltip
  gives all of it.
- The panel sets both directions with one control. The **Align** menu has only **Left**,
  **Center**, and **Right**, the ones that a column of numbers needs.
- A change in one direction keeps the place of each cell in the other one.
