// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import { mustAt } from "@synnaxlabs/x/testutil";
import { emit, TauriEvent } from "@tauri-apps/api/event";
import { clearMocks, mockIPC, mockWindows } from "@tauri-apps/api/mocks";
import { LogicalPosition } from "@tauri-apps/api/window";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import type { Runtime, StoreState } from "@/index";
import { TauriRuntime } from "@/tauri";

type Event = Parameters<Parameters<Runtime<StoreState>["subscribe"]>[0]>[0];

const WINDOW_PROPS: Record<string, unknown> = {
  "plugin:window|scale_factor": 1,
  "plugin:window|is_visible": true,
  "plugin:window|is_maximized": false,
  "plugin:window|is_minimized": false,
  "plugin:window|is_fullscreen": true,
  "plugin:window|inner_position": { x: 0, y: 0 },
  "plugin:window|inner_size": { width: 800, height: 600 },
  "plugin:window|available_monitors": [],
  "plugin:window|get_all_windows": ["main"],
};

describe("TauriRuntime", () => {
  let created: Record<string, unknown> | undefined;
  let commands: string[];
  let createError: string | undefined;
  let responses: Record<string, unknown>;
  beforeEach(() => {
    created = undefined;
    commands = [];
    createError = undefined;
    responses = { ...WINDOW_PROPS };
    mockWindows("main");
    mockIPC(
      (cmd, args) => {
        commands.push(cmd);
        if (cmd === "plugin:webview|create_webview_window" && createError != null)
          throw new Error(createError);
        if (cmd === "plugin:webview|create_webview_window")
          created = (args as { options: Record<string, unknown> }).options;
        return responses[cmd] ?? null;
      },
      { shouldMockEvents: true },
    );
  });
  afterEach(() => clearMocks());

  describe("create", () => {
    it("should hide the title and place the window controls", async () => {
      const runtime = new TauriRuntime({ trafficLightPosition: { x: 12, y: 23 } });
      await runtime.create("child", {});
      expect(created).toMatchObject({
        label: "child",
        titleBarStyle: "overlay",
        hiddenTitle: true,
        trafficLightPosition: new LogicalPosition(12, 23),
      });
    });

    it("should leave the window controls to Tauri without a position", async () => {
      const runtime = new TauriRuntime();
      await runtime.create("child", {});
      expect(created?.trafficLightPosition).toBeUndefined();
    });

    it("should create the window with the background throttling policy", async () => {
      const runtime = new TauriRuntime({ backgroundThrottling: "disabled" });
      await runtime.create("child", {});
      expect(created?.backgroundThrottling).toBe("disabled");
    });

    it("should leave background throttling to Tauri without a policy", async () => {
      const runtime = new TauriRuntime();
      await runtime.create("child", {});
      expect(created?.backgroundThrottling).toBeUndefined();
    });

    it("should reject when Tauri fails to create the window", async () => {
      createError = "a webview with label `child` already exists";
      const runtime = new TauriRuntime();
      await expect(runtime.create("child", {})).rejects.toThrow();
    });

    it("should move a window off a HiDPI monitor back to the origin", async () => {
      const area = { position: { x: 0, y: 0 }, size: { width: 2000, height: 1000 } };
      // 2000 physical pixels at a scale of 2 span 1000 logical pixels.
      responses["plugin:window|available_monitors"] = [
        { name: "hidpi", scaleFactor: 2, ...area, workArea: area },
      ];
      const runtime = new TauriRuntime();
      await runtime.create("child", { position: { x: 1500, y: 100 } });
      expect(created).toMatchObject({ x: 0, y: 0 });
    });

    it("should raise a tiny size and maximum size to the minimum", async () => {
      const runtime = new TauriRuntime();
      await runtime.create("child", {
        size: { width: 10, height: 400 },
        maxSize: { width: 300, height: 20 },
      });
      expect(created).toMatchObject({
        width: 250,
        height: 400,
        maxWidth: 300,
        maxHeight: 250,
      });
    });
  });

  describe("set size and position", () => {
    let args: Record<string, unknown>;
    beforeEach(() => {
      args = {};
      mockIPC(
        (cmd, a) => {
          args[cmd] = a;
          return responses[cmd] ?? null;
        },
        { shouldMockEvents: true },
      );
    });

    it("should take crude dimensions", async () => {
      const runtime = new TauriRuntime();
      await runtime.setSize([900, 700]);
      expect(JSON.stringify(args["plugin:window|set_size"])).toContain('"width":900');
      expect(JSON.stringify(args["plugin:window|set_size"])).toContain('"height":700');
    });

    it("should take crude minimum and maximum dimensions", async () => {
      const runtime = new TauriRuntime();
      await runtime.setMinSize({ x: 300, y: 200 });
      await runtime.setMaxSize([1200, 900]);
      expect(JSON.stringify(args["plugin:window|set_min_size"])).toContain(
        '"width":300',
      );
      expect(JSON.stringify(args["plugin:window|set_max_size"])).toContain(
        '"height":900',
      );
    });

    it("should take a crude position", async () => {
      const area = { position: { x: 0, y: 0 }, size: { width: 2000, height: 1000 } };
      responses["plugin:window|available_monitors"] = [
        { name: "main", scaleFactor: 1, ...area, workArea: area },
      ];
      const runtime = new TauriRuntime();
      await runtime.setPosition([100, 200]);
      expect(JSON.stringify(args["plugin:window|set_position"])).toContain('"x":100');
      expect(JSON.stringify(args["plugin:window|set_position"])).toContain('"y":200');
    });
  });

  describe("close", () => {
    it("should destroy the window only after the hook before the close", async () => {
      const runtime = new TauriRuntime({
        beforeClose: async (label) => {
          // A timer fires after every pending microtask, so a close that does not
          // wait for the hook destroys the window first.
          await scheduler.nextTask();
          commands.push(`before close ${label}`);
        },
      });
      await runtime.close("main");
      const DESTROY = "plugin:window|destroy";
      expect(
        commands.filter((cmd) => cmd === DESTROY || cmd.startsWith("before close")),
      ).toEqual(["before close main", DESTROY]);
    });
  });

  describe("subscribe", () => {
    it("should report fullscreen when the window resizes", async () => {
      const runtime = new TauriRuntime();
      const listener = vi.fn<(event: Event) => void>();
      await runtime.subscribe(listener);
      await emit(TauriEvent.WINDOW_RESIZED);
      await vi.waitFor(() => expect(listener).toHaveBeenCalled());
      runtime.release();
      const { action } = mustAt(listener.mock.calls, 0)[0];
      expect(action?.type).toEqual("drift/runtimeSetWindowProps");
      expect(action?.payload).toMatchObject({ label: "main", fullscreen: true });
    });

    it("should wait 200 ms after the last move to report it", async () => {
      vi.useFakeTimers();
      try {
        const runtime = new TauriRuntime();
        const listener = vi.fn<(event: Event) => void>();
        await runtime.subscribe(listener);
        await emit(TauriEvent.WINDOW_MOVED);
        await vi.advanceTimersByTimeAsync(150);
        expect(listener).not.toHaveBeenCalled();
        await emit(TauriEvent.WINDOW_MOVED);
        await vi.advanceTimersByTimeAsync(150);
        expect(listener).not.toHaveBeenCalled();
        await vi.advanceTimersByTimeAsync(100);
        expect(listener).toHaveBeenCalledOnce();
        runtime.release();
      } finally {
        vi.useRealTimers();
      }
    });

    it("should report resizes again after the window becomes resizable", async () => {
      // The Tauri event mock keeps a handler after unlisten and warns when it fires.
      vi.spyOn(console, "warn").mockImplementation(() => {});
      const runtime = new TauriRuntime();
      const listener = vi.fn<(event: Event) => void>();
      await runtime.subscribe(listener);
      await runtime.setResizable(false);
      await runtime.setResizable(true);
      await emit(TauriEvent.WINDOW_RESIZED);
      await vi.waitFor(() => expect(listener).toHaveBeenCalled());
      runtime.release();
      const { action } = mustAt(listener.mock.calls, 0)[0];
      expect(action?.type).toEqual("drift/runtimeSetWindowProps");
      expect(action?.payload).toMatchObject({ label: "main" });
    });
  });
});
