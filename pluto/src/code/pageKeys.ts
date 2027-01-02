// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { IKeybindingService } from "@codingame/monaco-vscode-api/services";
import type * as monacoT from "@codingame/monaco-vscode-editor-api";
import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { map } from "@synnaxlabs/x";
import { useEffect } from "react";

type Monaco = typeof monacoT;
type KeyPress = Parameters<IKeybindingService["resolveKeyboardEvent"]>[0];

// Lyra's names for the keys that Monaco names differently. Monaco names the other keys
// as Lyra does, such as Enter and F2.
const MONACO_KEY_NAMES: Partial<Record<string, string>> = {
  ArrowUp: "UpArrow",
  ArrowDown: "DownArrow",
  ArrowLeft: "LeftArrow",
  ArrowRight: "RightArrow",
  Plus: "Equal",
  "`": "Backquote",
  "-": "Minus",
  "=": "Equal",
  "[": "BracketLeft",
  "]": "BracketRight",
  "\\": "Backslash",
  ";": "Semicolon",
  "'": "Quote",
  ",": "Comma",
  ".": "Period",
  "/": "Slash",
};

const monacoKeyName = (key: string): string => {
  if (/^[A-Z]$/.test(key)) return `Key${key}`;
  if (/^[0-9]$/.test(key)) return `Digit${key}`;
  return MONACO_KEY_NAMES[key] ?? key;
};

interface MonacoKey {
  // The key as a keybinding rule takes it.
  keybinding: number;
  // A press of the key. Monaco resolves a press from its modifiers and key code only.
  press: KeyPress;
}

// Returns null when Monaco has no name for the key, such as a symbol that Shift types.
const toMonacoKey = (
  monaco: Monaco,
  chord: Shortcut.Chord,
  mac: boolean,
): MonacoKey | null => {
  const keyCode: unknown =
    monaco.KeyCode[monacoKeyName(chord.key) as keyof Monaco["KeyCode"]];
  if (typeof keyCode !== "number") return null;
  // The + key is Shift and = on a US keyboard.
  const shift = chord.shift || chord.key === "Plus";
  const { KeyMod } = monaco;
  let keybinding = keyCode;
  if (chord.mod) keybinding |= KeyMod.CtrlCmd;
  if (chord.control) keybinding |= mac ? KeyMod.WinCtrl : KeyMod.CtrlCmd;
  if (chord.alt) keybinding |= KeyMod.Alt;
  if (shift) keybinding |= KeyMod.Shift;
  const press = {
    ctrlKey: mac ? chord.control : chord.mod || chord.control,
    metaKey: mac && chord.mod,
    altKey: chord.alt,
    shiftKey: shift,
    // Monaco's editor API and its keybinding service declare the same key codes in two
    // enums.
    // eslint-disable-next-line @typescript-eslint/no-unsafe-enum-assignment
    keyCode,
  } as KeyPress;
  return { keybinding, press };
};

// Monaco's VS Code workbench commands by the first chord of their keys, such as Mod+P
// to open a file. Monaco's own editing commands, such as Mod+/ to comment a line, are
// not here.
const workbenchCommandsOf = (
  keybindings: IKeybindingService,
): Map<string, string[]> => {
  const commands = new Map<string, string[]>();
  for (const { command, chords, isDefault } of keybindings.getKeybindings()) {
    if (!isDefault || command?.startsWith("workbench.") !== true) continue;
    const [first] = chords;
    if (first == null) continue;
    map.getOrInsert(commands, first, () => []).push(command);
  }
  return commands;
};

const createRules = (
  monaco: Monaco,
  keybindings: IKeybindingService,
  bindings: ReadonlyMap<string, Shortcut.Binding[]>,
  mac: boolean,
): monacoT.editor.IKeybindingRule[] => {
  const workbenchCommands = workbenchCommandsOf(keybindings);
  const rules = new Map<string, monacoT.editor.IKeybindingRule>();
  const add = (keybinding: number, command: string | null): void => {
    rules.set(`${keybinding} ${command}`, { keybinding, command });
  };
  for (const [command, list] of bindings)
    for (const binding of list) {
      if (!Shortcut.reachesCommandsInField(binding)) continue;
      for (const chord of binding) {
        const key = toMonacoKey(monaco, chord, mac);
        if (key == null) continue;
        // A rule with no command leaves the key unbound in Monaco, so the page takes
        // its submit key from the editor as from every other field.
        if (command === Shortcut.SUBMIT_COMMAND) add(key.keybinding, null);
        const [dispatch] = keybindings
          .resolveKeyboardEvent(key.press)
          .getDispatchChords();
        // A rule whose command starts with "-" removes the command from the key.
        for (const workbench of workbenchCommands.get(dispatch ?? "") ?? [])
          add(key.keybinding, `-${workbench}`);
      }
    }
  return [...rules.values()];
};

/** @returns Monaco's keybinding service. Monaco must be initialized. */
export const resolveKeybindings = async (): Promise<IKeybindingService> => {
  const { getService, IKeybindingService } =
    await import("@codingame/monaco-vscode-api/services");
  return await getService(IKeybindingService);
};

/**
 * Gives the page each of its keys that reaches commands from a text field, when an
 * editor has focus, as any other field does. The key leaves Monaco's VS Code workbench
 * commands, such as Mod+P to open a file, but Monaco's own editing keeps it, such as
 * Mod+/ to comment a line. The submit key always goes to the page. The rules follow the
 * bindings of the nearest shortcut provider.
 */
export const usePageKeys = (
  monaco: Monaco | null,
  keybindings: IKeybindingService | null,
): void => {
  const { allBindings, os } = Shortcut.useContext();
  const bindings = allBindings();
  useEffect(() => {
    if (monaco == null || keybindings == null) return;
    const rules = monaco.editor.addKeybindingRules(
      createRules(monaco, keybindings, bindings, os === "macOS"),
    );
    return () => rules.dispose();
  }, [monaco, keybindings, bindings, os]);
};
