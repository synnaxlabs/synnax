# Menus and selects

- Menus use 13 px text in 28 px items. This includes context menus, the filter menu, and
  its values.
- The filter menu, its submenus, and the pickers of a filter chip use the context menu
  surface: an l6 border, the large radius, 6 px padding, and the overlay shadow.
- Menus and non-modal dialogs share one fill, `--pluto-gray-l1-l2`. A select keeps its
  bordered search and its framed list. In a submenu, the list has no frame and sits on
  the menu surface.
- A context menu that is taller than the window takes the height of the window and
  scrolls.
- A submenu opens 100 ms after the pointer stops on its item, and at once on a click or
  ArrowRight. ArrowLeft and Esc close one level. While the pointer moves toward an open
  submenu, the items it crosses do not light or open.
- A submenu opens with its first item level with its parent item, and laps 4 px over the
  edge of the menu on either side. It fades in when it opens first, and it replaces
  another submenu with no animation.
- A menu goes at most one submenu deep, as the Apple HIG asks of context menus. A
  submenu in a submenu makes the pointer cross two edges without a slip. When a group of
  items needs its own submenu, put it in the menu, not in another submenu.
- The item whose submenu is open stays lit (l4). Only one item is lit at a time. A
  highlight follows the pointer with no fade.
- The search of a menu or a submenu looks like the search of a select: the l3 fill and
  an l7 hairline under it. It spans the top of the menu.
- Typing in an open context menu or the filter menu filters its items, as in Linear. The
  first printable key opens a search at the top, with the caret after that key. The
  search is a normal field: a click places the caret. Items whose text does not match
  hide, and so do dividers with no match on one side. With no match, one muted line says
  "No matches". While the search has the focus, the first match is lit, and Enter picks
  the lit item. The arrow keys move into the items, and a key typed on an item goes on
  in the search. Esc closes the search, then the menu. Every menu is at least 32rem (192
  px) wide, filtering or not, except the menu that asks which command to send, such as
  Close or Open: it is as wide as its text, so it covers less of the schematic. Keys
  typed into a field, such as the search of a picker, never reach the filter.
- The filter also searches in submenus. Each word must be in the item or in the names of
  its submenus, in any order, so "copy link" finds Copy › Link. A match shows its icon,
  the submenu name with a caret, then its label. A submenu whose name matches shows
  itself, not its items. A picker, such as Color, shows nothing. A select shows its
  matching options only when it opts in: Labels does, and Parent does not, because range
  names would fill the menu. A key typed in an open submenu, outside a field, closes the
  submenu and goes to the search.
- Every explorer filters through `View.Filter`: one menu item for each property, which
  opens its picker as a submenu. A chip opens the same picker below the chip.
- Values have 4 px corners. A picked value tints, with no checkbox, and picked values
  next to each other join into one highlight.
- A menu that shows and hides facts has an icon and a name on each item, and an eye at
  the right edge. A hidden fact is dim, with a slashed eye. Facts that read as one sit
  together, such as Device and Port, and a divider sets the rest apart. A click keeps
  the menu open. Rejected: the tint of a picked value, because facts that all show join
  into one blue block, and a strip of toggle buttons, for the same reason.
- A context menu acts on the item that the user clicked, with no headings. On a plot, a
  range name has the range actions, and a channel or a line has the channel actions.
  Rejected: a range group and a channel group under headings in one menu. Each heading
  style read as an item or as a disabled item.
- A divider separates groups of actions, never single items. Delete, Reload Console, and
  Log out are the exceptions: each one is a group of its own. Every Console context menu
  ends with Reload Console, except the schematic canvas menu, which ends with its mode
  items.
- A resource has one context menu on every surface that shows it. Ranges use the same
  menu in the toolbar, the explorer, the overview, the plot strip, and the plot legend.
  A surface can add items, and the action of a click on the resource comes first.
- A right click on a channel, a range, or a device in a select opens its full menu: on
  an option in the open list, and on a chosen one, in a read-only single select too. A
  select that shows only an icon has it in its list only. Shift+F10 opens it on the lit
  option. The menu of a device has no "Move to new folder", which needs a tree. Delete
  in it deletes the record, after a confirm. An item that acts closes the list too,
  except Rename. Esc closes only the menu, and the search keeps the focus. A window of
  time beside the ranges is not a range, so it has no menu. A select in a modal has no
  menu, because an item can open a tab behind the modal, and a picker inside a menu has
  none either.
