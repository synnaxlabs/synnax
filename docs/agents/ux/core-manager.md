# Synnax Core Manager

The tool that controls the Core on its own computer, on Windows and macOS (`manager/`).
RFC 0137 holds its design. It draws with Lyra, so the rules of each component hold here
too. This file holds what is only here.

## Rights and marks

- Each person at the computer can see the state, read the log, save a support file, and
  start or restart the Core. Only an administrator can stop it, start it after an
  administrator stopped it, update it, uninstall it, or change its settings.
- No lock icon shows who can do what. The system asks for the password when it needs
  one. macOS has no mark at all. On Windows, a shield stands before the label of a
  button that itself opens the prompt, and on no other. Rejected: a lock on every button
  for administrators, because locks on most buttons say nothing.
- A restart, an update, and a save that restarts the Core name the recordings they
  interrupt, and ask first. With no recording, a restart does not ask.
- A stop from the icon asks nothing: its item names what it interrupts, and the system
  asks for an administrator. Rejected: a question in the window, because a person who
  picks Stop then gets a window that they did not ask for. Stop in the window asks in
  its place while something records.

## Words

- The tool is "Synnax Core Manager" in the Start menu, in Applications, and in its title
  bar, and "Core Manager" in the menu and the panel. The program that it controls is the
  "Synnax Core", or "the Core" in a sentence.
- "Remove from Menu Bar" and "Add to Menu Bar" on macOS. "Remove from system tray" and
  "Add to system tray" on Windows.
- A label ends with "…" only when the person must choose something next, as in "Update
  from a file…". A question before an action is no reason for one.

## Menu on macOS

- A click on the icon opens a real menu of macOS, never a drawing of one. Every other
  icon of the menu bar opens one, and a person can press, drag, and release on an item.
- The items have no icons, and their labels are in title case, as in every menu of
  macOS. The words are those of the panel.
- The state, the version, and the recordings stand above the actions as plain lines,
  with the time at the right. The dot beside the state and a failure are the only color.
- It names at most five recordings, and then counts the rest. With no recording, it has
  no such section.
- What an action interrupts or copies is a small second line under its label. Before
  macOS 14.4 it stands in parentheses after the label.
- Only Open Core Manager, Finish Setup, an update, and a fix open the window. The
  question before a restart and a failure are small dialogs of the system.

## Panel on Windows

- 280 px wide. The first line has the name with the version and the state, and the
  second has the address and the time since the start. Then come the recordings, and the
  actions as menu items. A note such as "Interrupts 3 recordings" is a small second line
  under the name of its item.
- The copy button of the address shows on hover.

## Window

- 420 by 668 px on macOS, and 420 by 626 px below the title bar on Windows. It is not
  resizable, on the standard l0 background with no nebula.
- The top is the logo in a ring, the name with the version, the state, and Restart,
  Stop, and Open Console. They stay in view. Only the icon of Stop is red.
- The facts stand below in l1 cards, 9 px from the edges of the window: the update, the
  recordings, how to connect, and the data. When they need the room, the space around
  the logo shrinks first. Then the cards scroll, and fade out above the footer.
- The address and the certificate code each have their own line. Their buttons show on
  hover and on focus, before the value, so the value does not move.
- The data card has the size of the data, the free space, and a bar for both. The path
  is a button that shows the folder in File Explorer or Finder.
- Settings, Log, and More are quiet text buttons in the footer. Rare actions go in More.

## A move of the data

- Home, the Folder setting, the menu, and the panel show the same bar with the same line
  under it: "12 GB of 48 GB copied, about 9min left". It guesses no time in the first 10
  s. On Home it takes the place of the data card.
- The Core works on, so its state stays "Running", and Stop stays. What the Core refuses
  during a move is disabled, not hidden, because it comes back.
- A Core that is stopped during the copy shows its own state and Start. "Moving data",
  with no buttons, is only for the last part, which needs the Core stopped.
- The card on Home has **Cancel** during the copy. It asks no question, because the
  system asks for an administrator, and the Core only keeps its folder.
- The result is a notice on Home until the person dismisses it: "The data moved", with a
  button that shows the old folder, or why the move failed.

## Settings

- The settings take the place of the page in the same window, with Back in the header.
- A field in a card has its label and one line of help at the left, and its control at
  the right edge, checkboxes too. This differs from `forms.md`, because the page is one
  narrow column of short settings. The network fields share a line, with their labels
  above them.
- A note about a field stands under it, in its card.
- The save bar shows only after a change. It says what the save interrupts, and has
  Discard and one primary button that names what happens: "Save", "Save and restart", or
  "Save and start".
- Each setting can change while the Core is stopped, whoever stopped it. Rejected:
  "Start it first", because a person often stops the Core to change its settings.
- Nothing changes before the save, and what the person typed stays when a save fails.
- The folder of the data is not part of the save: **Move…** starts a change of its own.
- The page has no editor for the settings file. It shows the file in Finder, or opens it
  in Notepad.
