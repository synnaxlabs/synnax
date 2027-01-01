// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Reducer } from "@reduxjs/toolkit";
import { deep } from "@synnaxlabs/x";
import { TauriEvent } from "@tauri-apps/api/event";
import { mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { beforeEach, describe, expect, it } from "vitest";
import * as z from "zod";

import {
  closeWindow,
  configureStore,
  createWindow,
  MAIN_WINDOW,
  reducer,
  type SliceState,
  type StoreState,
} from "@/index";
import { TauriRuntime } from "@/tauri";
import { STORE_CHECKS } from "@/testutil";

const RESPONSES: Record<string, unknown> = {
  "plugin:window|scale_factor": 1,
  "plugin:window|is_visible": true,
  "plugin:window|is_maximized": false,
  "plugin:window|is_minimized": false,
  "plugin:window|is_fullscreen": false,
  "plugin:window|inner_position": { x: 0, y: 0 },
  "plugin:window|inner_size": { width: 800, height: 600 },
  "plugin:window|available_monitors": [],
};

const listenZ = z.object({
  event: z.string(),
  target: z.object({ label: z.string().optional() }),
  handler: z.number(),
});
const unlistenZ = z.object({ eventId: z.number() });
const createZ = z.object({ options: z.object({ label: z.string() }) });
const destroyZ = z.object({ label: z.string() });
const internalsZ = z.object({
  runCallback: z.custom<(id: number, event: unknown) => void>(),
});

/**
 * The window side of Tauri for one run of the app. Tauri's own event mock ignores the
 * target of a listener, so this one sends each event to the listeners of its window.
 */
class Shell {
  windows: string[];
  private listeners: Array<z.infer<typeof listenZ>> = [];

  constructor(...windows: string[]) {
    // No spec clears the mock: a store that still emits would fail without end.
    this.windows = windows;
    mockWindows(MAIN_WINDOW);
    mockIPC((cmd, args) => this.handle(cmd, args));
  }

  /** Destroys the window as the OS does, with no request to the page in it. */
  destroy(label: string): void {
    this.windows = this.windows.filter((w) => w !== label);
    const event: string = TauriEvent.WINDOW_DESTROYED;
    const { runCallback } = internalsZ.parse(
      Reflect.get(window, "__TAURI_INTERNALS__"),
    );
    this.listeners
      .filter((l) => l.event === event && l.target.label === label)
      .forEach(({ handler: id }) => runCallback(id, { event, id, payload: null }));
  }

  private handle(cmd: string, args: unknown): unknown {
    switch (cmd) {
      case "plugin:event|listen": {
        const listener = listenZ.parse(args);
        this.listeners.push(listener);
        return listener.handler;
      }
      case "plugin:event|unlisten": {
        const { eventId } = unlistenZ.parse(args);
        this.listeners = this.listeners.filter(({ handler }) => handler !== eventId);
        return null;
      }
      case "plugin:window|get_all_windows":
        return this.windows;
      case "plugin:webview|create_webview_window":
        this.windows.push(createZ.parse(args).options.label);
        return null;
      case "plugin:window|destroy":
        this.destroy(destroyZ.parse(args).label);
        return null;
      default:
        return RESPONSES[cmd] ?? null;
    }
  }
}

const start = async (preloadedState?: StoreState) =>
  await configureStore<StoreState>({
    runtime: new TauriRuntime(),
    reducer: { drift: reducer as Reducer<SliceState> },
    preloadedState: deep.copy(preloadedState),
    enablePrerender: false,
    middleware: (getDefault) => getDefault(STORE_CHECKS),
  });

describe("windows across starts of the app", () => {
  let shell: Shell;
  let state: StoreState;
  beforeEach(async () => {
    shell = new Shell(MAIN_WINDOW);
    const store = await start();
    store.dispatch(createWindow({ key: "a", label: "a" }));
    store.dispatch(createWindow({ key: "b", label: "b" }));
    await expect.poll(() => shell.windows).toEqual([MAIN_WINDOW, "a", "b"]);
    state = store.getState();
  });

  it("should not open a window again that the OS destroyed", async () => {
    shell = new Shell(MAIN_WINDOW);
    const store = await start(state);
    expect(shell.windows).toEqual([MAIN_WINDOW, "a", "b"]);
    shell.destroy("a");
    const left = store.getState();
    shell = new Shell(MAIN_WINDOW);
    await start(left);
    expect(shell.windows).toEqual([MAIN_WINDOW, "b"]);
  });

  it("should forget a destroyed window that was open before main reloaded", async () => {
    shell = new Shell(MAIN_WINDOW, "a", "b");
    const store = await start(state);
    shell.destroy("a");
    expect(Object.keys(store.getState().drift.windows)).toEqual([MAIN_WINDOW, "b"]);
  });

  it("should keep a window that Drift closes and opens again", async () => {
    shell = new Shell(MAIN_WINDOW);
    const store = await start(state);
    store.dispatch(closeWindow({ key: "a" }));
    store.dispatch(createWindow({ key: "a", label: "a" }));
    await expect.poll(() => shell.windows).toEqual([MAIN_WINDOW, "b", "a"]);
    expect(store.getState().drift.windows).toHaveProperty("a");
  });

  it("should open every window again after a close of the whole app", async () => {
    shell = new Shell(MAIN_WINDOW);
    const store = await start(state);
    store.dispatch(closeWindow({ key: MAIN_WINDOW }));
    await expect.poll(() => shell.windows).toEqual([]);
    const left = store.getState();
    shell = new Shell(MAIN_WINDOW);
    await start(left);
    expect(shell.windows).toEqual([MAIN_WINDOW, "a", "b"]);
  });
});
