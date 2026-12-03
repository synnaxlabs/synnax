# Top bar and toolbars

## Top bar

- The right end of the top bar holds what applies to the whole Console. It ends with
  docs ("?"), the Library, the Settings gear, then the Core badge, the order Jira and
  Confluence use.
- The left bar holds toolbars only. Settings and the Library are tabs, not toolbars, so
  their buttons never go in the left bar.
- The Library holds what users make to use again: labels, colors, enumerations, and
  ICDs. Settings holds who gets in and with what: preferences, users, secrets,
  certificates, and the license.
- The islands of a pre-workspace surface, such as login or the project splash, are not
  the top bar. Their right end is the Core island, then the island of the theme toggle.
  On the project splash, the Settings gear shares the island of the theme toggle.
  Settings opened there puts its "Projects" back button at the top of its section list,
  above the collapse button, never in the islands.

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

## Toolbar search

- A search action in a resource toolbar header turns the title into a field. The search
  glyph sits where the title icon was, and the term starts at the title text.
- While the field is open, the header holds a toggle that shows the results in their
  groups, and a close button. Esc or the close button ends the search, and the tree
  comes back as it was.
- In the flat layout, each match shows the name of its group at gray step 8. The start
  of each word that the term matches takes the primary color.
- At most 100 matches show. A closing line says when more exist.

## Ranges toolbar

- The toolbar is one list in three groups: Running, Favorites, and Recent. Never call
  the middle group "Pinned". Each heading has an icon: the in-progress stage icon in
  amber, a filled star in goldenrod, and the completed stage icon in blue.
- The heading icon sits over the item carets, and the title over the color marks.
  Collapsed headings are 3 px apart, and the first is 6 px below the header. A collapsed
  group stays collapsed across sessions.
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
