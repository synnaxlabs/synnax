# Modals and forms

## Modals

- Header: an icon tile, the breadcrumb, and the close button, with no divider. The last
  breadcrumb segment is the brightest. The close tooltip says "Close" and shows the Esc
  cap.
- Body: fields are 18 px (3 rem) apart, with labels above them. Help and error text sits
  in that gap, so a field never moves when an error shows.
- A modal that creates a named object starts with a title field: a bare heading input
  with no label, and a placeholder that names the object ("Channel name"). It sits 24 px
  (4 rem) above the other fields.
- A description follows the title as plain body text (13 px), 6 px (1 rem) below it,
  with no label and the placeholder "Add a description". The other fields start 24 px (4
  rem) below it. An error of the title shows between the two and moves the description
  down.
- Footer: no divider. Cancel, then the primary button, at the trailing edge. The leading
  edge holds only Back, a mode switch ("Create more"), a status summary, or, in a dialog
  that creates an item, a text button that imports the item instead (Import folder in
  Create folder, Import symbol in the editor of a new symbol). A dialog that deletes for
  good says "This cannot be undone." there. Under a body, the footer lines up with the
  content edge of the body: a leading summary starts on it, with its description under
  its message, not centered, and the last button ends on it.
- A two-pane modal with a bar under its header, such as Add data (`ICD.Picker`), is the
  exception: a gray step 6 divider sits above the bar and above the footer, so the side
  list ends on a line. Its hint sits under each pane title, above the values it
  explains, and the footer's leading edge holds only the summary of the picks.
- A modal is placed once, when it opens, by its full height: the tallest it gets in
  normal use, with a section or two open. Its top then holds still while it changes
  size. A modal that expands declares its full height by hand, and any other modal has
  it when it opens. A full height of 60% of the window or less puts the top 15% down, or
  10% in a window of 800 px or less. A taller modal sits 8% down, and never lower than
  centered.
- A modal changes size in one motion of 150 ms: the new fields, the fields below them,
  and the bottom edge move together. A step that replaces the modal keeps its top, or
  takes its own top when that is higher, and does not enter again. With reduced motion,
  the size changes at once.
- Esc closes the modal from any field. Validation never changes the status of the
  primary button; errors show at their fields.
- Every step of the device connect flow is 930 px (155 rem) wide
  (`PlatformDevice.ConnectFrame`), so the modal keeps its size between steps.
