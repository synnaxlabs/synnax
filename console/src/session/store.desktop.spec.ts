// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted((): { engine: "tauri" } => ({ engine: "tauri" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

vi.mock("@tauri-apps/api/window", () => ({
  getCurrentWindow: () => ({ label: "main" }),
}));

import { Drift } from "@synnaxlabs/drift";

import { Session } from "@/session";
import { MemoryKV } from "@/testutil";

// The longest entry Windows Credential Manager takes, in UTF-16 units.
const MAX_ENTRY_LENGTH = 1280;

const LINK: Session.Account.Link = {
  secret: "link-secret",
  email: "someone@example.com",
  user: "user_a",
};

const RECEIVED: Session.Account.Received = {
  ...LINK,
  key: `license-key-${"k".repeat(4000)}`,
  analyticsAllowed: true,
};

interface KeychainArgs {
  account: string;
  secret: string;
}

describe("createStore in Synnax Desktop", () => {
  let db: MemoryKV;
  let keychain: Map<string, string>;
  let locked: boolean;
  let unreadable: boolean;
  /** The number of keychain writes that succeed before the keychain locks. */
  let writesLeft: number;
  let onPersistError: ReturnType<typeof vi.fn<(error: Error) => void>>;

  beforeEach(() => {
    db = new MemoryKV();
    keychain = new Map();
    locked = false;
    unreadable = false;
    writesLeft = Infinity;
    onPersistError = vi.fn<(error: Error) => void>();
    mockIPC((cmd, args) => {
      if (!cmd.startsWith("keychain_")) return undefined;
      if (locked) throw new Error("the keychain is locked");
      if (unreadable && cmd === "keychain_get") throw new Error("the read was denied");
      const { account, secret } = args as unknown as KeychainArgs;
      if (cmd === "keychain_get") return keychain.get(account) ?? null;
      if (cmd === "keychain_delete") return void keychain.delete(account);
      if (writesLeft-- <= 0) throw new Error("the keychain is locked");
      if (secret.length > MAX_ENTRY_LENGTH) throw new Error("the entry is too long");
      return void keychain.set(account, secret);
    });
  });

  afterEach(clearMocks);

  const createStore = async (): Promise<Session.Store> =>
    await Session.createStore({
      runtime: new Drift.NoopRuntime(),
      enablePrerender: false,
      openKV: () => db,
      onPersistError,
    });

  const flush = async (store: Session.Store): Promise<void> =>
    await Session.Persist.flush(store.dispatch);

  /** Logs the machine out as an erase of all data does. */
  const erase = async (store: Session.Store): Promise<void> => {
    store.dispatch(Session.Account.clear());
    await Session.Persist.clearSecrets(store.dispatch);
    await flush(store);
  };

  const readAccount = (store: Session.Store): Session.Account.SliceState =>
    Session.Account.selectSliceState(store.getState());

  const readFile = (): string => JSON.stringify([...db.store.values()]);

  const readKeychain = (): string => [...keychain.values()].join("");

  /** Stores the session file of the 0.62 release, with the account in two slots. */
  const writeShippedFile = (account: Partial<Session.Account.SliceState>): void => {
    const slice = { version: 0, analyticsAllowed: true, ...account };
    db.store.set("global.0", { account: slice });
    db.store.set("global.1", { account: slice });
    db.store.set("global.slot", { slot: 1 });
  };

  it("should keep the link in the keychain and out of the session file", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await flush(store);
    expect(readFile()).not.toContain(LINK.secret);
    expect(readKeychain()).toContain(LINK.secret);
    expect(readAccount(await createStore())).toEqual({
      version: 0,
      link: LINK,
      analyticsAllowed: true,
    });
  });

  it("should keep a received license key in the keychain and out of the session file", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.receive(RECEIVED));
    await flush(store);
    expect(readFile()).not.toContain("license-key-");
    expect(readAccount(await createStore()).received).toEqual(RECEIVED);
    expect(onPersistError).not.toHaveBeenCalledWith(
      expect.objectContaining({ message: "failed to write the secret store" }),
    );
  });

  it("should drop the license key from the keychain once it is applied", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.receive(RECEIVED));
    await flush(store);
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await flush(store);
    expect(readKeychain()).not.toContain("kkkk");
    const account = readAccount(await createStore());
    expect(account.received).toBeUndefined();
    expect(account.link).toEqual(LINK);
  });

  it("should delete the link from the keychain when the account is cleared", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await flush(store);
    store.dispatch(Session.Account.clear());
    await flush(store);
    expect(keychain.size).toBe(0);
    expect(readAccount(await createStore()).link).toBeUndefined();
  });

  it("should delete the link from the keychain when the state is cleared", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await flush(store);
    expect(keychain.size).toBe(1);
    store.dispatch(Session.Persist.clearState());
    await flush(store);
    expect(keychain.size).toBe(0);
  });

  it("should move the secrets of an earlier release out of every slot of the file", async () => {
    writeShippedFile({ link: LINK, received: RECEIVED });
    const account = readAccount(await createStore());
    expect(account.link).toEqual(LINK);
    expect(account.received).toEqual(RECEIVED);
    expect(account.analyticsAllowed).toBe(true);
    expect(readFile()).not.toContain(LINK.secret);
    expect(readFile()).not.toContain("license-key-");
    expect(readAccount(await createStore())).toEqual(account);
  });

  it("should keep the secrets of an earlier release in the file while the keychain is locked", async () => {
    writeShippedFile({ link: LINK });
    locked = true;
    expect(readAccount(await createStore()).link).toEqual(LINK);
    expect(readFile()).toContain(LINK.secret);
    expect(onPersistError).toHaveBeenCalledWith(
      expect.objectContaining({ message: "failed to open the secret store" }),
    );
    locked = false;
    expect(readAccount(await createStore()).link).toEqual(LINK);
    expect(readFile()).not.toContain(LINK.secret);
  });

  it("should keep the secrets of an earlier release through a save while the keychain is locked", async () => {
    writeShippedFile({ link: LINK });
    locked = true;
    const store = await createStore();
    store.dispatch(Session.Account.setAnalyticsAllowed(false));
    await expect(flush(store)).rejects.toThrow("failed to write the secret store");
    const reopened = await createStore();
    expect(readAccount(reopened)).toEqual({
      version: 0,
      link: LINK,
      analyticsAllowed: false,
    });
    locked = false;
    await flush(reopened);
    expect(readFile()).not.toContain(LINK.secret);
    expect(readAccount(await createStore()).link).toEqual(LINK);
  });

  it("should keep a new login out of the file that holds the login of an earlier release", async () => {
    writeShippedFile({ link: LINK });
    locked = true;
    const store = await createStore();
    const link = { ...LINK, secret: "new-secret" };
    store.dispatch(Session.Account.link({ ...link, analyticsAllowed: true }));
    await expect(flush(store)).rejects.toThrow("failed to write the secret store");
    expect(readFile()).not.toContain("new-secret");
    locked = false;
    await flush(store);
    expect(readFile()).not.toContain(LINK.secret);
    expect(readAccount(await createStore()).link).toEqual(link);
  });

  it("should keep the stored license key whole when the write of a new one stops early", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.receive(RECEIVED));
    await flush(store);
    const next = { ...RECEIVED, key: `license-key-${"n".repeat(4000)}` };
    store.dispatch(Session.Account.receive(next));
    writesLeft = 2;
    await expect(flush(store)).rejects.toThrow("failed to write the secret store");
    expect(readAccount(await createStore()).received).toEqual(RECEIVED);
    writesLeft = Infinity;
    await flush(store);
    expect(readAccount(await createStore()).received).toEqual(next);
    expect(readKeychain()).not.toContain("kkkk");
  });

  it("should reject the flush of a logout that the keychain refuses", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await flush(store);
    locked = true;
    store.dispatch(Session.Account.clear());
    await expect(flush(store)).rejects.toThrow("failed to write the secret store");
    locked = false;
    await flush(store);
    expect(keychain.size).toBe(0);
  });

  it("should not log the machine out when a launch cannot read the keychain", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await flush(store);
    locked = true;
    const blocked = await createStore();
    expect(readAccount(blocked).link).toBeUndefined();
    locked = false;
    blocked.dispatch(Session.Account.setAnalyticsAllowed(false));
    await flush(blocked);
    expect(readAccount(await createStore()).link).toEqual(LINK);
  });

  it("should erase a login that the launch could not read", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.receive(RECEIVED));
    await flush(store);
    unreadable = true;
    const blocked = await createStore();
    unreadable = false;
    await erase(blocked);
    expect(keychain.size).toBe(0);
  });

  it("should delete the login and reject when an erase cannot read the keychain", async () => {
    const store = await createStore();
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await flush(store);
    unreadable = true;
    const blocked = await createStore();
    await expect(erase(blocked)).rejects.toThrow("failed to clear the secret store");
    expect(keychain.size).toBe(0);
  });

  it("should erase the login of an earlier release from every slot of the file", async () => {
    writeShippedFile({ link: LINK });
    locked = true;
    const store = await createStore();
    locked = false;
    await erase(store);
    expect(readFile()).not.toContain(LINK.secret);
    expect(keychain.size).toBe(0);
  });

  it("should save the rest of the state and try again after a refused write", async () => {
    const store = await createStore();
    locked = true;
    store.dispatch(Session.Account.link({ ...LINK, analyticsAllowed: true }));
    await expect(flush(store)).rejects.toThrow("failed to write the secret store");
    expect(readFile()).toContain('"analyticsAllowed":true');
    expect(readFile()).not.toContain(LINK.secret);
    expect(onPersistError).toHaveBeenCalledWith(
      expect.objectContaining({ message: "failed to write the secret store" }),
    );
    locked = false;
    await flush(store);
    expect(readAccount(await createStore()).link).toEqual(LINK);
  });
});
