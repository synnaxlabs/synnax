# Tasks and devices

## Task forms

- Task-wide settings (Data saving, Auto start) are toggle buttons in the task footer,
  next to the start button. Each shows its icon and "On" or "Off", and its tooltip names
  the setting. They stay, read-only, when the footer hides the start button.
- A deploy that fails before its start command goes out shows in the task footer, not
  only in a toast, until the next deploy, a new task status, or a change to the config
  that the deploy tried. A rename keeps it. On a running task the message is "Failed to
  deploy changes", and the footer description starts with "The task still runs its last
  deployed config." Rejected: "Failed to start task" there, which reads as if the task
  stopped.
- A failed deploy, a reply to a task command, or a problem on the task status toasts
  only if no focused window shows the task's tab when the toast would show. Where the
  tab shows, the footer shows it, and a toast would cover it. A warning waits 5 s, so
  the Console checks the tab when the wait ends. When the Console cannot check, it
  toasts. A problem that did not toast because its tab showed does not toast later when
  the tab closes, unless it turns from a warning into an error while no focused window
  shows the tab. A failed tare or clear always toasts: the task still runs, so its own
  status replaces the reply in the footer at once.
- The header stays compact: the rack name hangs under the utility buttons and adds no
  height.
- An input has one **Channel** select in its details (`Task.ChannelField`). It holds the
  channel that the input writes, or "New channel". "Create channel" picks a new one: it
  is pinned under the list and stays there during a search. The list offers only a
  channel that fits: its data type suits the input, and no calculation or other entry of
  the task writes it. A channel that another task writes shows the name of that task,
  dim, at the end of its line. The select of a command leaves such a channel out. With a
  new channel, a **Name** field shows below, with the name that the Core plans as its
  placeholder, or "Channel name" until the Core knows one. For a taken name it says
  "Saves as tank_2". A rename of an existing channel stays in the task's list.
- **A deploy takes a channel from another task only after it asks**
  (`Task.useConfirmDeploy`). Until then, the field says which task also writes the
  channel, and the list line shows a gray `Icon.About`. The question is "Take ox_tank_pt
  from Feed pressures?", and each task shows what it loses, and whether it restarts or
  stops. "Keep in both" shows only while none of those tasks runs, because a running one
  would stop the start. An output leaves only with its command and its state. A start of
  a config that the task ran before asks nothing.
- **The folder of a new channel is part of its name** (`Channel.PathInput`):
  `engine.fuel.tank`. A task has no folder of its own: a separate Folder field was
  rejected as bloat. The folder is dim and the name bright until the user edits them.
  Typing suggests folders, and the folder button at the end of the field lists them all.
  Tab and Enter take the highlighted folder, and Escape keeps the text as typed. A
  folder that does not exist says "Creates folder engine.fuel". A name cannot reach a
  folder of another project, so "Move to folder" disables those folders while a new
  input is selected.
- A new input takes the folder of the selected input, or else of the last one, however
  it is added: the add button, a duplicate, a free port, a drop, or a field of a message
  that is switched on for the first time. The list shows the folder, dim, after the name
  of a new channel only.
- "Move to folder" on the selected inputs moves the channels that exist and changes the
  names of the new ones. In a tree of fields, it also shows on a message, topic, or
  endpoint, and moves each of its fields, with the switched-off ones and the time field.
  A new topic, record, message, or endpoint starts with no folder.
- In a tree of fields, the details hold the name of a channel that exists too, because
  the tree lists fields and not channels.
- A list line that shows a command and a state has a caret beside each name that opens
  the same select. The cell shows the name alone, and the list shows the folder. A pick
  of one never changes the other.
- A task whose entry details hold no channel field puts the same select behind a caret
  in each line (`Task.ChannelSelectButton`), for inputs too: Modbus, Logix, OPC UA, and
  NI digital.
- A port or device change keeps the channel of an entry. A pick of another channel gives
  its raw readings a new channel too.
- The command that moves a channel to another place says **Change source**, or **Change
  output** for the command channel of an output, after the sections of the channel page.
  On the page itself, one pencil in the header of that section opens it. The page has no
  other quick actions. The field for the place has the word of the task form: Port
  (LabJack, NI), Entry (EtherCAT), Address (Modbus), Node ID (OPC UA), or Tag (Logix).
  "Change port" was rejected: a register is not a port.
- **Replace device** lists the same model first, then the other models of the kind, each
  with its model in gray. When channels do not fit the new model, the dialog lists only
  those, each with its reason and a port select on "No port". Synnax never picks a port
  by itself, and a channel left on "No port" stays in its task, switched off. When no
  port helps, the line says "No port fits". What else changes is one gray line per
  change, and the only button is Replace.
