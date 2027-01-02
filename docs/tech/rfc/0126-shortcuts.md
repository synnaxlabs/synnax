# 126 Shortcuts

- **Author**: Emiliano Bonilla
- **Date**: 2026-11-20
- **Related**: [RFC 0041 - Action-based undo and redo](0041-action-based-undo-redo.md),
  [RFC 0050 - Console multi-window](0050-console-multi-window.md),
  [RFC 0066 - Lyra](0066-lyra-primitives-package.md),
  [RFC 0103 - Strongly typed task fields](0103-typed-task-fields.md),
  [RFC 0114 - Schematic symbol model](0114-schematic-symbol-model.md)

## 0 Summary

Every Console shortcut is a named command in one list, and a key is data that points at
a command. The area that owns the state provides the action, and the focused area wins.
The palette, menus, tooltips, the macOS menu bar, a shortcut sheet, and a Settings page
read keys only from that list. A schematic holds a list of control keys that drive its
symbols while the operator holds control of it. Control keys (phases 9 and 10) are on
hold until the rest of the design ships.

## 1 Motivation

The paths and lines in this section are as of commit `f6a180579bf`, the `main` that this
RFC started from. Phases 2 to 6 removed most of this code.

- **A shortcut is a hook call**: `Triggers.use` binds a key where it is called
  (`lyra/src/triggers/hooks.ts:81-143`). Each hint passes the keys again, so hints
  drift: the tab menu shows Ctrl+E and also binds it, and one press renames two tabs
  (`console/src/feature/panel/ContextMenu.tsx:33`,
  `console/src/app/triggers/use.ts:126`).
- **Commands carry no keys**: `Command.create({ trigger })` renders a hint and binds
  nothing (`console/src/platform/command/command.tsx:64-90`). 1 of 49 commands sets it.
- **The engine keeps a set of held keys**: Keys come from `e.code`, Meta becomes
  Control, and chords are unordered sets (`lyra/src/triggers/triggers.ts:235-245`).
  macOS sends no keyup while Cmd is held, and Safari drops Shift keyups, so the Provider
  patches the set by hand (`lyra/src/triggers/Provider.tsx:172-181`).
- **Priority is a number**: Tooltip 200, menu 150, code editor 120, and dialog 100 stand
  in for "the focused area wins".
- **Users cannot change or find keys**: No setting, no stored binding, no list of all
  shortcuts. Single-letter toolbar keys cannot be turned off (WCAG 2.1.4).
- **No key drives a control**: The diagram blocks Space and Enter from actuating a
  focused control (`pluto/src/vis/diagram/Diagram.tsx:507-527`, SY-4825). SY-2473 asks
  for a key to take control.

## 2 Vocabulary

- **Command**: A named action with an icon and default keys, such as `window_close`.
- **Chord**: One key plus modifiers. **Mod** is ⌘ on macOS and Ctrl elsewhere;
  **Control** is ⌃ and exists only on macOS.
- **Binding**: One chord, or a sequence of chords such as `C` then `C`.
- **Area**: A part of the page that provides commands, such as a window, a tab, or a
  modal. Areas nest.
- **Control key**: A key that a schematic binds to one of its symbols.

## 3 Principles

1. **One list**: Each Console key is a command in the list, and every surface reads its
   keys from the list. Arrow keys in a list, Enter in a field, and drag gestures are not
   commands. Control keys belong to a schematic, not to the list (§4.5).
2. **Same action, every input**: A key, the palette, a menu item, and a click run the
   same action, so they cannot do different things.
3. **A key never changes meaning across modes**: A control key never means anything
   else, anywhere (NUREG-0700 Rev 3 §7.3.1).

## 4 Design

### 4.0 Commands

The Console defines its commands as module-level `const` lists, one group per area
(`console/src/app/command/commands.ts`). `Command.create` gains default `keys`; its
hint-only `trigger` goes. A command id names its object, then its verb, in snake case,
such as `window_close`. A command that many areas provide, such as Lyra's `undo` and
`copy`, has a bare verb. A command is available where the focused area, or an area
around it, provides it. A schematic provides Group selection, so its key and its palette
entry exist only while a schematic has focus. The window provides the global commands.
`useVisible` stays as the permission and platform gate. A command can take a target, so
the palette's per-result actions are commands with the highlighted resource as the
target.

A command whose key acts apart from its palette action also takes `useOnKey`. Close
window is the one case: a held Mod+W closes the window after 350 ms, so a quick press
that closes tabs never closes the window. Any key up or a blur ends the hold, because
macOS sends no W key up while ⌘ is held (`console/src/platform/window/commands.tsx`,
`useHoldToClose`).

