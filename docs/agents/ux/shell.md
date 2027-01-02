# Top bar and toolbars

## Top bar

- The right end of the top bar holds what applies to the whole Console. It ends with
  docs ("?"), the Library, the Settings gear, then the Core badge, the order Jira and
  Confluence use. Synnax Desktop shows "Reconnecting" there in place of the badge, and
  only while the Core is down.
- A red "Not saving" text with a warning icon comes first at that end while the disk of
  the Core is full. It shows in every window, on hover it says what to do, and nothing
  hides it. A toast alone can be missed, and lost data cannot be recovered.
- The Core badge is a pack of two standard outlined buttons: the avatar of the logged-in
  user, then the connection status icon. Neither shows text, and each opens its own
  menu. The avatar sits inset in its button.
- The account menu holds who is logged in, their settings, and Log out. The Core menu
  holds the state, address, version, and license of the Core, its settings, Edit
  connection, and Disconnect. The copy button of the address shows on hover or focus.
- The left bar holds toolbars only. Settings and the Library are tabs, not toolbars, so
  their buttons never go in the left bar.
- The Library holds what users make to use again: labels, colors, text styles,
  enumerations, scales, and ICDs. Settings holds who gets in and with what: preferences,
  users, secrets, certificates, and the license.
- A pre-workspace surface, such as login or the project splash, has one island in the
  look of the top bar: the theme toggle, the Settings gear on the project splash, then
  the Core badge at the far right. Before a login, the badge is only the status icon,
  with the name and address of the Core on hover.
- The login card shows the name and address of the Core under the logo. The Core list,
  the login form, and the projects share one card height, so the card does not move
  between them. The login card grows only for login providers or an invite code.
- Picking a Core always shows the login form. A logout keeps no login details.
- Settings opened on the project splash puts its "Projects" back button at the top of
  its section list, above the collapse button, never in the islands.

## Tab widths

- Panel tabs and component tabs have different rules. A panel tab is a filled box in the
  one strip of the window, so equal widths look tidy. A component tab has no box until
  it is selected, and each pane has its own strip, so equal widths leave gaps beside
  short names and cut long ones.
- Each panel tab is 180 px wide, whatever its name. The tabs of a full strip shrink
  together to 120 px, then the strip scrolls. At 120 px, a tab still shows its icon and
  the start of its name.
- A dashed border marks the tab of a draft panel at every width, selected or not, and
  keeps the panel's own icon. The dashes are about as quiet as the borders of the other
  tabs: the same gray while the tab is selected, and one step up, gray step 6, while it
  is not. They are 1 px thick, because a dash gets shorter as its border gets thinner,
  so a quiet gray is hard to see in the 0.5 px border of a sharp screen. Rejected:
  stronger dashes, because they stand out more than the selected tab; and stripes or
  dots behind the name.
- The "Draft" badge shows beside the name and says what the dashes mean. When a full
  strip makes the tab narrower than about 146 px, the badge goes and the name takes its
  room. A screen reader always gets "Draft" after the name.
- The tooltip of a draft tab shows only what the tab hides. While the badge is hidden,
  it shows "Draft", with the full name above it when the name is cut. While the badge
  shows, it shows a cut name only, as on every other tab.
- Rejected marks for a draft: a badge that stays, because at 120 px it cuts a name as
  short as "Settings"; a tooltip alone, because nobody sees it at a glance; a pencil in
  the place of the icon, because it hides the icon a person picked; an italic name,
  because it is easy to miss; and a dot or a pencil after the name, because it cuts long
  names, and a dot means a status.
- Each component tab fits its name, from 100 to 200 px. A full strip cuts the longest
  names first, down to 100 px, then the strip scrolls. Rejected: one width for every
  component tab, and tabs that all shrink in proportion, which cuts short names too.
- A click changes no width: not of a tab, and not of a name. The start of a rename
  changes none either. So the selected tab has the limits and the text weight of the
  others, and the close button lies over the icon. Rejected: a wider floor or a bolder
  name for the selected tab.

## Window controls

- On Windows, the Console draws its own minimize, maximize, and close buttons with the
  10 px, 1 px stroke glyphs of Windows 11. The glyphs are gray step 10, and they dim to
  the disabled text color while the window does not have focus.