- The search of a channel select also finds a channel by its device and port, and the
  option then shows the two in place of its folder (`shell.md`).
- Rename edits the name in place where the menu opens over it: in a list or a tree, on a
  page, and in a select, both in the field and on an option of the open list. The list
  stays open, and the search gets the focus back. Where no name can be edited, such as
  on a line of a plot, Rename opens the rename dialog of the search palette, with the
  name selected. The menu shows a key for Rename only in a tree.
- A context menu over a selected item acts on every selected item, those that a scroll
  or a search hides included, in the order of the list. Over any other item, it acts on
  that item only. `ContextMenu.useSelection` does this for a list that draws only the
  items near the screen.
- A menu never says "Move" alone: "Move to folder" names where the item goes. A pick
  there ends the task, so it closes the whole menu. A submenu that toggles values, such
  as Labels, stays open.
- The heading of a group in an explorer has its own menu: it opens the task or device,
  selects the items of the group, downloads the data of its channels, and expands or
  collapses every group. It never deletes, renames, or moves.
- An item for an integration, such as "Upload to Sift", shows only while the Core has
  that integration.
- A submenu of targets keeps a target that already has the change, with a check, and
  disables it. Add to plot does this for a plot that shows the range.
- A selection of two or more ranges has Compare under Add to plot. It opens a new plot
  in relative time with the ranges, named "Compare A and B".
- In a selection, an option that only some of the items have shows a minus mark. The
  first click adds it to all of them, and the next click removes it from all of them.
- The search of a picker that changes a record names the change, such as "Set
  parent...", not "Search ranges...", so a person knows what a pick does.
- A picker that links a record to another offers what the edited record can refer to:
  for a record of a project, the records of that project and the global ones; for a
  global record, global ones only. In the picker of a project record, a select that
  lists records by name ends a global one with the small gray word "Global". A field
  still names a stored pick from outside that scope. The editor gives the scope with
  `Project.DocumentProvider`, and the list reads it with `Project.useDocumentFilter`, or
  `Project.useDocumentWhere` for channels.
- A picker leaves out a choice that the Core would reject. The Parent picker leaves out
  the edited ranges and every range nested in them.
- A single select whose value can be empty has a "No <noun>" option with the none icon
  (`Icon.None`), such as "No parent". It is pinned under the list, below a divider, and
  it shows during a search. A click on the current value to clear it is not sufficient,
  because users do not find it.
- One divider, as wide as an option, separates the list of a select from the options and
  buttons pinned under it. `Select` draws it when its `footer` starts with an option or
  a button, so a caller never adds one. A text hint there has no divider.
- A select of things users make, such as labels or ranges, creates them in place. With
  an empty search, a pinned "Create <noun>" opens the create modal. While the user
  types, it adds the text, "Create <noun> "text"", which creates the item at once and
  picks it. An item that needs a choice from the user opens the create modal with the
  text as its name: a label asks for its color. An enumeration asks for its entries, so
  a mistake never strands an empty one. The Console never picks a color for the user.
  The option hides when the text matches a name in any case, and after a click until the
  text changes, so a second click makes no copy. It needs create permission. A filter
  never creates. A new parent range covers the ranges that move into it. Under the
  divider, the create option comes first, then "No <noun>". The "Replace with" select of
  the enumeration delete dialog only picks: a new enumeration has only a blank entry for
  the users to move to.
- A create button at the foot of a dialog, such as "Create project" in the project
  selector or "Create palette", is a small `Button.CreateListItem` with its own margin:
  1rem from the sides and the bottom of the dialog. Under a hairline, it keeps the same
  1rem above, so its fill has an even edge. It matches a small button: 24 px, with 12 px
  text. A dialog never restyles it.
- In a group, all items have an icon or none do.
- "Copy" puts data on the clipboard. "Duplicate" makes a new resource. A menu never
  calls a duplicate "Copy".
- Copy is one submenu when a resource has several forms to copy: a channel has Link,
  Name, Path, Python code, TypeScript code, and JSON.