- A confirmation is narrow. Its title names the action and the object ("Delete
  channel"), its body states the result once, and its button is the verb ("Delete").

## Dialogs of cards

A large dialog whose parts work on each other, such as Delete data, Retention rule,
Download data, and Upload to Sift, puts each part in a card. `Modals.Cards` is its body.

- One card for each question or answer: the channels, the time, what the delete takes.
  The control of a value and the picture of it share a card, such as the time fields and
  the timeline. No divider crosses the dialog; a card can hold one under its controls.
- A card has a 1 px gray step 5 border, the large radius, and the l1 fill. The gaps
  between the cards are equal, 12 px (2 rem), and the outer cards line up with the
  header and the footer.
- The channels, or the form, stand at the side, over the full height. The rest stacks
  beside them, and the result comes last, above the button.
- Below 900 px, the cards stack, and the body scrolls. The footer stays.
- Delete data and Download data set the time in the same way: fields above a timeline of
  the saved data. Red shows what a delete takes, and blue shows what a file holds.
- Download data opens on the last hour that has saved data, with its real dates. From a
  range, a plot, or a channel on a plot, it opens on that time.
- Several ranges show by name, each with a button that leaves it out. The other ranges
  on the timeline fade, and a Shift click adds one.

## Choosing many channels

`Channel.Chooser` is the list for a dialog or a task that acts on many channels at once,
such as Delete data, Download data, and a Sift stream task. In a form it is
`Channel.ChooserField`. A plot, a table cell, or a task field that takes a few channels
keeps the select.

- The channels sit in their folders, with a checkbox on each line. The first line takes
  everything shown: "All channels", "12 matches", or "Selected".
- A folder with some channels chosen shows the minus mark and "2 of 16". Its checkbox
  takes the rest, and a second click clears them. A click on its line opens it.
- Enter in the search adds every match to the choice. A pasted list searches for each
  name and gives the ones with no channel under "Not found". `*` stands for any text.
- A Shift click takes every line from the last one clicked.
- The foot shows the count, a button that clears the choice, and "Show selected". A line
  keeps its place when its check goes, so a wrong click is easy to undo.
- Chosen channels that are not in the list show as a count at the top, with "Remove".
- A user who cannot edit sees only the chosen channels, with no checkboxes.
- A dialog about disk space shows the size of each line and sorts by name or by size.

## Forms

- A required mark (the red asterisk) shows only on a field that a person can empty and
  that the form refuses when empty. A switch, a checkbox, a select with a default, and a
  number with a default never have a mark.
- Use a switch only when the change applies at once, as in toolbar properties and live
  preferences. In a form that commits on a button, use a checkbox. A footer mode switch
  ("Create more") stays a switch, because it changes the dialog at once.
- A checkbox in a form has its label above it or in the label column, like every other
  field. Its box starts at the edge of the label.
- When flags pick one of a few kinds, show one button selector with an icon per kind,
  never a checkbox per flag and never one dialog per kind. The Create channel dialog has
  Data, Virtual, and Calculated. One button opens it, a change of kind keeps what the
  user typed, and each kind has its own search command that opens the dialog on it.
- Flags that depend on each other, such as TLS and CNSA 2.0, are one select of the modes
  they make, never a checkbox that shows another. The Connect a Core dialog has
  Security: None, TLS, and TLS (CNSA 2.0). A select of a few modes hides its search, and
  its trigger fits the longest value, so the row does not move when the value changes.
- A label is a noun phrase in sentence case. It is never a question, and it never
  changes with state: "Virtual channel", not "Is virtual".
- An error message is a sentence about its field ("Name is required"), never a raw
  schema message. One sentence has no period at its end. In a message of two or more
  sentences, each one ends with a period, the last too.
- A field with an error under it also has a red border, and a warning has an amber one.
  The value keeps its color, and a control with no border, such as a title, stays as it
  is. While the field has the focus, it looks like any other focused field. When the
  focus leaves, the red or amber border comes back.
- A placeholder shows what an empty field gets: the default of an optional field
  ("9092", "Auto"), or "None" when it has no default. A required field has none, and its
  label has the mark. A placeholder never holds an example value or an instruction. A
  validation message teaches a strict format ("Must be host:port, for example
  localhost:9092"). A modal's title field and the description under it, a search, a
  filter, and a select prompt keep their placeholders. A small name with no label, such
  as a new row on a Library page, has the placeholder "Name" and an `aria-label` that
  says which name.
- The description of a status, such as a notification, keeps its period, also after one
  sentence. See `../status.md`.
- Fields that belong together share a row, such as a username and a password. A row is a
  `Flex.Box x` of two or three fields in a stacked `Form.Sections`. Its first label
  stays in the label column, and its later fields line up with the later fields of every
  other row. A connect form follows the stricter rule below.
- In a connect form, two fields share a line only when both are short and are parts of
  one answer: timeout and retries, or parity and stop bits. Space alone is no reason.
  The second starts right after the first, at the same place in every pair
  (`Form.Pair`). A checkbox shares its line with the one field it reveals. A field that
  a choice reveals beside it, such as the trust of an encryption, takes the second half
  of the line (`Form.Halves`), so the choice moves nothing.
- One kind of field has one name, one section, and one place in every connect form. The
  sections are Connection, Security, and one for each other topic, named after what is
  in it (Timing, Requests), never Advanced. "Connect from" comes first in Connection. In
  Security, Authentication comes before Encryption, and None is the first choice of
  both. A timeout is always under Timing. Use the shared fields: `TLS.EncryptionField`,
  `HTTP.AuthenticationField`, `Secret.LoginField`, and `Address.Field`, or
  `TLS.AddressField` for a server that also takes TLS.
- The host input takes a pasted URL, or a host with a port, and fills each field that it
  names. A line under Host names the parts that no field took, such as the login. A URL
  with another scheme, or an address that the form refuses, pastes as text.
- A connect form shows a field when Connect might fail on a typical device if nobody
  touches it: the address, the login, the encryption, and what the device dictates, such
  as a baud rate. Every other field sits in a closed section (`Form.OptionalSection`),
  so each form opens at 1280x800 with no scroll.
- The header of a closed section shows the values of its fields and how many differ from
  the defaults. The section opens when one of its fields has an error, or when a check
  of the whole section fails, such as the health check of an HTTP server.
- Only those sections open and close. Connection and Security have no caret, so a caret
  always means "you can skip this". The caret hangs in the margin, so every title and
  label starts on one edge.
- Connect tries the connection before it saves. When that fails, the form stays open,
  the footer shows what failed with the reason under it, as `Status.Summary` draws every
  status, and **Save anyway** sits between Cancel and Connect until the connection
  changes. Cancel and Back stop a test. A rename alone saves with no test, and the
  button then says **Save**. The header of a stored device says "Edit connection" in
  place of "Connect".
- In a window too narrow for its lines, a connect form puts each field on its own line
  and wraps its button groups. It never scrolls sideways.
- A row never starts with a checkbox, except a checkbox that reveals the field beside
  it, such as Optional with Fill value. In a row of three, the later two fields are
  short: a number or a duration. Wide later fields squeeze the first control.
- A number or a duration field is 144 px (24 rem) wide wherever it sits. A form can set
  another width when its values need one.
- A port field is as wide as "Port is required", its message when empty
  (`Address.PortInput`), so that error moves nothing. A longer message wraps under the
  input. It takes whole numbers from 1 to 65535. A port where 0 means any port (`any`),
  such as the local port of a UDP socket, also takes 0 and shows it empty.
- A row of three fits the dialog with no overflow into its padding, so its labels are
  short.
- Two text fields on one line, such as a username and a password, are equally wide. The
  second sits in the control of the first, not in the later field columns
  (`Form.Halves`).
- Two number fields on one line, such as Scale and Offset, sit together at the start of
  the control of the first, each 144 px wide, with the form's gap between them. They
  never spread to the ends of the line.
- A range is two numbers joined by "to". In a column too narrow for both, such as the
  symbol editor's inspector, the end moves under the start. The numbers never shrink.
- A dialog shows its settings in sections, not tabs, while they fit with no scroll. The
  Modbus connect dialog has no tabs.
- A section holds a whole topic, so a short topic joins its neighbor: the OPC UA login
  and its certificates sit in Security. An action that fills a field sits beside that
  field ("Find endpoints" beside Message security), not on a line of its own.
- A value in a dialog field, such as a thumbprint, sits on one line with its actions as
  icon buttons at the end. Each icon button has a tooltip that names it.
- A field shows its error as text under it, also in a row or beside another field. An
  error is never only in a tooltip. The other controls of the row stay on the line of
  the input, and the text widens no input. A long reason, such as why the TLS proxy did
  not start, can go under the whole row. Some older rows still show the error on hover.
  Do not copy them. A grid shows the errors of its cells in one line under it: see
  "Table input". A list with compact rows does the same at its bottom: see "Record
  tables" in `lists.md`.
- A control with a border gets a red border on an error, and the value typed in an input
  with a border keeps its normal color. A control with no border, such as a text select
  or a button group, gets red text.
- Two fields that share one error, such as the start and the end of a range, show it
  once, under the pair. A warning shows as text in the same places as an error.
- The header row of a task form, with its rates and other numbers, grows by the lines of
  a message. A message under one of these numbers leaves out the name that the label
  shows: "Must be at least 0".
- A line under a pair of fields can explain the pair as a whole, such as "The task sends
  (value − offset) ÷ scale" under the Scale and Offset of a commanded write field. It
  starts at the first control.
- An error about the whole form, such as a refused login, shows in an error note under
  the submit button. The note keeps its space while empty, so nothing moves when it
  shows. It is one plain sentence ("Incorrect username or password."), and it is empty
  before the first attempt.
- A span of time (a timeout, a delay, a window) is a typed duration field, never a
  number with a unit suffix. Use `Form.TimeSpanField` when the stored unit is the unit
  of a number typed alone, and `Input.TimeSpan inline` with its own `unit` when they
  differ. The person types "500ms", "2.5s", or "1min 30s". A number alone takes the unit
  people think in for that field, such as milliseconds for a click delay and seconds for
  a timeout, whatever unit the value is stored in. The readings and a hint show under
  the field while it has focus, also when it already has a value. A bound is a message
  under the field ("Timeout must be 1min or less"), never a silent clamp.
- A range duration on the timeline keeps the popover editor (`Input.TimeSpan`), because
  it reads as a value, not as a form field.

## Auto values

An auto field holds a value that the Console picks until a person sets one: an axis
bound, a log precision, or the line plot X channel.

- The field shows the "Auto" badge (`Input.AutoBadge`) at its end, where a unit sits.
  Violet (`--pluto-auto-z`, `--pluto-auto-text`) means auto. Primary blue stays for
  focus and selection.
- The field never shows a value that it does not use, such as 0 for an auto bound. A
  field with room shows the prompt "Enter a value to override". A narrow field shows
  only the badge.
- A set value removes the badge and shows the Auto button (`Input.AutoButton`): the Auto
  icon in violet, with the tooltip "Auto". The button, or an empty field, puts the field
  back in auto.
- A select whose empty value is an auto mode shows the mode as a value ("Time") with the
  badge, never "Select channel". The mode is a `Select.Item` in the select's `footer`,
  so it stays under the list and the search never hides it. It has a one-line hint that
  ends "Best for most needs." Its `label` leaves the hint out of the trigger.

## Table input

- A table input holds plain values that belong to one record or field: an open list in a
  few short columns, such as headers, enumeration entries, or scale points.
- A record, with its own name, menu, or uses, goes in a record table. A fixed set of
  values is a set of fields on one line, such as host and port. A value with more fields
  than fit in a cell goes in a list with a details pane, as in MQTT read.
- A ruled grid: the cells join into one box with shared lines, and headings sit in the
  box. Row labels and remove buttons sit outside it. A cell draws its border on the grid
  line, so focus and hover frame the whole cell.
- Every cell can be edited at all times. Empty and filled cells look different at rest.
- The add button sits under the last row and names the item ("Add header"). It moves
  focus to the first cell of the new row. An empty table shows only the add button.
- Every row shows its remove button at all times, at the end of the row. A remove moves
  focus to the row that takes its place.
- A table whose items have an order shows a drag handle in each row's gutter, in place
  of the row label. A drag drops the row in the place of the row it lands on, and a line
  on the grid shows where. The up and down arrows on a focused handle move the row by
  one.
- Enter moves down, Shift+Enter moves up, and Tab moves right.
- Esc puts back the value the cell held when it took focus. A second Esc leaves the
  cell. Esc never commits typed text.
- A cell with an error has a red frame, and its typed value keeps its normal color. One
  line of text under the grid names the cell and gives the message ("Value 1: Value must
  be at most 65535"). No row moves. With several errors, the line shows the first in row
  order and counts the others ("(2 more errors)"). Warnings come after errors, in amber.
- In a column whose values must differ, a value that another item has stays in its cell,
  marked and not sent. It saves when the user's own edit frees it. When another user
  frees it, the cell shows the stored value again. A pasted item with such a value saves
  with a free value, and its cell shows the value it repeats, marked.
- Paste keeps the values that parse. A cell whose text does not parse keeps its value
  and shows the error until an edit. A blank number or boolean cell does not parse. A
  first row with words in its number or boolean cells, and none that parse, is a
  heading, and paste drops it. A single value pasted into a text cell goes to that cell.
  Into a checkbox, a custom cell, or a cell whose column has its own reader, it parses
  like a block. Elsewhere, such as on a select, paste ignores it.
