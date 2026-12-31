# Foundations

## Gray steps

Code asks for gray by step number (`color={9}`, `var(--pluto-gray-l9)`). Each step has
one job. Pick the step by its job:

| Steps        | Band    | Jobs                                               |
| ------------ | ------- | -------------------------------------------------- |
| l0, l1, l2   | Surface | canvas; panes and cards; toolbars                  |
| l3, l4, l5   | Fill    | rest; hover; press                                 |
| l6, l7, l8   | Border  | separator; control border; strong border           |
| l9, l10, l11 | Text    | secondary text and icons; body text; emphatic text |

Non-modal dialogs and menus use `--pluto-gray-l1-l2`, halfway between l1 and l2. Modals
keep the modal surface.

A card on an l1 page uses l0, the same as the shell islands. Settings on the project
splash sits on an l0 page, so its nav and cards are l1.

Hover moves one fill step from rest, and press moves one more. Disabled text is
`--pluto-text-disabled`. A disabled outlined control (an input, a select trigger, an
outlined button) has fill l2 and border l4, and its caret has the disabled text color. A
disabled button inside an enabled input keeps the input's border (l7), so the field
reads as one box; only its text dims.

## Status colors

Success is primary blue, warning is yellow (amber in light), and error is red. Every
status color is a step of the palette ramps in `lyra/src/theme/theme.ts`, never a hex
from another system. Text on a 15% tint of its status (badges, notes) uses
`--pluto-primary-text`, `--pluto-warning-text`, or `--pluto-error-text`. Each is the
step nearest the status color that reads on the tint: a darker step in light mode, and a
lighter step or the base step in dark mode.

## Series colors

The Core ships 16 series colors for data, in a palette of named colors named "Series"
(`core/pkg/service/color/builtin.go`). Each has a light and a dark value with 3:1
contrast on the canvas of its theme. The first eight keep the old hues and stay apart
under each color vision deficiency. The last eight fill the hue gaps and only pass the
contrast check, so lines past the eighth can look alike to a color-blind user.

A palette lists its colors in the order that a user sets by drag, as Figma lists styles.
A new line takes the first series color in that order that no other line uses.

A plot in relative time draws each range in one color, to compare the ranges. With only
one range that has a zero, there is nothing to compare, so each channel keeps its line
color, as in absolute time. A hidden range counts, so the eye never recolors a line.

A range takes its own color on the plot when it is clearly apart from the other colors
of the plot: an OKLab distance of 0.05 or more in normal vision and in three simulations
of color blindness. Else it takes the series color that the fewest colors of the plot
are close to. The Core picks the color when the range joins the plot and saves it on the
plot. Rejected: an exact match only, which lets a range's red sit next to the series
red.

A user adds a series color in the Library, where they set its value. The Series palette
in a color picker has no "+".

## Shape and size

- Lyra's rem is 6 px. Write sizes in rem with the existing tokens. Round a fractional
  rem to a whole pixel with `round(..., 1px)`.
- Radius has five steps: tiny 4, small 6, medium 9, large 12, and huge 18 px. Outlined
  and text buttons, inputs, and keycaps use tiny. Filled buttons, tags, tooltips, tabs,
  and the boxes that overlays draw on a canvas use small. View tabs, filter chips, and
  cards use medium. Modals, menus, explorer bars, and page sections use large. The
  Settings section list uses huge, and medium when it shows only icons. Do not add a
  step.
- Every avatar is a square with rounded corners, a person and a project alike. Never use
  a circle.
- To crop a picture, the person moves and zooms the picture under a frame that stays in
  place (`Crop.Crop`). The frame has the corners of the result.
- A person with no picture shows their initials on a color, never a generic person icon,
  so a list of people stays easy to scan.
- Each program has its own name and its own tile color, with the same Synnax mark.
  Synnax Console is a dark tile, and Synnax Desktop is a blue gradient. Synnax Core is a
  white tile with a blue gradient mark, and Synnax Core Manager uses it too. Synnax
  Driver is a green tile. No name holds the word "Enterprise". Rejected: a tile shape or
  a picture for each program.
- A custom icon looks precise, never cartoony: about 1.5-unit strokes on a 24 grid,
  square ends, corner radii of 1 unit or less, and filled shapes cut by clean gaps.
- An icon centers on its ink, not its box. A star moves up 3.6% of its box, so it lines
  up with the text and the icons next to it.
- The Visualizations toolbar and the "Create visualization" tab use a dot chart
  (`Icon.Visualization`): columns of dots, 2, 4, 1, and 3 high. Do not use the icon of
  one kind of visualization, such as the line plot. Rejected: a bar chart, whose rising
  bars read as a signal meter.
- Commands that close, zoom, or clear a selection never share a plain sign: each icon
  shows what the command acts on, with a sign in it. Close tab is a tab with an X, and
  Close window is a window with an X. Clear selection is four selection corners around
  an X, and Zoom to selection is the same corners around a solid square. Zoom in and
  Zoom out are a magnifier with a plus or a minus. Close dialog keeps the plain X, and
  the zoom buttons over a preview keep the plain minus and plus. These icons have 2-unit
  strokes and corner radii up to 2.5 units, because they sit in a list next to bold
  icons, such as the plain magnifier, whose strokes are 2.25 units.
