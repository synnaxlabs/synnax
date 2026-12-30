Plan review: 2026-12-03, the shape holds; fixed the key arbitration (Cmd+E renamed the
focused tab), who owns Enter, the Phase 2 scope (nine menus), Arc code coloring, and two
citations. The one ruling it raised (the range Alt+Enter) is decided: it always plots
(§5.12).

# 124 Search palette results and actions

- **Author**: Emiliano Bonilla
- **Date**: 2026-12-03
- **Related**: [RFC 0099 - Toolbar tree search](0099-toolbar-tree-search.md)

## 0 Summary

A result in the search palette (Ctrl+P) shows an icon and a name, and it has one action:
Enter opens it. To rename a channel, start a range, or plot a range, a user closes the
palette, finds the resource in a toolbar, and right-clicks it.

This RFC gives each result type its own short row, a pane with the highlighted result's
details, and its actions on keys: Enter, Cmd+Enter, Alt+Enter, Cmd+E, and Cmd+K for the
type's full context menu. The founder locked the shape in a prototype in the dev Console
(decisions L1 to L11, §5).

## 1 Principles

1. **One context menu per resource**: Cmd+K and a right-click open the same menu as the
   tree and every other surface (`docs/agents/ux/menus.md`). The palette adds its quick
   actions first.
2. **One meaning per key**: Enter does what a click does. Cmd+Enter does the same in a
   new place. Cmd+E renames on every surface. Alt+Enter is a type's own action.
3. **Every key has a button**: the pane lists each quick action with its keys, and the
   menu lists all of them (`docs/agents/ux/interaction.md`).
4. **Facts name themselves**: a pane shows a value with no label when the value says
   what it is ("Indexed by time"). A label is the fallback.
5. **No live data**: no values or sparklines until their architecture exists (L6).
   [RFC 0138](0138-sparklines.md) replaces this for channels.

## 2 Design

### 2.0 What the user sees

```
┌ Type to search or > to view commands ──────────────────────────────────────┐
│ ◎ Tank overpressure guard          │ ◎ Tank overpressure guard   Automation │
│ ⟟ tank_pressure        Calculated  │ ● Task not deployed                    │
│ ▭ Hotfire 11   Nov 30 14:02  4m    │ ┌──────────────────────────────────┐   │
│                                    │ │ authority 100                     │   │
│                                    │ │ sequence guard { ...              │   │
│                                    │ │ 14 lines                          │   │
│                                    │ └──────────────────────────────────┘   │
│                                    │ Edit ↵  Open beside ⌘↵  Rename ⌘E  More ⌘K │
└────────────────────────────────────────────────────────────────────────────┘
```

- **Row**: icon and name, then the facts that tell results of that type apart (L3, L4).
  A channel shows its kind and data type. A range shows its start and duration. The name
  fades before the facts shrink.
- **Pane**: the highlighted result's head, then its facts, then the action bar at its
  foot (L4, L5). Arc and calculated channel code sits in the code snippet box and fades
  where a short pane cuts it; a cut block shows its total line count (L11).
- **Action bar**: Lyra text buttons with their keys, on one line. Actions that do not
  fit fold into More from the right. Enter and More never fold. More is Cmd+K.
- **Layout**: wide, the list takes 48% (at least 340 px) beside the pane. Below a 140rem
  palette, the pane stacks under the list. A short window drops results, never the
  actions (L10).

### 2.1 Keys

| Key       | Meaning                                         | Types           |
| --------- | ----------------------------------------------- | --------------- |
| Enter     | What a click does today                         | All             |
| Cmd+Enter | The same in a new place: a split beside, a plot | All but project |
| Alt+Enter | The type's own most-used action                 | Range, task     |
| Cmd+E     | Rename; a calculated channel edits its formula  | All that rename |
| Cmd+K     | The type's full context menu                    | All             |

Start and Stop of tasks and Arcs have no quick key (L8). Copy actions are in the menu
only (L7).

### 2.2 Per type