The palette lists available commands, the ones the focused area provides first, and
shows each key. Menu items name a command and bind no key of their own.

### 4.1 Chords and matching

Lyra `Shortcut` replaces `Triggers`. It matches each `keydown` alone, with modifiers
read from the event. A letter matches the character the layout types, so Mod+Z follows
the Z key on an AZERTY keyboard, and case never matters. The US key position (`e.code`)
stands in when the character is not ASCII, on the digit row, and when Shift typed a
symbol. A symbol that Shift typed also matches without Shift, so ⌘/ works where `/`
needs Shift, as on a German keyboard (`lyra/src/shortcut/chord.ts`, `eventChords`).
Other keys match by name (`Enter`, `F3`). The engine skips a key while an input method
composes, and every AltGr chord.

A key that runs a command or starts a sequence loses its default and goes no further,
and so do its key repeats. A repeat runs nothing. A sequence waits 1 s for its next
chord, as in Zed and tinykeys, and shows the pending keys. Gestures (Shift+drag,
Alt+wheel) read their modifiers from the pointer event (`pluto/src/viewport/use.ts`,
`holds`).

### 4.2 Areas

`Shortcut.Area` grows out of `Triggers.Scope`: it is active while its condition holds
and its parent is active. A key runs the command in the active area that wins it. An
overlay, such as a dialog or a menu, wins over the page, and the overlay opened last
wins over the overlays under it, whatever their depth. Under the same overlay, an area
that holds the focus, such as a tree, wins over the areas outside it. Then the deeper
area wins, and at equal depth the one mounted last (`lyra/src/shortcut/Provider.tsx`,
`outranks`). The modal stack and the tab mosaic mount areas as they mounted scopes.

In a text field, single keys and Shift chords go to the field. So do Alt chords that
type a character or move the caret, with or without Shift: Alt with a character, Space,
an arrow, Home, End, Backspace, or Delete. AltGr chords match nothing (§4.1). The field
keeps Mod+A, Mod+C, Mod+V, Mod+X, Mod+Y, Mod+Z, and Mod+Shift+Z. It also keeps Mod with
an arrow, Home, End, Backspace, or Delete, with or without Shift, which move the caret
and delete words and lines. Other Mod chords, Alt with a key that types nothing (such as
Alt+Enter), and Escape reach commands. So Mod+Z in a field undoes the typing, not the
document (decision 13).

Monaco binds keys of its own and stops them. Pluto's code editor adds a Monaco rule with
no command for each key that the page owns in the editor: Mod+Enter, Mod+P, and
Mod+Shift+P (`pluto/src/code/Editor.tsx`). Monaco then leaves these keys to the page, as
any field does. Other keys that Monaco binds stay with Monaco while the editor has the
focus, as in every code editor. So ⌘/ toggles a comment there, and the palette opens the
shortcut sheet.

### 4.3 Hints, the sheet, and the menu bar

`Shortcut.Text` takes a command and renders its current keys with the symbols of the
platform the provider names (`docs/agents/ux/buttons.md`, keycaps). ⌘/ opens the
shortcut sheet, a floating dialog that is also a palette command. It lists the keys that
work now, in groups by what the commands do (`job` in
`console/src/platform/command/command.tsx`). The groups of the focused view come first,
with the mouse gestures as the last of them. Then come the groups that every view has.
In a schematic, it also lists the control keys (§4.5). It searches by name or by pressed
keys and links to Settings.

On macOS, the desktop Console builds its menu bar from the list with
`@tauri-apps/api/menu` in place of Tauri's default menu: Synnax, File, Edit, View,
Window, and Help (`console/src/app/menu/layout.ts`). Each window builds its own menu bar
and shows it when the window takes focus, so an item runs its command in the focused
window. An item is gray where no active area provides it. The bar updates one frame
after focus moves, a pointer up, or a key up, so it reads the areas the page has drawn
(`console/src/app/menu/Bar.tsx`). An item that runs a command shows a key only when the
key is one chord that reaches commands from a field. A key that a field keeps would run
the item while a person types. The Edit items are the native macOS items (Undo, Redo,
Cut, Copy, Paste, Select All), which keep their standard keys, such as ⌘C and ⌘Z (`muda`
`PredefinedMenuItem`). In a text field, WebKit sends these keys to the menu, so the
field still copies, pastes, and undoes.

A key reaches the page first: WebKit gives each key combo to the focused page and sends
it to the menu only when the page does not take it
(`WebViewImpl::performKeyEquivalent`). The engine takes the default of each key that
runs a command (§4.1), so WebKit never sends that key to the menu too, and the command
runs once. Edit items send their action to the focused element, so they act on a text
field. Windows keeps its custom title bar.

