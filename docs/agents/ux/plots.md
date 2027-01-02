# Plots

## Plot ranges

- Ranges are bars in a strip above the plot. Overlapping ranges stack in lanes by start,
  longer first, so a parent sits above its children. Three lanes are 20 px and show the
  name. Up to four more are 4 px, with no name.
- A bar is its range color tinted over the background, with a 1 px border in the color.
  The name is in the range hue, centered on its cap height, and fades at its end. A side
  cut by the plot edge has square corners and fades out over 40 px, and the name stays
  at the edge. A fade means only "more of this range is outside the view".
- The time sits at the bar's end with tabular digits: `T+h:mm:ss` for a running range,
  and the short length (`10min`) for any other. The name gets the room first.
- A running bar ends at the newest sample of a live plot, or at now. Its end is a 2 px
  cap in the range color that bends around the corners, with a glow that pulses every
  1.6 s, drawn at 15 Hz. 30 Hz doubled the CPU cost for no visible gain. Rejected: a
  fade, a dot, stripes, or a hollow bar for "running", and elapsed time after the name.
- In the plot, each range draws its start and end lines. Only a range that holds no
  other range gets a fill, so fills do not stack. A range with no color is not drawn.
- Hover fills the range, dims the others, and shows its name, start, end, and duration.
  A running range shows its start, how long it has run, and its planned end if it has
  one. The tooltip wraps a name past 240 px.
- A click on a range zooms to it and pauses the plot. A second click on that range goes
  back to the view and pause state from before. If the view changes between the two
  clicks, the second click zooms in again. Clicks nest, one level per click.
- The menu of a range starts with "Zoom to range", which does what a click does. While
  the plot shows that zoom, the item reads "Zoom out". The tooltip hides while the menu
  is open.

## Plot zoom on live data

- A zoomed or panned plot follows the newest data if and only if the newest data is in
  view. Otherwise it keeps its exact times while new data records, until the user resets
  the zoom or moves back to the newest data. There is no pixel allowance near the edge,
  only slack for float rounding. A view that follows keeps its span and the place of the
  newest sample. A view of the future waits until the data fills it, then follows.
- A view that keeps its times keeps the values on each y axis too, also when its auto or
  manual bounds change. An axis that joins the view, or that gets a new line, shows its
  normal bounds. A view that follows fits its y axes to the live data.
- The Session stores a view that keeps its times, or a zoom made in a pause, as exact
  times and the values of each y axis. It stores any other view as a position. So a
  reload shows the same data.

## Plot breaks

- On an absolute time x1 axis, each gap between ranges, past a margin on each side,
  collapses into a seam. A seam draws a 12 px grey band through the plot and the range
  strip, with dashed edges, and a `//` centered in a gap in the axis line.
- All segments share one tick interval. In each segment, the first tick whose full label
  fits is an anchor with the date and time: "Nov 18 14:31". No label comes before the
  anchor of its segment, and no label overlaps a seam or an anchor.
- A range bar that crosses a seam draws on each side, cut at the seam with the fade of
  the plot edge. A range wholly inside a collapsed gap draws nothing.
- A click on a band, or on its `//` on the axis, opens the break in every plot mode. An
  open gap keeps a faint `//` at its middle, and a click on it closes the gap. A click
  on the plot never closes a gap, so a click on data stays a click on data.
- When a break opens or closes, the times at the edges of the view stay in view. The
  zoom history and the selection keep their times too.
- The plot menu holds "Open all breaks" while a break is closed, and "Close all breaks"
  while one is open. Reset zoom closes all breaks. The Session stores the open breaks
  with the view, so a reload shows the same times.
- A toggle in the plot controls hides and shows the breaks. Hidden breaks show the plot
  in true time. The toggle resets the zoom, and it shows while the plot has a break,
  shown or hidden. The Session stores whether the breaks hide.
- Over a band, the tooltip lists the hidden time ("Hidden", "From", "To") and "Click to
  show". Over a segment, it lists only the lines of that segment.
- A measure across a closed break keeps the true ΔX and ΔY and marks ΔX with `//`. It
  draws no oblique line and no slope, as no line joins data across a break.
- A select drag stops at the seams of the segment where it starts. A zoom box crosses
  seams. To select across a gap, open its break.

## Plot controls

- The controls on a plot hold tools for reading it: zoom, pan, select, reset zoom,
  tooltip, the range strip, the breaks toggle, measure, and hold. Each is state of the
  window, never saved with the plot. A setting saved with the plot goes in the toolbar,
  even when it changes what the plot shows, such as the time mode.

## Sparklines

- A sparkline is a setting of a value, never a component of its own. It draws the recent
  samples of the value's channel, by default the last 2 min, with no axis, no time
  labels, and no hover. A person who needs those opens a line plot.
- The number stays fixed: a new sample never moves it, and it draws over the line. With
  overlay off, the line takes the free space beside, above, or below the number. With no
  free space, it draws behind the number, lighter.
