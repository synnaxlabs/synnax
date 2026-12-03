# Symbols

## Symbol motion

- The symbol editor groups the motion kinds. "Follow a value" holds Fill, Rotation, and
  Position. "Loop" holds Spin and Flow. Blink has its own control.
- The editor shows the `level` motion as Fill. The stored name stays `level`.
- Until number states arrive, the picker offers only None, Spin, and Flow. Keep the
  groups ready for the other kinds.

## Symbol editor

- The left panel has two tabs that split its width, each an icon and a name: Drawing
  (`Icon.Shape.Path`) holds Parts and Handles, and Data (`Icon.Variable`) holds States
  and Commands. The state strip and the zoom controls sit over the canvas, and the
  inspector is at the right.
- Each pane header is one line: the name, then its actions.
- A click on a shape selects it as its part holds it, and the inspector shows that part.
  Shift, Cmd, or Ctrl adds or removes a shape. A double click selects the shape itself.
  A Shift+drag or a middle-button drag pans. A right click opens the menu of the
  selection's actions, and Cmd+G makes a part of the selected shapes.
- A click never edits the drawing. Every shape gets its id when the drawing loads or
  imports.
- The parts tree takes several parts and shapes at once. A drag moves them into a part,
  and Cmd+C copies their names.
- A selection that no one part holds, such as shapes of two parts, shows only its
  actions in the inspector.
- The strip picks All states or one value of a state. The Look section keeps the title
  "Look". With a value picked, a badge at the end of the title line shows the value's
  color dot and name.
- Never put a value name in a sentence, such as "Look while Base". Value names are
  labels, and most do not read as words.
- A value shows its enumeration color as a dot before its name, in the strip, the badge,
  and the "Changes in" buttons. A value with no color shows no dot.

## Schematic editing

- The canvas menu shows the items for its target: one symbol, several symbols, a group,
  one line, several lines, or the empty canvas. A selection of symbols and lines gets
  the menu of several symbols, and Arrange moves only its symbols. Paste shows on every
  target. Undo and Redo show grayed when there is nothing to undo or redo. Other items
  hide when they do not apply.
- A right click outside the selection selects the item and its group. A right click in
  the selection keeps it, and one on the empty canvas clears it. The target stays the
  same while the menu is open.
- The Console builds the menu from the parts in `Schematic.Menu` and its own parts:
  Arrange, Open line plot, and the mode items. Each part shows only for its targets and
  in its mode. A new item is a new part, never a slot.
- One symbol that reads a numeric channel has Open line plot first, in edit and view
  mode. The plot shows the numeric channels that the symbol reads, not the channels it
  sends commands to.
- Arrange › has Align › for two or more items that can move, Space evenly › for three or
  more, then Rotate right and Rotate left. Rotate turns the selection around its center
  when two or more items can move. Otherwise it turns each item in place.
- Select connected and Select same kind (⌥⌘A) are on the symbol and line menus, never on
  a group or the canvas. The first click of Select connected adds the line through its
  junctions, and the next click adds the system: each pipe and symbol joined to it.
  Select same kind adds each symbol that draws the same symbol and each pipe of the same
  variant. Neither adds a group box.
- The editing keys act only in edit mode. R, ⇧R, the ⌥ keys, ⌥⌘A, and the menu keys act
  only while the canvas has the focus, so R opens the Ranges toolbar everywhere else.
  ⌘A, Esc, ⌘G, ⇧⌘G, ⌘Z, and ⇧⌘Z act anywhere in the focused tab.
- Keys: R and ⇧R rotate. ⌥A, ⌥H, and ⌥D align left, center, and right. ⌥W, ⌥V, and ⌥S
  align top, middle, and bottom. ⌥⇧H and ⌥⇧V space evenly. ⇧⌘G ungroups. ⇧F10 and the
  Menu key open the menu at the selection, or at the center of the canvas when nothing
  is selected. They also open the menu in view mode.
- A drag on a line slides the part under the pointer and selects the line on release. A
  click only selects. ⌥-drag on a line draws a branch, as ⌥-drag on a symbol pulls a
  copy.
- The press zone of a line is 18 screen px wide, the size of the tee grip, so near a
  junction the grip takes the press.
- A junction shows only its tee grip: a ring on hover, a filled dot when selected. A
  drag on the tee moves the junction, and every arm stays square. Hover on a tee tints
  the lines that follow it, in the hover blue of a line.
- A selected line's end grip sits 16 px back from a tee, so the tee grip shows beside
  it. A drag on the end grip pulls the end off the tee.
- A pulled end starts from the corners the line shows. A pulled end let go on empty
  canvas goes back. A new line let go there places a corner, and the pen goes on.
- A connection point holds one line. A line dropped on a connection point in use joins
  that point's line through a new tee 24 px out, one major grid step.
- A line being drawn never moves other lines and never decides where a tee sits.
- While a person draws or pulls a line, every tee shows as a ring, a filled dot marks
  where a tee forms, and a tee that goes away on release hides.