- Each button is 36 px wide and clicks over the full height of the top bar. Its hover is
  a 28 px pill with the tiny radius, like the other text buttons in the bar. On hover,
  close turns `--pluto-error-m1` with a white glyph, the Windows close red.
- The click areas reach the window's top edge, and the close button's reaches the
  corner, so a throw to the corner closes the window. In an island before a workspace,
  the click areas reach past the island to the edges.
- Rejected: full-height backplates as Windows 11 draws them. At 46 px they take too much
  space, at 36 px they are taller than wide, and short ones that hang from the top edge
  move the glyphs off the bar's center line.
- A window with nothing of its own in the top bar, such as the one of the Core
  management tool, keeps the title bar of Windows, in the color of its background. A
  panel with no title bar lets Windows draw its border and corners. A page that rounds
  its own corners shows the white of the window behind them.

## Toolbar search

- A search action in a resource toolbar header turns the title into a field. The search
  glyph sits where the title icon was, and the term starts at the title text.
- While the field is open, the header holds a toggle that shows the results in their
  folders, and a close button. Esc or the close button ends the search, and the tree
  comes back as it was.
- In the flat layout, each match shows the name of its folder at gray step 8. The part
  of each word that the term matches takes the primary color: its start for a prefix,
  and the whole word for a match within one edit.
- At most 100 matches show. A closing line says when more exist.

## Ranges toolbar

- The toolbar is one list in three groups: Running, Favorites, and Recent. Never call
  the middle group "Pinned". Each heading has an icon: the in-progress stage icon in
  amber, a filled star in goldenrod, and the completed stage icon in blue.
- The heading caret sits over the item carets, the icon over the color marks, and the
  title over the names. Collapsed headings are 3 px apart, and the first is 6 px below
  the header. A collapsed group stays collapsed across sessions.
- A line is the caret, the color mark, the name, the muted parent, the time, then Stop
  or the star. The time is the elapsed time in Running, the start in Favorites, and
  "ago" in Recent. The caret's hover box never touches the color mark.
- Running nests each range under its running parent. Favorites keeps star order; with
  none, it shows "Star a range to add it here". Recent sorts by end, newest first. A
  finished child of a running range shows in Recent with its muted parent, and nests
  under the parent when the parent ends.
- Only the star and the Favorite menu item add a favorite. Plot, create, search, and
  links never add one. The plot's Ranges picker searches every range, newest first, so
  no range needs a star to be plotted. A range that has not started shows in the toolbar
  only as a favorite.
- The Favorites heading holds a Clear button while a favorite shows. A click removes
  every favorite at once, with no confirmation. The ranges stay on the Core.
- The header holds the explorer, then + (the create form set to the last hour), then
  Start. + and Start are outlined `Toolbar.CreateAction` buttons. The toolbar has no
  active range, and new plots open on Rolling 30s.
- Next shows beside Stop on a running range with a parent. It stops the range, and each
  running range below it, at the click time, and opens a draft below the range. Enter
  starts the new range at that same time; Escape cancels both. Start child shows on
  hover on each running range, opens a draft as the last child, and stops nothing.
- A draft suggests a name from the order of the children of the parent's previous
  sibling, or else adds one to a trailing number. It suggests the color of the matched
  range, and its swatch changes the color.
- The hover card (0.7 s, to the right) shows the name, color, stage, path, start, end,
  duration, a strip of the children in time, the first 6 children, and the labels. It
  has no buttons.
- The menu is the explorer's menu. In the toolbar, Start child and Next work in place. A
  line drags onto a line plot's Ranges field.
- At 46rem the parents hide, and Start child and Next move to a hover cover over the
  time. At 38rem finished times hide. At 34rem live times and the explorer button hide.
  A line without Next keeps its slot, so the times line up.

## Visualizations toolbar

- The toolbar lists the open project only, never every project. It holds the project's
  folders, then its visualizations in no folder. No panel is an item of it: the panel
  strip lists them.
- A gray panel icon at the right end of a visualization shows that a panel the user sees
  holds it. A hover, or the arrow keys, opens its card on the range card's frame: the
  type icon, the name, and the first holding panel in the strip's order with " +N", or
  "Not open". Under the divider are the facts of the search palette, without the
  project. While the pointer or the arrow keys rest on the item, each tab that holds the
  visualization is marked, and so is the pill of each other panel that holds it.
  Rejected: pictures, one-word labels, channel lists on the item, two-line items, "Go
  to" items, and a tree selection that follows the focused tab.
