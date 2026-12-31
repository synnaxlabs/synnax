# Shared items and pickers

## Shared items

- A shared item is a record that many places use: a named color, a text style, an
  enumeration, a scale, a label, or an ICD message.
- A user never needs to leave the field to create or edit a shared item. The Library is
  still a full editor for every type: create, edit, find, and delete, and, where the
  type supports them, see what uses an item and Replace with.
- Each type has one form and one save path. The field and the Library may lay out its
  fields differently, such as a Light and Dark switch in a picker and two columns in a
  table.
- The field's picker creates in place, as every select of things users make does. A
  group in the picker, such as a palette, ends with a "+" text button that adds an item
  to that group. The Series palette is the one exception: it has no "+", because a user
  adds a series color in the Library.
- Where a create happens follows the user's goal. In the Library the item is the goal,
  so it creates in place. In a field the item serves another goal, so a create that
  needs more than a name is a draft, and nothing exists until the user clicks Create.
  The draft stays in the picker when the picker already edits that kind of value, as the
  color picker does. Otherwise it opens the create modal, as for a label or an
  enumeration. The modal asks before Esc or a click outside discards a changed draft.
- A scale is the exception: **Create scale** in an input makes the record at once, named
  after the channel, and its fields show in the form under the picker and save as the
  user types. Most scales belong to one sensor, so a draft would put a dialog between
  the user and a few numbers. When the user picks another scale or none before an edit
  to the new one, the Console deletes it.
- A right click on an item in a picker opens its menu, with Edit. Shift+F10 and the Menu
  key open it on a focused item. Edit opens the type's editor in place. A picker has no
  hover edit button.
- A user without create access sees no create item and no "+". A user without update
  access gets no menu.
- An edit reaches every user of the item. When other places use the item and the Core
  can list them, the editor shows "Used by N".
- When the Core refuses to delete an item that something uses, the delete dialog lists
  the users before it asks and disables Delete while any remain, as for an ICD that a
  task uses.
- A format change of an ICD message asks first when the message has fields, because it
  removes them all, or when tasks use the ICD. A remove of a message asks first when
  tasks use the ICD. Each also asks while the uses load or after their read fails, and
  says that a task that uses the message shows an error until someone changes it.
  Otherwise the change happens at once. The confirm lists the tasks that use the ICD
  under "Tasks that use <ICD>", because the Core lists users only per ICD. The Core
  never refuses the save, so the confirm stays enabled when the task lookup fails, and
  shows the error. A blank name reads "this message" or "this ICD". The editor removes a
  field at once: that is a direct edit of the ICD.
- A save of a task drops each link to a field that an ICD edit removed. It keeps each
  other break that the stored task has, and the task shows it as an error. The Core
  refuses a save that adds a new break, and a new task must have none.
- The message format field of a task names the ICD and counts the tasks that use it, as
  the ICD icon and "<ICD> · Used by N tasks", and its popover lists them. The icon, not
  a word after the name, marks it as an ICD, so a name the user wrote shows as written.
  The count is per ICD, so the text names the ICD and is never false for the message.
  The ICD list column and the ICD editor header say "Used by N".
- In a task's ICD tree, the menu of fields says "Delete from ICD", because a field
  belongs to the ICD, so the delete reaches every task that uses it. It asks first, with
  the same confirm. A message or a source keeps Remove, which changes only the task.
  Fields of several ICDs get no delete. A blank field name reads "this field".

## Pickers

- A card that creates something shows the item's own icon in a large icon tile, then its
  name and a short description. Never draw a custom illustration or a preview of the
  result: line art and colored drawings were both rejected.
- A card is a Lyra `card` button, alone or in `Select.Buttons`. It rests halfway between
  gray steps 1 and 2, hovers halfway between steps 2 and 3, and presses to step 3. It
  has a gray step 6 border and the medium radius. Its icon tile has fill step 3 and
  border step 5, so the tile stands out from the card. An outlined button's fill is too
  strong for a card, and its tiny radius too sharp.
- The header is a quiet title (h4, gray step 10, weight 450) over a huge borderless
  search across the content width, with a gray step 8 search icon and a gray step 6
  hairline under it. The hairline takes the primary color while the search has focus,
  because a picker that is not a dialog loses focus, and typed keys then go elsewhere.
- A search disables each item that does not match it and leaves it in place, so the
  layout does not move. The arrow keys and the pointer move one highlight, and Enter
  picks the highlighted item.

## Color picker

- With named colors, two tabs split the picker's width: Library (`Icon.Library`) and
  Custom (`Icon.Sliders`). It opens on Library while the value is linked or absent, and
  on Custom while the value is a fixed color.
- One 1.5rem inset holds the tab boxes, the search icon, the titles, and the swatches.
  Swatches are 21 px with 8 px gaps across and down. Eight across set the width: 242 px.
- Library has the select dialog's search under the tab bar's hairline, with a hairline
  under it. Each palette sits under its title, which ends with the name of the color an
  open swatch menu acts on, else the hovered color, else the focused color, else the
  linked one. A hovered name stays until the pointer leaves the palette, and a focused
  name until the focus leaves it. Swatches have no tooltips.
- A swatch shows the color's value for the current theme only.
- An edit in Custom stores a fixed color and unlinks the value. There is no unlink
  button.
- An optional color puts a square Auto button at the right of the tab bar, on both tabs.
- A named color has one view in the picker for create and edit. Its labels, Name,
  Palette (create only), and Color, share an 8rem column at the left. Every control is
  small: 24 px, with 12 px text. The Light and Dark buttons each show a swatch of their
  value. Create sits at the trailing edge, under a hairline across the view, 9 px from
  each edge. An edit saves at once.
- The saturation and brightness plane has the tiny radius.
- The hex and alpha inputs pack into one control, and the alpha input keeps its opacity
  icon. Hex codes are Inter, and the inputs fit the widest hex.

## Text style picker

- A place that draws text has one style picker with the Color field beside it, never a
  size field and a weight field.
- The picker has the Library and Custom tabs of the color picker, and opens on the same
  one: Library while the text points at a style, Custom while it holds its own values.
- A text size is a number in pixels, from 8 to 120.
- A size or a weight set under Custom takes the text off its style, and the button then
  reads the values, such as `19 px, Medium`. The text keeps the color that the style
  gave it. The way back is to pick the style.
- A color never takes the text off its style. Auto is the color of the style, else the
  color of the theme. For the label of a line, it is the color of the line.
- For several items the picker shows Mixed where they differ. A picked style goes to
  every item. A size leaves the weight of each item alone, and a weight leaves the size.
- The Library tab draws each name in its style, from the largest to the smallest, at 28
  px at most. The size and the weight sit at the end of the line, in gray.
- Create and edit use one view, laid out as the view of a named color.
