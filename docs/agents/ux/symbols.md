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

## Schematic lines

- Pipes join as fittings do, with no disc where they meet.
- The main of a tee is the two arms that line up. At a cross, it is the wider pair, then
  the more level one.
- Each inside corner of a tee or cross rounds with a 3 px fillet in the branch's color.
  The branch's tint stops at the main's bore.
- Where two sizes meet, the thin line tapers from the wide size over 6 px.
- Two lines that meet at a corner with nothing else draw as one bend.
- Line widths 1 to 4 draw pipes 6, 10, 14, and 20 px wide.
- The pipe, tank, cylinder and nozzle share one wall thickness of 1.5 px. Scaling a
  symbol leaves the connected pipe's width and wall thickness alone.
- A port defaults to size 2. The dilution unit's condensing line, the radiation shield's
  coolant line and the impulse tubes on differential pressure transmitters and meters
  use size 1. If the mounting block is too small, the impulse tube's bore and walls
  narrow together. Each pipe still meets the transmitter at its full width.
- Where a pipe meets a tank or a cylinder, the wall opens between the pipe walls, and
  each pipe wall turns into the vessel wall through a 5 px fillet in the vessel's color.
  A box, a wire, and the valve of a cylinder never open a wall. A jacketed pipe opens
  the wall across its inner tube only, so the inner tube runs into the vessel.
- How pipes join a part is its ends look: plain, welded, flanged, socket weld, tri
  clamp, grooved, or compression. A symbol or tank sets it, or takes the schematic's. A
  pipe draws the look at a symbol, just outside its outline. A tank draws its nozzle's
  flange itself, in its own color, clear of the fillets.
- A nozzle's neck is part of its tank. Both walls of the neck run on from their fillets
  to the nozzle's face, 2.5 px past the fillet that ends furthest out, in the tank's
  color, and the pipe begins at the face. A flanged nozzle's flange stands on the face.
- A tee or cross draws its ends look on every arm, past the fillets. An olet tee flares
  its branch out of the run's wall, and a block tee draws a block over the joint. A thin
  run's look starts past its taper, at its own size. A look draws only on an arm that
  runs straight far enough to hold it, clear of a corner and of the look at its other
  end. Two pipes at a tee draw no look, but a block draws while any pipe meets it. A
  block tee stays while any pipe meets it and goes with its last one. An olet tee closes
  up as a T or a cross does, since with no branch it is only a run.
- At a tank nozzle, a pipe draws every look but flanged in its own color, from the
  nozzle's face, where the tank's flange would stand.
- A valve body's flat ends are its flange faces. So a flanged pipe draws only its own
  ring at a valve: the seam from the flat end, then one ring. At every other symbol, it
  draws the whole flange.
- A tank's level draws a 1.5 px line along its surface, inside the wall: lighter than
  the level, or darker where the level is already light. With its level color on Auto,
  the line draws in the wall color.
- A vessel shows its medium. A tank or cylinder with no fill color tints its inside in
  the wall color at 10%, over an opaque ground, as a pipe at rest does. With its level
  color on Auto, a tank's level fills at 65% of the wall color, opaque. A color that a
  person picks draws as picked, and a picked fill draws under a live level.

## Live lines

- A line with no source keeps its static look. In Telemetry, set a state to a local
  value or read it from a channel. Tubes take Flow and Contents, and a capillary takes
  Contents only. Vacuum, power, electric signal, and connection take Flow. Data takes
  Messages.
- One channel drives the flow of a line, and its data type decides what the line shows.
  A boolean or uint8 channel is a state: on moves the marks at nominal speed, and the
  form shows no nominal rate. Any other channel, or a local value, is a rate that sets
  speed and direction. A line whose channel type is not known shows the unknown badge.
- A line shows its medium. Every medium tints the bore at 10% at rest. A pipe with no
  color tints in the gray of its walls, as a tank does. While it moves, liquid tints the
  bore at 40%, and gas and two phase at 35% and 65% of that. Empty clears the bore and
  stops motion. The tint eases between values over 250 ms. A fitting, a valve, or a pump
  does not read its line's contents, so its 10% tint stays on an empty line and on a
  line with no data.
- A line keeps the color its user picked in every state: with no flow, empty, stale, or
  with no data. A missing reading or a deleted channel clears the tint and the marks,
  and the badge of its pipe says why ("Why data is lost").
- The nominal rate defaults to 100. A negative rate reverses motion. Bands move at 66
  px/s at nominal and follow the square root of the fraction of nominal. Motion stops
  below 5% and caps at 150%. Ease changes over 250 ms. Data sends more packets at a
  higher rate. Packets already in flight finish their trip.
- A stale reading freezes the marks. Reduce motion holds the marks still. A line has no
  glow.

## Default colors

- A part with no color of its own draws in one gray, gray l10, on both themes: a pipe, a
  tank, a vessel, a valve, a pump, and the lines and fills of every other symbol. It is
  the gray of the symbol names. `theme.symbolColor` holds it. Rejected: the brightest
  ink on pipes and tanks, which is too bright, and tanks brighter than their pipes.
- A wire with no color (a connection, a capillary, or an electric, power, or data line)
  stays one step lighter, at gray l9, so the pipes lead. A pneumatic or hydraulic signal
  draws as a tube, in the default gray.
- A color that a person picks never changes with this default. A gray picked for a
  symbol draws as black or white, whichever the theme reads as ink. A gray picked for a
  line draws as picked.
- The text of a text box and of a readout stays gray l11. The border of a readout is
  gray l6.
- The color picker shows the color that the part draws in while its color is Auto. For
  the level of a tank, that is the tint of its wall.

## Line parts

- A line part sits on its pipe and takes the width of the widest pipe at its ports. It
  draws for a 10 px pipe when no pipe holds it. The pipe runs on under it from each
  handle to its center, with no seam. Only a tube runs on: a line with no tube, such as
  a signal or connection line, stops at the part's handle.
- A part draws in the symbol's color. A body that covers its pipe, such as a filter, a
  vent, or a flame arrestor, fills its inside with the ground, so no flow shows in it,
  then tints it at 10%, as a pipe at rest.
- A flange is two solid rings 2.5 px thick, with a 2.5 px seam in the ground between
  them, that stand 3 px out of the pipe walls. Every flange takes this drawing: on a
  part, at the end of a pipe, on a tee's arm, and on a tank's nozzle.
- A flame arrestor is a drum three times the pipe across and four times along, with
  tapered shoulders, as a DN 100 arrestor is.
- The vent is a gooseneck that ends open, so it does not read as a cap.

## Valves

- A valve is a body, a mark at its center that names its type, and an actuator on a stem
  above it. Each of the ten grid bodies (gate, ball, globe, butterfly, plug, diaphragm,
  needle, angle, three way, and three way ball) takes each of the eight actuators, and
  each pair is its own built-in, such as `globe_valve_pneumatic`. The check, breather,
  and four way bodies take no actuator, and the mass flow controller takes only its own
  head.
- Every actuator sits on the same stem. The solenoid is wider than tall. The
  proportional mark is one arrow across the coil, with its head out past the top corner.
- The actuators are none, solenoid, pneumatic (a diaphragm), piston, positioner, motor,
  proportional, cryogenic, and hand wheel.
- A piston actuator is a barrel between two end caps. Its piston rides at the top of its
  stroke, with air under it, while the valve is open, and at the bottom while it is
  shut. Its air enters the side of the barrel under the piston.
- A positioner is a box beside a diaphragm actuator. Its bar fills while the valve is
  commanded open, a link carries air into the dome, and an arm feeds back the stem. Its
  signal enters the left side of the box.
- A dome-loaded regulator is a regulator with a pilot line on its dome, not its own
  kind. A regulator's sense line leaves the side of its dome and meets the pipe past the
  body.
- Each type has one drawing. The old names of one type, such as the two check valves and
  the two reliefs, draw the same valve and keep their handle keys. The ISO check valve
  stays in the ISO set.
- The symbols toolbar offers one item per drawing. An old name that draws the same as
  another item with the same handles, such as `valve` or `check_valve_with_arrow`, stays
  valid for the nodes that store it but has no item. `ALIASES` in `valves/symbols.ts`
  names each one. Change symbol marks the item that the old name draws, and Select same
  kind takes it as that item's kind. The electric regulator with a motor keeps its own
  item, since its handles differ.
- The Style tab of a grid valve starts with a Valve section: a Body select and an
  Actuator select, with None for no actuator. `valve` and `butterfly_valve_two` show
  them too, since each draws a pair of the grid. A pick swaps the built-in name to the
  new pair, as one undo step. The node keeps each binding whose state the new valve has
  and drops the rest. A valve that still has the default name of the old one takes that
  of the new one, as Change symbol does. A pick that keeps the pair changes nothing.
- With several items selected, the Valve section edits each grid valve, and says "N of
  M" when other items are selected too. A part that the valves do not share shows Mixed.
  A pick sets that part on each valve, and each keeps its other part.
- A Body pick never moves a pipe: Body lists only the bodies whose ports sit where the
  ports of every selected valve sit, and is disabled when those differ. Change symbol
  changes the port layout.
- A valve sizes to its pipe: each line port stands 1.75 pipe widths from the body's
  center. It keeps the box valves had before, so a stored position keeps its meaning,
  and its body's center stays put as its pipe changes width. While a person views the
  schematic, only the drawing takes a press: a press beside it, in its box, reaches the
  pipe or canvas under the box. While a person edits, a press anywhere in the box
  selects and moves the valve, and no press sends it a command.
- A valve is at least 30 px across with a driven actuator, and 26 px for a hand, check,
  or self-acting valve, so one on the thinnest pipe still reads and takes a click.
- The body of an open valve fills at 40% of its color, and its actuator fills while it
  is driven, so a normally open valve fills only its body while open and only its
  actuator while shut. A shut valve keeps its color, and its medium tints its body at
  10%, as in a pipe at rest. A housing around a valve takes the tint for both. A valve
  whose channel has no data draws as shut in its color, a custom symbol's too, and its
  unknown or stale badge shows that the data is lost. A built-in valve whose state has
  no source draws only that tint in its color, a normally open valve too, so it reads as
  neither open nor shut. Its Default field shows no entry, and an entry that a person
  picks there draws instead, as the default of a custom symbol does.

## Pumps

- State turns a pump on and moves its mechanism at nominal speed. An optional Rate sets
  speed and direction while State is on. A negative rate reverses the motion. Rate alone
  never turns a pump on. Default sets only the static appearance. Show both sources
  together before the enumeration and default. The casing and ports stay still.

- A pump's casing is its pipe: the pipe walls swell around the part that works, through
  3 px fillets, and meet the walls of its pipe at any width and scale. Each port opens
  to the pipe on its handle, so suction and discharge can differ in size, and a port
  with no pipe opens to the widest pipe the pump holds. A casing that cannot hold a wide
  pipe keeps its size.
- A centrifugal pump is a volute. The pipe curls around the impeller and leaves at a
  tangent 18 px above suction, with the impeller in the middle of the casing. Other
  pumps take a round, long, or chambered casing, with both ports on the suction line.
- Each kind shows the part that moves in the real machine, as its own part: an impeller,
  a rotor, screws, a piston, a diaphragm, or a jet.
- A pump draws at 1.1 times the sizes in these rules, so it reads larger than its lines.
  It keeps the box pumps had before, centered on the suction line, so a stored position
  keeps its meaning.
- A running pump fills its casing at 40% of its color and draws its moving part in the
  theme's brightest ink: white on the dark theme. A stopped pump keeps its color, and
  its medium tints its casing at 10%, as in a pipe at rest. A pump whose channel has no
  data draws as stopped. An ejector's jet shows only while it runs.
- No line or part that takes its user's color turns gray for its state, because gray
  would replace that color. How strongly its body fills shows open and shut, running and
  stopped, or on and off. The stale and unknown badges show lost data. A part that never
  takes the user's color, such as a lamp, may rest in gray.

