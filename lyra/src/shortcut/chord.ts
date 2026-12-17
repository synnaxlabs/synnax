// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { runtime } from "@synnaxlabs/x";

/**
 * One key plus the modifiers held with it. The key is empty for a modifier alone. Mod
 * is ⌘ on macOS and Ctrl elsewhere. Control is ⌃ on macOS. Elsewhere it is the Ctrl
 * key, so a binding with Control matches the same keys as one with Mod.
 */
export interface Chord {
  key: string;
  mod: boolean;
  control: boolean;
  alt: boolean;
  shift: boolean;
}

/** One chord, or chords pressed one after another. */
export type Binding = Chord[];

const MODIFIERS = ["Mod", "Control", "Alt", "Shift"] as const;
type Modifier = (typeof MODIFIERS)[number];
const MODIFIER_FIELDS: Record<Modifier, keyof Omit<Chord, "key">> = {
  Mod: "mod",
  Control: "control",
  Alt: "alt",
  Shift: "shift",
};

const FUNCTION_KEYS = Array.from({ length: 24 }, (_, i) => `F${i + 1}`);

const NAMED_KEYS = new Set([
  "Plus",
  "Enter",
  "Escape",
  "Tab",
  "Space",
  "Backspace",
  "Delete",
  "Insert",
  "Home",
  "End",
  "PageUp",
  "PageDown",
  "ArrowUp",
  "ArrowDown",
  "ArrowLeft",
  "ArrowRight",
  ...FUNCTION_KEYS,
]);

const CODE_PUNCTUATION: Record<string, string> = {
  Backquote: "`",
  Minus: "-",
  Equal: "=",
  BracketLeft: "[",
  BracketRight: "]",
  Backslash: "\\",
  Semicolon: ";",
  Quote: "'",
  Comma: ",",
  Period: ".",
  Slash: "/",
};

const isLetter = (key: string): boolean => /^[A-Z]$/.test(key);

const isSymbol = (key: string): boolean =>
  key === "Plus" || (key.length === 1 && !isLetter(key));

// Mouse gestures, keys that print but that no key press matches.
const GESTURES = new Set([
  "Click",
  "Drag",
  "Scroll",
  "RightClick",
  "RightDrag",
  "MiddleClick",
  "MiddleDrag",
]);

// Printable ASCII, less the space and the "+" that joins a chord.
const isCharacter = (key: string): boolean => /^[!-*,-~]$/.test(key);

const parseChord = (binding: string, text: string): Chord => {
  const parts = text.split("+");
  const chord: Chord = {
    key: "",
    mod: false,
    control: false,
    alt: false,
    shift: false,
  };
  if (parts.length === 1 && MODIFIERS.includes(text as Modifier)) {
    chord[MODIFIER_FIELDS[text as Modifier]] = true;
    return chord;
  }
  const key = parts.pop() ?? "";
  for (const part of parts) {
    if (!MODIFIERS.includes(part as Modifier))
      throw new Error(`Shortcut "${binding}" has an unknown modifier "${part}"`);
    const field = MODIFIER_FIELDS[part as Modifier];
    if (chord[field]) throw new Error(`Shortcut "${binding}" repeats "${part}"`);
    chord[field] = true;
  }
  const upper = key.toUpperCase();
  if (isCharacter(upper)) chord.key = upper;
  else if (NAMED_KEYS.has(key) || GESTURES.has(key)) chord.key = key;
  else throw new Error(`Shortcut "${binding}" has an unknown key "${key}"`);
  return chord;
};

/**
 * Parses a binding such as "Mod+Shift+P", or a sequence such as "G G". Modifiers are
 * Mod, Control, Alt, and Shift. A key is a printable character or a named key such as
 * Enter, Escape, ArrowUp, or F3. The + key is Plus. A key can also be a mouse gesture:
 * Click, Drag, Scroll, RightClick, RightDrag, MiddleClick, or MiddleDrag. A modifier
 * alone, such as "Shift", is a chord with no key. Gestures and lone modifiers only
 * print, as in "Shift+Drag"; no key press matches them.
 * @throws when the binding names an unknown modifier or key.
 */
export const parse = (binding: string): Binding =>
  binding
    .split(" ")
    .filter((text) => text.length > 0)
    .map((text) => parseChord(binding, text));

const formatChord = (chord: Chord): string => {
  const parts: string[] = MODIFIERS.filter((m) => chord[MODIFIER_FIELDS[m]]);
  if (chord.key.length > 0) parts.push(chord.key);
  return parts.join("+");
};

/** @returns the canonical text of a binding, with modifiers in a fixed order. */
export const format = (binding: Binding): string => binding.map(formatChord).join(" ");

/** @returns whether Mod means Command on the platform. */
export const isMac = (os?: runtime.OS): boolean => os === "macOS";

const typedKey = (key: string): string | null => {
  if (key === " ") return "Space";
  if (key === "+") return "Plus";
  const upper = key.toUpperCase();
  if (isCharacter(upper)) return upper;
  return NAMED_KEYS.has(key) ? key : null;
};

// The key at the event's position on a US keyboard.
const positionKey = (code: string): string | null => {
  if (/^Key[A-Z]$/.test(code)) return code.slice(3);
  if (/^Digit[0-9]$/.test(code)) return code.slice(5);
  return CODE_PUNCTUATION[code] ?? null;
};

/**
 * @returns the chords a keydown can stand for, best match first. A letter keeps the
 * layout's character, so Mod+Z follows the Z on an AZERTY keyboard. The US position
 * stands in when the character is not ASCII, when Shift typed a symbol, and on the
 * digit row. A symbol that Shift typed, such as "?", also matches without Shift.
 */
export const eventChords = (e: KeyboardEvent, os: runtime.OS | undefined): Chord[] => {
  // The input method owns a key while it composes. Safari marks the first such key only
  // with the keyCode.
  // eslint-disable-next-line @typescript-eslint/no-deprecated
  if (e.isComposing || e.keyCode === 229) return [];
  if (e.getModifierState("AltGraph")) return [];
  const mac = isMac(os);
  if (e.metaKey && !mac) return [];
  const mods = {
    mod: mac ? e.metaKey : e.ctrlKey,
    control: mac && e.ctrlKey,
    alt: e.altKey,
    shift: e.shiftKey,
  };
  const typed = typedKey(e.key);
  const position = positionKey(e.code);
  const typedSymbol = typed != null && isSymbol(typed);
  const chords: Chord[] = [];
  if (typed != null) {
    chords.push({ ...mods, key: typed });
    if (e.shiftKey && typedSymbol && typed !== position)
      chords.push({ ...mods, key: typed, shift: false });
  }
  const standsIn =
    typed == null || (e.shiftKey && typedSymbol) || e.code.startsWith("Digit");
  if (position != null && position !== typed && standsIn)
    chords.push({ ...mods, key: position });
  return chords;
};
