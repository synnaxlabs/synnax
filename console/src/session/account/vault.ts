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

// This entry holds "<side>:<count>:" and the first part. The other parts are on one of
// two sides, and a write uses the side that the stored value does not. So a write that
// stops early leaves the stored value whole.
const HEAD = "desktop-account";

// Windows holds at most 2560 bytes of UTF-16 in one entry, and a license key is longer.
const PART_LENGTH = 1200;

const SIDES = ["a", "b"] as const;
type Side = (typeof SIDES)[number];

const partEntry = (side: Side, part: number): string => `${HEAD}.${side}.${part}`;

const get = async (account: string): Promise<string | null> =>
  await invoke("keychain_get", { account });

const set = async (account: string, secret: string): Promise<void> =>
  await invoke("keychain_set", { account, secret });

const remove = async (account: string): Promise<void> =>
  await invoke("keychain_delete", { account });

// Deletes the last part first, so a delete that stops early leaves no gap that hides a
// part from the next one.
const removeParts = async (side: Side, first: number): Promise<void> => {
  let end = first;
  while ((await get(partEntry(side, end))) != null) end++;
  for (let part = end - 1; part >= first; part--) await remove(partEntry(side, part));
};

const readHead = async (): Promise<{
  side: Side;
  count: number;
  text: string;
} | null> => {
  const head = await get(HEAD);
  if (head == null) return null;
  const [side, count] = head.split(":", 2);
  return {
    side: side as Side,
    count: Number(count),
    text: head.slice(side.length + count.length + 2),
  };
};

const readSecrets = async (): Promise<Secrets> => {
  const head = await readHead();
  if (head == null) return {};
  let { text } = head;
  for (let part = 1; part < head.count; part++)
    text += (await get(partEntry(head.side, part))) ?? "";
  return secretsZ.parse(JSON.parse(text));
};

const writeSecrets = async (secrets: Secrets): Promise<void> => {
  if (deep.equal(secrets, {})) {
    await remove(HEAD);
    for (const side of SIDES) await removeParts(side, 1);
    return;
  }
  const old: Side = (await readHead())?.side ?? "b";
  const side: Side = old === "a" ? "b" : "a";
  const text = JSON.stringify(secrets);
  const count = Math.ceil(text.length / PART_LENGTH);
  const partOf = (part: number): string =>
    text.slice(part * PART_LENGTH, (part + 1) * PART_LENGTH);
  for (let part = 1; part < count; part++)
    await set(partEntry(side, part), partOf(part));
  await set(HEAD, `${side}:${count}:${partOf(0)}`);
  await removeParts(old, 1);
  await removeParts(side, count);
};

const secretsOf = ({ [SLICE_NAME]: { link, received } }: StoreState): Secrets => ({
  ...(link != null && { link }),
  ...(received != null && { received }),
});

/**
 * Keeps the login link, with its secret and its license key, in the operating system's
 * keychain in place of the session file.
 */
export const createVault = <S extends StoreState>(): Persist.Vault<S> => {
  // What the keychain holds, or undefined after a write that may have failed midway.
  let held: Secrets | undefined;
  // Secrets from the session file that the keychain does not hold yet. The file keeps
  // them until it does, or a login would be lost.
  let unmoved: Secrets = {};
  const write = async (state: StoreState): Promise<void> => {
    const secrets = secretsOf(state);
    if (held != null && deep.equal(held, secrets)) return;
    held = undefined;
    await writeSecrets(secrets);
    held = secrets;
    unmoved = {};
  };
  const strip = <P extends Partial<S>>(state: P): P => {
    const slice = state[SLICE_NAME];
    if (slice == null) return state;
    const { link, received, ...rest } = slice;
    const isUnmoved = (key: keyof Secrets): boolean =>
      slice[key] != null && deep.equal(slice[key], unmoved[key]);
    const kept = {
      ...(isUnmoved("link") && { link }),
      ...(isUnmoved("received") && { received }),
    };
    if (deep.equal(kept, secretsOf({ [SLICE_NAME]: slice }))) return state;
    return { ...state, [SLICE_NAME]: { ...rest, ...kept } };
  };
  return {
    strip,
    write,
    open: async (state) => {
      // Only a release that kept the link in the file leaves one there.
      const stored = secretsOf(state);
      if (!deep.equal(stored, {})) {
        unmoved = stored;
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
      unmoved = {};
    },
  };
};
