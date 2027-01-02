// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { openStore, type Store } from "@/session/legacy/read";

// Not empty: 0.56 crashes at startup when the password of its active Core is empty.
const CLEARED_PASSWORD = "cleared";

const isRecord = (value: unknown): value is Record<string, unknown> =>
  typeof value === "object" && value !== null;

const clearPassword = (params: unknown): boolean => {
  if (!isRecord(params)) return false;
  const { password } = params;
  if (typeof password !== "string" || password === "" || password === CLEARED_PASSWORD)
    return false;
  params.password = CLEARED_PASSWORD;
  return true;
};

const clearSlot = (state: unknown): boolean => {
  if (!isRecord(state) || !isRecord(state.cluster)) return false;
  const { clusters } = state.cluster;
  if (!isRecord(clusters)) return false;
  let changed = false;
  for (const core of Object.values(clusters)) {
    if (!isRecord(core)) continue;
    // The connection parameters sat under props before version 2.0.0 of the slice.
    for (const params of [core, core.props]) if (clearPassword(params)) changed = true;
  }
  return changed;
};

/**
 * Replaces each password that 0.56 or earlier saved in the legacy store with a
 * placeholder, in every slot. Everything else stays as it is, so a rollback finds its
 * state and only has to log in again. Writes nothing when there is no password.
 * @param open - Opens the legacy store. Defaults to the real one.
 * @throws {AggregateError} if a slot is not readable, after it clears the others.
 */
export const clearPasswords = async (
  open: () => Promise<Store> = openStore,
): Promise<void> => {
  const store = await open();
  try {
    const changed = new Map<string, unknown>();
    const unreadable: unknown[] = [];
    for (const key of await store.slotKeys())
      try {
        const state = await store.get(key);
        if (clearSlot(state)) changed.set(key, state);
      } catch (err) {
        unreadable.push(err);
      }
    if (changed.size > 0) await store.setMany(changed);
    if (unreadable.length > 0)
      throw new AggregateError(unreadable, "failed to read a legacy state slot");
  } finally {
    await store.close();
  }
};
