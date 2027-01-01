# UI and UX

How the Console, Lyra, Pluto, the Portal, and the docs site look and behave. For a
change to how something looks or behaves, load the `ux-work` skill.

<!-- R-03faa4 ruled Q2159 -->

**When you build or change a part, you SHOULD read its file in "Component files" and
build it to the locked spec there.** Rejected options stay rejected. When the founder
locks a rule, add it to its file in the same PR.

## Principles

<!-- R-5eda6e ruled Q2159 -->

- **You SHOULD fix the named problem and keep the rest.** The grays, radii, type sizes,
  focus ring, and motion are decided.

<!-- R-bcd5d3 ruled Q0515 -->

- **The same decision SHOULD look the same everywhere.** Use an existing token, size, or
  component, and build from Synnax's own parts.

<!-- R-a2044c ruled Q2159 -->

- **You SHOULD copy the conventions of the category, never another brand's signature.**
  New ideas go where Synnax differs: the live plot, the schematic, and the mosaic.

<!-- R-a7d3c5 ruled Q2159 -->

- **Vibrant color SHOULD stay part of Synnax's character.** No rule mutes or reserves
  color.

<!-- R-3b9677 ruled Q2159 -->

- **Information SHOULD be precise, and its atmosphere MAY have flair.** Data, forms, and
  controls are exact and calm.

<!-- R-b79d13 ruled Q2158 -->

- **For UI research, you SHOULD study how SCADA products serve operators, and take the
  bar for beauty from the best modern software.** Learn SCADA's conventions, such as
  P&ID symbols, but its austere style never limits a design. Sources: `prior-art.md`.

<!-- R-ddbdcb ruled Q1055 -->

- **Where beauty and a cleaner code structure conflict, you SHOULD keep the beauty.**
  Only a real cost (a stored shape, a performance limit, a bug) beats it.

<!-- R-4af6f5 ruled Q0740 Q1629 -->

- **You SHOULD shape each screen from its data and its users, never by copying a similar
  screen.**

<!-- R-0b5615 ruled Q2009 Q2010 Q2159 -->

- **When the user asks for a color to be lighter, darker, or more visible, you SHOULD
  read it as contrast and check both themes.** If the direction is unclear, ask one
  short question.

<!-- R-a2a5c7 ruled Q2159 -->

- **Every action SHOULD respond at once and keep focus, and every keyboard shortcut
  SHOULD have a visible button or menu item.**

<!-- R-8751b1 ruled Q2159 -->

- **Actions that start or stop hardware SHOULD have no keyboard shortcut, only a menu
  item.**

<!-- R-7eb2ed ruled Q1634 Q1343 -->

- **The UI SHOULD use the product's own words** (`words.md`).

<!-- R-e89f79 ruled Q1617 Q2127 -->

- **Before you show UI work, you SHOULD check it yourself in the running dev Console
  with the browser tool:** every word, state, and size, in light and dark.

<!-- R-c78392 ruled Q0361 -->

- **You SHOULD judge sizes by what the eye sees on screen, not by numbers in the code.**

<!-- R-63e540 ruled Q1427 -->

- **The founder SHOULD judge the look and the flow, and specs and tests SHOULD pin
  behavior.**

<!-- R-e7b0f5 ruled Q2159 -->

- **Settled design decisions SHOULD NOT change without the founder.** Settled: the dark
  theme surfaces, the plot frame, and the panel tabs. Open: the Portal text and control
  scale, the docs reading numbers, the typeface, and the icon set.

<!-- R-c09f0e ruled Q2015 Q2016 Q2017 -->

- **12. You SHOULD balance friction against safety: ask "Are you sure?" only when a
  mistake is costly or cannot be undone.** Do not block or prompt the user all the time,
  and keep the product safe where it needs to be; agents lean too far toward safety.
  Keep "Are you sure?" on delete as a general rule. For a change that touches links,
  follow `confirms.md`.

## Component files

- color, gray, radius, size, icon, type, focus ring, motion: `foundations.md`
- button, keycap, tag, badge: `buttons.md`
- top bar, window controls, toolbar, search palette: `shell.md`
- modal, dialog, card, form, field, switch, table input, channel chooser: `forms.md`
- confirm, delete, where used: `confirms.md`
- task form, device, port map: `tasks.md`
- shared item, named color, enumeration, picker: `shared-items.md`
- symbol, symbol editor, schematic line, tee, readout, unit, redline, setpoint, state of
  a button, waiting light, control cell: `symbols.md`
- menu, context menu, select, dropdown: `menus.md`
- list, caret, group heading, record table: `lists.md`
- explorer, view tab, filter chip, record page, Settings: `explorers.md`
- Synnax Core Manager, its panel, window, and settings: `core-manager.md`
- table view, column letters, row numbers: `tables.md`
- status, toast: `statuses.md`
- code block, code preview, log: `code-and-logs.md`
- plot, legend, tooltip, axis, sparkline, video view: `plots.md`
- response time, keys, focus, hover, copy, selection, drag: `interaction.md`
- docs page: `docs-pages.md`
