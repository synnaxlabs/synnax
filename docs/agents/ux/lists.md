# Lists and record tables

## Lists with checkboxes

- Explorers and record lists use `Select.Item` with `checkable`. Only the checkbox, a
  Shift click, or a Cmd click selects. A plain click runs `onActivate`, or does nothing.
- The selection can be empty. The checkbox shows on hover and stays while selected.
- The checkbox sits 12 px from the item's left, top, and bottom edges and 6 px before
  the content (`margin-inline` in `lyra/src/select/Item.css`). The checkbox in a
  headings band sits the same way. Gaps of 9 and 12 px to the content were rejected.
- Hover tints the item faintly, and a press does not deepen the tint.
- A timeline lane is checkable too, and spaces its checkbox as a tree item does. Its
  label gives up the checkbox width, so the bars stay on the time axis.
- The first timeline lane sits 6 px below the time axis, as the first tree item sits
  below the top of its list. The axis lines and now go on through that room.

## Carets

- A caret that opens or closes a part in place sits left of the title, before the icon:
  folders, ranges, group headings, the boxes of a record page, and a line such as "Raw
  payload". The caret of a select stays at the right end, because it opens a menu.
- The Console and the Core management tool use one caret (`Caret.Disclosure`): bold, one
  size, gray l9. It points right while closed and down while open. The sites keep their
  own carets.

## Items and headings that open

- Ask what the user uses: the part that opens, or what is inside it.
- The part itself, such as an enumeration, a range, or a folder in a toolbar: an item of
  the list, with no fill and no border.
- What is inside, such as the colors of a palette or the ranges in Recent: a group
  heading, with a filled bar and no border.
- A folder is an item in the Channels toolbar, and a heading where a list is grouped by
  folder, as in the channel explorer.
- A box on a page, such as Child ranges, has a border.

## Tree items

- A tree item is one line. More facts go in a hover card beside the item
  (`Toolbar.Card`), which the arrow keys open too. Two-line items were rejected.

## Guide lines

- Items inside an item step in, with one line under the caret of each parent
  (`Tree.Rules`): folders, ranges, layers, and the folders on the Disk space page.
- The lines show only while the pointer is over the list, or while the keyboard focus
  moves in it.
- What is under a group heading does not step in and has no line. The bar already groups
  it.

## Create button under a list

- A button pinned under a list in a page, such as "Add channel", matches a one-line item
  of the list: 33 px, with 13 px text and the inset of the items
  (`Button.CreateListItem` at its default size). It keeps that height under taller
  items, such as messages. It is small under a list of small items, such as the folders
  of the symbol library, and at the foot of a dialog (`menus.md`).

## Group headings

- A list that groups its items, such as the palettes on the Colors page or the groups of
  the Ranges toolbar, heads each group with `Header.Group`: one full-width bar that
  opens and closes the group. The History list of the docs releases page is the one
  exception.
- The bar is l2 with the item radius. Its height is the Lyra size nearest the item
  height: `large` above a 40 px item. Hover and press fill the whole bar with a button's
  transition.
- On an l1 panel, such as the lists of the symbol editor, the bar is l3: two steps above
  the panel, as l2 is on an l0 page.
- The title is a plain string or a span at the button label weight. The count follows in
  tiny l9 text, then an optional badge.
- The caret starts the bar. In a list with checkboxes it sits over the checkboxes, an
  icon over the icons, and the title over the names.
- Actions, such as a "+" that creates an item in the group, sit at the end and do not
  open or close it. Rename edits the title in place.

## Record tables

- A task's channel list is a record table: one item per channel, built from
  `Task.Views.ListChannelItem`. The task supplies only its own fields.
- The Users page of Settings is a record table with checkable items, like the range
  explorer: the name, then a role select in place. A right click opens the menu of the
  selected users. A "You" badge follows the current user's name.
- The Labels page of the Library is a record table with checkable items, like the range
  explorer: a color swatch, then the name. Click the swatch to recolor. A right click
  opens the menu of the selected labels. You create a label from the page or from any
  label field.