- A disabled channel dims to half strength. Its enabled dot stays at full strength, as
  the way to enable the channel again.
- A new task takes the only device of its make. With two or more, the device stays
  empty.
- A task body without a device names the next step. With no device of its make, it says
  so and offers to connect one ("Connect MQTT broker"), then selects the new device.
  Otherwise it says "No device selected" and offers "Select device", which opens the
  device select.
- A task that reads fields of an ICD message, such as MQTT read, lists them in a tree
  under their topic, like a folder tree. Each field shows once, in the tree. The topic
  details hold the subscription and the timestamp. A field's details hold its format,
  which saves to the ICD, then its channel. A field that the task does not read is
  struck through, and its dot starts reading it. Rejected: a list of topics with a
  channel table, and a fields table in the topic details, which showed each field twice.
- A topic that reads several messages holds a node for each, with its fields beneath. A
  message's details hold its name and match, from the ICD, then its timestamp.
- A topic that reads one message picks it in **Message format**, from the messages of
  every ICD, each shown with its format, as the tree shows it, then its ICD's name.
  Under them, "Create JSON message", "Create text message", and "Create binary message"
  make an empty message of that format in the topic's ICD and pick it, with no modal:
  the item names the format, and the name is the one that Add message gives. The user
  renames it in the ICD. The create items ignore the search, which matches ICD names and
  the names of their messages. A new topic's message goes into the ICD that most of the
  task's topics read. A pick deletes the message that the topic read before when it is a
  message the task made, has no fields, and no other topic reads it, so new topics leave
  no empty messages behind. A message that the user made in the ICD editor stays. The
  form knows the messages that the task made only while it stays open, so after a reload
  or a reopened tab, an empty message stays too. Rejected: a stored task-level ICD,
  which repeats each topic's ICD key.
- A field's format stays short, so its channel shows with no scroll: Scale and Offset
  share a line, Units shows only for a number type, and Enumeration is one picker until
  it links one. Enum mapping, on a string field or a field that still holds a mapping,
  is one line until it holds a mapping.
- An input that reads a number, and an analog output, has a **Scaling** section: the
  scale picker, then the fields of the picked scale, which edit the Library item. Its
  header holds the newest value of the channel, or of the state channel of an output, in
  the unit of its sample. Under the picker it says how many other channels and tasks
  share the scale and when its calibration is due. A date past due warns and never
  blocks a deploy. When the input states no unit, the fields ask for the raw unit beside
  the scaled one. Rejected: a scale editor in a dialog, and a preview of the port before
  a task is deployed.
- The last item of the Scaling section of an input is **Save raw reading**, a checkbox
  with the name of the raw channel beside it. With it on, the header shows the raw
  reading, an arrow, and the value. After an edit that changes the value or its unit, it
  also shows the value after a redeploy. It hides each number that repeats another.
- A task that lists its channels in a record table, such as Modbus read, names the scale
  of each channel in a Scale column. A click on it opens the Scaling section under the
  item.
- A linked enumeration shows one line per entry: its color, name, value, and device
  words, one input each. An entry with no word shows one empty input that reads "None".
  An empty input stores no word: typing in it adds one, and clearing a word removes it
  but keeps the input. A "+" adds an empty input, and each input of an entry with two or
  more has a remove button. The default and the fixed write value of a field with words
  pick from the first word of each entry, so a word that spells a number never reads as
  that number. Each starts at the first entry that has a word.
- A task form is at most 1000 px wide. A task whose channel table needs more room sets
  `--console-task-form-max-width`. Modbus uses 1200 px.
- Port banks sit side by side in columns eight ports wide, each under its title. They
  wrap to one column in a narrow pane.
- A port field that lists an accessory's ports, such as the 80 that a Mux80 adds to a
  LabJack T7, shows one bank at a time. A tab for each bank names its connector and its
  port numbers ("X3 48–71"). The tabs wrap to a second line in a narrow pane. The field
  opens on the bank of the channel's port, and the Ports view shows every bank.
- As the Arc task controls get narrow, the Driver name keeps its space longest. Below
  450 px, the performance select, auto start, and redeploy show only their icons. Below
  280 px, the Driver select shows only its icon too.
- The Arc task controls show the Driver, performance, and auto start as task-wide
  settings: they stay, read-only, for a user who cannot command the task.

## Devices

