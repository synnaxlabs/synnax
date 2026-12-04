# Interaction details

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
  type and index. A range shows its color, start, and length, or "Planned" when it has
  no start. Other tree resources show their type name.
- **Colors** fill the tile: a swatch, a palette color, or a range with a color.
- **Many objects** show the grabbed object's preview with two plates behind it and a
  count.
- **Schematic symbols and Arc stages** drag as the drawing alone, at canvas size, with
  the top-left corner on the pointer, where the drop places the node.
- **Tabs and panel tabs** drag as `Haul.Copy` of the tab at rest: its icon stays, its
  close button goes, and the copy holds the grab point.
- **The source dims** to 40% opacity until the drag ends. A selection dims every
  selected item.

Each source passes its own preview to `startDrag`, which requires one. There is no
preview map. Each object type has one preview component in its own module, such as
`Channel.HaulPreview`. A generic part (a select trigger, the tree) gets its preview from
its domain wrapper, through `renderHaulPreview` or the tree item's `haulPreview`. A
preview renders above every provider, so it takes plain values, not hooks.