- Secrets and certificates are two record tables in Settings, not a toolbar. A secret
  shows where its value comes from and a "Used by" count that opens what uses it. A
  certificate shows when it is valid.
- The lists of Settings and the Library share `Collection.Table`: search and a filled
  create button above, headings, checkable items, and a right-click menu. End each item
  with a "More" button (`Collection.MenuButton`), so the keyboard reaches that menu.
- Create in place when every field you set is a column, such as a label or a secret. The
  create item opens at the top with check and X buttons, and Enter and Esc. It stays
  open and empty after each create, and the new item fades in under it.
- A record whose next step is to fill in its children, such as an enumeration, starts
  with one blank child. The create item closes, and the record opens with that child
  focused.
- Use a modal when the item needs a field the list does not show, such as a user's
  password, or when the create returns a value to copy, such as an API key's token.
- A record table names its columns in a band above the items. Explorers have no
  headings.
- Declare the columns once with `List.Columns`. Each item lays out its own grid, so give
  each column a width that does not follow its content, such as `30rem` or `1fr`.
- A heading over a field lines up with the field's text, not its box.
- A write task names two channel columns, Command and State
  (`Task.Views.LIST_WRITE_CHANNEL_COLUMNS`). The enabled switch follows the state name.
- One line of text by "Add channel" shows the first error of a task's channel list. It
  names the channel by its port, register, or tag, gives the message, and counts the
  others apart ("port0/line2: Another channel uses port0/line2 (2 more errors)"). A
  channel with no name yet goes by its row ("Row 3: Tag is required"). When channels on
  two devices have the same name, the device leads it ("Module 2 port0/line2"). Warnings
  come after errors and have their own count ("1 more warning"). The line stays outside
  the scroll area, so it also names a channel that is out of view. No item moves. A list
  with a details form has the same line for the channel names. It leaves out the
  selected channel, because the details form shows the text of its errors. The details
  form shows the text of every other error. The line also shows why the Console could
  not read a channel of the list.
- A record table that does not fit its pane scrolls sideways, and the headings scroll
  with it. Fields never shrink to fit: a cut value can read as another value.
- An item of a record table can open a drawer under it for fields that need more room
  than a column, such as the scale of a Modbus input. The drawer is as wide as the
  visible part of the table, and it scrolls into view when it opens.
- A field whose glyph shows its value, such as the Modbus byte order, drops its name
  when the form is below its maximum width. Its menu still names each option.
- A task channel's icon shows its state, in place of the flow arrow in a record table:
  the arrow for a channel that exists, a green `Icon.New` for one that deploying will
  create, and an amber `Icon.None` for one that is missing, with its name in gray. The
  two state circles look the same size: the tinted `Icon.New` disc is drawn a little
  wider than the dashed ring, because a faint fill looks smaller. Each state but the
  first has a tooltip that says what deploying does, below the name at its left edge.
  The name never takes a state color.
- A channel that deploying will create shows its typed name, or else the name that the
  Core plans for it. "New channel" in gray is only for a channel whose name nobody knows
  yet, such as before the first answer of the Core. The form opens without that answer,
  and one answer names all lines at once, with no change of layout.
- A typed channel name that deploying will number, because another channel holds it,
  keeps its text. The field's help text gives the name that deploying uses: "Saves as
  pressure_2". A free typed name shows no help text.
- A channel that deploying skips, such as a disabled one, shows no `Icon.New`. In a
  list, its tooltip says that deploying skips it.
- A missing channel shows the name deploying will use, or "No channel" in gray when
  nobody knows it, and a rename edits that name. Its data type unlocks too, because
  deploying creates a new channel.
- A channel name input shows the same state icons at its start. An item in a folder tree
  shows them at its end, before its switch, so the pointers keep one left edge. Neither
  shows an icon or a tooltip for a skipped channel: the tree strikes through the item or
  its folder.