| Type       | Row facts        | Pane                                           | Enter / Cmd+Enter / Alt+Enter       |
| ---------- | ---------------- | ---------------------------------------------- | ----------------------------------- |
| Channel    | Kind, data type  | Index, calculation code                        | Plot or log / New plot or log / -   |
| Range      | Start, duration  | The range card                                 | Open / Beside / Add to plot or Plot |
| Arc        | Task state       | Task state, rack, code or graph, compile state | Edit / Beside / -                   |
| Task       | Type icon, state | State, rack, channels, data saving             | Configure / Beside / Plot           |
| Schematic  | -                | Symbols, controls, reads, project              | Open / Beside / -                   |
| Line plot  | -                | Channels in their colors, ranges, project      | Open / Beside / -                   |
| Log, table | -                | Channels, size, project                        | Open / Beside / -                   |
| Project    | -                | Counts of each type                            | Switch to project / - / -           |
| ICD        | -                | The head only                                  | Open / Beside / -                   |

A channel's Enter names the target when the palette opened over a plot or a log ("Add to
plot"); otherwise "Plot" or "Log" (L9). A range's Alt+Enter plots the range in the same
way: "Add to plot" over a plot, else "Plot". Start is in the menu only (§5.12).

### 2.3 Structure

```
app/search/List.tsx ── SEARCH_LIST_ITEMS: one Search.ListItem per type
        │
feature/search/List.tsx ── Palette.BaseList(listItem, pane, menu)
        │
platform/palette/List.tsx
   ├─ the list: rows; Enter and a click run the type's useOnSelect
   ├─ the pane: ListItem.Pane for the highlighted key
   │     └─ the action bar: buttons that show keys, and one key map at priority 1
   └─ the menu: ListItem.ContextMenu (the type's one menu) with the quick actions first
```

- **`Search.ListItem` carries its parts**: like `Tree.Item` (`platform/tree/item.tsx`),
  a type's row is a component with two component statics, `Pane` and `ContextMenu`.
  `Search.createListItem` builds it from the type's `useOnSelect`, as on `main`, and
  `SEARCH_LIST_ITEMS` stays the one map. The prototype's `SEARCH_PANES` and
  `SEARCH_MENUS` maps go. A type's pane and menu both call the type's own actions hook
  inside its feature; no hook becomes a static.
- **Enter is the row's click**: Enter and a click run the type's `useOnSelect`
  (`platform/search/ListItem.tsx` on `main`). The pane's Enter button calls the same
  handler. Nothing registers actions, in render or in an effect.
- **The pane owns the other keys**: only the highlighted result mounts a pane. Its
  action bar binds Cmd+Enter, Alt+Enter, Cmd+E, and Cmd+K in one key map at priority 1
  that acts on the press, as `feature/schematic/Keys.ts` does. It calls
  `stopPropagation` on the press and the release. The buttons show their keys with
  `triggerIndicator` and bind nothing. A Lyra button `trigger` does not work here: it
  clicks on the release at priority 0, so the global Cmd+E (`app/triggers/use.ts`)
  renames the focused tab on the press before the button renames the result. Also, macOS
  sends no key up for E while Cmd is held. Stopping the release too keeps a Cmd+Enter
  button in the focused tab (`Triggers.SAVE`, as in
  `feature/ethercat/device/Configure.tsx`) from a click.
- **A modified Enter is not Enter**: the hover cursor of a Lyra select takes Cmd+Enter
  and Alt+Enter as Enter (`lyra/src/select/useCursor.ts`, `loose: true`, priority 0).
  The key map binds both keys in every type and stops them, so the cursor never sees
  them; a type with no action for a key leaves it inert. Lyra's cursor does not change.
- **Cmd+K opens the menu at the action bar**: the key map and the More button open the
  menu that a right-click on the highlighted row opens, through `openContextMenu`
  (`lyra/src/menu/keyboard/keyboard.ts`). Lyra exports it and gives it an optional
  point, so the menu opens at More. While the menu is open, the key map still acts and
  closes it.
- **Shared menus**: the tree menus of channels, line plots, logs, tables, schematics,
  and projects, the two Arc menus, the task toolbar menu, and the ICD menu take the
  shape of `platform/range/menu/ContextMenu.tsx`: the resource keys, then callbacks a
  surface supplies (`onRename`), then `primaryMenuItems` and `extraMenuItems`. Copy,
  Copy properties, Link, Export, and Delete move into the shared menu and read their
  resource through Flux, not the tree state. The tree passes Group (and New directory
  for Arc). The palette passes its quick actions first, and the shared menu leaves out
  the items they repeat. The Arc menu gains Start and Stop (L8).