- The line is the average, 1.25 px in primary blue, over a pale band from the least to
  the greatest sample, so a spike of one sample shows. A 2 px dot marks the newest
  sample of a line that ends inside its cell.
- The scale is automatic and has no setting. Noise fills at most a quarter of the
  height, and a move below the last digit of the number stays flat.
- Extra channels are gray lines under the line of the value, on the same scale.
- A redline tints its zones behind the line at 22%. It reaches the scale only when its
  threshold is near the line.
- A line ends at the newest sample, not at the clock. It breaks where the channel has no
  samples.

## Why data is lost

A plot gives the reason, the count, and the list of a schematic. "Why data is lost" in
`symbols.md` has the rules that they share.

- The legend shows the clock of a line that stopped sending, or a "?" when its channel
  has sent nothing. Hover on the line's legend entry gives the reason. Rejected: a clock
  at the end of the line in the plot.
- Only a line that can still get samples can be lost: one on a live window, or on a
  running range. A plot of a past range shows no clock and no count.
- A line is lost by its own pace: after three times the usual gap between its samples,
  and never before 30 s. The usual gap is the second longest gap of its last 100
  samples, so one old outage does not count. A channel stores no rate. Rejected: one
  fixed time, which calls each slower channel lost between two samples.
- The count shows and hides with the controls. It stays while its list is open, and
  while the legend is hidden, because no clock shows then.
- A line of the list fades the other lines to 25% and their legend entries to 40%. In
  relative time, the lost line stays bright in every range. When it has left the window,
  only its legend entry stays bright.
- A plot has no edit mode, so the clocks, the count, and the reasons always show.

## Video view

