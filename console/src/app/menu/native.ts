// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import {
  Menu,
  MenuItem,
  type PredefinedMenuItemOptions,
  Submenu,
} from "@tauri-apps/api/menu";

import { isCommand, type Item, LAYOUT } from "@/app/menu/layout";
import type { Command } from "@/platform/command";

// The keys macOS can show beside an item, by the name Lyra gives them.
const NAMED_KEYS = new Set([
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
]);
const CHARACTERS = new Set(["`", "\\", "[", "]", ",", "=", "-", ".", "'", ";", "/"]);
const LETTER_OR_DIGIT = /^[A-Z0-9]$/;
const FUNCTION_KEY = /^F([1-9]|1\d|2[0-4])$/;

// Each time the bar shows, Tauri gives macOS the submenus with these ids to fill: the
// Window menu with the open windows, and the Help menu with a search field.
const ROLE_IDS = {
  window: "__tauri_window_menu__",
  help: "__tauri_help_menu__",
} as const;

/**
 * @returns the binding as an accelerator, such as "Cmd+Shift+P", or null when a menu
 * cannot show it. A menu shows one chord that a text field passes to the commands.
 * WebKit gives the menu each key that the page leaves alone, so a key that the field
 * keeps would run the item while a person types.
 */
const toAccelerator = (binding: Shortcut.Binding): string | null => {
  const [chord] = binding;
  if (binding.length !== 1 || !Shortcut.reachesCommandsInField(binding)) return null;
  const { key, mod, control, alt, shift } = chord;
  const fn = FUNCTION_KEY.test(key);
  if (!LETTER_OR_DIGIT.test(key) && !CHARACTERS.has(key) && !NAMED_KEYS.has(key) && !fn)
    return null;
  const modifiers = [
    mod && "Cmd",
    control && "Ctrl",
    alt && "Alt",
    shift && "Shift",
  ].filter((m) => m !== false);
  return [...modifiers, key].join("+");
};

// An item shows the first of its keys that runs its command now, so Mod+W shows on the
// item it closes. A gray item shows a key that no command takes.
const acceleratorOf = (
  ctx: Shortcut.ContextValue,
  command: string,
  enabled: boolean,
): string | null => {
  for (const binding of ctx.bindings(command)) {
    const accelerator = toAccelerator(binding);
    if (accelerator == null) continue;
    const runs = ctx.commandOf(binding);
    if (runs === command || (runs == null && !enabled)) return accelerator;
  }
  return null;
};

interface CommandItem {
  command: string;
  item: MenuItem;
  enabled: boolean;
  accelerator: string | null;
}

/** The menu bar of one window. */
export interface NativeMenu {
  /** Grays each item that no active area provides, and shows the keys that run it. */
  sync: (ctx: Shortcut.ContextValue) => Promise<void>;
  /** Shows the menu bar of the window. */
  show: () => Promise<void>;
  close: () => Promise<void>;
}

interface CreateNativeMenuParams {
  commands: Command.Command[];
  run: (command: string) => void;
}

/** Builds the menu bar from the layout. Every item starts gray. */
export const createNativeMenu = async ({
  commands,
  run,
}: CreateNativeMenuParams): Promise<NativeMenu> => {
  const names = new Map(commands.map(({ key, commandName }) => [key, commandName]));
  const entries: CommandItem[] = [];
  // Tauri routes a click by the item's id across every window, so each item takes the
  // unique id Tauri makes.
  const createItem = async (command: string): Promise<MenuItem> => {
    const text = names.get(command);
    if (text == null) throw new Error(`The menu bar has no command ${command}`);
    const item = await MenuItem.new({
      text,
      enabled: false,
      action: () => run(command),
    });
    entries.push({ command, item, enabled: false, accelerator: null });
    return item;
  };
  const toNative = async (item: Item): Promise<MenuItem | PredefinedMenuItemOptions> =>
    isCommand(item) ? await createItem(item) : { item: item.native };
  const submenus = await Promise.all(
    LAYOUT.map(
      async ({ name, items, role }) =>
        await Submenu.new({
          id: role == null ? undefined : ROLE_IDS[role],
          text: name,
          items: await Promise.all(items.map(toNative)),
        }),
    ),
  );
  const menu = await Menu.new({ items: submenus });
  return {
    sync: async (ctx) => {
      const updates: Promise<void>[] = [];
      for (const entry of entries) {
        const enabled = ctx.available(entry.command);
        const accelerator = acceleratorOf(ctx, entry.command, enabled);
        if (enabled !== entry.enabled) {
          entry.enabled = enabled;
          updates.push(entry.item.setEnabled(enabled));
        }
        if (accelerator !== entry.accelerator) {
          entry.accelerator = accelerator;
          updates.push(entry.item.setAccelerator(accelerator));
        }
      }
      await Promise.all(updates);
    },
    show: async () => {
      await menu.setAsAppMenu();
    },
    close: async () => {
      await Promise.all([
        menu.close(),
        ...submenus.map(async (s) => await s.close()),
        ...entries.map(async ({ item }) => await item.close()),
      ]);
    },
  };
};