- Its "+" opens a picker of visualizations only, "Create visualization".
- A drop on empty space moves the visualizations out of their folders, to the top of the
  project. "Move to project" in a visualization's menu moves it to another project.
- Projects are created, switched, renamed, and deleted in the project selector, not in
  this toolbar.
- "By kind" sections (schematics, plots, logs) were rejected: the user's folders order
  the list.

## Component toolbar

- The component toolbar at the bottom keeps the height that the user set, also when it
  has nothing to show, such as "No properties to configure" on Settings. Rejected: a
  toolbar that shrinks to its header.

## Channels toolbar

- The open project's channel folders and channels fill the toolbar, with no heading. One
  section, "Global", is docked at the bottom and holds the channels in no project. No
  other project's channels show.
- "Global" starts closed. The Console remembers whether it is open. Open, it takes 40%
  of the toolbar's height, and each part scrolls on its own. No divider goes above it.
- A drag of a top-level channel or folder from one part to the other moves it between
  the project and Global. A closed "Global" opens after the drag rests on it for 0.5 s.
- The menu has the same moves: "Move to Global", and "Move to <project>" for the open
  project. The items show only when each selected item sits at the top level, or in a
  selected folder that takes it along.
- A move goes through the change dialog (`confirms.md`). One that breaks a link does not
  happen, and the dialog says "A global record can use only global records." or "A
  project cannot use another project's records."
- The header has one "+", which opens the Create channel dialog for every kind of
  channel (`forms.md`). The explorer and the menu of a folder have the same one action.
- A channel or folder that a user creates with no folder picked goes at the top of the
  open project. One created in a folder goes in the folder's tier. A new channel of a
  task goes in the folder that its name gives, and with none it is global.
- The search covers the open project and Global. While it is open, the results fill the
  toolbar and the section hides.
- One tree with a project folder and a Global folder at its top was rejected.
- The end of a channel's line says where the channel comes from, then its newest value:
  "DAQ left AIN2 2.15". All of it is gray, so the names stand out. The device and the
  port read as one place: one space between them, one tooltip, and the device a step
  dimmer. Two columns of them were rejected.
- A device with a problem colors its own name. A folder shows how many channels are in
  it, those of its folders included, and a status dot while a device that feeds one of
  them has a problem.
- The name of a channel never gives up room. A long device name fades, or hides when too
  little of it would show. A narrow toolbar drops the same fact on every line: the
  device, then the value, then the port.
- An eye in the header opens a menu that shows and hides the device, the port, and the
  value (`menus.md`). The choice belongs to the person, on every Core.
- A search hit shows its folder in place of the device and the port. A hit that the
  search found by its device and its port shows those two in place of its folder, with
  the matched words marked. So do the search palette and every channel select. In the
  Devices toolbar, the search also finds the channels that tasks use, each once per
  device, with its port and its device.
- A double click adds the channel to the plot or log in focus, when it fits there and
  the user can edit it. With anything else in focus, it opens the page of the channel. A
  double click never changes a schematic or a table, because the user must choose the
  symbol or the cell: they drag the channel there. The Devices toolbar does the same.
- Rejected: a double click that always makes a new plot, since a look at five channels
  left five plots in the project.

## Search palette

- A result is one short line: its icon, its name, and only the facts that tell results
  of its type apart, such as the start and the duration of a range. Each type sets its
  own line.
- When the search matches a result's description and not its name, the line shows the
  description right after the name, from a few words before the first match, with the
  matched words marked. It is small, muted text on one line, as an option preview in
  `menus.md`, and fades before the facts, which keep their place at the trailing edge.
  The pane shows the description first among the facts, with the line breaks its author
  typed, up to three lines.
- A channel can also be found by a device and a port together, such as "daq left ain2".
  A port matches only as typed or by its start, since a port one digit off is another
  sensor. Ports that match as well come in port order. A device name alone does not list
  its channels: the Devices toolbar does that.
