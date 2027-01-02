// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { appLocalDataDir, join } from "@tauri-apps/api/path";
import { LazyStore } from "@tauri-apps/plugin-store";

import { Runtime } from "@/session/runtime";

export interface Entry {
  key: string;
  value: unknown;
}

/** Reads the value for a key, or null if the store does not hold the key. */
export type Read = (key: string) => Promise<unknown>;

/**
 * A SugaredKV is a spiced up key-value store that provides a few extra goodies needed
 * for efficient persistence.
 */
export interface SugaredKV {
  /** @returns the value for the key, or null if the store does not hold the key. */
  get(key: string): Promise<unknown>;
  /** Sets a key-value pair in the store. The value must be serializable. */
  set(key: string, value: unknown): Promise<void>;
  /** Deletes a key-value pair from the store. */
  delete(key: string): Promise<void>;
  /**
   * Write every entry as one unit. A partition commits its state slot and the pointer
   * naming it together, so a reader never sees the pointer moved onto a slot whose
   * bytes did not land.
   */
  setMany(entries: Entry[]): Promise<void>;
  /**
   * Write the entries that build returns, as {@link setMany} does. In a browser, no
   * other tab can write between a read that build makes and this write. Build must
   * await nothing but its reads, or the browser closes the transaction early.
   * @throws {Error} if build throws or the store rejects the write. Nothing is written.
   */
  update(build: (read: Read) => Promise<Entry[]>): Promise<void>;
  /** Delete every key as one unit, for the same reason {@link setMany} exists. */
  deleteMany(keys: string[]): Promise<void>;
  /** Get the number of key-value pairs in the store. */
  length(): Promise<number>;
  /** Every key the store holds, in no particular order. */
  keys(): Promise<string[]>;
  /** Clear the store of all key-value pairs. */
  clear(): Promise<void>;
}

class TauriKV implements SugaredKV {
  private readonly name: string;
  private store: Promise<LazyStore> | null = null;

  constructor(name: string) {
    this.name = name;
  }

  async get<V>(key: string): Promise<V | null> {
    return (await (await this.open()).get<V>(key)) ?? null;
  }

  async set<V>(key: string, value: V): Promise<void> {
    await this.setMany([{ key, value }]);
  }

  async setMany(entries: Entry[]): Promise<void> {
    const store = await this.open();
    for (const { key, value } of entries) await store.set(key, value);
    // One save for the batch: the plugin rewrites the whole file per call.
    await store.save();
  }

  // Only the main window saves the session, so nothing else writes the file.
  async update(build: (read: Read) => Promise<Entry[]>): Promise<void> {
    await this.setMany(await build(async (key) => await this.get(key)));
  }

  async delete(key: string): Promise<void> {
    await this.deleteMany([key]);
  }

  async deleteMany(keys: string[]): Promise<void> {
    const store = await this.open();
    for (const key of keys) await store.delete(key);
    await store.save();
  }

  async length(): Promise<number> {
    return await (await this.open()).length();
  }

  async keys(): Promise<string[]> {
    return await (await this.open()).keys();
  }

  async clear(): Promise<void> {
    const store = await this.open();
    await store.clear();
    await store.save();
  }

  /**
   * The plugin resolves a relative path against the roaming app data directory, which
   * copies whole files between machines at logoff. A session belongs to the machine it
   * runs on, so the file is named absolutely under the local directory instead.
   */
  private open(): Promise<LazyStore> {
    this.store ??= (async () => {
      const path = await join(await appLocalDataDir(), `${this.name}.json`);
      return new LazyStore(path, { autoSave: false, defaults: {} });
    })();
    return this.store;
  }
}

const OBJECT_STORE = "kv";

/**
 * Browser-side store. IndexedDB rather than localStorage: a session holds up to four
 * slots for each of its three partitions, which outgrows localStorage's few-megabyte
 * cap on a heavy workspace, and its quota errors surface only as a failed write.
 */
class IndexedDBKV implements SugaredKV {
  private readonly name: string;
  private db: Promise<IDBDatabase> | null = null;

  constructor(name: string) {
    this.name = name;
  }