### 4.4 Changing shortcuts

Settings, Console, Keyboard shortcuts lists every command with its keys. A person
searches by name or by pressing keys, clicks a command and presses new keys, and resets
a command to its default. A key that another command in an overlapping area uses names
that command and asks before it takes the key. F1 to F12, alone or with Shift, are
refused, so they stay free for control keys (§4.5). F2 alone, which renames, is not. A
switch turns off each binding whose first chord types a character with no modifier but
Shift, Space included (`console/src/platform/command/command.tsx`, `isSingleKey`). So it
covers Shift+A and the sequence G then G, as WCAG 2.1.4 asks. Escape, Enter, Delete, and
the arrows stay on. Only changes are saved, in a global-scope session slice beside the
theme (`console/src/session/shortcut/slice.ts`), because a keyboard layout belongs to a
computer.

### 4.5 Control keys

Control keys are on hold until the rest of this design ships. This section records the
design for when phases 9 and 10 start again. A prototype of phase 9 is on the branch
`shortcut-control-keys`.

A schematic holds one key list, set by anyone who can edit the schematic:

```
ControlKey struct {
    function    uint8    // 1 to 12
    shifted     bool
    node        string
    interaction string?  // RFC 0114 interaction key; none presses a button node
}

Schematic struct {
    control_keys ControlKey[] = []
}
```

With no interaction, a key presses a `button` node. With one, it names an interaction of
a `symbol` node's symbol. The Core refuses a duplicate key, a function outside 1 to 12,
F2, Shift+F10, an empty interaction, a node the schematic does not hold, and a target
that the node does not have, in the same check as the node's bindings (RFC 0114 §4.4). A
symbol save or "Change symbol" that removes an interaction removes the control keys that
name it in the same transaction, and its confirm lists them beside the bindings that it
removes (RFC 0114 decision 19). Deleting a node deletes its entries, and the undo of
that delete puts them back, in the Go and TypeScript reducers alike (RFC 0041). Copying
a node copies no key.

No Console command takes F1 to F12 alone or with Shift, with two exceptions that follow
platform conventions. F2 edits in place, as in VS Code, Excel, and Windows: it renames a
symbol in the code editor, edits the text of a selected table cell, and else renames the
selected tree item or the focused tab. Shift+F10 opens the context menu of the focused
list, tree, or schematic, as in Windows (`pluto/src/schematic/Keys.tsx`). So a control
key never takes F2 or Shift+F10, and a schematic has at most 22 keys. The host also
takes some function keys before the page sees them: macOS can bind F11 to Show Desktop,
and a browser keeps keys such as F11 and F12. The key list offers only the keys that
reach the page on every host where the Console runs (open question 4). In the desktop
Console, `tauri-plugin-prevent-default` takes the default of F3, F5, Shift+F5, and F7
(`console/src-tauri/src/main.rs`, the plugin builder). A control key still acts on these
keys.

Control keys are not commands. The schematic reads its key list with a listener of its
own, outside the command list and the field rule of §4.2 (`Listener.ts` in
`pluto/src/schematic/controlKey` on the prototype branch). No command takes these keys,
so the two never compete for a key. A function key types nothing, so a control key also
acts from a text field in the schematic, such as a setpoint field. The shortcut sheet
lists the control keys beside the commands.

A control key is armed only while the operator holds control of the schematic
(`Session.Schematic.useSelectControlIsAcquired`) and its tab has focus. On a `button`
node, a key down starts a press and a key up ends it, as mouse down and mouse up do, so
fire, momentary, pulse, and the hold delay behave as they do with the mouse
(`pluto/src/vis/button/aether/button.ts`, `onMouseDown` and `onMouseUp`;
`lyra/src/hooks/useHold.ts`). A `symbol` node takes its press from key down and key up
too, so its hold delay (`on_click_delay`) applies: the interaction runs only after the
key is held that long, and an earlier key up cancels it
(`pluto/src/schematic/node/common/toggle/Button.spec.tsx`). The key then does what a
click on the interaction does (principle 2). Where a click opens a menu or an input, the
key opens it too and writes nothing until the operator picks a value: each case where
`next` opens its menu, and an `ask` command (RFC 0114 §4.3). A key up ends the press of
the same physical key (`e.code`), whatever modifiers it carries. A press that started
before arming does nothing, and a key repeat starts no press.

