// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

// The order that Shortcut.format prints.
const MODIFIERS = ["Mod", "Control", "Alt", "Shift"];
const PC: Record<string, string> = { Mod: "Ctrl", Control: "Ctrl" };
const MAC: Record<string, string> = { Mod: "Cmd", Control: "Ctrl", Alt: "Option" };
const NAMES: Record<string, string> = { Escape: "Esc", Plus: "+" };

// PageUp prints as "Page Up", and a letter as its capital.
const spellKey = (key: string): string => {
  if (key.length === 1) return key.toUpperCase();
  return NAMES[key] ?? key.replace(/([a-z])([A-Z])/g, "$1 $2");
};

const spellChord = (chord: string, names: Record<string, string>): string => {
  const parts = chord.split("+");
  const modifiers = MODIFIERS.filter((m) => parts.includes(m)).map(
    (m) => names[m] ?? m,
  );
  const keys = parts.filter((part) => !MODIFIERS.includes(part)).map(spellKey);
  // Mod and Control are the same key off macOS.
  return [...new Set(modifiers), ...keys].join("+");
};

const spell = (keys: string, names: Record<string, string>): string =>
  keys
    .split(" ")
    .filter((chord) => chord.length > 0)
    .map((chord) => spellChord(chord, names))
    .join(" then ");

/**
 * @returns a shortcut such as "Mod+K" in words, for outputs that cannot draw keycaps:
 * "Ctrl+K (Cmd+K on macOS)". A shortcut with the same keys on each platform prints
 * once. It reads a shortcut as Shortcut.parse does, but imports nothing, because the
 * search index script runs in plain Node.
 */
export const toText = (keys: string): string => {
  const pc = spell(keys, PC);
  const mac = spell(keys, MAC);
  return pc === mac ? pc : `${pc} (${mac} on macOS)`;
};