  async get<V>(key: string): Promise<V | null> {
    return await this.run("readonly", (store) => store.get(key) as IDBRequest<V>).then(
      (value) => value ?? null,
    );
  }

  async set<V>(key: string, value: V): Promise<void> {
    await this.setMany([{ key, value }]);
  }

  async setMany(entries: Entry[]): Promise<void> {
    await this.update(async () => entries);
  }

  async update(build: (read: Read) => Promise<Entry[]>): Promise<void> {
    const db = await this.open();
    const tx = db.transaction(OBJECT_STORE, "readwrite");
    const store = tx.objectStore(OBJECT_STORE);
    const committed = new Promise<void>((resolve, reject) => {
      tx.oncomplete = () => resolve();
      tx.onabort = tx.onerror = () =>
        reject(new Error(`${this.name} write failed`, { cause: tx.error }));
    });
    try {
      const entries = await build(
        async (key) => (await this.settle<unknown>(store.get(key))) ?? null,
      );
      for (const { key, value } of entries) store.put(value, key);
    } catch (err) {
      // The abort rejects this too, and the caller gets the first error.
      committed.catch(() => {});
      tx.abort();
      throw new Error(`${this.name} write failed`, { cause: err });
    }
    await committed;
  }

  async delete(key: string): Promise<void> {
    await this.deleteMany([key]);
  }

  async deleteMany(keys: string[]): Promise<void> {
    const db = await this.open();
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(OBJECT_STORE, "readwrite");
      const store = tx.objectStore(OBJECT_STORE);
      for (const key of keys) store.delete(key);
      tx.oncomplete = () => resolve();
      tx.onabort = tx.onerror = () =>
        reject(new Error(`${this.name} delete failed`, { cause: tx.error }));
    });
  }

  async length(): Promise<number> {
    return await this.run("readonly", (store) => store.count());
  }

  async keys(): Promise<string[]> {
    return await this.run(
      "readonly",
      (store) => store.getAllKeys() as IDBRequest<string[]>,
    );
  }

  async clear(): Promise<void> {
    const db = await this.open();
    // Resolves on commit, not request success: the callers reload the page right
    // after, and navigation aborts a transaction that has not committed yet.
    await new Promise<void>((resolve, reject) => {
      const tx = db.transaction(OBJECT_STORE, "readwrite");
      tx.objectStore(OBJECT_STORE).clear();
      tx.oncomplete = () => resolve();
      tx.onabort = tx.onerror = () =>
        reject(new Error(`${this.name} clear failed`, { cause: tx.error }));
    });
  }

  private open(): Promise<IDBDatabase> {
    this.db ??= new Promise<IDBDatabase>((resolve, reject) => {
      // Storage is evictable under pressure until the origin asks to keep it. The
      // request is advisory: the engine may grant it silently, refuse it, or ask the
      // user, and the session runs either way.
      void navigator.storage
        ?.persist?.()
        .catch((err: unknown) => console.error("failed to request storage", err));
      const request = indexedDB.open(this.name, 1);
      request.onupgradeneeded = () => request.result.createObjectStore(OBJECT_STORE);
      request.onsuccess = () => resolve(request.result);
      request.onerror = () =>
        reject(new Error(`failed to open ${this.name}`, { cause: request.error }));
    });
    return this.db;
  }

  private async run<V>(
    mode: IDBTransactionMode,
    op: (store: IDBObjectStore) => IDBRequest<V>,
  ): Promise<V> {
    const db = await this.open();
    return await this.settle(
      op(db.transaction(OBJECT_STORE, mode).objectStore(OBJECT_STORE)),
    );
  }

  private async settle<V>(request: IDBRequest<V>): Promise<V> {
    return await new Promise<V>((resolve, reject) => {
      request.onsuccess = () => resolve(request.result);
      request.onerror = () =>
        reject(new Error(`${this.name} operation failed`, { cause: request.error }));
    });
  }
}

/**
 * @param name - The store's name. Tauri makes it a file in the app's local data
 * directory, which holds other stores; IndexedDB databases are already scoped to the
 * origin.
 * @returns A new SugaredKV instance.
 */
export const openSugaredKV = (name: string): SugaredKV =>
  Runtime.ENGINE === "tauri" ? new TauriKV(name) : new IndexedDBKV(name);
