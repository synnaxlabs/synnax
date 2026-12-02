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