- Copy as JSON in a resource tree copies the stored record of the resource. The
  schematic canvas keeps Copy properties for its own copy (`symbols.md`, "Schematic
  editing").
- An open select marks the current value and opens scrolled to it. The first arrow key
  moves on from the current value, as in a native dropdown.
- An open select lists its current values first when it sets `selectedFirst`, as
  `Select.Single` does, or when it pins them with `fixedItems`.
- A `selectedFirst` select shows no divider: the joined tint of several values marks
  where they end. Its order is set when it opens and holds while it stays open, so an
  item never moves under the pointer. A current value that loads after it opens joins
  the values listed first, until the user scrolls, moves the cursor, or searches. A
  search lists its matches in their own order. GitHub and GitLab do the same.
- Any other select keeps its order, as `Select.Simple` does. A filter menu keeps its own
  order.
- The placeholder of an empty `shadow` or `text` multiple select is a text button. A
  click on it opens the select beside it, as a click on a tag does. The placeholder and
  the add button take the select's size, medium by default, so they stand a step above
  the small tags. A list item passes small, so the item keeps one height.
- A tag or count that opens a select rests at l0, and fills l2 on hover and l3 on press.
  Its outline goes from l6 to l8.
- A click on a tag opens its select beside that tag. While the select is open, a change
  to the tags never moves it sideways. It keeps its first x until the window resizes. If
  the tag goes or folds into the count, the select stays where it is, in the window.
- A group of tags that runs short stacks its tags, then folds the last ones into a
  count: the dots of the first hidden tags, then "+N". With no tag shown, the count
  reads "N labels", then "+N" with its dots. Only a group too narrow for that shows
  nothing.
- Only a tag that shows a color dot shows as a dot in the count. Tags with other icons,
  such as channels, fold into a plain "+N".
- The list of hidden tags lines up their names. When one has a dot, a tag with no dot
  keeps the room of one.
- An outlined group, such as a select in a form, keeps its outline at every step.
- A field in a list item uses the `shadow` variant: no box at rest, a border on hover,
  and a box while open. Fields in forms and detail panes keep their box.
- A field that asks for a decision before a confirm keeps its box, even in a list item.
- A `shadow` select hides its caret at rest and shows it on hover, on focus, and while
  open. The caret keeps its space while hidden, so the value never moves. A select that
  shows only its icon has no caret.
- An option with a description shows the icon beside the name and the description under
  the name, through `Select.ItemDescription`. The dropdown is wide enough for each
  description on one line. Only a narrow window wraps it, and it is never cut.
- An option shows a short preview after its name as one line of small, muted text, such
  as the entries of an enumeration ("Open, Closed"). The preview fades at its end and
  never wraps, so the option keeps the item height of its list. It is never tags.
- A select with a few described options, such as the Arc performance level and the plot
  line sampling, has no search. A user reads the options instead.
- A role select shows each role's icon (`Access.Role.icon`) beside its name, in the
  dropdown and on the closed select. Its floating dropdown stops at 60rem
  (`--pluto-dialog-max-width`), so long descriptions wrap.
- A select that shows only its icon is a square button, never a wide box.
- A device select shows the selected device's status as a badge at the end of the
  trigger, before the caret (`Status.ConnectionBadge`). The badge says "Connected" or
  "Disconnected" from the status `connected` flag, in the color of the status variant.
  Its tooltip shows the message and the description. A success status with no
  description has no tooltip, because "Device connected" only repeats the badge. A word
  from the variant was rejected, because one variant covers both states. The Core gives
  a device that no Driver has reached the info status "Waiting for the Driver", so its
  badge is "Disconnected" in the info color. A gray "Unknown" badge has two cases. A
  device with no status shows it with no tooltip. While the Console cannot reach the
  Core, every device shows it, with a tooltip that gives the last status, such as
  `The Console cannot reach the Core. The last status was "Device connected".` The
  disabled variant alone never means unknown: a Driver also writes it, so it too turns
  to "Unknown" in an outage. A select of a connectionless integration, such as UDP,
  shows no badge and no status dot, because nothing checks whether the Driver reaches
  its devices.
- A certificate select shows the certificate's expiry as a badge in the same place,
  beside the caret. A long name fades before it.
