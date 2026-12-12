// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { invoke } from "@tauri-apps/api/core";

import { Session } from "@/session";

type Address = Pick<Session.Core.Core, "host" | "port" | "insecure" | "username">;

type Target = Address & Pick<Session.Core.Core, "key">;

/**
 * The scheme, user, and address of a Core. The scheme is part of it, so a token saved
 * for TLS never goes out in plain text.
 */
export const addressOf = ({ host, port, insecure, username }: Address): string =>
  `${insecure ? "http" : "https"}://${encodeURIComponent(username)}@${host}:${port}`;

/**
 * The keychain account a saved Core's session token is stored under. It holds the key
 * of the saved Core, so two saved Cores never resume each other's session.
 */
export const accountOf = (core: Target): string => `${addressOf(core)}#${core.key}`;

// The dev server has no keychain, so its sessions last as long as the tab. The tab
// keeps each token sealed with a key that scripts cannot export.
const storageKey = (core: Target): string => `synnax-sealed-token:${accountOf(core)}`;

const CIPHER = { name: "AES-GCM", length: 256 } as const;
const IV_LENGTH = 12;
const KEY_DB = "synnax-session-key";
const KEY_STORE = "keys";
const KEY_ID = "token";

interface SealingKey {
  id: string;
  key: CryptoKey;
}

// Resolves the stored sealing key, and stores fresh in its place when there is none.
const storedKey = async (fresh?: SealingKey): Promise<SealingKey | undefined> => {
  const open = indexedDB.open(KEY_DB, 1);
  open.onupgradeneeded = () => open.result.createObjectStore(KEY_STORE);
  const db = await new Promise<IDBDatabase>((resolve, reject) => {
    open.onsuccess = () => resolve(open.result);
    open.onerror = () =>
      reject(new Error(`failed to open ${KEY_DB}`, { cause: open.error }));
  });
  try {
    return await new Promise((resolve, reject) => {
      const tx = db.transaction(KEY_STORE, fresh == null ? "readonly" : "readwrite");
      const store = tx.objectStore(KEY_STORE);
      const get = store.get(KEY_ID);
      get.onsuccess = () => {
        if (get.result == null && fresh != null) store.put(fresh, KEY_ID);
      };
      tx.oncomplete = () => resolve(get.result ?? fresh);
      tx.onabort = tx.onerror = () =>
        reject(new Error(`${KEY_DB} transaction failed`, { cause: tx.error }));
    });
  } finally {
    db.close();
  }
};

// An entry is the id of the key that sealed it, a dot, and the base64 of IV + sealed.
const readTabToken = async (core: Target): Promise<string | undefined> => {
  const entry = sessionStorage.getItem(storageKey(core));
  if (entry == null) return undefined;
  const [id, sealed] = entry.split(".");
  const stored = await storedKey();
  // clearing the origin's IndexedDB loses the key, and with it the session
  if (stored?.id !== id) {
    sessionStorage.removeItem(storageKey(core));
    return undefined;
  }
  const bytes = Uint8Array.from(atob(sealed), (c) => c.charCodeAt(0));
  const plain = await crypto.subtle.decrypt(
    { name: CIPHER.name, iv: bytes.subarray(0, IV_LENGTH) },
    stored.key,
    bytes.subarray(IV_LENGTH),
  );
  return new TextDecoder().decode(plain);
};

const writeTabToken = async (core: Target, token: string): Promise<void> => {
  const fresh = {
    id: crypto.randomUUID(),
    key: await crypto.subtle.generateKey(CIPHER, false, ["encrypt", "decrypt"]),
  };
  const { id, key } = (await storedKey(fresh)) ?? fresh;
  const iv = crypto.getRandomValues(new Uint8Array(IV_LENGTH));
  const sealed = await crypto.subtle.encrypt(
    { name: CIPHER.name, iv },
    key,
    new TextEncoder().encode(token),
  );
  const bytes = new Uint8Array(IV_LENGTH + sealed.byteLength);
  bytes.set(iv);
  bytes.set(new Uint8Array(sealed), IV_LENGTH);
  sessionStorage.setItem(
    storageKey(core),
    `${id}.${btoa(String.fromCharCode(...bytes))}`,
  );
};

/** Reports whether this tab holds a session token for the Core, on the dev server. */
export const tabHoldsToken = (core: Target): boolean =>
  sessionStorage.getItem(storageKey(core)) != null;

/**
 * Reads the session token saved for the Core: from the keychain on desktop and from
 * the tab on the dev server. Resolves undefined when none is saved, and always on a
 * page a Core serves.
 *
 * @throws if the keychain cannot be read, or the tab's token fails to decrypt.
 */
export const readToken = async (core: Target): Promise<string | undefined> => {
  if (!Session.Runtime.CORE_SELECTABLE) return undefined;
  if (Session.Runtime.ENGINE !== "tauri") return await readTabToken(core);
  const token = await invoke<string | null>("keychain_get", {
    account: accountOf(core),
  });
  return token ?? undefined;
};

/**
 * Saves the Core's session token. A no-op on a page a Core serves.
 *
 * @throws if the keychain cannot be written.
 */
export const writeToken = async (core: Target, token: string): Promise<void> => {
  if (!Session.Runtime.CORE_SELECTABLE) return;
  if (Session.Runtime.ENGINE !== "tauri") {
    await writeTabToken(core, token);
    return;
  }
  await invoke("keychain_set", { account: accountOf(core), secret: token });
};

/**
 * Removes the Core's saved session token. A no-op on a page a Core serves.
 *
 * @param expected - Removes the token only while it is still this one, so a token
 * another window saved since stays.
 * @throws if the keychain cannot be written.
 */
export const deleteToken = async (core: Target, expected?: string): Promise<void> => {
  if (!Session.Runtime.CORE_SELECTABLE) return;
  if (Session.Runtime.ENGINE !== "tauri") {
    if (expected == null || (await readTabToken(core)) === expected)
      sessionStorage.removeItem(storageKey(core));
    return;
  }
  await invoke("keychain_delete", { account: accountOf(core), expected });
};

/**
 * Moves the session token the keychain holds for one Core to another, such as the same
 * Core under a new username. It writes the new entry before it deletes the old one. A
 * no-op on a page a Core serves, and when no token is saved.
 *
 * @throws if the keychain cannot be read or written.
 */
export const moveToken = async (from: Target, to: Target): Promise<void> => {
  const token = await readToken(from);
  if (token == null) return;
  await writeToken(to, token);
  await deleteToken(from, token);
};
