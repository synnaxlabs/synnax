# Code blocks and logs

## Code blocks

- Code to copy in the Console colors keywords `--editor-token-keyword`, strings
  `--pluto-secondary-m1`, functions `--pluto-primary-z`, and comments `--pluto-gray-l7`.
  The sites set more readable colors in `site/common/src/base.css`.
- Arc code has one palette for the Console and the sites, in
  `arc/ts/src/grammar/tokens.ts`. Each color reads at 4.5:1 on every surface that shows
  Arc code, a selection included. Its keywords and functions differ on purpose from
  those of the other languages, which the Console never shows under the selection of an
  editor.
- The copy button sits at the top right, centered on the first line. A one-line block
  centers its line in the box.

## Logs

- A log follows new lines only while its view is at the end. A scroll up or a text
  selection holds the lines, and "Jump to latest" goes back to the end.
- An error or a warning tints its line and colors its level word with
  `--pluto-error-text` or `--pluto-warning-text`. Times, logger names, and debug lines
  are gray l9.
- Long lines wrap with a hanging indent. A log never scrolls sideways.
- "Copy logs" copies a short header (product, version, state, time), then the lines as
  plain text with UTC ISO times.

## Code previews

- A preview of code, such as an Arc program in the search palette, takes the colors of
  its editor and sits in the box of a code block.
- Long lines wrap. A preview never scrolls or fades sideways.
- A short pane cuts the code, never the box. Cut code fades at the bottom, and the
  corner of the box shows the total ("14 lines"), never "N more lines".
