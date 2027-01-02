# Explorers and record pages

## Explorer bars

- An explorer has two bars. The first holds the search, then the views. The second holds
  Filter and its chips on the left, and the sort, layouts, and Create on the right.
- The search is 40% of the bar, from 156 to 270 px. A hairline that runs the full height
  of the bar separates it from the views. Its icon is above the Filter icon. While it
  holds a term, a close button ends it, and so does Esc.
- Both bars sit in one island: an l1 card with an l5 border and the large radius, inset
  6 px from the top and 9 px from the sides of the panel. An l4 line separates the two
  bars. The second bar's controls are 28 px with 13 px text.
- Each bar is 42 px (7rem) tall. The filter bar grows when its chips wrap.
- A narrow explorer never pushes a control out of the island. Below 900 px the chips
  take their own line under Filter and the actions. A chip wider than its line cuts its
  value first, then its other parts, and fades each cut. Below 528 px the layouts and
  the grouping show only their icons, below 372 px the sort does, and below 282 px
  Filter does. Each one is then a square with a tooltip that names it. Below 420 px the
  search folds to its icon, and a press opens it over the views until it loses the focus
  with no term.
- The bars have no edit toggle. The search shows on every view. On a static view, and on
  a saved view that the user may update, the user changes the filters, the sort, and the
  layout. Other saved views show the filter chips, the sort, and the layout read-only.
  Create view shows when the user may create views.

- An explorer that groups its items has one "Group by" select, an icon with the name of
  the grouping, in place of a layout select. The channel explorer groups by Folder,
  Device, Task, or No grouping. A group is one level deep: its heading gives the full
  path of a folder, joined with dots, and the count of its items.
- The channel explorer sorts by Name or Largest first. While the largest are first, each
  channel shows the size of its saved data, with a bar against the largest channel, in
  place of its newest value. The heading of a group shows its total, and the group that
  holds the most comes first. A channel with nothing saved says "No data". In a narrow
  pane, the bar goes and the size stays.
- While items are selected, the filter bar shows how many ("3 selected") with a close
  button and Esc, those that a scroll or a search hides included. While the sort is by
  size, it adds their total ("3 selected, 861 MB").
- Mod+A selects every item only in an explorer that reads all its items at once. In one
  that reads pages, it would miss the items of a page not yet read.
- A list shows no names over its columns. The parts of an item at its right edge, such
  as its task, its device, and its value, are chips that line up from the right. A
  narrow explorer drops the least needed chip first and never the name.

## View tabs

- A view is a 28 px pill with the medium radius: an icon, then the name, with a 6 px
  gap. Names are l9. The open view takes the text color, a fill, and an l6 border.
- The add view button sits right after the last view, not at the end of the bar.
- A view has an icon and a color, picked from "Change icon" in its context menu with the
  same picker as panels. The fixed view shows the explorer's icon.
- Create view opens a modal like the project modal: an icon button, then the name. The
  name has no default value.
- The panel stores the view each explorer tab shows, so the view lasts through a reload
  and a move to another window, and everyone who opens the panel sees it. Opening a view
  changes the tab in place. A user who may not change the panel cannot open another view
  in it.
- A panel shows a saved view in one tab at most. Opening a view that another tab shows
  focuses that tab.
- The panel tab name follows the view: the explorer's name ("Range explorer") on the
  static view, and the view's name alone on a saved view, where the explorer's icon
  tells the type. A rename of the view changes it, and a rename of the tab renames the
  view. When the view is deleted, the tab shows that it was deleted, with Close and
  Restore, like the tab of any deleted resource. Rejected: "Ranges › <view>", whose
  prefix took half of the room for the name.
- "Open in new tab" in a view's context menu, or Cmd+click (Ctrl+click on Windows and
  Linux) on a view, opens it in a new explorer tab beside the current one. The current
  tab keeps its view. The saved view the current tab shows has no "Open in new tab".
- Opening the explorer from the sidebar or the command palette focuses its first tab in
  the panel, whichever view it shows, and opens one only when the panel has none.

## Filter chips

- A chip is a row of parts: name, operator, value, and remove. It has an l2 fill, an l5
  border, the medium radius, and l6 lines between its parts.
- A chip is 26 px tall, and each part has 10.5 px of padding on each side. The text is
  13 px.
- The name icon and the operator are muted (l9). The remove part is 28 px wide. Its icon
  is 12 px and l8, and it takes the text color on hover.
- A part that opens something gets l3 on hover and l4 on press.
- The dots of a labels value overlap a little, as one group.

## Record headers

- The header of a record page, such as a range overview, puts its actions on the top
  line, beside the parents. The name takes the full width under them.
- The page of a record with a handle shows its path under the name, in code type: the
  text that Arc, calculations, and scripts use, such as `chamber.chamber_pt_1`. A click
  copies it, and the copy icon shows only on hover.
- A parent shows its color square, as the explorer does, at 80% opacity, then its name
  at weight 500 in gray l9. A caret the size of the text separates two parents. The
  parents never wrap: the furthest up fades first.
- A record page has the one menu of its record. A right click on the page and a "⋮"
  button in the header open it, less the items that the header shows. A right click on a
  parent opens the menu of that parent. A right click on another record in the page,
  such as the task that writes a channel, never opens the menu of the page's record. The
  header of a range holds only Plot, "⋮", and the star, so copy, download, and link live
  in the menu.
- The nearest parent of a range changes in place. A caret after its name opens the
  Parent picker under it. The caret shows while the pointer is over the parents, on
  focus, and while open, and it keeps its space while hidden. A range with no parent
  shows "+ Parent" at all times. A person who cannot edit the range gets neither.
  Rejected: a parent that changes only from the menu.
