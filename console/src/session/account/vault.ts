// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { deep } from "@synnaxlabs/x";
import { invoke } from "@tauri-apps/api/core";
import type { z } from "zod";

import { SLICE_NAME, sliceStateZ, type StoreState } from "@/session/account/slice";
import type { Persist } from "@/session/persist";

const secretsZ = sliceStateZ.pick({ link: true, received: true });
type Secrets = z.infer<typeof secretsZ>;

const ENTRY = "desktop-account";

// Windows holds at most 2560 bytes of UTF-16 in one entry, and a license key is longer.
const PART_LENGTH = 1200;

const entryOf = (part: number): string => `${ENTRY}.${part}`;

const get = async (part: number): Promise<string | null> =>
  await invoke("keychain_get", { account: entryOf(part) });

const set = async (part: number, secret: string): Promise<void> =>
  await invoke("keychain_set", { account: entryOf(part), secret });

const deleteFrom = async (first: number): Promise<void> => {
  for (let part = first; (await get(part)) != null; part++)
    await invoke("keychain_delete", { account: entryOf(part) });
};

// The first entry starts with the number of entries and a colon.
const readSecrets = async (): Promise<Secrets> => {
  const first = await get(0);
  if (first == null) return {};
  const split = first.indexOf(":");
  const count = Number(first.slice(0, split));
  const parts = [first.slice(split + 1)];
  for (let part = 1; part < count; part++) parts.push((await get(part)) ?? "");
  return secretsZ.parse(JSON.parse(parts.join("")));
};

const writeSecrets = async (secrets: Secrets): Promise<void> => {
  if (secrets.link == null && secrets.received == null) return await deleteFrom(0);
  const text = JSON.stringify(secrets);
  const count = Math.ceil(text.length / PART_LENGTH);
  const partOf = (part: number): string =>
    text.slice(part * PART_LENGTH, (part + 1) * PART_LENGTH);
  for (let part = 1; part < count; part++) await set(part, partOf(part));
  // Last, so a write that stops early leaves the shorter value before it readable.
  await set(0, `${count}:${partOf(0)}`);
  await deleteFrom(count);
};

const secretsOf = ({ [SLICE_NAME]: { link, received } }: StoreState): Secrets => ({
  ...(link != null && { link }),
  ...(received != null && { received }),
});

const strip = <S extends Partial<StoreState>>(state: S): S => {
  const slice = state[SLICE_NAME];
  if (slice?.link == null && slice?.received == null) return state;
  const { link: _, received: __, ...rest } = slice;
  return { ...state, [SLICE_NAME]: rest };
};

/**
 * Keeps the login link, with its secret and its license key, in the operating system's
 * keychain in place of the session file.
 */
export const createVault = <S extends StoreState>(): Persist.Vault<S> => {
  // What the keychain holds, or undefined after a write that may have failed midway.
  let held: Secrets | undefined;
  const write = async (state: StoreState): Promise<void> => {
    const secrets = secretsOf(state);
    if (held != null && deep.equal(held, secrets)) return;
    held = undefined;
    await writeSecrets(secrets);
    held = secrets;
  };
  return {
    strip,
    write,
    open: async (state) => {
      // Only a release that kept the link in the file leaves one there.
      const stored = secretsOf(state);
      if (!deep.equal(stored, {})) {
        await write(state);
        return state;
      }
      // An unreadable keychain must not look like a logout, which would delete it.
      held = stored;
      held = await readSecrets();
      return { ...state, [SLICE_NAME]: { ...state[SLICE_NAME], ...held } };
    },
    clear: async () => {
      held = undefined;
      await writeSecrets({});
      held = {};
    },
  };
};