- In the Console and the docs site, a third-party logo takes the text color. Only an
  identity provider logo, on the Console login screen and in the linked accounts, takes
  its brand colors (`Icon.Colored`). The website's integrations grid tints a logo in its
  brand color on hover.

## Compound icons

- A compound icon is a base icon with a modifier (add, import, export) or a stack. Draw
  it as one glyph with `Icon.createFromPath`. Do not layer icons at run time.
  `scripts/compound_icon.py` makes the glyph of a base and a modifier. For a line base,
  give it the line width (`--line-width`), so the cut ends get round caps.
- The modifier sits at top right: 9 units wide, centered at (17.5, 6.5), with a 2.5-unit
  stem (2 on a line base). The base scales to 0.9 from its bottom-left corner.
- An eye modifier is 11 units wide, centered in an 11-unit square at top right. It is
  wider than it is tall, so at 9 units it reads too small.
- Cut the base 1.75 units clear of the modifier, with no backing disc. Cut with the
  modifier's box, with a circle on a round base, or with the modifier's outline when a
  box removes a small detail. A cut line keeps its round caps. Remove slivers.
- A folder holds its modifier as a knockout. The project icon replaces its top dot with
  the modifier.
- An explorer icon is a diagonal stack: a solid back copy at top right, cut 1.75 units
  clear of the front copy at bottom left. The channel explorer is the exception, because
  open waves cannot stack: a compass needle between one pair of signal waves, 23 units
  wide. Rejected: a stack of waves, and the symbol in a magnifier or on cards.
- An item that adds to a thing that exists uses the plain base icon ("Add to active
  plot").

## Type

- Levels: h1 33, h2 27, h3 21, h4 16, h5 14, p 13, small 12, and tiny 11 px. Headings
  are weight 500, h5 is 450, and p, small, and tiny are 400.
- Small text is 12 px: field labels, help and error text, table headings, toast
  descriptions, and small buttons.
- Tiny text is 11 px, only for small extras: times, keycaps, tags, counts, and task
  subtitles.
- A button label at the p or small level is weight 450. Inputs, switches, list items,
  menu items, tabs, and select triggers keep the weight of their text. Do not change any
  other weight, and do not change font smoothing.
- A message that can take three or more lines is left-aligned, over the full width of
  its column. A shorter one can be centered. Never justify text.
- DOM text is Inter, and its `Text` variant sets the treatment. Canvas text has its own
  rules.

| Variant           | Use for                                             | Examples                                                                                           |
| ----------------- | --------------------------------------------------- | -------------------------------------------------------------------------------------------------- |
| `prose` (default) | All other text, including static numbers            | Labels, names, IDs and UUIDs, URLs and topics, OPC UA node IDs, hex codes, "Tank 1", static counts |
| `numeric`         | Numbers that change in place or line up in a column | Live values, relative times, timestamps, table value columns                                       |
| `code`            | Code and raw machine text                           | Code editors, logs, pasted PEM or JSON (code inside a sentence is `Text.Code`)                     |
| `keyboard`        | Key caps                                            | Shortcut hints                                                                                     |
| `link`            | Links                                               | Docs links                                                                                         |

When unsure, use `prose`.

- Code inside a sentence, such as a flag, a command, a path, or a variable, is a
  `Text.Code` in a `Text` with `flow`. The sentence wraps as one paragraph, and the code
  takes its size and baseline. A token of up to 32 characters moves to the next line
  whole. A longer one wraps like the text around it, and the text after it follows
  directly. A wide character, such as a Chinese one, counts as two.

- Canvas data (axis ticks, values, tooltip and measure values) draws in Inter with
  tabular digits, through `variant: "numeric"` in `theme.fontString`.

## Overflow

- Cut text fades at its end (`Text` with `overflow="fade"`) everywhere: trees, tabs,
  selects, tags, toasts, table cells, and titles. No "…" and no cut in the middle. A cut
  input value fades until the input takes focus.
- Text cut after two or more lines (`lineClamp`) ends with "…" after its last whole
  word. Browsers cut a clamped line at a word, so a fade at the edge of the box misses
  the text. A word wider than the box breaks, so it wraps.
- A cut name shows its full text in a tooltip on hover, only when it is cut.
  `Tooltip.Overflow`, mounted once, does this for every `overflow="fade"` or `lineClamp`
  label. An element's own tooltip wins over it.
- A name under edit stays inside its box and scrolls to the caret, with no fade.
- Prose wraps with `overflow-wrap: anywhere` and is never cut: modal text, toasts,
  confirmations, errors, and tooltips.
- A number never clips, because a clipped number reads as a different valid number.
- A flex child that holds cut text needs `min-width: 0`.

## Focus and motion

- The focus ring is `outline: 1px solid var(--pluto-primary-z)` at its current offset.
- Menus, dropdowns, dialogs, and the palette keep their motion. Use the durations that
  exist: 0.1 s for dropdowns and menus (`--pluto-dialog-animation`), and 0.15 s for
  modals (`--pluto-modal-animation`) and button colors (`--pluto-btn-transition`). Do
  not add a duration or a curve. Two exceptions are locked: a schematic lens fades over
  160 ms, and the flash of a tab lasts 0.7 s (`interaction.md`). With reduced motion,
  the flash stays for the same time and does not fade.