- In a narrow pane, the parents move to their own line under the actions.
- A pane shorter than 100rem has less space above the header and between the sections.
- A word of a time line ("started", "ended") wraps with its time, never alone.
- In a narrow pane, a field of a record shows its value under its name.

## Page sections

- A section of a record page, such as Child ranges or Metadata, is an outlined box like
  the channel box of a task form: an l6 outline, the large radius, an l1 body, and an l2
  header bar 37 px tall with a line under it.
- The header holds one text button with the section's caret, icon, and title. It
  collapses the box to its bar. An action in the header opens the box again.
- An empty section shows no box, only one muted "+ Noun" line that adds its first item.
- A section that lists other records, such as Source on a channel page, SHOULD show each
  one as a list item, not as labeled fields: the icon, a bold name, a quiet second line,
  and the state at the right edge. The state is that of the named record, and a click
  anywhere on the item opens that record. A task looks as it does in the Tasks toolbar.
  Labeled fields are for facts about the record of the page, such as Details.
- A section whose change acts on live data, such as Calculation on a channel page, reads
  as plain text and has an edit mode, so nobody takes typing for a live edit. A pencil
  in the header opens it. The text stays where it was and becomes an editor. Nothing
  changes before Save. A calculation has no other place to edit it: no menu, no palette
  action, and a dialog that only creates.
- The edit mode ends with Cancel and the filled Save (Cmd+Enter) at the bottom right, as
  a dialog does. The header then holds no action. Cancel waits while a save is in
  flight. A refused save keeps the text. Its error shows under the field at fault, or
  else at the left of the buttons.
- Each input in the edit mode has its name on its line and its help text under it. These
  lines have no hover background. The plain text leaves out a field that is not set,
  such as the primary input of a calculation. The edit mode always shows its input.
- A section that shows one picture, such as Saved data, SHOULD need no labels: the
  place, the unit, and the words of a fact say what it is. Its main number sits beside
  its title in gray, and "Deletes after 90 days" sits at the right edge of the header.
  Rejected: labeled fields over the picture.

### Saved data

- The section is on the page of a channel, after Details. It says how much the channel
  saved, when, and how long the data stays. A channel with nothing saved has no such
  section.
- The chart is an overview, so it has no zoom, no pan, and no size axis. The dialogs
  that it opens hold that power.
- A pointer over a bar shows its time and size. A click picks the bar, and a drag picks
  the bars it covers. While the pointer moves, a band of the primary color follows it at
  full height, also over empty time. On release, the band settles on the picked bars.
- While bars are picked, the header is about them: the size that a delete takes in the
  primary color, then Plot, Create range, Download data, Delete data, and Clear. The
  line under the chart gives their time. Escape, a click on empty time, or a click on
  the one picked bar also clears them. A pick also goes away with its data, such as
  after a delete.
- A right click on a bar opens the menu of the picked bars alone. Where there is no
  data, it opens the menu of the page.
- The time that the data stays opens the retention rule. An inherited one has the icon
  of the folder or the project that it comes from.

## Settings

- The section list shows names at 800 px and wider, and only icons below. A Sidebar
  button at its top collapses it to icons and expands it again. The choice is not saved,
  so Settings always opens expanded.
- The list animates over 0.15 s: the width changes, the names and group headings fade,
  and a line fades in between groups, never above the first. A pane that turns narrow
  snaps to icons.
- The toggle and each icon keep their place in both modes, so the icon-only list is as
  wide as it takes to center the icons.
- The page padding steps down below 100rem and 72rem, as on the range overview.
- An entry's control moves under its label when the label has less than 36rem. In a card
  narrower than 72rem, every control goes under its label.
- A name column is at least 24rem wide, and a short value column 12rem to 16rem. A list
  that does not fit scrolls sideways.
- A button beside a field, such as a create button or "Set password", goes under the
  field when the field has less than 30rem.
- The Profile name field is at most 50rem wide. The license stats stack below 96rem.
- The items of Keyboard shortcuts have the inset and the height of the other lists in
  Settings. The fill of the button that holds an item's keys has the same space above,
  below, and after it.

### Disk space

- The page answers three questions from top to bottom: what Synnax uses and when the
  disk will be full, what fills it over time, and which folders hold it.
- The first line is what Synnax uses, never the use of the whole disk: on a laptop,
  other files are nearly all of it. The bar holds only what Synnax uses and what is
  free. One small line under it names the size of the other files and of the disk. Free
  space always shows, because a full disk stops recording, whoever fills it.
- What Synnax uses is "All channels" plus deleted data that still waits for its space.
  The metadata, logs, and software of Synnax count as other files.
- Each folder at the top level has one series color, the same in the bar, the chart, and
  the list. Gray is what no folder names: the smaller folders, deleted data that still
  waits for its space, and free space. With more than 16 folders, the smaller ones share
  the last line, "25 smaller folders".
- A pointer over a folder in the bar, the chart, or the list dims the others everywhere.
- The list sorts by size. Projects are a level of their own only when there is more than
  one place at the top. A folder opens to its 12 largest channels, and "more" shows the
  rest.
- The folders add up to "All channels". Channels that are written together share their
  timestamps, so folders that share some split them.
- "Deletes after" shows the time that applies, inherited or not, and a click opens the
  retention rule. The menu of a line offers "Retention rule" and "Delete data".
- Once the Core says that the disk is full or almost full, its words replace the
  forecast.
- When the sizes do not load again, the page keeps the last ones, and the caption of the
  chart says so and offers "Try again". With no chart, that line shows in its place.