- Status sits at the right end. In a list, such as the device tree, select items, and
  the find view, a device shows its status as a dot (`Status.Indicator`), and a Driver
  shows its heart. A closed device select shows a badge instead (see "Menus and selects"
  in `menus.md`). A list is for scanning, and a chosen device answers one question, so
  it gets words.
- The integration says how a device's location reads (`Location.Format`). The telling
  part is gray l9 and the rest l7: the slot of an EtherCAT path, the host of an address,
  and the first address of a list with a count. An address hides the schemes of its
  integration, such as `https://` and `mqtts://`, because a scheme never tells two of
  its devices apart. While any part is hidden or cut, a tooltip shows the whole
  location.
- A device tree item is one line: the logo, the name, and the location at the right end.
  The location gives up its width first, down to its telling part, and then the name
  fades. Two lines were rejected for the tree.
- A device opens to the channels that tasks use on it, in port order. Each line is the
  port, the name, and the newest value at the right end, and it has the menu and the
  drag of the channel tree. The port and the value are gray l9, so in a long list only
  the names stand out. Bright values and bold device names were rejected. The ports of a
  device share one column, 7.5 rem wide, or 12 rem once a port such as `port0/line31`
  needs it, so the names line up. A channel at several addresses shows a count ("2
  addresses"), and a disabled port is dim. An address longer than a port, such as a node
  ID, sits after the name and shows only when 12 rem of it fits. A narrow line gives up
  the address, then the value, then the end of the name. A tooltip gives only what the
  line leaves out: each port of a count, a long address, or that the port is disabled.
- An open device whose ports are known shows how many its tasks use, such as "4/16",
  before its location, which stays in place when the device opens. A port counts once,
  and a disabled entry still holds its port. A port that a channel needs beside its own
  counts too, such as the negative input of a differential pair. A click opens the list
  of the free ports: one line per bank, with its prefix and then a button for each
  number. A user who cannot change tasks sees the numbers as text. A user who cannot see
  every task gets no count, never a wrong one. Beside the count, the location gives up
  all of its width before the name fades.
- A click on a free port opens **Use port**, which gives the port a channel without the
  form of the task:
  - The channel is new by default. The name has the focus and starts with the folder of
    the last channel of its kind in the task. The dialog names that channel when the new
    one copies its settings: a digital line has none. The select above it also lists
    each channel that the port can take. A pick of one that has a source opens **Change
    source** with the port filled in.
  - The channel joins the task on the device with the most channels of its kind, and the
    dialog names that task. A select shows only when several tasks fit.
  - With a running task, the main button is **Create and deploy**, since the channel has
    no data before a deploy, and **Create channel** saves without one. With a stopped
    task or none, **Create channel** is the main button: a deploy starts hardware, so it
    takes a click on the other button.
  - A port with a name on the terminal and an address shows both: "EIO0 (DIO8)".
- A device select item is two lines in 48 px: the name, then the location 3 px below it,
  with the status dot at the right. It has no logo, because the select lists one make
  and the closed select shows the logo.

## Port maps

- A task whose channels sit on ports shows its port map above its record table, in the
  `map` slot of `Task.Views.List`, with no switch to a Ports view: LabJack write, NI
  digital read and write, and the Modbus register map. Other port tasks show the map in
  the Ports view of the narrow list pane.
- Above the list, a section's title and its count share one line, with a thin line
  between sections. Each bank or port is one row, with its label in a 6.5 rem gutter. A
  port of more than eight lines wraps every eight. The rows fill columns read down, each
  as wide as a row of eight (`Task.Port.Rows`). Titles beside the rows, rows read
  across, and a matrix with no cell numbers were rejected.
- The Ports view keeps each title over its grid, with a thin line between sections or
  devices and 2.5 rem above and below it. Labels beside or above each bank were
  rejected.
- An NI device's location ("Dev3") is a chip at the right end of its title line: small,
  on gray step 3. The usage text does not repeat it. Plain text alone was rejected,
  because it stands out too little.
- In a map, a click on a used port selects its channel. A click on a free port adds a
  channel there: the port shows a + under the pointer, and its tooltip reads "Add a
  channel on FIO3". The pointer stays an arrow. A used port keeps its tint, and its
  tooltip names its channels.
- A port field or picker moves its channel. A click on any port moves the channel there,
  and a free port's tooltip reads "Move to FIO3". It shows no +.
- A click on a Modbus register selects its channel, and an add selects the new channel.
- The pointer on an item marks its port in the map, and the pointer on a port marks its
  item (`Task.Port.HoverProvider`). A port in conflict darkens on hover.