A press that ends with no key up never fires a click (decision 14). A blur, ⌘ going
down, a release of control, and a lost tab focus each end a press this way. ⌘ is in the
list because macOS sends no key up while ⌘ is held. A momentary control writes its rest
value at that end only while the schematic still holds control. The schematic writes the
rest value of each held momentary control before it gives up control. When another
writer takes control away, the key writes nothing.

A bound key loses its browser default in the schematic's area, armed or not, so F5 never
reloads the page in place of moving a valve. An unarmed press writes nothing and shows a
status: message "Control key not active", description "Take control of {schematic} to
use {key}." A node whose symbol is missing (RFC 0114 `missing`) keeps its control keys
until "Change symbol" moves it, as it keeps its bindings. A press of such a key writes
nothing and shows a status: message "Control key target not found", description "{node}
has no symbol. Change its symbol to use {key}." The key list marks the entry the same
way. Each symbol shows its key on the canvas. Taking and releasing control is a
schematic command.

## 5 Implementation phases

Phase 2 adds `lyra/src/shortcut` beside `lyra/src/triggers`, so phases 3 to 6 each move
a set of areas and leave `main` green. Phase 3 fixes the double Ctrl+E. It also replaces
the Monaco re-dispatch to `window`, whose synthetic events hid the focused field, with
Monaco rules that leave the page's keys unbound (§4.2, `pluto/src/code/Editor.tsx`).

Phase 6 deletes the held-key set and the numeric priorities. It cuts the page's
prevent-default list to four keys that the Console binds by default: Mod+P, Mod+Shift+P,
Mod+G, and Mod+Shift+G. The Provider blocks them even under a modal, where no command
runs them, so the press never prints or finds in place of its command. Phase 6 drops
three other blocks. Phase 5 moved Ungroup from Mod+U to Mod+Shift+G, the key Figma uses,
so Shift reverses Group, and the schematic reference lists it
(`site/docs/src/docs/reference/visualize/schematics.mdx`). The 0.58 release notes keep
Mod+U, because they record that release. The Console now binds no Mod+U, so view source
stays with the browser in the browser Console, and the desktop Console blocks Ctrl+U
with the webview's other keys (`tauri-plugin-prevent-default`). Ctrl+click needs no
block, because the Console draws its own context menu (`lyra/src/menu/ContextMenu.tsx`).
The arrow keys lose their global block, because each list blocks the arrows that move
its cursor (`lyra/src/select/useCursor.ts`).

Phase 7 gives each panel tab a title and its mouse gestures. Phase 8 comes after phase
7, so its Help menu opens the sheet and the keyboard settings, and its items show
changed keys. It keeps the plugin's Meta+W block (`console/src-tauri/src/main.rs`), so
Meta+W cannot close a window before the menu bar mounts.

Phases 9 and 10 are on hold until the other phases ship. Phase 9 lands with no way to
set a key, so phase 10 ships the setting and the canvas badge together.

| Phase | Scope                                                     | Touches                                                                                                                                                                                                                  | Depends on |
| ----- | --------------------------------------------------------- | ------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------ | ---------- |
| 1     | Fix the Shift+Tab block and wrong shortcut hints          | `console/src-tauri`, `pluto/src/vis/diagram`, `site/docs`                                                                                                                                                                | -          |
| 2     | Add the Lyra `Shortcut` engine with areas and commands    | `lyra/src/shortcut`                                                                                                                                                                                                      | -          |
| 3     | Move Console commands and window keys onto `Shortcut`     | `lyra/src/shortcut`, `console/src/platform/command`, `console/src/feature/command`, `console/src/app/palette`, `console/src/app/triggers`, `console/src/feature/panel`, `console/src/platform/modals`, `pluto/src/panel` | 2          |
| 4     | Move toolbar, dialog, menu, and button keys onto commands | `console/src/platform/nav`, `console/src/feature`, `console/src/platform`, `lyra/src/button`, `lyra/src/menu`, `lyra/src/dialog`                                                                                         | 3          |
| 5     | Move schematic, Arc, and code editor keys onto commands   | `pluto/src/vis/diagram`, `pluto/src/schematic`, `pluto/src/arc`, `pluto/src/code`, `console/src/feature/schematic`, `console/src/feature/arc`                                                                            | 3          |
| 6     | Move plot, log, and table keys and remove `Triggers`      | `pluto/src/lineplot`, `pluto/src/log`, `pluto/src/table`, `pluto/src/viewport`, `console/src/feature/lineplot`, `lyra/src/triggers`                                                                                      | 4, 5       |
| 7     | Add the shortcut sheet and the keyboard settings page     | `lyra/src/shortcut`, `console/src/app/command`, `console/src/app/settings`, `console/src/platform/panel`, `console/src/session`                                                                                          | 6          |
| 8     | Build the macOS menu bar from the command list            | `console/src/app`, `console/src-tauri`                                                                                                                                                                                   | 7          |
| 9     | Add control keys to schematics and run them in control    | `schemas/synnax`, `core/pkg/service/schematic`, `core/pkg/service/schematic/symbol`, `client/ts`, `client/py`, `pluto/src/schematic`, `pluto/src/vis/button`, `console/src/feature/schematic`                            | 6          |
| 10    | Set, show, and list control keys in schematics            | `pluto/src/schematic`, `console/src/feature/schematic`, `console/src/app/palette`                                                                                                                                        | 7, 9       |

