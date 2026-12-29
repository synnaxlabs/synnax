// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Size, TimeStamp } from "@synnaxlabs/x";
import { emit } from "@tauri-apps/api/event";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { afterEach, describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import { Native } from "@/native";

const STARTED = 1_700_000_000_000_000_000n;

// As the native side sends it: with the names of the state file, and times as strings.
const SNAPSHOT = {
  condition: "held",
  icon_hidden: false,
  file_vault: true,
  hold: { user: "ana", created: String(STARTED), start_type: "delayed" },
  state: {
    version: "0.63.0",
    data: "/Library/Application Support/synnax-core/data",
    phase: "stopped",
    step: "serve",
    process: 412,
    started: String(STARTED),
    updated: String(STARTED),
    addresses: [],
    activities: [
      {
        type: "task",
        name: "Load cells",
        started: String(STARTED),
        auto_start: false,
      },
    ],
  },
};

const mockCommands = (answers: Record<string, unknown> = {}) => {
  const calls: [string, unknown][] = [];
  mockIPC(
    (command, args) => {
      calls.push([command, args]);
      return answers[command];
    },
    { shouldMockEvents: true },
  );
  return calls;
};

describe("Native.tauri", () => {
  afterEach(clearMocks);

  it("should read the state now, and again at each change until it ends", async () => {
    mockCommands({ core: SNAPSHOT });
    const onChange = vi.fn<(snapshot: Core.Snapshot) => void>();
    const end = Native.tauri().watchCore(onChange);
    await vi.waitFor(() => expect(onChange).toHaveBeenCalledOnce());
    expect(onChange.mock.calls[0][0]).toMatchObject({
      condition: "held",
      fileVault: true,
      hold: { user: "ana", created: new TimeStamp(STARTED), startType: "delayed" },
      state: { activities: [{ type: "task", name: "Load cells", autoStart: false }] },
    });
    await emit("core", { ...SNAPSHOT, condition: "starting" });
    expect(onChange).toHaveBeenCalledTimes(2);
    expect(onChange.mock.lastCall?.[0].condition).toBe("starting");
    end();
    await emit("core", SNAPSHOT);
    expect(onChange).toHaveBeenCalledTimes(2);
  });

  it("should read an update, and show the Core without one that it cannot read", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const update = {
      from: "0.63.0",
      to: "0.64.0",
      phase: "running",
      step: "install",
      when_idle: false,
      undo: false,
      refused: false,
      process: 512,
      started: String(STARTED),
      updated: String(STARTED),
    };
    const snapshot = { ...SNAPSHOT, condition: "updating", latest: "0.64.0", update };
    mockCommands({ core: snapshot });
    const onChange = vi.fn<(snapshot: Core.Snapshot) => void>();
    Native.tauri().watchCore(onChange);
    await vi.waitFor(() => expect(onChange).toHaveBeenCalledOnce());
    expect(onChange.mock.calls[0][0]).toMatchObject({
      condition: "updating",
      latest: "0.64.0",
      update: { to: "0.64.0", step: "install", whenIdle: false },
    });
    expect(error).not.toHaveBeenCalled();
    await emit("core", { ...snapshot, update: { ...update, step: "polish" } });
    expect(onChange.mock.lastCall?.[0].condition).toBe("updating");
    expect(onChange.mock.lastCall?.[0].update).toBeUndefined();
  });

  it("should show the condition of a Core that writes what it does not know", async () => {
    const error = vi.spyOn(console, "error").mockImplementation(() => {});
    const activities = [{ type: "forecast", name: "Tomorrow" }];
    mockCommands({ core: { ...SNAPSHOT, state: { ...SNAPSHOT.state, activities } } });
    const onChange = vi.fn<(snapshot: Core.Snapshot) => void>();
    Native.tauri().watchCore(onChange);
    await vi.waitFor(() => expect(onChange).toHaveBeenCalledOnce());
    expect(onChange.mock.calls[0][0]).toMatchObject({
      condition: "held",
      hold: { user: "ana" },
    });
    expect(onChange.mock.calls[0][0].state).toBeUndefined();
    expect(error).toHaveBeenCalledOnce();
  });

  describe("the data of older Cores", () => {
    const FOUND = {
      path: "/Users/ana/Desktop/synnax-data",
      size: "48000000000",
      written: String(STARTED),
      running: true,
      process: 3141,
      listen: "0.0.0.0:9090",
    };

    it("should read what the search finds, also without what it does not know", async () => {
      const { path, written } = FOUND;
      mockCommands({ find_data: [FOUND, { path, written, running: false }] });
      const [first, second] = await Native.tauri().findData();
      expect(first).toMatchObject({ path, running: true, listen: "0.0.0.0:9090" });
      expect(first.size).toEqual(Size.gigabytes(48));
      expect(first.written.equals(STARTED)).toBe(true);
      expect(second.size).toBeUndefined();
      expect(second.listen).toBeUndefined();
    });

    it("should read the folder that the person chose, or that there is none", async () => {
      mockCommands({ choose_data: FOUND });
      expect(await Native.tauri().chooseData()).toMatchObject({ path: FOUND.path });
      mockCommands({ choose_data: null });
      expect(await Native.tauri().chooseData()).toBeNull();
    });

    it("should reject with the reason that a folder has no data", async () => {
      mockIPC(async () => await Promise.reject(new Error("no data of a Core")));
      await expect(Native.tauri().chooseData()).rejects.toThrow("no data of a Core");
    });
  });

  it("should hand on a question from before the page, and each one after", async () => {
    mockCommands({ question: "stop" });
    const onAsk = vi.fn();
    Native.tauri().watchQuestion(onAsk);
    await vi.waitFor(() => expect(onAsk).toHaveBeenCalledExactlyOnceWith("stop"));
    await emit("question", "restart");
    expect(onAsk).toHaveBeenLastCalledWith("restart");
  });

  it("should ask nothing when no question waits", async () => {
    const calls = mockCommands({ question: null });
    const onAsk = vi.fn();
    Native.tauri().watchQuestion(onAsk);
    await vi.waitFor(() => expect(calls).toHaveLength(1));
    expect(onAsk).not.toHaveBeenCalled();
  });

  it("should read the networks of this computer", async () => {
    const wifi = { name: "Wi-Fi", address: "10.0.4.17", network: "10.0.4.0/22" };
    mockCommands({ networks: [wifi] });
    expect(await Native.tauri().readNetworks()).toEqual([wifi]);
  });

  it("should send each action with its arguments", () => {
    const calls = mockCommands();
    const bridge = Native.tauri();
    bridge.change({ type: "set", port: 9091, diskReserve: 2000 });
    bridge.openWindow("restart");
    bridge.openConsole();
    bridge.hideIcon();
    bridge.change({ type: "update", version: "0.64.0", whenIdle: true });
    bridge.checkRelease();
    bridge.chooseFile();
    bridge.dismissUpdate();
    bridge.showData();
    bridge.showSettings();
    bridge.change({ type: "setup" }, "a Secret_word");
    expect(calls).toEqual([
      ["change", { change: { type: "set", port: 9091, disk_reserve: 2000 } }],
      ["open_window", { question: "restart" }],
      ["open_console", {}],
      ["hide_icon", {}],
      ["change", { change: { type: "update", version: "0.64.0", when_idle: true } }],
      ["check_release", {}],
      ["choose_file", {}],
      ["dismiss_update", {}],
      ["show_data", {}],
      ["show_settings", {}],
      ["change", { change: { type: "setup" }, password: "a Secret_word" }],
    ]);
  });
});