- When room runs out, the name of the device fades before the port.
- A command MAY have up to three other words that find it, such as "preferences" for
  "Open settings". A person chooses them one command at a time, from what people type,
  and never by a rule that gives each verb its synonyms. A match on the name comes
  first, then a match on another word, then a guess, such as a typo or only a part of
  the term. The list never shows another word, so it MAY be one that `words.md` keeps
  out of the UI, such as "rack" for "Create Driver". Rejected: the matched word after
  the name, since it reads as a part of the command.
- The pane beside the list shows the highlighted result: its name and type, the facts
  that describe it, then its actions at the foot.
- The pane of a record with a handle shows its path under the name, as its page does
  (`explorers.md`, "Record headers").
- A channel that goes to a plot shows its reading first, edge to edge under the path:
  the newest value at the top left, "Live" or the age of the last sample at the top
  right, and a filled plot of the last 2 min of data that starts at the pane's edge.
  Hairlines name the highest and the lowest value at the right, and "2 min ago" and
  "Now" stand under the ends of the line. A stopped channel shows clock times there. A
  divider closes the reading.
- The reading takes 44% of the pane between the name and the actions, at least 156 px,
  and never depends on what the channel holds, so a long calculation cannot shrink it.
  Its room is held from the start, and it loads once the result has been highlighted for
  150 ms. No other type shows live data.
- The facts of a channel follow in one order: its description, its calculation, its
  folder, then what writes it and what reads it, one per line with its icon. Up to five
  show by name. A longer list shows four and "and 3 more". A fact that is empty takes no
  room.
- Enter does what a click does. Cmd+Enter opens the result in a new place: beside the
  focused tab, or for a channel, in a new plot, log, or video view. Alt+Enter is the
  most used other action of the type, and a type can have none. Cmd+E renames the
  result. Cmd+K opens the menu of the result with these actions first. A right-click
  opens the same menu.
- Start and Stop of a task or an Arc have no key. They are only in the menu, because a
  wrong key stops a capture or moves hardware.
- A channel goes to a log when a plot cannot show it: a timestamp channel, a virtual
  channel with no expression, or a string, JSON, bytes, or UUID channel. Other channels
  go to a plot. Enter adds any channel except video to a focused log: "Add to log". Else
  Enter adds a plot channel to a focused plot: "Add to plot". Both need a user who can
  edit the plot or log. Else Enter opens the page of the channel: "Open". Cmd+Enter
  always makes a new view: "Create plot", "Create log", or "Create video". A channel of
  another project always opens in its own project.
- The palette is 81.5rem tall under its search field for every type of result, so it
  never changes size as a person types a name. The command list is as tall when it shows
  every command, and shrinks to the ones that match.
- The list takes 48% of the palette, at least 340 px, and the pane takes the rest. A
  palette narrower than 140rem puts the pane under the list, 265 px tall, with the
  reading of a channel on its left half and the facts on its right. A short window takes
  results away, never the actions.

## Shortcuts dialog

- The dialog lists the keys that work now, in columns, grouped by what the commands are
  for. What a person does in this view comes first (Arrange, Order, Selection, Edit,
  View, Mouse), then what works in every view (Tabs, General, Toolbars). In this order
  the columns end near the same line. A command names its group (`job`). Rejected:
  groups by view, a card for each group, and a panel at the side.
- Each key shows in the chip of a tooltip or a button (`buttons.md`).
- It has one column for few keys and up to three for many, and it is as wide as its
  columns.
- The search field and "Edit shortcuts" share a line of their own under the title, since
  the dialog can be too narrow for one line with the title. The field is the standard
  outlined one, in Settings too, and the button that searches by keys joins its end.
- A search fades what does not match and moves nothing, so a person learns where each
  key is. In a short window, it scrolls to the first match. It matches the start of each
  word, so "cut" finds Cut and not every name with "shortcuts". It also matches the
  other words of a command, as the command palette does, so "mirror" finds Flip
  horizontal. The search in Settings does the same.
- A search that finds no key that works now lists the matches that work elsewhere, each
  under what to do to use it: "Edit a schematic and click its canvas to use:". Each
  command holds that text (`requires`), so change it when the condition of the keys
  changes. The text names a click ("Click a log", never "Open a log"), since only the
  focused tab takes keys and an open log can sit beside it. A key that works in every
  view has no such text, so when another command has it here, the heading names that
  command: "Align left uses these keys here:". Rejected: a heading or a note that says
  "not available", since it gives no reason, and a link to Settings.