## 6 Resolved decisions

1. **One list of commands, keys as data**: VS Code, Zed, and JetBrains bind keys to
   command IDs, and every surface reads that table. Keeping hooks and adding a hint
   registry leaves two lists that drift, and a key could work where its palette entry is
   hidden. The trade is real: every shortcut moves.
2. **The focused area wins**: Zed, Windows `ScopeOwner`, and Godot `shortcut_context`
   resolve by focus depth. Numbers have no owner and collide.
3. **Each press matched alone**: tinykeys, @github/hotkey, VS Code, and TanStack Hotkeys
   do this. The held set is the cause of the Cmd, Shift, and blur patches.
4. **Mod and Control stay separate**: Apple reserves Control for the system (⌃A,
   ⌃Space). The trade is real: a Mac user who pressed ⌃P must press ⌘P.
5. **The typed character first**: Matching `e.code` fires Mod+Z on the AZERTY W key and
   labels it Z. VS Code maps through a layout map, which WKWebView does not have.
6. **A sheet beside the palette**: Linear, Figma, and VS Code keep both. The palette
   finds a key whose name you know; the sheet shows the rest.
7. **Changes saved per computer**: VS Code keeps keybindings local. The trade is real: a
   person on two computers sets keys twice.
8. **Control keys belong to the schematic**: InTouch, WinCC, FactoryTalk, LabVIEW, and
   Ableton store the key with the screen. NUREG-0700 §2.2.4 limits keys each user
   defines. The trade is real: an operator cannot pick keys that suit them.
9. **One key list, not a key per symbol**: A key points at one control by construction,
   and a copy carries no key. The trade is real: a node delete edits the list too.
10. **F1 to F12, alone or with Shift**: A letter would open the Channels toolbar until
    control is taken and a valve after. WinCC and FactoryTalk use function keys. F2 and
    Shift+F10 keep their platform meanings, so principle 3 holds. The trade is real: Mac
    laptops need Fn, and a schematic has at most 22 keys.
11. **The narrow stored type**: RFC 0103 gives each field its narrowest correct type, so
    a control key stores a function number and a flag, not a chord. The trade is real:
    other keys need a new schematic version.
12. **Taking control arms the keys**: No single event starts an action (NASA-STD-8739.8
    SWE-134), and control authority already marks who may act.
13. **A text field keeps Mod+Z**: A person who types in a field and presses Mod+Z
    expects the typing to undo, as in VS Code and every browser. `Triggers` sent Mod+Z
    to the document instead, because some controlled inputs lose the browser's undo
    history. The trade is real: where a field rewrites its own value, Mod+Z in that
    field does nothing, and the person leaves the field to undo the document.
14. **A press that ends early never fires**: The mouse fires a fire-mode control at
    mouse up, but a blur, a lost focus, or a loss of control is not a choice to act. The
    trade is real: an operator who holds a fire key while a modal opens must press it
    again.
15. **A save removes the control keys that it orphans**: RFC 0114 decision 19 does this
    for bindings, so the Core never holds a key that names nothing. A key that stays and
    shows a status at its next press keeps a link that the Core cannot check. The trade
    is real: an editor who adds the interaction again sets the key again.
16. **A control key is a click**: On a `symbol` node, the key opens the menu or input
    that a click opens. A key that sent the next command on an unknown value would act
    on a state that the operator cannot see. On stale data the key sends one command, as
    a click does (RFC 0114 decision 16). The trade is real: on a valve with no data, the
    key opens a menu in place of moving the valve.

## 7 Open questions

1. How an editor sets a control key: a field in the symbol form, or a key map mode in
   which each symbol shows a target, as in Ableton. Both get built in the dev Console.
2. The look of the key badge on a symbol.
3. The default key for taking and releasing control.
4. Which function keys reach the page on each host: macOS with and without its standard
   function key setting, Windows, and the browser Console. Phase 9 tests each key on
   each host before the key list offers it.
