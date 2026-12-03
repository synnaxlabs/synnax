# UI and UX

Rules for how the Console, Lyra and Pluto components, the Portal, and the docs site look
and behave. This file loads with the Console, Pluto, Lyra, and site `AGENTS.md` files.
The rules for each foundation and component are in the other files of this folder,
listed in "Component files". Read the file for each part you change. For a change to how
something looks or behaves, load the `ux-work` skill. A rule holds until the founder
changes it. When the founder locks a new rule, add it to the matching file in the same
PR as the change.

## Principles

1. **Fix the named problem. Keep the rest.** The grays, radii, type sizes, focus ring,
   and motion are decided. Change a value only to fix a problem that someone named. A
   difference from Radix, Geist, or Linear is not a problem by itself.
2. **Exact decisions, repeated everywhere.** The best products have the same layouts.
   They differ in small values that they apply the same way on every screen. Use an
   existing token, size, or component before you add a value.
3. **Copy conventions, never signatures.** Use the conventions of the category: keyboard
   grammar, the command palette, the layout skeleton. Never copy the signature of
   another brand, such as the shadcn default look or the glow and glass of Linear's
   site. Put new ideas only where Synnax is different: the live plot, the schematic, and
   the mosaic workspace.
4. **Vibrant color is a Synnax signature.** Plot lines, diagram elements, and status
   colors keep their hues. No rule mutes or reserves color.
5. **Precision in the information, flair in the atmosphere.** Data, forms, and controls
   are exact and calm. Character goes in backgrounds, heroes, and start screens.
6. **Never industrial.** Synnax UI is software UI. Do not frame it as an HMI or SCADA
   screen, and do not use their standards as prior art.

## Friction and safety

**Balance friction and safety** (default)

- Default: ask only when a mistake loses something for good or touches running hardware.
  Everything else happens at once and is reported or can be undone. For a change that
  touches links between records (`../stored-data.md`, principle 11):
  1. Plan every change that touches links before it runs: rename, move, delete, and
     edits to part of a record.
  2. Fix and count a dependent that only describes the target. Ask about a dependent
     with value of its own, or one that runs hardware.
  3. Keep "Are you sure?" on delete, and say what the delete affects.
  4. Show every blocker at once, one choice per group, with safe defaults. Never one
     error per try.
  5. Stopping a running task is a named step. A failed stop changes nothing.
  6. Every record has "where used", from the same index the plan uses.
  7. Scripts get the same plan as a dry run.
- Why: the user must not be blocked and prompted all the time, and the product must be
  safe where it needs to be. Agents lean too far toward safety.
- Deviate when: users have made a mistake that a confirm would have stopped. Show the
  evidence.
- Generalizes to: every confirm, prompt, and block in the Console, the clients, and the
  CLI.
- Checked by: the `ux-work` skill and the PR review in the Console, Pluto, Lyra, and the
  docs site. In the clients and the CLI, the plan review checks it.

## Interaction

- Respond to every input in less than 100 ms. Show a spinner only after 150 to 300 ms,
  and keep it for at least 300 ms. A plot draws its axes at once and streams data in.
- Every command that a key runs also has a button or a menu item.
- Cmd+C on selected tree items copies their names, one per line. The HTML form makes
  each name a link when a link opens its type, so a paste into chat or email opens the
  resource. The tree menu has the same Copy item. A text selection, such as a name in a
  rename, copies as text.
- Hover can show rare actions, never the current state. A control that shows on hover
  keeps its space, so the layout does not move.
- Focus never gets lost. After an add, focus goes to the new item. When a dialog closes,
  focus goes back to where it was.
- In a field that commits on blur, Enter or a blur commits the typed text. Esc discards
  it and puts back the stored value.
- Dialogs, drawers, and dropdown lists set `overscroll-behavior: contain`.
- An empty state has one primary action, named as a verb and a noun ("Create channel").

## Prior art

Study these first. Take their conventions, never their signatures.

| Source                                                                                                                        | Study it for                                       |
| ----------------------------------------------------------------------------------------------------------------------------- | -------------------------------------------------- |
| [Linear](https://linear.app/now/behind-the-latest-design-refresh)                                                             | restraint, keyboard flow, the create modal         |
| [Radix Themes](https://www.radix-ui.com/themes/docs/overview/getting-started), [Geist](https://vercel.com/geist/introduction) | exact component specs, one job per color step      |
| [Primer](https://primer.style/product/)                                                                                       | forms, dialogs, validation                         |
| [Apple HIG](https://developer.apple.com/design/human-interface-guidelines)                                                    | menus, button order, shortcuts, switch or checkbox |
| [Raycast](https://www.raycast.com), [Superhuman](https://blog.superhuman.com/how-to-build-a-remarkable-command-palette/)      | the command palette, keycaps, speed                |
| [VS Code](https://code.visualstudio.com/api/references/contribution-points)                                                   | commands, tabs, a dense workspace                  |
| [Vercel guidelines](https://github.com/vercel-labs/web-interface-guidelines)                                                  | loading, focus, numbers, scrolling                 |
| [NN/g](https://www.nngroup.com/articles/toggle-switch-guidelines/)                                                            | research on switches and response times            |

## Open decisions

Do not change these without the founder: the dark theme surfaces, the plot frame, tabs
joined to their panel, the Portal text and control scale, the docs reading numbers, the
typeface, and the icon set.

## Component files

- `foundations.md`: gray steps, status colors, series colors, shape and size, compound
  icons, type, overflow, focus and motion
- `buttons.md`: buttons, keycaps, tags and badges
- `shell.md`: top bar, window controls, toolbar search, Ranges toolbar
- `forms.md`: modals, forms, auto values, table input
- `tasks.md`: task forms, devices, port maps
- `shared-items.md`: shared items, pickers, color picker
- `symbols.md`: symbol motion, symbol editor, schematic editing
- `menus.md`: menus and selects
- `lists.md`: lists with checkboxes, carets, group headings, record tables
- `explorers.md`: explorer bars, view tabs, filter chips, record headers, page sections,
  Settings
- `statuses.md`: status and toasts
- `code-and-logs.md`: code blocks, logs
- `plots.md`: plot ranges, breaks, controls, range select, axes, data tab, lines tab,
  legend, hover and tooltip
- `interaction.md`: text selection, drag previews
- `docs-pages.md`: docs pages
