// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { LazyStore, Store as TauriStore } from "@tauri-apps/plugin-store";
import * as z from "zod";

import { Runtime } from "@/session/runtime";

/**
 * The store the 0.56 and earlier Console wrote. Relative, so it resolves against the
 * roaming app data directory where 0.56 left it. Only {@link clearPasswords} writes it.
 */
const STORE_PATH = "persisted-state.json";

const SLOT_KEY = "console-version";
const STATE_KEY = "console-persisted-state";

const slotZ = z.object({ version: z.number().int() });

export interface Reader {
  (key: string): Promise<unknown>;
}

const tauriReader = (): Reader => {
  const store = new LazyStore(STORE_PATH, { autoSave: false });
  return async (key) => (await store.get(key)) ?? null;
};

// The pre-IndexedDB browser build namespaced localStorage by the store's filename.
const localStorageReader = (): Reader => {
  const read = (key: string): unknown => {
    const item = localStorage.getItem(`${STORE_PATH}:${key}`);
    return item == null ? null : JSON.parse(item);
  };
  return async (key) => read(key);
};

export const openReader = (): Reader =>
  Runtime.ENGINE === "tauri" ? tauriReader() : localStorageReader();

/** The legacy store, opened to change its slots in place. */
export interface Store {
  /** Every state slot the store holds, by key. */
  readSlots: () => Promise<Map<string, unknown>>;
  /** Overwrites the given slots and leaves every other key as it is. */
  writeSlots: (slots: Map<string, unknown>) => Promise<void>;
  close: () => Promise<void>;
}

const isSlotKey = (key: string): boolean => key.startsWith(`${STATE_KEY}.`);

const openTauriStore = async (): Promise<Store> => {
  const store = await TauriStore.load(STORE_PATH, { autoSave: false, defaults: {} });
  return {
    readSlots: async () => {
      const slots = new Map<string, unknown>();
      for (const key of (await store.keys()).filter(isSlotKey))
        slots.set(key, await store.get(key));
      return slots;
    },
    writeSlots: async (slots) => {
      for (const [key, value] of slots) await store.set(key, value);
      await store.save();
    },
    // The plugin writes every open store to disk when the app exits.
    close: async () => await store.close(),
  };
};

const openLocalStorageStore = (): Store => {
  const prefix = `${STORE_PATH}:`;
  return {
    readSlots: async () =>
      new Map(
        Object.keys(localStorage)
          .filter(
            (key) => key.startsWith(prefix) && isSlotKey(key.slice(prefix.length)),
          )
          .map((key) => [
            key.slice(prefix.length),
            JSON.parse(localStorage.getItem(key) ?? "null"),
          ]),
      ),
    writeSlots: async (slots) =>
      slots.forEach((value, key) =>
        localStorage.setItem(`${prefix}${key}`, JSON.stringify(value)),
      ),
    close: async () => {},
  };
};

export const openStore = async (): Promise<Store> =>
  Runtime.ENGINE === "tauri" ? await openTauriStore() : openLocalStorageStore();

/**
 * Reads the whole state blob the previous release last committed, or null when it left
 * none behind.
 * @param read - Reader over the legacy store.
 */
export const readState = async (read: Reader): Promise<unknown> => {
  const slot = slotZ.safeParse(await read(SLOT_KEY));
  if (!slot.success) return null;
  return await read(`${STATE_KEY}.${slot.data.version}`);
};
