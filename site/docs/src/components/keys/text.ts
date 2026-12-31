// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

const PC: Record<string, string> = { Mod: "Ctrl", Control: "Ctrl" };
const MAC: Record<string, string> = { Mod: "Cmd", Control: "Ctrl", Alt: "Option" };
const NAMES: Record<string, string> = { Escape: "Esc", Plus: "+" };

const spell = (keys: string, modifiers: Record<string, string>): string =>
  keys
    .split(" ")
    .map((chord) =>
      chord
        .split("+")
        .map((key) => modifiers[key] ?? NAMES[key] ?? key)
        // PageUp prints as "Page Up".
        .map((key) => key.replace(/([a-z])([A-Z])/g, "$1 $2"))
        .join("+"),
    )
    .join(" then ");

/**
 * @returns a shortcut such as "Mod+K" in words, for outputs that cannot draw keycaps:
 * "Ctrl+K (Cmd+K on macOS)". A shortcut with the same keys on each platform prints
 * once.
 */
export const toText = (keys: string): string => {
  const pc = spell(keys, PC);
  const mac = spell(keys, MAC);
  return pc === mac ? pc : `${pc} (${mac} on macOS)`;
};
