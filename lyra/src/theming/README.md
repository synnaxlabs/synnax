# Grayscale

The theme has twelve gray steps, `l0` to `l11` (`lyra/src/theme/theme.ts`). Code asks
for gray by step number, such as `color={9}` or `var(--pluto-gray-l9)`. Each step has
one job:

| Steps        | Band    | Jobs                                               |
| ------------ | ------- | -------------------------------------------------- |
| l0, l1, l2   | Surface | canvas; panes and cards; toolbars                  |
| l3, l4, l5   | Fill    | rest; hover; press                                 |
| l6, l7, l8   | Border  | separator; control border; strong border           |
| l9, l10, l11 | Text    | secondary text and icons; body text; emphatic text |

See `docs/agents/ux/foundations.md` for the full rules.