- A live picture has no sign. A sign to the left of the buttons shows only while the
  picture is late ("No new picture for 2s"), or paused with nothing recorded ("Paused 2s
  ago"), and stays when the pointer leaves. A late picture also dims. Rejected: a "Live"
  sign, because it says only that nothing is wrong, and "Live" as the pause button,
  because in other players a click on it returns to live.
- When the channel holds stored video, a time strip sits under the picture: the time
  that is recorded, the ranges of a line plot over it, and its ticks. Rejected: a strip
  over the picture, which hides part of it, and a drag on the picture with no strip,
  which shows nobody where the recordings are.
- A pause keeps the picture, and play goes on from it. "Live" shows only while the view
  is not live.
- The sign of a recorded picture is its time: whole seconds while it plays, milliseconds
  while it is paused. In a gap it adds "Not recorded, picture from 14s before", and the
  picture dims. An old picture never looks current.
- A tile under 480px wide hides the speed and the step buttons. The arrow keys still
  step.
- A view with a saved range opens paused at the start of the range, with the strip over
  all of it. A later edit of the range moves no open view: each user keeps their place.
  "Live" leaves the range, and the strip follows now again. A deleted range says
  "Deleted range", and a camera with nothing recorded says "Not recorded". Neither shows
  a picture: live video in its place would pass for the recording.
- An empty range field says "Live", and so does the option under its list that empties
  it.
- The sign has an l2 background and an l7 border, so it reads over any picture.
- The pause button keeps the corner, so it does not move when the text of the sign
  changes.

## Plot range select

- The dialog opens above the field. The Live row holds one chip per preset and an Off
  chip, which shows while the plot has no live window.
- A duration typed into the search (`15s`, `2h`, `1:30`) lists a live option at the top
  of the list. Picking it replaces the live window. Enter sets it and closes the dialog.

## Plot axes

- The toolbar's axes sit in a `Properties.Rail` on the left, the same rail as the
  schematic element config. Each tab shows `LinePlot.axisIcon`: a faint plot frame with
  the axis side drawn solid. An inset band was rejected for the first style.
- A person who can edit the plot clicks the unit on an axis to change it. It looks like
  text until the pointer is on it, and it stays text for everyone else. Units of a
  schematic and a table: `symbols.md`.
- An axis takes the unit of its first channel that has one. A line that does not convert
  draws its own numbers, and the axis names the unit of that line too.
- A pick converts the limits and the rules of the axis in the same edit and the same
  undo. A typed limit or a rule saves the unit of the axis, so the axis offers no Auto.

## Plot data tab

- The labels share one column as wide as the widest label, so every field starts at one
  edge. X1, the field people change least, sits at the end of the Ranges row, as both
  set the x axis. Below a toolbar width of 144rem it takes its own row at the bottom.
- The time mode, "Absolute" and "Relative" at medium size, sits right of X1. It moves
  down with X1 below 171rem. X1 then fills its row, and the time mode lines up with the
  right edge of Y1 and Y2. Below 76rem it shows only its icons: a clock and a timeline.
  A change of mode resets the zoom, because a zoom in one mode means nothing in the
  other. Rejected: the plot controls (the mode is saved), and the toolbar header (it
  holds actions and tabs).
- The X1 dialog floats, so it can be wider than its trigger.

## Plot drops

- A channel dropped on the plot area goes to Y1, on a Y axis to that axis, and on the X
  axis becomes its channel. A string, JSON, bytes, video, or UUID channel has no target,
  as the axis pickers hide these types. Both read `LinePlot.UNPLOTTABLE_DATA_TYPES`.
- A channel drag that takes a new tab makes a plot of only the channels that search
  opens in a plot. Both read `ChannelView.of`. A drop on an open plot still takes a
  timestamp channel and a virtual channel with no expression.
- The Plot item of the channel menu and a channel drag refuse the same channels, for the
  same reason: more than 100, or channels of several projects. Both read
  `LinePlot.plan`. For channels of one other project, the item opens the plot in that
  project, but the drag refuses them, as its drop names a place in this one.

## Plot lines tab

- The aggregation and detail of a line are compact selects, not rows of buttons. The
  trigger shows an icon and a label that says what it sets ("Min/max", "Medium detail").
  Each option says what it does to the plot in a few words ("Keeps spikes visible"), not
  how it works, so the dropdown stays narrow.
- A waveform marks min/max, a sine wave marks average, and `Icon.Meter` marks the
  detail.
- Icon buttons alone were rejected: a user must hover each one to learn it.

## Plot legend

- A legend that no one moved starts inside the plot area, 12 px right of the left axis.
  It follows the edge of the plot when an axis is added or grows, so it covers no axis
  label. After a drag it keeps its place in the frame.
- A padded Lyra `Divider` separates the axis groups: the shared border, with 0.5rem
  above and below. A 1 px line with no space was too heavy.
- In relative time, each range name sits above its channels. The range name is weight
  500 in gray l10, and a channel is weight 400 in gray l9. Only the range has a swatch.
  With one range that has a zero, each channel has its line's swatch and the range name
  has none (`foundations.md`, "Series colors"). When the lines use more than one axis,
  each channel starts with its axis ("Y1") under or after the swatch, in the style of
  the axis names of the absolute legend and the Data tab: weight 500 in gray l9. With
  one axis, the label adds nothing. Rejected: a swatch on each channel (one color again
  and again), a guide or bar in the range color, an axis at the end of the channel, and
  an axis icon (a small box at text size).
- A range name wraps to a second line, then is cut. A channel name stays on one line and
  fades. Each name is at most 40rem wide. The swatch, the T0 badge, and the eye stay on
  the first line, 3 px or more after the name. A wrapped name keeps the full width of
  its box, because CSS cannot shrink it to its longest line. Rejected: JS that measures
  the lines (the legend lays out in CSS only), and range names on one line, which hides
  the end of a long name, where names often differ.
- The eyes take no room at rest. On hover the legend grows to the right as they fade in,
  so no text moves.
- The clock of a line that lost its data sits before the eye, at the right edge. All
  clocks share one column, the column of the T0 badges, however long the names are.
- Option or Alt click on an eye shows only that item, and a second one restores what was
  hidden before. A channel hidden in all ranges shows again only in the range whose eye
  the user clicks. A rolling window is named as its saved range is, such as "Rolling
  5min".
- A range's T0 badge sits at the right edge, before its eye, so the badges of all ranges
  line up.
- A right click on a channel opens the channel menu, and on a saved range the range
  menu. The items of the plot, such as Isolate, come first. Undo and Redo are only in
  the menu of the plot itself. In relative time, a deleted channel or a time window
  keeps only the items of the plot. An entry that would have no items has the menu of
  the plot: a live window, or a deleted channel in absolute time.
- Show all is a plot menu item, shown when an item is hidden. Rejected: a "Show all (N
  hidden)" button at the end of the legend, which took a line for an action the menu
  already has.

## Plot hover and tooltip

- A name in the plot tooltip stays on one line, at most 40rem wide as in the legend, and
  fades. A name has the color of its swatch in the legend. Rejected: two lines, which
  double the height because each range repeats under every channel, a cut in the middle,
  and 24rem, which cut common channel names after about 20 characters.
- The pointer on a legend entry draws its lines twice as wide and on top. The other
  lines draw at 25 percent over the background: the other ranges in relative time, and
  the other channels in absolute time and in relative time with one range. This is the
  count of ranges that picks the color, so the color and the dim always change together.
  The name of the only range dims nothing, because each line belongs to it. The pointer
  on a line of the plot only makes its tooltip entry bold. Rejected: a dim from the
  plot, which flickers as the pointer crosses lines to read values.
- The tooltip groups by channel. Under each channel, each range shows its color, name,
  and value, from high to low. Rejected: channels under each range, and one flat list.
- The tooltip lists as many entries as fit inside the plot, and stays inside it. The
  last entry then reads "and N more". Rejected: a fixed count, which cuts a compare of 2
  channels and 8 ranges, and no limit, where entries past the plot edge do not show.
