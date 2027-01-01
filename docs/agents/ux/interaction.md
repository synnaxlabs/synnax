# Interaction details

## Responses, focus, and keys

- Respond to every input in less than 100 ms. Show a spinner only after 150 to 300 ms,
  and keep it for at least 300 ms. A plot draws its axes at once and streams data in.
- Every command that a key runs also has a button or a menu item.
- A key for the whole window takes a modifier. The toolbars take Alt (Option on macOS)
  and a letter: C channels, R ranges, T tasks, W visualizations, D devices, A Arcs, S
  statuses, and B the component toolbar. A plain letter acts only on the view that has
  the focus, such as H to hold a plot or R to rotate a symbol. On the canvas of a
  schematic in edit mode, the align keys (Alt+A, H, D, W, V, and S) win. Rejected: plain
  letters for toolbars, Alt with a digit, and no keys.
- While a dialog, a menu, or a dropdown is open, a key with no modifier but Shift never
  acts on the page behind it.
- Cmd+C on selected tree items copies their names, one per line. The HTML form makes
  each name a link when a link opens its type, so a paste into chat or email opens the
  resource. The tree menu has the same Copy item. A text selection, such as a name in a
  rename, copies as text.
- Hover can show rare actions, never the current state. A control that shows on hover
  keeps its space, so the layout does not move. A hover card can add detail to a state
  the item already shows, such as where an open visualization is open.
- Focus never gets lost. After an add, focus goes to the new item. When a dialog closes,
  focus goes back to where it was.
- In a field that commits on blur, Enter or a blur commits the typed text. Esc discards
  it and puts back the stored value.
- Dialogs, drawers, and dropdown lists set `overscroll-behavior: contain`.
- An area that scrolls up and down always keeps the space of its scroll bar, taken from
  its right padding, so its content does not move when the bar shows. It sets
  `overflow-y: var(--pluto-scrollbar-overflow)` and subtracts `--pluto-scrollbar-width`
  from the padding. The Console and the manager set both tokens, and in Lyra and Pluto
  each read has a fallback, `auto` and `0px`, for the sites. An area with no right
  padding, such as a table, a log, or code, keeps `overflow-y: auto`, and so does a
  context menu. Rejected: `scrollbar-gutter` outside Firefox, because it moves the
  content in WebKit.
- An empty state has one primary action, named as a verb and a noun ("Create channel").
- An open that lands on the tab already in focus changes nothing, so the tab and the
  frame of its split flash once: a primary fill and line on the tab, and a 1 px primary
  line at 40% on the frame. A click that changes the page, such as one that brings a tab
  to the front, never flashes, and neither does the second click of a double click.
  Rejected: the tab alone, the frame alone, and a glow on the frame.
- A mark holds the look of that flash, with no fade, while the user points at the
  resource of a tab in another part of the window. It never scrolls a tab into view.

## Text selection

- Selection is off by default. The Console's `body` turns it off. Selection inherits, so
  a component turns it back on with `-webkit-user-select: text` and `user-select: text`,
  never with `!important`. WebKit reads only the prefixed form.
- Text that people paste somewhere else is selectable: dialog messages, error text,
  read-only values (IDs, keys, addresses, thumbprints, versions), code, and logs. A
  toast is not, because its copy button copies the whole status.
- Controls are not selectable: buttons, tabs, menu items, tree and list items, field
  labels, and toolbar titles. A record list copies through its context menu.
- Plots, schematics, tables, and the log keep their own selection, and Cmd+C copies it.
- A copy button shows a check while it stays in view. A menu item that copies shows a
  toast, because the menu closes.

## Drag previews

A drag shows the smallest true form of the object, with the facts that matter. It is
never so small that it is hard to read.

- **Objects** use `Haul.Preview`: a tile, the name, then one line of facts. The frame
  stays the same, and each type fills the tile and the facts. A channel shows its data
  type, and its kind when it is calculated or virtual. A range shows its color, start,
  and length, or "Planned" when it has no start. Other tree resources show their type
  name.
- **Colors** fill the tile: a swatch, a palette color, or a range with a color.
- **Many objects** show the grabbed object's preview with two plates behind it and a
  count.
- **Schematic symbols** drag as the drawing alone, at canvas size, with the top-left
  corner on the pointer, where the drop places the node.
- **Tabs and panel tabs** drag as `Haul.Copy` of the tab at rest: its icon stays, its
  close button goes, and the copy holds the grab point.
- **The source dims** to 40% opacity until the drag ends. A selection dims every
  selected item.

Each source passes its own preview to `startDrag`, which requires one. There is no
preview map. Each object type has one preview component in its own module, such as
`Channel.HaulPreview`. A generic part (a select trigger, the tree) gets its preview from
its domain wrapper, through `renderHaulPreview` or the tree item's `haulPreview`. A
preview renders above every provider, so it takes plain values, not hooks.
