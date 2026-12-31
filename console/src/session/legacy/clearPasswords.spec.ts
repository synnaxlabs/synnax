// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { beforeEach, describe, expect, it, vi } from "vitest";

const mocks = vi.hoisted(() => {
  const ref: {
    engine: "web" | "tauri";
    entries: Map<string, unknown>;
    path: string;
    calls: string[];
  } = { engine: "web", entries: new Map(), path: "", calls: [] };
  return ref;
});

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

// The desktop store is a file behind Tauri IPC, so the plugin stands in for it.
vi.mock("@tauri-apps/plugin-store", () => ({
  LazyStore: class {},
  Store: {
    load: async (path: string) => {
      mocks.path = path;
      return {
        keys: async () => [...mocks.entries.keys()],
        get: async (key: string) => structuredClone(mocks.entries.get(key)),
        set: async (key: string, value: unknown) => {
          mocks.calls.push(`set ${key}`);
          mocks.entries.set(key, value);
        },
        save: async () => {
          mocks.calls.push("save");
        },
        close: async () => {
          mocks.calls.push("close");
        },
      };
    },
  },
}));

import { Legacy } from "@/session/legacy";

const PREFIX = "persisted-state.json:";
const SLOT = "console-persisted-state";

// Made up, in the shape 0.56 wrote. The text outside the Cores says "password" too.
const createSlot = (password: string) => ({
  version: { consoleVersion: "0.56.12", updateNotificationsSilenced: false },
  cluster: {
    version: "3.0.0",
    activeCluster: "b",
    clusters: {
      b: {
        name: "Test stand",
        host: "stand.example.com",
        port: "9090",
        username: "operator",
        password,
        secure: true,
        key: "b",
      },
      a: { name: "New", host: "h", port: 9091, username: "", password: "", key: "a" },
    },
  },
  schematic: {
    schematics: {
      s: { label: 'password: 50 °C \u2028 "text"', zoom: 0.1234567890123 },
    },
  },
  layout: { layouts: { p: { args: { password: "a label, not a login" } } } },
});

// The shape before version 2.0.0 of the cluster slice.
const createPropsSlot = (password: string) => ({
  cluster: {
    activeCluster: null,
    clusters: {
      a: { key: "a", name: "Old", props: { host: "h", port: 9090, password } },
    },
  },
});

const readLocalStorage = (): Record<string, string> => ({ ...localStorage });

describe("Legacy.clearPasswords", () => {
  beforeEach(() => {
    localStorage.clear();
    mocks.engine = "web";
    mocks.entries.clear();
    mocks.calls = [];
  });

  describe("browser", () => {
    it("should change only the passwords of the Cores, in every slot", async () => {
      const before = {
        [`${PREFIX}console-version`]: '{"version":1}',
        [`${PREFIX}${SLOT}.0`]: JSON.stringify(createSlot("first-secret")),
        [`${PREFIX}${SLOT}.1`]: JSON.stringify(createSlot("second-secret")),
        [`${PREFIX}${SLOT}.2`]: JSON.stringify(createPropsSlot("third-secret")),
        unrelated: '{"password":"first-secret"}',
      };
      Object.entries(before).forEach(([key, text]) => localStorage.setItem(key, text));
      await Legacy.clearPasswords();
      expect(readLocalStorage()).toEqual({
        ...before,
        [`${PREFIX}${SLOT}.0`]: before[`${PREFIX}${SLOT}.0`].replace(
          "first-secret",
          "cleared",
        ),
        [`${PREFIX}${SLOT}.1`]: before[`${PREFIX}${SLOT}.1`].replace(
          "second-secret",
          "cleared",
        ),
        [`${PREFIX}${SLOT}.2`]: before[`${PREFIX}${SLOT}.2`].replace(
          "third-secret",
          "cleared",
        ),
      });
    });

    it("should leave the migration able to read the store", async () => {
      localStorage.setItem(`${PREFIX}console-version`, '{"version":1}');
      localStorage.setItem(
        `${PREFIX}${SLOT}.1`,
        JSON.stringify(createSlot("first-secret")),
      );
      const before = await Legacy.migrate();
      await Legacy.clearPasswords();
      expect(before.core?.selected).toBe("b");
      expect(await Legacy.migrate()).toEqual(before);
    });

    it("should clear the other slots when it cannot read one", async () => {
      localStorage.setItem(`${PREFIX}${SLOT}.0`, '{"cluster":{');
      localStorage.setItem(
        `${PREFIX}${SLOT}.1`,
        JSON.stringify(createSlot("first-secret")),
      );
      await expect(Legacy.clearPasswords()).rejects.toThrow(
        "failed to read a legacy state slot",
      );
      expect(readLocalStorage()).toEqual({
        [`${PREFIX}${SLOT}.0`]: '{"cluster":{',
        [`${PREFIX}${SLOT}.1`]: JSON.stringify(createSlot("cleared")),
      });
    });

    it.each<[string, unknown]>([
      ["null", null],
      ["no Cores", { layout: {} }],
      ["a corrupt Core registry", { cluster: { clusters: "corrupt" } }],
      ["a corrupt Core", { cluster: { clusters: { a: null } } }],
    ])("should leave a slot that holds %s as it is", async (_, slot) => {
      const text = JSON.stringify(slot);
      localStorage.setItem(`${PREFIX}${SLOT}.0`, text);
      await Legacy.clearPasswords();
      expect(readLocalStorage()).toEqual({ [`${PREFIX}${SLOT}.0`]: text });
    });
  });

  describe("desktop", () => {
    beforeEach(() => {
      mocks.engine = "tauri";
    });

    it("should change only the slots that hold a password, and save once", async () => {
      mocks.entries.set("console-version", { version: 0 });
      mocks.entries.set(`${SLOT}.0`, createSlot("first-secret"));
      mocks.entries.set(`${SLOT}.1`, createSlot(""));
      await Legacy.clearPasswords();
      expect(mocks.path).toBe("persisted-state.json");
      expect(Object.fromEntries(mocks.entries)).toEqual({
        "console-version": { version: 0 },
        [`${SLOT}.0`]: createSlot("cleared"),
        [`${SLOT}.1`]: createSlot(""),
      });
      expect(mocks.calls).toEqual([`set ${SLOT}.0`, "save", "close"]);
    });

    it("should write nothing once the passwords are gone", async () => {
      mocks.entries.set(`${SLOT}.0`, createSlot("first-secret"));
      await Legacy.clearPasswords();
      mocks.calls = [];
      await Legacy.clearPasswords();
      // An open store is written when the app exits, so it must close.
      expect(mocks.calls).toEqual(["close"]);
    });
  });
});
