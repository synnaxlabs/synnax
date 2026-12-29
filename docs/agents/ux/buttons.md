# Buttons, keycaps, and tags

## Buttons

- Filled is the one primary action of a region: a footer, a card, or a form. Outlined is
  a secondary action next to it. Text buttons are for toolbars, inline actions, and
  menus.
- In a resource toolbar header, each create action is outlined (`Toolbar.CreateAction`).
  The other actions in that header are text buttons.
- A filled button darkens on hover and darkens again on press, in both themes, so its
  label keeps a contrast of 4.5:1. The label is white on primary and error, and black on
  warning. Error starts at `--pluto-error-m1`, because white does not read on
  `--pluto-error-z`. A button with a custom color fades its own color instead.
- An icon-only button has a tooltip that names the action in a word ("Close"), then
  shows its keys.

## Keycaps

- Tooltips and buttons show a shortcut as one chip: 18 px tall, a faint fill, a faint
  hairline, 11 px glyphs at gray step 9, and 3 px between keys. Inside a tooltip, the
  fill is one step darker. On a filled button, the chip mixes the label color.
- Menus and the list of the palette show a shortcut as plain glyph text at gray step 8
  ("⌘E"), with no chip.
- The pane of the search palette shows its actions as text buttons in one line, each
  with its keys in the chip of a button. The labels are short and never name the result
  ("Add to plot", "Open beside"). The Enter action is gray step 11, and the others are
  step 9. An action that does not fit folds into More, which opens the full menu.
- The label comes first, and the keys follow it. Word keys start with a capital (Esc,
  Tab). On macOS, modifiers follow Apple's order: ⌃ ⌥ ⇧ ⌘, and Backspace shows as ⌫.
  Windows and Linux spell them out: Ctrl, Alt, Shift.
- A modal shows its commit shortcut in its primary button ("Create ⌘↵"), never as a hint
  in the footer.

## Tags and badges

- A tag (`Tag.Tag`) names an object that a person acts on: a label, a range, or a user.
  A person can open, remove, or drag it.
- A badge (`Badge.Badge`) shows a short fact that the program writes about the item
  beside it: "Connected", "Auto", or "Dev3". It is not interactive. It has a color only
  when the color means something.
- An indicator (`Status.Indicator`) is a dot that shows the color of a state, with no
  words.
- A choice between options is a button or a tab, never a pill. Fluent, Polaris,
  Atlassian, and Primer split these roles the same way.