- **Rename**: the palette's Cmd+E opens the rename modal (`Modals.useRename`); the
  tree's Cmd+E renames the selected item in place; a tab keeps its Cmd+E. The Rename
  item shows ⌘E only where Cmd+E renames that item: the palette and the trees. Phase 2
  binds the trees' Cmd+E with the same key map pattern, while the tree has focus.
- **Open beside**: the Cmd+Enter of most types splits the focused tab. The hook lives in
  `platform/panel` with the other open hooks, not in `platform/search`.
- **Arc code**: the pane colors Arc code with the grammar and colors of the Arc editor.
  `Code.useColorized` in Pluto waits for Monaco through the provider's `preload`, sets
  the editor's theme, and calls `monaco.editor.colorize`. It starts no language server.
  `Code.Preview` in `platform/code` shows the text plain until the colored text is
  ready. Rejected: Shiki (the prototype's `platform/code/Arc.tsx`), because it is a
  second highlighter with its own copy of the grammar and the colors.
- **The focused view**: the plot or log under the palette, so a channel or range action
  can name and use it. `Panel.useFocusedResource` reads the resource of the focused tab
  from the session, not from an effect that calls the client (the prototype's
  `FocusedViewProvider`). A range adds itself to that plot through `Range.useAddToPlot`,
  which the range menu's Add to plot item also calls.
- **Project counts**: `Project.useResultContents` in Pluto counts the schematics, line
  plots, logs, and tables of a project from the client's list windows, and updates as
  they change. A count shows only when every list has loaded.
- **Who may act**: Rename shows only when the user may update the resource
  (`Access.useUpdateGranted`), and never on a built-in channel. Edit calculation follows
  the same rule.

### 2.4 Performance

- **Keystrokes**: no change to the search request or its page of 20 results. A row that
  stays in the results keeps its reads.
- **Rows**: channel, range, and task rows read their record through the client query
  tables, which group the cache misses of 10 ms into one request
  (`client/ts/src/query/table.ts`). An Arc row reads its task by Arc
  (`client.arcs.task.retrieve`): one small request for each Arc with no cached answer,
  then the cache answers. The other rows read nothing.
- **Pane**: one pane at a time. It reads only what it shows, through the same hooks as
  the toolbars. Its key map is one listener, mounted with it.
- **Code coloring**: Monaco loads at workspace start (`Code.usePreload()` in
  `app/window/Primary.tsx`). One pane colors one block, after the pane shows, off the
  key path.

## 3 What this RFC does not cover

- Live values and sparklines in rows or panes: they need their own architecture (L6).
  [RFC 0138](0138-sparklines.md) §3.4 adds them to the pane of a channel.
- The empty search (recent items) and dragging a result out of the palette: separate
  features.
- Moving the palette keys onto the Shortcut engine: the shortcuts RFC
  ([#6955](https://github.com/synnaxlabs/synnax/pull/6955), open) moves every Console
  key. It takes the number 0116, which `main` gives to range compare.

## 4 Implementation phases

Phase 1 fixes a Lyra input defect the prototype found: a placeholder wider than its
input ran past the outline. Phase 2 makes the shared menus, with the tree as their first
caller. Phase 3 is the palette.

| Phase | Scope                                               | Touches                                                                                                                                                                                                                                                                    | Depends on |
| ----- | --------------------------------------------------- | -------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ---------- |
| 1     | Keep a long placeholder inside the input outline    | `lyra/src/input`                                                                                                                                                                                                                                                           | -          |
| 2     | Share each resource menu between surfaces           | `console/src/feature`, `console/src/platform/tree`, `console/src/platform/arc`                                                                                                                                                                                             | -          |
| 3     | Show details and actions for search palette results | `console/src/platform/palette`, `console/src/platform/search`, `console/src/platform/panel`, `console/src/platform/range`, `console/src/platform/code`, `console/src/feature`, `pluto/src/code`, `pluto/src/project`, `lyra/src/menu`, `lyra/src/select`, `docs/agents/ux` | 2          |

Phase 2 moves nine menus off what only their surface has today:

| Menu                                                            | Needs from its surface today                                                                                                                                                                                                       |
| --------------------------------------------------------------- | ---------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| Channel, line plot, log, table, schematic, project (`tree.tsx`) | `state.getResource` for names; `Tree.useResources` for Copy; `Tree.createUseRename` (edits the tree name in place); `Tree.createUseDelete` and Copy properties (`selection`, `state`); Group (`state.shape`, `rootID`, `parentID`) |
| Arc (`feature/arc/tree.tsx`, `platform/arc/ContextMenu.tsx`)    | The same set and New directory in the tree; the toolbar list's `getItem` and `textIdPrefix` in the second menu; the two merge in `platform/arc`                                                                                    |
| Task (`feature/task/Toolbar.tsx`)                               | The toolbar's `Content`, which holds delete, start, stop, and data saving; a rename of `text-<key>` in the toolbar list                                                                                                            |
| ICD (`feature/icd/Settings.tsx`)                                | `List.useUtilContext().getItem` and a rename in place in the settings list                                                                                                                                                         |

Tests: Phase 1 adds a case to `lyra/src/input/Input.browser.spec.tsx`. Phase 2 renders
each shared menu from keys alone, and pins the trees' Cmd+E. Phase 3 renders the
component that owns the key map (as `app/nav/bar/Top.spec.tsx` does) and pins three
cases: Cmd+E renames the result and not the focused tab, Cmd+Enter does not run Enter,
and Cmd+Enter does not click a `Triggers.SAVE` button in the focused tab. A
`createRenderCounter` spec pins that a move of the highlight renders the pane and two
rows, not the list.

Phase 3 adds the palette rules (L1 to L10) to `docs/agents/ux/shell.md`, the pane code
rule (L11, and that a code preview takes the editor's colors) to
`docs/agents/ux/code-and-logs.md`, and the action bar to `docs/agents/ux/buttons.md`:
its actions are buttons, so their keys show as the chip of a button. No phase changes
stored data, a wire format, or the client API.

## 5 Resolved decisions

**5.0 L1 Hybrid action model.** The highlighted result shows its quick actions with
keys; Cmd+K opens the full menu with them first; a right-click opens the same menu.
Rejected: a Raycast-only action panel, because the Console keeps one menu per resource.

**5.1 L2 Key meanings.** Enter and Cmd+Enter mean the same in every type. Rejected:
Raycast's per-item second action, because the user must read the row before each press.

**5.2 L3 and L4 Short rows and a pane.** Each type picks its row facts; the pane holds
the details. The founder tried a rich row and rejected it.

**5.3 L5 Hints in the pane.** The keys show on the action bar, not on the row and not in
a footer.

**5.4 L6 No live data.** RFC 0138 §3.4 replaces this for channels.

**5.5 L7 Verb keys.** Rename is Cmd+E on every surface: the tab key and Raycast's edit
key. Rejected: Cmd+R (browser reload) and Alt with a letter (macOS types a symbol).

**5.6 L8 No quick key for Start and Stop.** A wrong press stops capture or moves
hardware, and the saving is two key presses.

**5.7 L9 Channel actions per kind.** A stored or calculated channel plots; a virtual or
index channel goes to a log. Uniform verbs across types were rejected.

**5.8 L10 Layout.** 48/52 with a 340 px list floor, and the pane stacks below 140rem.
Rejected: hiding the pane in a narrow palette, and a 40/60 split.

**5.9 L11 Code in a box.** The founder compared it with code on the bare pane.

**5.10 Shared menus over palette menus.** The prototype built a reduced menu for each
type in the palette. It would drift from the tree menu, and the menu rule forbids two
menus for one resource. The trade is real: Phase 2 moves nine menus (the two Arc menus
merge) before the palette can use them.

**5.11 Enter is the row's; the pane owns the other keys.** The prototype had every row
register its actions into a map during render, and found the highlighted row by a DOM
query. Enter is already the row's click (`useOnSelect` on `main`), so it needs no
actions. Only the highlighted result needs the others, and its pane binds them in one
key map above the page. Rejected: a list of actions the pane registers in an effect,
because Enter would then wait on an effect and two owners would hold one action. Also
rejected: a Lyra button `trigger` per action, because it acts on the release at priority
0, under the global Cmd+E.

**5.12 A range's Alt+Enter always plots.** It adds the range to the plot under the
palette, or opens a new plot. Rejected: an action that changes with the range's state
(Start for a planned range), because the user must then read the pane before each press
(L2), and a wrong press changes a stored range (L8). Start stays in the Cmd+K menu.