## Items around a symbol

- The name, the readout, and the control icon of a symbol share one layout, its places.
  Each side of the body, and the center of a body that can hold a name, has an ordered
  list of items. The items on a side stack or sit side by side, and line up at its
  start, center, or end. An item can sit off its place by a nudge.
- A node stores only what a person moved. An item with no place takes its start side: a
  name above, or inside an instrument bubble, and a readout away from the actuator. A
  control icon that nobody placed is on no side: see "Who has control". A side with no
  layout stacks above and below the body, sits side by side beside it, and centers.
- Places turn and mirror with a body that turns. Text stays level, unless its label is
  vertical. A name that nobody moved keeps its side of the screen. A body that stays
  still, such as a tank, a box, or a gauge, keeps its places on the sides of the screen.
  Change symbol keeps each placed item on its side of the screen.
- In edit mode a drag on an item of a selected symbol shows the result while the pointer
  moves. The other items make room at once, a blue box marks where the held item lands,
  and a dot marks each other free place. The held item draws over the box. No dot covers
  an item or its badge, or lies in the box.
- An item keeps its place until another is clearly closer, so a crooked drag still swaps
  two items of a stack. Two items go side by side only once the held one is clearly past
  the other. The items glide for 0.15 s, or move at once for a person who asked for less
  motion.
- The drop stores each item on the sides it touches, in one undo step. Hold ⌘ (Ctrl on
  Windows) to put the item anywhere, which stores a nudge from its place. A drag with no
  key clears the nudge, and Esc puts every item back. The items of a locked symbol stay
  in place. Lines keep their route until the items rest.
- With several symbols selected, a drop moves the same item of each, in one undo step.
  Each keeps its other places. A side that holds other items keeps its alignment, and
  stacks or sets them side by side as the drag did only when it holds one other item. A
  locked symbol, and one that cannot hold the item there, stays as it is. A drop back
  where the item was changes no symbol.
- Rejected for the drag: a mark for the landing place with every item still, which hides
  the result until the release, and no dots, which hides the choices.
- The Label tab holds the Places section: a picture of the symbol with its items to
  drag, then Arrange (stacked or side by side) and Align for the side of the picked
  item. Reset clears the places and makes the name level. With several symbols the
  picture shows the one with the most items, and each change goes to them all. A drag
  moves only the dragged item of each symbol. No form has a position or a direction
  field for one item.
- Items grow away from the body, so a long name or a live number never covers it. Only a
  name, and the readout of a tank, can sit inside the body.
- The stale, unknown, and deleted badges sit beside the name, 4 px away, on the side
  away from the symbol: before the name, or after it when the name is on the right of
  the symbol. When another item is there, they take the free end of the name. They
  follow the name when a person moves it, and show their new side during the drag. They
  take no room, so a badge that comes or goes moves nothing. Their ground is solid, and
  a click on one goes to the symbol.
- A name inside the drawing, as in an instrument bubble, has no room beside it, so its
  badges sit at the right of the body, or on a side with no item.
- A symbol that shows no name shows no badge when a named symbol of the schematic shows
  the same problem of the same channel. Otherwise its badge sits at the right of the
  body, or on a side with no item.
- A symbol whose channel was deleted shows a yellow badge with an X, with no clock and
  no unknown badge for the same channel. Its hover panel says "Deleted channel" and to
  pick another one. Rejected: a gray "Deleted channel" text under the symbol, a dashed
  circle, which reads as the stale clock at 12 px, and a trash icon.
- A button, a setpoint, a select, an input, a gauge, or a scale with no channel shows a
  gray badge with the None icon in the same place, to the right of a button. A control
  with no channel is grayed out and takes no press, but keeps its look while a person
  edits, so its colors show. Yellow says that data is lost or that a command was not
  applied, and gray says that a part was never set up. A valve, a tank, a switch, or a
  fitting shows nothing, because many drawings have parts with no channel on purpose,
  and a readout keeps its dashes.
- Rejected for a part with no channel: a "No channel" text under it, a yellow, blue, or
  violet badge, and a plug icon, which is too complex at 12 px and means Disconnect in
  the account menu.
- Rejected places for the badges: the top right corner of the body, where a badge covers
  the drawing, and under or to the right of the symbol, where it covers the names of the
  symbols nearby.

## Why data is lost

- A badge says that data is lost, and the reason says why and what to do. The hover
  panel of a symbol starts with it: the task, calculation, or Driver that failed, its
  message and description, and for a calculated channel, the channel that it is made
  from.
- A small warning button with the number of causes sits under the toolbar, in line with
  its right edge. It stays when the toolbar fades out. It is gone when nothing is wrong
  and while a person edits. It is yellow while any data is lost, and gray when only
  parts with no channel are left. Lost data comes first in its list.
- Its list is a popover. It opens while the pointer is on the button, and a click holds
  it open until Escape or a click elsewhere.
- A line of the list names one cause and the number of symbols it touches. One failed
  task is one line, and so is one lost Driver. A click on a line opens what to fix.
- Pointing at a line fades every symbol that its cause does not touch.
- Old data never changes a color. A symbol, a readout, a gauge, and a table cell keep
  the colors of the last value, and the stale badge says that it is old. Motion and
  flashing stop, because they say that something happens now. A video picture still dims
  (`plots.md`), because nobody picked its colors. Rejected: a fade to 40%, because it
  changes a color that a person picked, and a limit that was passed then looks like one
  that was not.
- Data is stale after 30 s with no sample. A symbol and a table cell can set their own
  timeout. A line of a plot waits longer when its channel sends rarely (`plots.md`).
  Rejected: 5 s, which showed the clock on a healthy channel between two samples, and a
  timeout from the usual gap of the channel.
- A channel that has sent nothing counts as lost one second after a symbol or a line
  starts to read it, so a first sample on its way shows no badge.
- A pipe that lost data shows one badge for each problem, stale, unknown, or deleted,
  however many lines and tees make it. The badges sit in the middle of the longest
  straight stretch of the lines that lost data, on a solid ground, and the hover panel
  gives the reason. Where no stretch is 60 px long, it shows none when a symbol at the
  end of a line lost data too.
- A pipe runs on through a tee, a part on the line, and a meter, a check valve, or a
  regulator where two lines meet. It ends at every other symbol, because a wrong join
  hides a loss, and a missed join only draws one more badge. A line that a person still
  draws changes no pipe. The list of causes counts a pipe as one symbol.
- Rejected for pipes: a badge on each line, which puts three around a tee, a see-through
  badge, and no badge on a pipe with a lost symbol on it, which leaves most lost pipes
  without one.
- Rejected: a fixed box at the top of the schematic, which hides what is under it, the
  count inside the toolbar, a list that is always open, and the icon with no count.

## Who has control

- One icon next to each symbol that sends commands shows who has control, and it is the
  button that takes and returns control. It is 20 px: a person or an automation (`<>`)
  in the color of the holder. Yours has no box, another's has a thin line box, and
  absolute control fills the box.
- A click takes control of only that symbol, one step above the holder, or at the
  authority of the schematic when that is higher, and at most 254. A second click
  returns it. No dialog and no hover card opens. The word is "Return", never "Give
  back".
- Nobody can take control from a holder with absolute control.
- The one tooltip is the standard one, below the icon, in two sentences: who has
  control, then what a click does. "Purge sequence has control. Click to take control."
- A click on a symbol that another controls sends nothing. Its icon flashes, and the
  tooltip says who has control for 3 s. A typed value stays in its field.
- When another takes a symbol from you, a ring stays around the icon until the person
  points at it. It never blinks without end.
- Nobody in control draws no icon. The Controls lens shows an empty box there.
- While a person edits, the icon does not say who has control. A gray control glyph in
  its box shows where the icon sits. It shows on a selected symbol, and always where a
  person placed it, so the drawing stays clear. A click on it selects the symbol.
- A symbol whose **Control icon** is off shows it in two cases only: in the Controls
  lens, and for 3 s after a refused click. It then takes no room, so it moves nothing.
- An icon that nobody placed goes to the first clear spot next to the readout or the
  body. It never moves another item or a line, and its spot is not stored. A drag places
  it like any other item.
- The legend uses the same icons, with absolute control on a line of its own. Pointing
  at an icon marks its line, and pointing at a line keeps only its symbols bright. A
  click on a line's icon takes or returns all of its symbols. A click on its name opens
  the color picker. The legend hides while the schematic is edited, since nobody can
  take control then.
- The context menu of a symbol holds Take control, Take absolute control, and Return
  control. The control button of the schematic takes everything. While the schematic has
  control of any symbol, the button shows that, and a click releases all of them. The
  button hides while no symbol sends commands and the schematic has no control.
- A control cell of a table follows these rules. Its icon keeps its room beside the
  control, and the same room on the other side, so the control stays still in the middle
  of the cell. A cell has no **Control icon** switch, and a table has no legend.

## What a control shows

- The field of a setpoint, a select, or an input shows what a person asked for. Under a
  line, a smaller value, 13 px at 450 in gray l9, shows what the device reports. It has
  no word beside it and no hover text. Rejected: the words "Now", "Device", and
  "Reported by the device", also as hover text, and a large reported value, because the
  asked value is the one that a person works with.
- A gray check (l8) follows the reported value while it is what was asked for. No check
  shows while a person types or while the two differ. It comes after the value, so the
  value starts at the edge of the one above, and a check that goes moves nothing.
  Rejected: the check before the value, a channel icon in its place, and no icon.
- The sample of a sensor never lands on the asked number, so a number agrees once it is
  within 5% of the asked change. The change starts at the number that the device
  reported when the command went out. When nobody knows it, as after a reload, the two
  must be equal at the precision shown, so the check never claims too much. An entry and
  a text agree when they are equal. `command.agree` is the one rule.
- Set shows only while an edit waits. It takes its room from the field, so the symbol
  keeps its size and its lines stay in place. Only a field too narrow for both grows
  while a person types.
- After Set, a field keeps what was sent, because the reported value and the check under
  it are read against what was asked. A click on a setpoint selects the whole number, so
  the next one replaces it. Enter keeps a typed value and sends nothing. Esc in a
  setpoint, a text input, or a select drops the edit and shows the last command again.
  While a select's list is open, the first Esc only closes the list. Rejected: an empty
  field after Set, which also leaves a step with no number to start from.
- With a **Step**, a button joins each side of the field, as tall as both values. A
  press changes the edit, and Set sends it. While a typed number waits, both are dimmed
  and take no press, because a step from it has no clear start. A change of unit
  converts a step by the ratio alone: a step of 5 °C is a step of 9 °F, never 41 °F.
- A button or a select with a state channel has the strip of a readout under it: 9 px
  under a 1 px line, in the color of the entry that the device reports. The body keeps
  the color that a person picked. In a select, an entry with no color leaves the strip
  empty, and an enumeration with no colors gives no strip. Rejected: the asked state in
  the strip, because it shows a command as a fact.
- A button with a state always has its strip. With no enumeration, zero is Off and every
  other value is On. While no entry has a color, each entry other than zero takes the
  primary color, because the built-in On has none. Once one entry has a color, an entry
  with none leaves the strip empty. A button with no state channel has no strip.
- A switch has no strip. Its track takes the color of On.
- A color tints each surface of a field and colors each of its lines. The field and the
  reported value take 8% of it, over gray l1 and l0. A step button takes 20%, 30% under
  the pointer, and 40% while pressed. The border of a strip takes the color of the
  button above it, and a 1 px line in gray l0 parts the two, so a solid button and a
  state in one color stay apart.
- The side connection points of a button stay level with its face, with a strip or
  without one.
- The control icon sits under the strip or the reported value, in the middle, 4 px away,
  and takes no room. In a table it stays beside the control. Rejected: beside the name,
  and inside the reported value.
- A button whose state channel was deleted still sends, because it can be a stop button.
  It shows the deleted badge. Only a deleted command channel disables it.
- Every control and readout on a schematic and in a table has a 1 px border on every
  screen. The rest of the Console draws 0.5 px on a dense screen. Rejected: 0.5 px on a
  control.

## Presses while a command is pending

- A press on a valve, a switch, or a table's Switch sends the other command only when
  the state agrees with the newest command. If they differ, it opens the menu of the two
  commands and sends nothing.
- The newest command is the value just sent from here, until its command channel reports
  it, another takes control, or 5 seconds pass. After that, it is the value that the
  command channel reports.
- A sent value never shows as the state.

## The wait for a device

- After a person presses a control, a light goes round its outline until the device
  responds. It starts after 0.2 seconds, so a fast device shows no light, and stops 5
  seconds after the press. A second press gives it 5 seconds more, with no gap.
- It shows only for a press by the person at this Console. A command of an automation or
  of another person shows only the real state. It ends when another command follows on
  the channel or when another takes control, because the device then answers another
  command. It also ends when a person picks another channel for the control, because the
  command never went there. A press is not kept: a schematic that a person opens again
  shows no light for it.
- The device has responded when the state agrees with what was sent ("What a control
  shows"). The state of a button agrees when it is on. A release of a momentary button
  ends the wait. A control with no state channel shows no light.
- A yellow warning badge, "Not applied", shows after 5 seconds only when the value did
  not move toward the target: a number that moved at most 5% of the asked change, or the
  same entry or text as at the press. A number on its way shows nothing. A valve that
  reports only Open and Closed and takes longer than 5 seconds shows the badge until it
  arrives. The badge goes when the value arrives, or with the next command. It is not in
  the list of lost data, because the data is there.
- The light follows the line of the body: every arm of a valve, the track of a switch,
  the button without its strip, the whole field of a setpoint, a select, or an input,
  and the box of any other symbol. It is the color of the part. With no color, a symbol
  that is a drawing, such as a valve, has a light in the color of its lines, and any
  other control has one in the primary color. On a filled button it contrasts with the
  fill. The outline of a valve or a switch and the lines of a colored field turn gray
  under it, so the light stands out. Nothing moves and nothing changes size.
- Only `stroke-dashoffset` moves. WebKit gives an element that animates its opacity or
  its transform a drawing layer of its own, which blurs a schematic above 100% zoom.
  With reduced motion, the light is a still line round the whole outline.

## Control cells of a table

- Four cells send commands: Button, Switch, Setpoint, and Select.
- A control follows "What a control shows". Its cell is low, so what the device reports
  stands to the left of the field, with its check, and a button and a select have the
  slim bar of a table readout under them in place of the strip: 3 px tall, 2 px under a
  24 px control. A command never shows as the state.
- A cell too narrow for the state or the units leaves them out, because a cut number can
  read as another number. A setpoint shows its state only where a typed number of six
  characters also fits whole beside Set, and its units only where that number fits whole
  beside them. Both widths follow the size of its text. Its step buttons go first, so a
  new step never hides the state. A change of type, and an edit or a paste that makes a
  cell need more room, such as a step or a larger size, widen a column that is too
  narrow. A fill widens it at most to the width of the column that it repeats.
- A select too narrow for the name of its state keeps its bar, so the color still shows.
- Units step aside while a person types, so the number has the room.
- The light of a wait goes round the control, as on a schematic, and "Not applied" shows
  in the corner of the stale badge, beside it when both show. A setpoint too narrow for
  its state still waits for it.
- Set shows only while an edit waits, also an edit that repeats the last command, so a
  person can send it again. It sends the number that the person typed or saw at the
  press, and nothing when the text is not a number.
- A switch rests its knob in the middle while its state is not known, and a click asks
  for Off or On. During a hold, the knob moves across, and a release before the end
  moves it back.

## Units

- A unit on a screen is part of the schematic, table, or plot, and only a person who can
  edit it can change it. A pick changes only that readout, cell, or axis, never the
  channel. In view mode a unit is plain text.
- A readout, gauge, tank, setpoint, or cell follows the unit of its channel, which the
  form shows as Auto. The list holds only the units that the channel converts to, by
  their symbol and full name. A channel with no known unit has a free text field, and
  its text converts nothing.
- A pick converts the redline, the range, and the nominal rate of the item in the same
  edit and the same undo, so its color and level stay.
- A number that does not convert shows in its own unit, with no level and no redline.
- A converted number always shows its unit, also in a narrow cell and beside a
  sparkline, where other numbers leave it out.
- The right-click menu shows Units only when the selected items convert to one another.
- The unit of a plot axis: `plots.md`.

## Readouts

- One symbol, the Readout, shows any channel: a number, text, or the name of an entry
  when it has an enumeration. The channel's type picks between them, so the form asks
  for no kind. Never add a symbol for one kind of content.
- A new readout uses the Readout text style, 16 px at 500, in a 28 px box. The box and
  the units follow the size of the number: at 16 px the units are 14 px, in gray l9,
  with no divider before them. A readout beside a symbol has no text style, so it is
  always 16 px. A button, an input, a setpoint, and a select keep the five size steps.
- The number, the word, and the text are gray l11, unless the readout has a text color.
- With no data a readout shows two dashes, never a blank box. They are gray l9, or on a
  fill the quiet color of its units. While no command is known, the field of a setpoint
  and of a text input shows them as its placeholder. Empty text that was sent is a
  value, so that field is blank. On a schematic, the reported value under either stays
  blank with no data.
- The color of a name's entry fills the strip under the box, and the person's fill,
  stroke, and text color always stay. An entry with no color leaves the strip empty. An
  enumeration with no colors has no strip. The box is as wide as the longest name, so it
  stays still when the state changes, and the name sits in the middle.
- A number and its units sit together in the middle of the box, with no divider. The
  readout centers the longest number of the last 10 seconds, counted in digits before
  the decimal point, so the decimal point stays still between 9.99 and 10.01. A minus
  sign takes no part in the centering.
- The text of a text channel sits in the middle of the box. Text wider than the box
  starts at the left and fades at the right.
- The width of a readout covers the whole box, units included, so two readouts with one
  width are equally wide. With no width set, the box holds four digits in total,
  decimals included: 8888, 888.8, or 88.88. A percent holds 0 to 100, and a readout
  beside a symbol holds the range of its rate. Scientific and engineering notation hold
  a two-digit negative exponent instead. The box keeps its decimals and grows for a
  longer number. A number too long for a width that the user set drops its decimals
  first, rounded, and gets them back 10 seconds after the last long number. The box
  grows only when the whole digits do not fit. A readout never hides a number behind a
  marker and never changes its notation.
- A number that matches no entry shows as the number and the unknown badge, never the
  word Unknown, so an operator reads what the device sent. With no data the box shows
  the dashes and has the badge.
- With an enumeration or a text channel, the number's fields and the Redline tab hide.
  Their stored settings stay.
- The side connection points of a readout stay level with its number, with a strip or
  without one, so a strip never bends a line. The bottom point sits under the strip.
- Redline bands show in a 1.5rem strip under the box, and the box's bottom corners turn
  square. Each band's range is its color at 22%. A 2.5 px pointer in gray l11 shows
  where the value is, with a gap of gray l1 on each side. In good values the strip shows
  nothing else. In a band that has a color and is not normal, the whole strip takes the
  color of the band, and the good values stay visible at 60% of it. So a value under a
  low limit is as easy to see as one over a high limit. More than 2% past an end of the
  strip, an arrow takes the place of the pointer; the 2% keeps the noise of a sensor at
  0 from flickering it. The number and the box never take a band's color. Rejected: a
  fill that ends at the value, because a value far under a low limit then shows almost
  no color; an arrow or a word at the corner; and the limits as numbers or thin lines.
- The strip covers its limits, not the values from 0: it reaches past the first and last
  limits by 35% of the range between them, or as far as one limit is from 0. A redline
  with no low limit and no threshold under 0 still starts at 0. The lowest band under a
  normal band is a low limit, so it holds every value under it, in the tint of a cell's
  sparkline too.
- On a smooth scale the zones blend, but the strip out of bounds takes the band's own
  color.
- The good values are those in a normal band or in no color: a band with no color, and
  with no low limit, the values below the first band. So a green band that is not marked
  normal turns the whole strip green, as v0.62 filled the whole box. Rejected: a fill up
  to the value when no band is normal, because a low value in red then shows almost no
  color.
- A flashing band dims the strip to 25% over the box for the second half of each second,
  never the pointer or the number, and every flashing readout dims on one shared clock.
  A stale value does not flash: its strip and pointer stay in place and keep their
  colors.
- A table cell shows its bands the same way in a slim bar: 3 px tall with round ends, 4
  px above the bottom of the cell and 16 px in from each side, with gray l3 under the
  zones. The pointer stands out 2 px past both edges. The cell keeps its height, and the
  number stays level with the number of a cell with no bands until it would touch the
  bar. A sparkline ends above the bar. The cell keeps the fill that a person picks.
  Rejected: a fill of the whole cell, because the number is hard to read on it, and the
  strip of a readout, because many of them in one table hide the values past a limit.
- In a table cell, the color of a name's entry fills the slim bar from end to end. The
  name and the units stay level with a number until they would touch the bar. A visible
  sparkline hides the units, because the number then has no fixed place beside them. A
  cell has no unknown badge: a sample that matches no entry shows as its number. With no
  data it shows the dashes of a readout, and so does the state beside a setpoint or a
  select.
- A table cell shows the stale badge as a 14 px tab in its top left corner, on a solid
  background, and the text keeps its color and place. The badge moves to the top right
  corner in a cell whose reading starts at the left. It is smaller than the badge of a
  symbol and stays inside the cell, because the cell beside it is another value. A cell
  with a deleted channel says so and has no stale badge. Rejected: a staleness color,
  because it looks the same as a color that a person picks or a redline.
- Each band has a Normal toggle, off by default, on a schematic and in a table. A band
  with a color that is not marked normal marks its values as off nominal.
- A symbol that names its state through an enumeration can show that state in a readout,
  such as Open or Closed: a valve, a pump, a switch, a contact, a light, or a custom
  symbol. A pump or compressor that reads a rate shows the rate. The readout is the box
  and the text of the Readout symbol, never a look of its own.
- The word is the name of the entry that fills the body, from the same reading and the
  same match, so the two never disagree. With no data the box shows the dashes, never
  Closed, and the symbol's one badge shows that the data is lost. A reading that matches
  no entry shows as its number.
- A built-in symbol reads 0 and 1 with a tolerance. When a person picks an enumeration
  with other values for it, the form stores an exact match, so each entry shows its own
  name.
- A readout starts on the side of the body away from the actuator, and it turns with the
  symbol. A person moves it as any item around a symbol.
- The readout of a valve's state and of a rate shows by default. Every other readout
  hides by default, because the motion or the fill of the symbol shows its state. Show
  readout on the Telemetry tab changes it. A node stores a choice only when it differs
  from the default, so the default changes in one place, `showsReadoutByDefault`. A pump
  sets its units, precision, and notation there too. A symbol with no channel, a local
  state, or only a command has no reading, so it shows no readout.
- Lines do not route around a readout, because its width can change with live data.
- The rotate button of a selected symbol keeps clear of its label and its readout.

## Gauges and scales

- A gauge and a scale are one instrument: a scale is the gauge laid out straight, and
  one form edits both. The ring covers 240° of a circle at first, and 180° or 270° when
  a person picks it. There is no bezel and no needle hub. Put the name above. The
  readout is in the middle of a ring, or between the name and the bar of a scale.
- The readout tells the value, and the track tells how close it is to the limits. So a
  new gauge has no color, and the readout never takes the color of a band.
- With only a redline, the zones show at 22% in the colors that the person picked, the
  good zone too. A pointer in gray l11 shows the value, with a gap of gray l1 on each
  side. Out of bounds the whole ring takes the color of the band, as in the strip of a
  readout, and the good values stay at 60% of it.
- With only a color, the track is gray l4 and fills from zero to the value, or from the
  end nearest to zero. With no color and no redline the fill is gray l9.
- With a color and a redline there are two tracks: the limits outside, the color inside.
  On a scale the limits are on the side of the target, and the color is on the side of
  the numbers. Out of bounds only the limits change, so the color never goes away. A
  color with no alpha has no track, and the limits take its room.
- A target is a blue triangle outside the track, always at the target. While the value
  is away from it, a 2.5 px line joins the two. The symbol keeps the room for it, so a
  target that a person adds moves nothing.
- More than 2% past an end, the track stops short and an arrow takes the rest. The
  readout stays true.
- With no data the track is empty and the readout is two dashes. Old data keeps its
  look. Both have the badge of every symbol beside the name.
- When zero is not an end of the range, a tick and a `0` mark it.
- The ends of a track are round by 45% of its width, at most 5 px. Breaks between zones
  are square.
- There are five sizes. The size sets the readout, the unit, the track, and the built-in
  text style of the name. A name with a style that a person picked keeps it. Each track
  has its own width field, which is Auto until a person types one.
- A gauge shows the numbers of its two ends, and a scale shows all its numbers, right of
  a standing bar or under a lying one. The smallest two sizes show none. A scale drags
  to any length along its bar only, and its rotate button lays it down or stands it up.
- Rejected: a line that turns into a triangle for the target, a color painted over the
  limits on one track, a gray good zone, an empty gray track for a clear color, a clock
  icon of its own for old data, and the name in the gap of the ring.

## The level of a tank

- A tank can show its level on a scale, in a readout, or both. Each has its own switch,
  both are off on a new tank, and one never moves the other. The tank keeps its look.
- The scale belongs to the tank: it moves and resizes with it. A 3 px bar stands 5 px
  outside the wall, as tall as the liquid, with its ticks and numbers away from the
  tank. It is on the right, or on the left when a person picks that.
- The bar shows the limits in their own colors. The target sits on the ends of the
  ticks, on the side of the numbers, and its arrow points at the bar. It takes no added
  room, and with no ticks it sits right beside the bar.
- The scale leaves out a number that a pipe crosses. A person can turn all its numbers
  off on a crowded schematic, which takes the scale from about 40 px to 15 px.
- The readout is an item of the tank, in the same box as every readout. It starts in the
  center, with the scale on or off, or above a tank that is less than 100 px wide. It
  snaps as the readout of a symbol does, and also over and under the scale. With the
  scale off, the limits show in a strip under it.
- A jacket shows no scale and no readout.
- The scale symbol stays, for a value that belongs to no tank.
- Rejected: an arrow that rides the level, and a readout with no box.

## Lenses

- The lens picker is three buttons, All, Active, and Controls, first in the controls at
  the top right. It hides while the schematic is edited, and no lens applies then.
- Active keeps open and running symbols, moving lines, and readings that are off
  nominal. The rate of a pump alone never makes it active. Controls keeps every reading,
  a sensor whose readout hides and a tank that shows its readout or its scale included,
  and each symbol, button, and input that can send a command and is not disabled.
- Everything else fades, other tanks included: to 25% over the canvas at a saturation of
  0.45, over 160 ms. A fade keeps the hue, and never recolors, moves, or hides a part. A
  faded part stays solid, so no line shows through it.
- Stale, missing, and deleted data never fades, except while a person points at a line
  in the list of causes ("Why data is lost").
- A part brightens at once, and fades only after one second at rest.
- A part under the pointer shows at full strength.
- A pointer on a button previews its lens after 120 ms, then at once on the next button.
  A click keeps it, and the highlight stays on the kept lens. A touch previews nothing.
- Escape returns to All. The controls stay shown while a lens other than All is kept.
- The kept lens belongs to the window, never to the schematic.

## Sensors

- A transmitter is the flowmeters' round steel head, on what it really sits on: a tap, a
  thermowell, a probe through a gland, two impulse tubes, or the flange on a top nozzle.
  A switch has a square head, and its window shows the contact.
- An inline sensor sits on the pipe wall. The pipe continues under the sensor, and its
  tap stays on the wall when the sensor changes size.
- A differential pressure transmitter has two independent inputs. A pipe ends at its own
  port and narrows into that impulse tube. A connection line meets the tube directly.
  Either input can take either kind of line, at its own width. The medium tints both
  tubes at 10%, as a pipe at rest.
- A sensor on a body (a beam, a shaft, a wall, a valve stem) draws a short stub of the
  body, in a darker steel than the sensor, with wavy ends where it breaks off.
- Steel is in the theme's grays: gray l4 with a gray l6 edge and a gray l8 lit line, and
  gray l2 with a gray l5 edge and a gray l7 lit line for a body.
- A sensor that measures a value holds it in a number state. Its display bar fills from
  the left over the state's range, in the node's color, over a quiet gray track. With no
  value, only the track shows. A displacement sensor's core moves 4 px each way from its
  middle with the value.
- A process or position switch reads the switch enumeration and takes no command. A
  process switch's contact is open while normal and closed when tripped. A position
  switch's light is an outline that fills while made. Both take the color of the state's
  entry.
- Impulse tubes, a current sensor's wire, the fitting under a sensor, and the display
  bar take the node's color. Nothing else on a sensor does.
- An instrument bubble is the tag form of ISA 5.1: the head's housing grown to hold the
  tag, shaped by where its function lives. A circle is in the field, a circle with a
  line is on the main panel, a circle in a square is in a DCS or PLC, a hexagon is in a
  computer, and a diamond in a square is in a safety system. Each host is its own
  built-in.
- The node's label is the tag, on the bubble's face, on one line. A new bubble starts
  with its label inside and a tag such as PT 101. The face holds a tag of that size at
  the default label size. The panel bubble's line runs under the tag.
- A built-in opts in to a label inside its drawing, as a tank and a box hold theirs.
  Change symbol to a bubble moves a default name that nobody placed inside it and keeps
  a written name above. A label inside a node that cannot hold it, such as a tank's
  changed to a valve, draws above the node.
- A field bubble joins its process through a connection line to the top of an instrument
  tap, the tap's handle 3, and the line stops at the top of the tap.

## Test stands

- A test stand part draws the real machine, simplified, at its real proportion: a thrust
  chamber with a contraction ratio of 4.7 and an expansion ratio of 12, a composite
  bottle at 1:3, a steel bottle at 1:6, and a stack at 1:21.
- Steel is in the sensors' grays. The node's color shows only where a medium is inside:
  propellant, gas, or a fluid. A part with two propellants fills both in that color.
  Burning gas is in the theme's grays.
- A line ends under the body. A port into a vessel's wall, such as an igniter's chamber
  or a chiller's evaporator, opens it through 5 px fillets, as a pipe meets a tank. A
  casing that is its pipe, such as a turbopump's housing, joins its pipe through 3 px
  fillets, as a pump's does. A pipe into a cabinet crosses its steel to the part inside.
- The thruster keeps the box it had before, with its injector end and its axis where
  they were, so a stored position keeps its meaning. The longer engine reaches past the
  box downstream. It keeps a fuel port on each side of its manifold, as it had. One port
  feeds the manifold, so once a pipe holds either one, the spare port closes. Its handle
  stays, so a pipe can still open it; a wire does not. With no pipe on either, both draw
  open.
- The thruster, a gas generator, an igniter, and a solid or hybrid motor read the switch
  enumeration, with Turn off and Turn on and no click. While on, the chamber burns, a
  plume shows past the exit, and an igniter's spark jumps. A flare stack reads the
  switch enumeration with no command, and its flame shows while lit.
- A machine that runs reads the pump enumeration and clicks to start and stop, as a pump
  does. While it runs, its moving part and its heater draw in the theme's brightest ink.
  A casing that is its pipe, on a turbopump's pumps and an axial fan, takes the color of
  its state and fills while it runs, as a pump's does.
- A quick disconnect and an axial fan are line parts. A quick disconnect reads the
  switch enumeration, on while mated, and takes no command. Mated, its halves meet, its
  poppets stand open, and it fills at 40%, as an open valve does. Demated, the halves
  stand apart, each poppet seals its face, and its medium tints it at 10%, as in a pipe
  at rest.
- A linear actuator holds its position in a number state. Its piston, rod, and rod eye
  move 9 px each way from the middle with it.
- Rotors, fan blades, couplings, flow, and sprays stay still until a state turns them.
- A vehicle, a thrust stand, a purge panel, an umbilical plate, a bank of bottles, and a
  spray header are containers of built-ins, not built-ins.

## Vacuum and cryogenics

- A vacuum has no color. A vacuum space has a hollow wall, gray l7 as the wall of a
  vacuum line, around an inside of gray l1, and its flanges take the same gray. The
  node's color shows only where a medium is: helium in a cold head, nitrogen in a dewar,
  or the mixture in a dilution unit. A part with two media fills both in it. The coolant
  tube of a radiation shield and the condensing line of a dilution unit tint at 10%, as
  a pipe at rest does.
- Solid parts are steel in the sensors' grays: plates, shields, magnets, and housings.
  Frost is the theme's brightest ink at 20%.
- A port opens a vessel's wall through 5 px fillets, as a tank's does. A flanged port
  meets its line at the seam of its flange pair, as a radar does. A blind port stands 12
  px out of the wall to the seam of its blind flange, as a tank's does.
- Pipe ends apply to the helium fittings on a cryopump and the nitrogen neck on a cold
  trap. Both symbols draw their own flanges on the vacuum ports.
- A cryopump, an ion pump, a leak detector, and a cold head read the pump enumeration
  and click to start and stop. While one runs, a cryopump's arrays frost, an ion pump's
  cells glow, and the leak detector's turbo and the cold head's displacer draw in the
  brightest ink.
- A residual gas analyzer, a bake-out heater, a temperature stage, a heat switch, and a
  dilution unit read the switch enumeration and click to turn on and off. While on, a
  heater draws in the brightest ink, the analyzer's filament glows and its spectrum
  lights, and helium fills a heat switch's gap. Its capillary keeps the node's color.
- A superconducting magnet reads the switch enumeration with no command. While it
  carries current, its field shows and its persistent switch's heater is lit.
- A vacuum gauge holds its reading in a number state. Its display lights from the left
  over the state's range. One gauge serves Pirani, ion, cold cathode, and capacitance.
- A bake-out heater is a line part: its jacket wraps a pipe of any width.
- Nothing moves yet: a displacer, a turbo, boiling nitrogen, and flow stay still.
- A dilution refrigerator or another cryostat is a container of built-ins: stages, a
  cold head, a heat switch, and a dilution unit. Its vacuum can is a sealed wall and its
  stage cooled shields are shield walls. A chamber with its pumps is a container too.

## Flowmeters

- A flowmeter's body is its pipe. The pipe walls swell into a short spool around the
  part that measures, through 3 px fillets, and meet the walls of its pipe at any width
  and scale while the body holds them. On a node scaled below that, the walls narrow to
  what the body holds: below about 70% on a default pipe, or about 47% for the ring
  piston and the venturi. Each kind reads by its inside: coils, a rotor, a bluff bar, a
  sound path, a heated tube, oval gears, a ring piston, a float, a cone, or a
  restriction.
- Every meter but the rotameter carries the sensors' round steel head. Its display bar
  fills from the left with the flow, a number state, over a quiet track. The orifice,
  the flow nozzle, and the venturi run two impulse tubes from taps up to a capsule block
  under the head.
- A Coriolis meter's line climbs through a bent tube as wide as its pipe while its bends
  hold it. On a node scaled below that, about 83% on a default pipe, the tube narrows to
  its bends, so it never folds over one or leaves its housing. A venturi is the pipe
  itself, narrowing to a throat.
- A rotameter stands upright at the default orientation. Its pipe runs in at the bottom,
  at handles 1 and 4, and out at the top, at handles 2 and 3. A rotation turns it as it
  turns every symbol, so a float sensor stored with a rotation lies on its side until it
  is turned back. Its float rises 22 px from its seat over the range of the flow. A
  variable area meter's cone moves 7 px downstream over that range.
- Rotors, gears, the ring piston, vortices, sound pulses, and flow in a meter stay still
  until a rate state turns them.
- A meter keeps the box it had before, 71 by 36 units, or 72 by 36 for the oval gear and
  the orifice, with its pipe through the middle, so a stored position keeps its meaning.
  The ultrasonic and thermal mass meters take the general meter's box. On a pipe wider
  than 10 px a meter grows with the pipe, as a valve does.
- The general, electromagnetic, turbine, vortex, ultrasonic, thermal mass, variable
  area, and flow nozzle meters share one box and the ports of their pipe, handles 1 and
  2, so a change of symbol between them moves no pipe on those handles. Every other
  meter sets its own ports, so a change to or from it moves the pipe ends.
- A meter's walls and bore run 1 px past each port, over the end of its pipe, so the
  pipe joins the meter with no seam.
- The medium tints a meter's bore at 10%, as it tints a pipe's bore at rest, and the
  walls take the node's color. Steel is in the sensors' grays.
- A meter has no flange face of its own. A flanged pipe draws the whole flange at a
  meter, just past the fillets of its spool, as it does at every symbol but a valve.
- `flowmeter_pulse`, `flowmeter_positive_displacement`, and `flowmeter_float_sensor`
  keep their names and draw a vortex, an oval gear, and a rotameter meter. The toolbar
  calls them Vortex, Oval gear, and Rotameter, and calls the nozzle Flow nozzle.

## Heat exchangers

- An exchanger is cut open: one medium sits inside the other, and the outline names the
  kind. Thirteen kinds, in the Heat exchangers group: general, U tube, fixed tube sheet,
  floating head, plate and frame, plate fin, spiral, kettle reboiler, coil in a bath,
  jacketed vessel, pipe in pipe, air cooler, and ambient vaporizer. The heaters come
  after them.
- A shell and tube exchanger is a channel head of the tube side, flanged to a shell of
  the shell side, with three U tubes or six straight tubes and four baffles inside. The
  tube side's nozzles leave the head's barrel, and the shell side's leave the shell.
- Shells, heads, baths, jackets, and headers are vessels: a port opens the wall through
  5 px fillets, as a tank's does. Liquid tints a vessel at 30% up to a level line, and
  gas at 10%. A passage that carries a medium (a tube, a coil, a plate's channel, a
  spiral's winding) tints its bore at 10%, as a pipe at rest does.
- Both media take the node's color, as a part with two media does elsewhere. The pipes
  on the nozzles show which medium is on which side.
- A plate and frame exchanger flanges its four ports itself, as the board draws them.
  Its pipes draw no ends look there, and its node takes no ends.
- A kettle's weir holds its liquid over the tubes, and the liquid past the weir stands
  lower. Condensate fills the lower half of its steam head. Bubbles stay out until a
  state shows it boiling.
- The spiral's two center passages meet their windings at the same width. They pass over
  the other turns with 3 px of clearance on each side at scale 1. The turns and gaps
  narrow as the symbol shrinks, leaving at least 1 px inside each tube. The spiral and
  bath coil show fewer turns when the walls would overlap. Their ports stay in place.
- The spiral, the coil in a bath and the general exchanger taper each passage to the
  width of its own pipe over the last 6 drawing units.
- A vaporizer's line is liquid up to the bend between its second and third legs, and gas
  past it. Frost, the theme's brightest ink at 20%, covers the first leg and the top
  half of the second.
- An air cooler reads the pump enumeration and clicks to start and stop. While it runs,
  its fan's blades draw in the brightest ink. Every other exchanger shows no state.
- Steel is in the sensors' grays, and a part that holds no medium, such as a plate fin's
  core or a spiral's rim, is Line gray.
- `heat_exchanger_general`, `heat_exchanger_m`, and `heat_exchanger_straight_tube` keep
  their handle keys and the boxes they had, 66 by 66 and 199 by 48 units, with the
  center of the drawing in the middle of the box. `heat_exchanger_m` draws the U tube
  with its head on the right, where the M's tubes met their pipes. A kept handle with no
  nozzle on the drawing sits at the apex of a head, on its axis. The toolbar calls them
  General, U tube, and Fixed tube sheet.

## Control

- Control hardware and safety devices are the Control hardware group: DAQ chassis, DAQ
  module, PLC, remote I/O node, network switch, computer, emergency stop, interlock,
  stack light, light, beacon, horn, arm switch, safety controller, and guard switch.
- Hardware is solid steel, seen from the front at its real proportion, in the sensors'
  grays. A module's face is a step lighter: gray l5 with a gray l7 edge and a gray l9
  lit line.
- Words on a face are part of it and keep their own type. What a device prints by a lamp
  or a port, such as RUN, ERR, OP, or a module's AI, and a display, are in the code
  face. A legend that names a choice or a service, such as SAFE and ARM, and the
  interlock's I, are in the sans face, spaced out. The theme styles every text, so a
  word sets its fill and type in its own style.
- A wire ends in a jack on the steel, and each jack, terminal, and port is a handle.
  Every jack draws its plug, since a built-in does not know which handles hold a line.
- A lamp is gray l7 while off. Lit, it takes the color of IEC 60073: green is success,
  amber is warning, and red is error. Safety paint keeps its standard colors in both
  themes: the red of an emergency stop on safety yellow, and a safety controller's
  yellow face.
- Hardware reads the switch enumeration, on while it runs, and takes no command. While
  on, its status lamps and display words light. The point lamps of a PLC and of a remote
  I/O node stay dark, since they would show states that the device's state does not
  hold.
- A safety device reads the switch enumeration and takes no command. It is on while it
  trips: an emergency stop while pressed, a guard switch while its door is open, and an
  interlock or a safety controller while it trips. An arm switch is on while armed, and
  a horn while it sounds. With no state, each draws its normal state.
- An emergency stop is a red mushroom on a yellow collar, seen from the side. Released,
  its head stands high over a green band. Pressed, it drops onto the collar.
- A guard switch's door and tongue stand 14 px away while open. Its lamp is green while
  closed and amber while open. An arm switch's key turns 45° to SAFE or to ARM, and the
  chosen side is bright. An interlock and a safety controller are lit while they permit.
- A stack light has red, amber, and green tiers from the top down, and each tier reads a
  light state of its own. A dark tier shows its glass at 40% of its color.
- The light is one tier of a stack light. Its glass is tinted in the color of its state
  and glows while on. It keeps its 64 unit box, with its drawing centered in it, and its
  four handles: the sides of its glass, the top of its cap, and its foot.
- A beacon reads the light enumeration. While on, its amber dome glows and its reflector
  shows. A horn's waves show while it sounds. Both stay still until a rate state can
  move them.
- A DAQ module draws 8 channels and a network switch 8 ports. A count of channels or
  ports would need a stored property, so each has one size.

## Power

- Power devices are their own toolbar group, after the control hardware: battery, BMS,
  battery cycler, DC power supply, electronic load, inverter, DC-DC converter, load
  bank, contactor, circuit breaker, drawout breaker, disconnect switch, fuse, utility
  source, transformer, bus, ground, UPS, drive, power meter, insulation monitor, and
  electric machine.
- A device is a steel case in the sensors' grays, with a dark window that holds its IEC
  60617 mark. Its conductors, windings, and bus bar draw in the node's color, 2 px wide
  as a line with no tube, so a wire meets them with no step. Each end of a conductor is
  a handle.
- Where the board tints the two sides of a converter or a transformer in two media, both
  take the node's color until color inheritance arrives.
- A device reads the switch enumeration, on while energized, and takes no command. The
  marks and words in its window take the color of its state, on or off. While on, the
  window, or a power meter's face, tints at 22% of that color, and a fan's blades draw
  in the theme's brightest ink. While off, the window has no tint. Fans stay still until
  a rate state can turn them.
- A contactor and a circuit breaker take Turn off and Turn on and a click, as a valve
  does, and are on while closed. A disconnect switch is worked by hand and only reports.
  Closed, a blade lies on its axis. Open, the blade swings up 32°. Both sides keep the
  node's color. A contactor's coil fills in the brightest ink while on, as a valve's
  actuator fills.
- A fuse is on while blown: its element parts at its neck and keeps its color.
- A battery holds its state of charge in a number state. Its charge fills from the left
  over the state's range, and the line along its front moves with it. Its negative end,
  positive terminal, and sense harness are handles. A cycler has its AC side on the left
  and the positive and negative of its DC side on the right.
- A drawout breaker's plug-in contacts reach 11 px past its case, under the chevrons of
  the one-line standards.
- A utility source, a transformer, a bus, and a ground show no state.
- A ground's earth bars draw in gray l9, as the board draws them, and do not take the
  node's color.
- A count or a quantity would need a stored property, so each draws one: a battery of
  four cells, a load bank of three steps, a meter of kW, and a bus with one incomer and
  four feeders.

## Agitators

- Agitators are the Mixers and agitators group, after the heat exchangers: pitched blade
  turbine, propeller, flat blade turbine, paddle, gate, anchor, helical ribbon, sawtooth
  disperser, two impellers, side entry, and inline rotor stator. The static mixer, a
  line part, comes last. A jacketed reactor is a vessel with an agitator on it, not a
  built-in.
- An agitator is its own symbol on a vessel's nozzle. Its one handle, "4", is where a
  pipe meets the flange it stands on. A pipe joins it to a tank's nozzle as a pipe end
  does: drag from the handle onto the wall or onto the nozzle. That short pipe is the
  nozzle's neck, and it runs straight when the handle stands over the nozzle.
- An agitator dropped or dragged with its handle within 20 screen px of the wall it
  faces joins that wall in one undo step: it takes a free nozzle or default point there,
  or forms a nozzle as a pipe end does, moves to stand one grid step out from it, and a
  neck pipe joins the two. A nozzle in use leaves the agitator where it lands.
- The drive stands on the flange: a stool with a window on the shaft, a gearbox, and a
  motor with ribs and a fan cowl, in solid steel in the sensors' grays. The flange pair
  takes the node's color and fits the width and scale of the neck's pipe. The agitator
  draws its own flange, so the pipe draws no ends where it meets it.
- An agitator draws the board's agitator at half its size: its box, the box agitators
  had before, is half as wide as the board's 140 px vessel. Its impellers take the
  board's sizes and depths in a vessel of the board's proportion, 180 by 140 and 210 by
  120 for two impellers, that reaches the bottom of the box. The flange keeps its full
  size, as every flange does. Strokes keep their width on the page: the shaft 1.5 px and
  the bars of anchors, gates, and ribbons 2 px. A person scales the agitator to the
  vessel it stands on.
- Each kind reads by its impeller, in gray l9: blades behind the shaft at 65%, and each
  blade in front over a 1 px edge in the ground. Anchors, gates, and ribbons follow the
  wall 5 to 7 board px in from it. The shaft is gray l9 at 80%: 3.9:1 on a blue liquid
  in the dark theme, and 3:1 in the light theme. A side entry agitator is a propeller 18
  px past the wall, with its drive outside.
- An agitator reads the pump enumeration and starts and stops with a click. While it
  runs, its impeller draws in the theme's brightest ink, and the drive stays steel. A
  white fill on a built-in draws in the theme's brightest ink, as a white stroke does.
  Impellers stand still at a 24° turn until a rate state can turn them.
- Wall baffles are left out, since an agitator does not know where its vessel's wall is.
- Each agitator keeps a box that holds its shaft and impellers: 87 units square, and 88
  by 86 for `agitator`, the boxes agitators had before. Handle "4" sits where it sat on
  `main`, at the middle of the box's top (0.5 and 0.01 of the box for `agitator`, 0.51
  and 0.02 for the other old names, 0.5 and 0.02 for the new ones), so a stored agitator
  keeps its shaft and impellers in its tank. The drive stands above the box. A side
  entry agitator's box reaches right into its vessel from a handle on its left edge. A
  pipe that leaves a handle on the face behind it, into its own symbol's box, as the
  neck does, leaves by the plain stub and runs straight. A pipe from a handle inside a
  symbol, as on an actuator, still runs clear of the symbol.
- `agitator`, `propeller_agitator`, `flat_blade_agitator`, `paddle_agitator`,
  `cross_beam_agitator`, and `helical_agitator` draw the pitched blade turbine, the
  propeller, the flat blade turbine, the paddle, the gate, and the helical ribbon, and
  keep handle "4".
- The inline rotor stator, `rotary_mixer`, sits on a line and draws as a pump does: a
  round casing that the pipe swells into, a ring of fixed teeth, and a toothed rotor. It
  keeps its handles "1" and "2" and its 50 by 33 unit box, centered on its line.

## Vessels

- A tank stands up, lies down, or is a sphere. A sphere fills its box, so it is a circle
  in a square box.
- Heads close the ends of a tank: at the top and bottom when it stands, and at the left
  and right when it lies down. Flat heads have 8 px corners. Dished heads are 2:1
  ellipses, a quarter of the width deep. Round heads are half spheres. A cone has a
  dished head at the top and a straight cone at the bottom, 0.9 of half the width tall,
  that ends in a 12 px flat for a drain. A tank that lies down draws a cone as dished
  heads. Heads that are too deep for the tank get shallower until both fit.
- A tank with no heads draws its corners from its border radius, as before heads.
  Properties show the border radius only while the tank has no heads, and show no heads
  and no border radius for a sphere.
- The level, its line, the fill, and the selection tint follow the outline. The level of
  a tank that lies down rises across its round section, and the level line of a sphere
  is a chord.
- The wall opens where a pipe meets it on every shape and head, and every nozzle sits on
  the outline, on heads and cones too.
- A tank with no nozzles keeps its eight default points: the middle of each side, and a
  quarter of the width in from each end of the top and the bottom, keyed "1" to "8". The
  first nozzle a tank gets also keeps each default point that holds a pipe, under its
  key, so no pipe comes loose. The free points go.
- A nozzle forms where a pipe end drops on the wall, on the side the pointer is nearest.
  It snaps to the middle of the side within 8 screen px of it, else to the 6 px grid
  while snap is on. It sits only where the wall turns at most 45° from its side, with
  its whole pipe on that run, and leaves square to the side. A 45° wall, such as a
  narrow cone, belongs to the top or the bottom.
- A drop within 8 screen px of a free default point takes that point. A drop near a
  nozzle, closer than both half pipes and two fillets, takes the nozzle: a free blind
  nozzle holds the pipe, and a nozzle in use joins its pipe in a tee. A tank's handles
  take no connection of their own, so the pen joins every pipe that ends on a tank.
- A nozzle leaves with its pipe unless it is blind, in the same undo step. A nozzle that
  holds no pipe leaves when it stops being blind.
- A blind nozzle that no pipe holds stands 12 px out of the wall, to the seam of a blind
  flange when its ends are flanged, else closed with a round cap, in the tank's color.
  Supports give way to it as they do to a pipe.
- A nozzle's own ends override the tank's, which override the schematic's. Properties ›
  Style lists the nozzles of a tank that has some, by side and then along it, each named
  by its side and place ("Top 25%"), with its pipe ends (Tank default first) and a Blind
  switch.
- When a tank lies down or stands up in Properties, its box and its corners turn a
  quarter turn. A sphere squares its box to its shorter side. A tank that lies down
  offers no cone, and takes dished heads in place of one.
- A tank that stands up stands on legs, a skirt, or lugs, a sphere on legs or a skirt,
  and a tank that lies down on saddles. Supports a shape does not take draw as the
  nearest that it does: saddles on a tank that lies down, else legs. Properties offers
  only the supports of the shape, and a change of shape writes the nearest fit.
- Supports are steel in the theme's grays, so they read in both themes: members in front
  fill gray l4 with a gray l6 edge, members behind the tank fill gray l2 with a gray l4
  edge, and a gray l8 line marks each lit upper edge. A skirt's door fills with the
  ground.
- Supports draw behind the tank: nothing of them shows inside its outline. A pipe that
  leaves the tank passes in front of them, as they give way across its width. A skirt's
  door moves clear of the pipes that leave the bottom, or hides when none fits.
- Legs and a skirt stand 18 px below the tank, and saddles 16 px. The node's box grows
  down by that much and keeps its top left, so a stored position keeps its meaning, the
  handles stay on the tank, and a bottom label sits under the supports. A resize changes
  the tank, not its supports. Lugs, and feet and base rings that reach past the sides,
  stay outside the box. Lines keep clear of every support.
- Legs have a pad 26 px above the bottom head, or 4 px above the middle of a sphere, and
  rear legs under the head braced to them. A sphere's skirt is 0.7 of its width. Lugs
  sit 0.12 of the height above the middle, at least 24 px above it so a side pipe passes
  under them, and below the top head. Saddles sit 0.28 of the length from the middle, on
  the shell clear of the heads.

## Containers

- A group with a wall is a container. The wall sets its size, so it does not fit its
  members as a group does, and a resize changes the wall.
- A part joins a container when a drag puts its center inside the wall, or a drop puts
  its top left corner there, and leaves when a drag puts its center outside, in the undo
  step of the drag or the drop. A drop of channels counts. Where walls nest, the nearest
  container wins: the one inside the most groups, then the smallest. A group with a
  layout takes and loses parts the same way. A member of any other group stays in its
  group.
- A container selects as a group does: a click takes it, its members, and its lines, and
  a double-click goes inside.
- Convert to container is on the menu of one box or one group. The container keeps the
  size the box draws at and the name of the box, and takes in each part beside it whose
  center its wall holds. It starts as a scope with the box outline.
- Properties show Wall (Sealed, Shield, Enclosure, Scope) and Outline (Box, Can,
  Cabinet, Custom symbol). A custom outline shows a Symbol picker. A pick of a wall kind
  moves a built-in outline that is the outline of the old kind to that of the new kind:
  a can for Sealed, a box for Shield and Scope, and a cabinet for Enclosure. In the
  Style tab of a selection that holds one container, Container is the first section.
- The box is a thin steel wall: a 1.6 px gray l4 line on a 3.6 px gray l6 edge, with 10
  px corners. The can hangs from a 10 px steel top plate that reaches 12 px past each
  side, and its wall is Rest at half strength, 1.5 px, with bottom corners up to 30 px.
  The cabinet is a 5 px sheet steel wall (a gray l4 core on a gray l6 edge) with 5 px
  corners and a gray l8 lit top line, filled with the ground, with a mounting plate 10
  px inside in gray l2 on a gray l4 edge, and two door hinges on the left.
- A scope has no wall: its outline draws as a dashed line in Rest at 70%, 1.25 px, with
  7 px dashes and 5 px gaps.
- A custom outline stretches to the container, and its strokes keep their width. It
  fills only the shapes that set a fill, as a symbol drawing does. A missing outline
  draws the box.
- The parts inside a container draw over the face of its outline, so a tank's level
  shows inside a cabinet or a filled custom outline.
- Where a line passes through a wall, the wall's kind sets the mark: a sealed wall draws
  a port for a pipe and a feedthrough for a wire, an enclosure draws a port for a pipe
  and a gland for a wire, and a shield and a scope draw none. A wire is an electric
  signal or a data link. Every other line carries fluid, so it takes a port.
- A port is a flange pair in gray l7 on the outside face of the wall. A feedthrough is a
  stub with a gray l7 flange and an alumina insulator that the pins pass through; on a
  plate it stands on the plate. A gland is a steel lock nut inside the wall, and a hex
  body and a dome cap outside it. Wires that pass a wall side by side, closer than their
  marks are wide, share one mark.
- Marks are computed from the lines on each layout, never stored, so they stay on the
  wall when a line or a container moves. A custom outline marks lines where they cross
  the drawn edge of its shapes, which the schematic traces as the outline draws. A shape
  inside another, such as a window in a hull, marks nothing.
- The outlines are the built-ins `outline_box`, `outline_can`, and `outline_cabinet`.
  They draw only as walls, so the symbols tab does not list them.
- A look can paint with a gray of the theme by its role: Ground, Box, Wall, Quiet, Line,
  Rest, Text, or Key, which are gray l0, l1, l6, l7, l8, l9, l10, and l11. The symbol
  editor offers it as Theme gray. A theme gray never takes the band of the theme.
- A container draws its name above its wall, from its left edge, as a symbol draws its
  label. A container with no name draws none, and shows Container in the layers panel.

## Groups

- There is one kind of group. It can stay plain, or get a label, a look, and a layout. A
  container and a tank with its accessories have none of these. Rejected: a Frame part
  beside the group.
- A group uses the standard label of a symbol, drawn inside it, above its padding, from
  its left edge. It starts as Heading, left, with a wrap width of 400 px. A double-click
  edits it. Rejected: a Title setting of its own, which looks like a second label.
- The look is a fill, a border, and one border radius for all corners, 9 px until a
  person sets one. Auto is transparent for the fill and the border, so neither has a
  switch. The radius is only in the Style tab. Rejected: a radius per corner, and corner
  handles on the canvas.
- The layout is Free, Row, Column, or Grid. Free is the default and moves nothing. The
  others keep the parts in line with one gap, 12 px until a person sets it, and align
  them to the start, the center, or the end. A grid sets its columns, and starts about
  as wide as it is tall.
- The bodies of the parts line up, not their names, so a pipe between two of them stays
  straight. A name, a readout, or a placed control icon that reaches past a body gets
  its own room, and the gap starts after it, so no name draws over the next part. A
  group inside another lines up by its frame when it has a fill, a border, or a label,
  and else by the parts in it, as nobody sees that frame.
- The order of the parts comes from where they sit, so a drag changes it. A tee is part
  of its lines, so it takes no place and does not join a layout.
- While a person drags a part, it stays under the pointer and the other parts make room.
  The drop puts it in the free place, in the undo step of the drag. A part joins by a
  drop, a paste, or a pick in the symbols tab, and leaves by a drag out.
- A layout moves only the parts of its group, and only after an edit, never while a
  person operates and never for a live value. So a group can grow over a loose part
  beside it. A part that changes size after an edit, such as a longer label, lines the
  group up again in an undo step of its own. An undo that comes at once takes back both,
  and a redo brings back both. A control keeps room for its control icon, whoever holds
  control.
- Align, Space evenly, and Straighten lines move no part of a group with a layout.
- Padding has four sides: 16 px with a fill or a border and 0 px without, until a person
  sets it. A change moves the edge, not the parts.
- With one group selected as a whole, bars on the canvas set the spacing. A bar in each
  gap sets the one gap, and the part after the bar follows the pointer. The four padding
  bars show while the pointer is over the group: a drag sets one side, ⌥ also the
  opposite side, and ⌥⇧ all four. ⇧ moves in steps of 10 px. A click opens a field to
  type the value. Each drag is one undo step. A bar moves along its edge to clear a
  connection point.
- A bar hides while a person drags a part, and for a locked group.
- A box selection that takes one group shows only the frame of the group. A dashed box
  around its parts would cross the label.
- The Arrange tab has the padding as two fields, top and bottom and left and right,
  which show Mixed when a pair differs. A button swaps them for a field per side.

## Symbol groups

- The full set has 15 groups, in this order: General, Vessels, Valves, Pumps and
  compressors, Fittings, Flowmeters, Sensors, Safety, Heat exchangers, Mixers and
  agitators, Control hardware, Power, Propulsion, Test equipment, and Cryogenics. The
  folders that a user adds come after them.
- A part goes in the group of what it is, whatever field uses it. A vacuum gauge is a
  sensor, a vacuum chamber and a gas bottle are vessels, a cryopump and a fan are pumps,
  and a vent stack is a safety part. A heater goes with the heat exchangers.
- Propulsion, Test equipment, and Cryogenics are field groups. Each holds only the parts
  that its field alone uses, such as a thruster, a dynamometer, or a dilution unit.
- Each group has its own icon, filled, in the look of the other Console icons. An icon
  can be abstract when it reads as its kind, such as the signal of Sensors.
- A code folder of drawings is not a group. Pluto lists the members of each group in one
  table, and a symbol is in one group of its set at most.

## Symbols tab

- The groups are one list down the left side of the tab, and the list scrolls by itself.
  The symbols of the picked group fill the rest. Rejected: a vertical toolbar of groups.
- The symbol search and the Full and ISO switch sit in the toolbar header, after the
  schematic's name.
- A set of symbols that a user makes is a folder, and it follows the built-in groups.
  Create folder is pinned at the end of the list. Its dialog also offers Import folder.
- A folder ends in a Create symbol cell. The editor of a new symbol has Import symbol in
  its footer.

## ISO set

- The library holds two sets of symbols: the full design, which is the default, and the
  ISO set. The symbols tab picks one with Full and ISO buttons after the search, and the
  Console remembers the pick for each schematic in its session. No setting changes the
  set of a schematic, a symbol, or a viewer.
- A symbols tab cell shows its symbol at its size on the canvas at 100%, strokes
  included, so a preview is a true miniature. Only a drawing too big for the cell
  shrinks, as a whole. Each drawing stands on the bottom of its area, so a row of valves
  shares one pipe line, and the title sits below it, clamped at two lines. The cell has
  square corners.
- The ISO set is Pluto's drawings from before the full design: 79 symbols in Vessels,
  Valves, Pumps and compressors, Fittings, Flowmeters, Safety, Heat exchangers, and
  Mixers and agitators. Each ISO group has the name, icon, and place of its twin in the
  full set. Both sets start with the General group.
- An ISO symbol is Pluto's own drawing in the symbol's color, with its closed shapes
  filled with the ground, on lines that keep the full look. A solid mark takes the
  symbol's color, a detail line and an open stroke stay unfilled, and a flowmeter keeps
  its F mark.
- An ISO symbol shows its state with a fill: its body fills at 40% of the symbol's color
  while it is open, running, or on, as a full design valve does, and is empty while it
  is not. It never turns gray, and the colors of its entries never show. A symbol with
  no color strokes and fills in the default color. Each ISO symbol with a state has a
  body that can fill, so the blades of an agitator are a closed ribbon, not a line. A
  normally open solenoid fills its valve while open and its coil while energized.
- The set adds a tank, a cylinder, and a horizontal cylinder. Each holds its level in a
  number state. Gray fills its liquid from the bottom, under a 1.5 px line in the
  symbol's color at the surface. Each keeps a tank's eight default points.
- An ISO name is `iso_` and the name of the drawing it comes from, such as
  `iso_ball_valve`. The check valve, cap, filter, and burst disc keep the names a
  release shipped, such as `iso_check_valve`. No name in the set says ISO.
- A pick of a set keeps the selected group when the set holds it, or a folder of the
  user's symbols, else selects its twin, such as Valves for ISO Valves, else General. A
  search looks through the picked set.

## Names and labels

- Each symbol, line, and group has one name. The layers panel, the header of Properties,
  the confirms, and a new line plot all use it.
- A label draws the name, unless it has its own text. Show hides a label and keeps the
  name. A button and an off-page reference have no Show, since the label is their face,
  and a blank button can still send a command.
- The Label section starts with Name, Text, and Show. An empty Text shows the name in
  gray, since that is what the label draws. Rejected: a Name field above the tabs, which
  takes a quarter of the panel.
- With no name, a text box goes by its text, a line by its two ends, and any other item
  by the default name of its type, such as Gate valve.
- A new symbol takes the default name of its type. A text box, a drawn line, and a group
  start with none, so a new group draws no label until a person names it.

## Schematic editing

- The canvas menu shows the items for its target: one symbol, several symbols, a group,
  one line, several lines, or the empty canvas. A selection of symbols and lines gets
  the menu of several symbols, and Align and Arrange move only its symbols. Paste shows
  on every target but a locked one. Undo and Redo show grayed when there is nothing to
  undo or redo. Other items hide when they do not apply.
- A right click outside the selection selects the item and its group. A right click in
  the selection keeps it, and one on the empty canvas clears it. The target stays the
  same while the menu is open.
- The Console builds the menu from the parts in `Schematic.Menu` and its own parts:
  Align and Arrange, Open line plot, and the mode items. Each part shows only for its
  targets and in its mode. A new item is a new part, never a slot.
- One symbol that reads a numeric channel has Open line plot first, in edit and view
  mode. The plot shows the numeric channels that the symbol reads, not the channels it
  sends commands to.
- Align › shows for two or more items when one can move and a second can move or is
  locked. It has Left, Center, and Right, then Top, Middle, and Bottom, then Space
  evenly across and Space evenly down for three or more items that can move.
- Arrange › has Straighten lines, then Rotate right and Rotate left. Rotate turns the
  selection around its center when two or more items can move. Otherwise it turns each
  item in place.
- Arrange › then has Flip horizontal and Flip vertical for a symbol that can flip, and
  after a divider Bring to front, Bring forward, Send backward, and Send to back. A line
  shows only the order items. A locked symbol and the members of a locked group do not
  flip or move in the order.
- Order: a symbol at level 0 or above draws over the lines and the group boxes, and one
  at -2 or below draws under them. Group boxes stay at -1. Front and back go to the top
  of the stack or under the lines. Forward and backward pass only the next symbol,
  group, or the lines that the selection overlaps. A group moves as one unit.
- A line rank sets which line bridges over the other where two lines cross. A new symbol
  lands over the lines, on top of the symbols of its kind. An order change writes only
  the items that move, and renumbers a neighbor only when no level is free between them.
- A flip draws the symbol mirrored, and its text stays readable. One symbol flips in
  place, and its lines move to the connection points that trade places. Two or more
  symbols also trade places across the center of the selection, and each group box stays
  around its members. A flip is one undo step.
- Order and flip keys: ] to the front, [ to the back, ⌥] forward, ⌥[ backward, ⇧H flip
  horizontal, ⇧V flip vertical. They act only while the canvas has the focus.
- Select connected and Select same kind (⌥⌘A) are on the symbol and line menus, never on
  a group or the canvas. The first click of Select connected adds the line through its
  junctions, and the next click adds the system: each pipe and symbol joined to it.
  Select same kind adds each symbol that draws the same symbol and each pipe of the same
  variant. Neither adds a group box.
- The editing keys act only in edit mode. R, ⇧R, the ⌥ keys, ⌘D, ⌥⌘A, ⌥⌘C, ⌥⌘V, and the
  menu keys act only while the canvas has the focus, so ⌥A, ⌥D, ⌥S, and ⌥W open the
  Arcs, devices, statuses, and visualizations toolbars everywhere else. ⌘A, Esc, ⌘G,
  ⇧⌘G, ⌘Z, ⇧⌘Z, and ⌘' act anywhere in the focused tab.
- Keys: R and ⇧R rotate. ⌥A, ⌥H, and ⌥D align left, center, and right. ⌥W, ⌥V, and ⌥S
  align top, middle, and bottom. ⌥⇧H and ⌥⇧V space evenly. ⇧⌘G ungroups. ⇧F10 and the
  Menu key open the menu at the selection, or at the center of the canvas when nothing
  is selected. They also open the menu in view mode.
- Shift-click adds an item to the selection or removes it. Cmd-click does not.
- A dimension grip edits one length. The Style tab shows that length in pixels at the
  current scale. In a selection, a drag adds the same distance to each eligible symbol
  until one reaches a limit. A typed value sets each length within its limits. Use whole
  pixels for edits and readouts at every zoom. Keep fractional coordinates for centers
  and connections.
- Keep the mount in place when changing blade height, the inlet in place when changing
  stack height and the pipe in place when raising a sensor. Space the ports of a
  differential pressure transmitter about its center. Adjust the span and depth of an
  immersion coil inside its frame, with both ports fixed. A tank sets the scale of a
  fitted coil. A detached coil or one in an ordinary group has its own Scale control.
- Junctions, vents, caps, drains, flanges, unions and instrument taps take their size
  from the pipe. Omit Scale for these symbols, including in a mixed selection and when
  pasting style. Preserve the scale of existing drawings. Changing another symbol into a
  fitting resets its scale to 100%.
- A symbol clicked in the Symbols tab lands at the view center on the grid, selected,
  and the tab stays open. The next one lands right of it by its width plus 24 px, center
  aligned, while it has not moved. At the edge of the view, the next one starts a new
  row 24 px below, under the first of the row, and lands at the view center when that
  row leaves the view too. The add and the landing are one undo step. The canvas takes
  the focus, so ⌘D, R, and the arrow keys act on the new symbol at once.
- A drag of a symbol from the Symbols tab puts no highlight on the canvas. A drag of
  channels does.
- ⌘D and Duplicate, after Paste in the menu of symbols, copy the selection right of
  itself by its width plus 24 px, with each line between two copies, and select the
  copy. A ⌘D on that copy repeats the person's move of it. ⌥-drag leaves a copy at the
  start, joined to the lines from outside the drag, and the dragged symbols move free.
  The copy and the move are one undo step.
- A drag is one undo step, also when it stops for a time. This includes a drag of the
  selection box, a symbol resize, a drag of a line segment, and a drag on the handle of
  a number field or a color picker in Properties. When a drag or a drop puts a symbol on
  a line and the line runs through it, one undo takes back both.
- A dropped channel picks its symbol by data type, with no prompt: a number or text
  makes a readout. Built-in channels drop the same way. A `<base>_cmd` and
  `<base>_state` pair of one numeric type dragged together makes one valve for uint8,
  else a setpoint, named `<base>`. With no `<base>_state`, `<base>` is the state.
  Timestamp, UUID, and video channels make none. Symbols stack in a column from the
  pointer, are selected, and undo in one step. A drop on a symbol fills its state or
  command slot, by the `_cmd` name, and never changes its type. A misfit falls through
  to the canvas. A drop gives the canvas the focus.
- Change symbol keeps the channels in the state and command slots, across shapes:
  `channel` and `stateChannel` map to the first state's source key, and `commandChannel`
  to its command.
- Snap is on by default, on a 6 px grid, and ⌘' turns it on or off for the schematic.
  Hold ⌘ during a drag to invert snapping for that drag. The modes are Box (the top left
  corner), Handles, and Partner, the default. A side handle snaps on y and a top or
  bottom handle on x. The box corner sets an axis with no handle. A handle with a line
  comes first, then the handle nearest the grab point.
- In Partner mode, a handle within one grid step of the line through the handle at the
  other end of its line snaps to that line, off the grid if necessary. A dashed guide
  shows the match during the drag. For a straight chain of tees, the guide follows the
  pipe through the tees to the far port.
- With snap on, an arrow key moves the selection to the next grid line and ⇧ with an
  arrow key moves it 1 px. With snap off, an arrow key moves 1 px and ⇧ with an arrow
  key moves one grid step.
- Selection and resize grips follow the symbol's body. The opposite grip stays put
  during a resize. A moving part keeps room for its travel. Effects such as sound waves
  leave the grips in place, and labels stay clear of the effects.
- Symbols and lines stay sharp at every zoom. In WebKit, one element with its own
  drawing layer blurs the whole view above 100%, so a magnified schematic has none. No
  part that a symbol shows, such as the caret of a select, sets `will-change`, and a
  part that calls for seconds, such as the control icon, animates its color, never its
  opacity or transform.
- Zoom goes from 25% to 400%. ⌘= and ⌘- step through the browser zoom stops, with or
  without ⇧ as in a browser. A press during a step goes on from that step. ⇧1 fits, ⇧2
  zooms to the selection, and ⇧0 goes to 100%. These keys act in edit and view mode,
  only while the canvas has the focus. A fit stops at 100% on every path, and zoom to
  selection stops at 200%, or fits when nothing is selected. Canvas text draws at its
  scale on the screen. Handles keep their size up to 100% and grow with the square root
  of the zoom above it. Grid dots shrink with the zoom below 100%. Above it, the snap
  grid dots grow with the square root of the zoom, and the plain grid dots keep their
  size. The grid draws under every fill, so a tank or a group box covers it.
- In view mode, a resize of the pane fits the schematic again while the view is still
  the last fit. A pan or a zoom keeps its view until the next fit. In edit mode a resize
  keeps the zoom, so an opened toolbar does not move the symbols under the pointer. If
  the resize hides a selected symbol, the view pans the least distance that shows it, at
  the same zoom. The fit then runs when edit mode ends.
- The fit button fits once. It is not a toggle, and no setting turns the refit on a
  resize on or off.
- The canvas controls hold a `[⤢|100%]` pack. The level sits over a hidden "000%", so
  the pack keeps its width. Its menu has Zoom in, Zoom out, Zoom to fit, Zoom to
  selection, and Zoom to 100%, and stays open after a pick. In edit mode, the snap mode
  button sits left of the magnet. It shows the icon of the current mode and hides while
  snap is off. A control stays shown while its menu is open.
- The canvas menu of the empty canvas has Zoom to fit, and Zoom to 100% in edit mode.
- A drag on a line slides the part under the pointer and selects the line on release. A
  click selects the line and moves nothing. ⌥-drag on a line draws a branch, as ⌥-drag
  on a symbol pulls a copy.
- A click on a part or a corner of a line picks it, and its handle fills. The arrow keys
  then move it in the steps that move a symbol: a part sideways, a corner in each
  direction. A dragged part stays picked. A part that lines up with the part beside it
  joins it, and the opposite key takes them apart. A part stops a stub from a connection
  point. With no part picked, or with more than one item selected, the keys do not move
  a line.
- The press zone of a line is 18 screen px wide, the size of the tee grip, so near a
  junction the grip takes the press.
- A click on a connection point selects its symbol. A drag on it draws a line, or moves
  the end of the line it holds. Its press zone keeps its size on screen outside the
  symbol and reaches 3 px of the drawing into it, so a small symbol stays easy to click
  and move.
- A loose tee shows open pipe arms. Drag it by its body. The first two pipes replace the
  arms they join. The third pipe hides any unused arm on a block tee.
- A loose cross shows four open arms. Once a pipe joins it, the cross shows only
  connected arms, just like a junction formed on a line.
- The tee grip shows a ring on hover and a filled dot when selected. A drag on the grip
  moves the junction and keeps the arms square. Hover on a tee tints the lines that
  follow it in the hover blue of a line.
- A selected line's end grip sits 16 px back from a tee, so the tee grip shows beside
  it. A drag on the end grip pulls the end off the tee.
- A pulled end starts from the corners the line shows. A pulled end let go on empty
  canvas goes back. A new line let go there places a corner, and the pen goes on.
- A connection point holds one line. Handles of one symbol at one point are one
  connection point. A line dropped on a connection point in use joins that point's line
  through a new tee 24 px out, one major grid step.
- An old schematic's shared connection points become tees 24 px out when an editor first
  turns on edit mode, in one change that undo does not take back. A viewer never
  converts.
- Drag a free port to a straight pipe or the open side of a rounded elbow to form a tee.
  The preview shows the joint. A crossing alone makes no connection.
- A small offset between facing ports eases into the pipe. Both ends stay square to
  their ports. A larger offset leaves room for a bend away from the tee.
- A line being drawn never moves other lines and never decides where a tee sits.
- While a person draws or pulls a line, every tee shows as a ring, a filled dot marks
  where a tee forms, and a tee that goes away on release hides.
- The properties of several items show in tabs: Arrange, Style, Label, Telemetry, and
  Control, in that order. A tab shows when an item in the selection has a field in it.
  The form of one symbol puts its label in a Label tab after Style. The picked tab stays
  for the schematic, in the forms of one item and of several items. When the selection
  has no field in the picked tab, the first tab shows.
- A group selected as a whole shows its own settings, in Arrange, Style, and Label, and
  not those of its parts. The header names it and offers no symbol change. Its parts
  show theirs when a person goes inside and selects them, or selects them without the
  group. A lock hides Arrange. A container and a tank with its accessories show the tabs
  of all they hold.
- A field edits each selected item that has it. A section that edits only some of the
  items says "N of M" in small gray text. A field whose values differ shows Mixed, a
  select with different values marks no option, and a switch shows the first item.
- One Color field sets the main color of each item: a symbol's color, else its stroke,
  else its fill, else its text. One pick is one undo step. Stroke and Fill show only for
  items where they are a second color, such as the fill of a box. Items of different
  kinds that are all on Auto show Auto.
- A Text section holds one style picker for the text of every item, and one color for
  the items whose text is not their main color. The Label tab has the same pair for the
  labels, but not for a button, whose label takes its size from the button.
- Align keeps one symbol still: the symbol that the menu opened on, or the symbol under
  the pointer for the ⌥ keys, else a locked top-level item in the selection. Align never
  moves what a lock holds. Spacing and Straighten lines skip it.
- Space evenly keeps the first and last symbols still. It lands the first handle of each
  other symbol on the 6 px grid, so the gaps differ by at most one grid step.
- Properties › Arrange › Spacing shows for two or more symbols that can move. Its Space
  evenly buttons are off below three. Each button has a gap field that shows the shared
  gap when the gaps differ by at most one grid step, negative where symbols overlap, and
  Mixed otherwise. The gaps include labels and skip empty label slots. A typed gap is
  exact and stacks from the anchor.
- A drag on a gap field moves at 1/8 of the default speed. It starts from the shown gap,
  or the average gap when Mixed. Each gap eases to that value over the first three grid
  steps, then all gaps move together in grid steps, or in pixels while ⌥ is held.
- Arrange › Straighten lines shows when the selection holds a line, or a symbol that a
  line joins to another. It first lines up the ports of two symbols that face each
  other. Then it removes each step of 12 px or less left in the line. A step that takes
  a line around a symbol or a label, or clear of another line, stays. With nothing to
  straighten, a status says so. It has no key.
- Straighten lines moves one side of a line: the symbol at that end and each symbol that
  straight lines join to it, so a straight line stays straight. The side with the fewest
  symbols outside the selection moves, then the smaller side, then the end with fewer
  lines. A group moves whole, except to straighten a selected line inside it. A locked
  symbol never moves.
- Straighten lines moves a symbol by up to 12 px, or by less than the size of the
  smaller of the two symbols. Over 12 px, a side moves only when it is a single symbol
  or is all selected. When the other end is selected too, it must be both.
- Copy properties (⌥⌘C) copies the properties of one item. Paste properties › All (⌥⌘V)
  pastes them all, and Style, Label, Telemetry, or Control pastes the fields of that
  tab. The submenu lists only the tabs that change an item in the selection. A paste
  skips group boxes and each field a target does not have, and a lock does not stop it.
  Color follows the main color rule. Names, channels, label text, position, and keys are
  never copied. A paste is one undo step.
- The copied properties have their own store, so ⌘C and ⌘V keep the copied items. Copy
  and paste properties show and act only in edit mode, and the keys act only while the
  canvas has the focus.
- The canvas names its item Copy properties, an exception to the Copy as JSON rule in
  "Menus and selects": it copies styles for a paste, not a record.
- A click on a symbol in a group selects the outermost group, its members, and the lines
  it holds. A group holds a line when both ends are in it. Members and held lines show
  no ring, fill, grips, or ends of their own; the group box draws the ring. A press on a
  junction takes only the junction.
- A double-click goes into a group and selects the member, and a dashed outline marks
  the group. A drag then moves that member alone, and the box refits on all four sides.
  Esc selects the group again. Out of a group, a drag on a member moves its outermost
  selected group, or its whole group when none is selected.
- With several items selected, no item shows its edit controls. A click in the selection
  keeps only the item under the pointer, Shift-click takes it out, and a click on the
  empty canvas clears the selection.
- In edit mode a locked symbol or group acts as the canvas: a click or drag passes
  through it, so a box selection can start on it. Box selection, ⌘A, Select connected,
  and Select same kind skip it. Its ports stay live, and a selected locked group keeps
  its lock chip. A lock has no effect in view mode.
- A right click selects a locked item. Its menu has Copy, Copy properties, Unlock, and
  the symbol items, with no Cut, Paste, Delete, Group, Arrange, or Select items. In a
  mixed selection, Delete, Cut, Ungroup, Align, Space evenly, and Rotate skip the locked
  items.
- Lock and Unlock are on the symbol and group menus. ⇧⌘L locks the selection, or unlocks
  it when all of it is locked, anywhere in the focused tab. The empty canvas menu has
  Unlock all while an item is locked.
- A locked symbol, and each member of a locked group, stays editable in Properties.
  Paste makes unlocked copies.
- The layers panel shows in edit mode only, as an island at the top left of the canvas,
  built like a toolbar: its button and the title in a `Toolbar.Header`, and a search
  action that swaps the title for a field. The button draws the panel icon
  (`Icon.Sidebar`), which also hides the list in Settings and in the task forms. It
  keeps one place open or closed. Closed, only the button shows, as a 24 px outlined
  square. Rejected: the layers icon, which does not say that it opens or closes; a caret
  with the word "Layers"; and an X.
- The panel opens and folds into its button as a clip, with the motion of menus (0.1 s).
  Reduced motion skips the fold. Its right edge resizes it from 180 to 480 px, 240 by
  default. The width and the open state are per schematic, in the session.
- The tree lists the symbols top of the stack first, and each group where its topmost
  member draws. A group lists its members, then a Lines item with the lines it holds.
  The top-level Lines item sits where the lines draw and holds the lines that join two
  groups or no group. A line with an end that no symbol holds shows its kind's name.
- A symbol shows a thumbnail at a 1.25 px stroke, gray, with no text. A line shows a
  glyph of its kind, and hover names the kind. A group shows the group icon.
- A click on a group or a Lines item selects all it holds and opens or closes it. The
  caret only opens or closes. A Lines item shows as selected when each of its lines is.
  Shift-click adds the range between two items, and Cmd-click adds or takes out one
  item, each with all it holds. Only a selection made on the canvas opens the groups
  that hold it.
- What a selected item holds shows a faint tint, 35% of the selected color, so the item
  a person picked stands out. Rejected: the full color on each part of a selected group.
- A double-click opens the Properties tab. Rename is only on the menu, and works on a
  symbol, a line, and a group.
- Hover outlines the item on the canvas. A lock button shows on hover, and stays shown
  while the item is locked.
- A right-click opens the canvas menu at the pointer, with the panel items on top:
  Rename, Zoom to selection, and Collapse all on a group or Lines item while one is
  open. Empty panel space acts as the empty canvas: a click clears the selection, and a
  right-click clears it and puts Expand all and Collapse all on top, each only when it
  changes something.
- A drag reorders symbols and groups. A drop on the top or bottom half of an item goes
  over or under it, and on the middle half of a group goes inside it on top. The moved
  items are selected, and no group opens.
- Search filters by name and opens the items that hold a match. Esc or the close button
  ends it.
