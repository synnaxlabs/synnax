// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Drift } from "@synnaxlabs/drift";
import { act, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

const mocks = await vi.hoisted(async () => {
  const { pinOS } = await import("@/testutil/pinOS");
  pinOS("Windows");
  const ref: { engine: "web" | "tauri" } = { engine: "web" };
  return { ref, pinOS };
});

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks.ref);
});

import { Command } from "@/app/command";
import { renderCommands } from "@/app/command/testutil";
import { CaptureStatuses, createConsoleWrapper, type TestStore } from "@/testutil";

const KEY = "window_toggle_full_screen";

const press = async (): Promise<void> =>
  await act(async () => {
    fireEvent.keyDown(document.body, {
      key: "F",
      code: "KeyF",
      ctrlKey: true,
      shiftKey: true,
    });
  });

const renderHandlers = async (): Promise<{ store: TestStore; messages: string[] }> => {
  const { wrapper, store } = await createConsoleWrapper({
    client: null,
    bindings: Command.BINDINGS,
    os: "Windows",
  });
  const messages: string[] = [];
  render(
    <>
      <Command.Handlers />
      <CaptureStatuses
        onStatuses={(statuses) => messages.push(...statuses.map((s) => s.message))}
      />
    </>,
    { wrapper },
  );
  return { store, messages };
};

// jsdom has no Fullscreen API, so this installs one that behaves as the browser does:
// each change of the element raises an event.
const installFullScreen = ({ enabled = true, byBrowser = false } = {}) => {
  let element: Element | null = null;
  const set = (next: Element | null): void => {
    element = next;
    document.dispatchEvent(new Event("fullscreenchange"));
  };
  const request = vi.fn(async () => set(document.documentElement));
  Object.defineProperties(document, {
    fullscreenEnabled: { configurable: true, get: () => enabled },
    fullscreenElement: { configurable: true, get: () => element },
    exitFullscreen: { configurable: true, value: async () => set(null) },
  });
  Object.defineProperty(document.documentElement, "requestFullscreen", {
    configurable: true,
    value: request,
  });
  const query = Object.assign(new EventTarget(), { matches: byBrowser });
  Object.defineProperty(window, "matchMedia", {
    configurable: true,
    writable: true,
    value: () => query,
  });
  return {
    request,
    isOn: () => element != null,
    leave: () => set(null),
    // The element goes before the event, so a press can come between the two.
    leaveBeforeEvent: () => {
      element = null;
    },
  };
};

describe("app/command full screen", () => {
  const suiteMatchMedia = Object.getOwnPropertyDescriptor(window, "matchMedia");

  beforeEach(() => {
    mocks.ref.engine = "web";
  });

  afterEach(() => {
    for (const name of ["fullscreenEnabled", "fullscreenElement", "exitFullscreen"])
      Reflect.deleteProperty(document, name);
    Reflect.deleteProperty(document.documentElement, "requestFullscreen");
    if (suiteMatchMedia == null) Reflect.deleteProperty(window, "matchMedia");
    else Object.defineProperty(window, "matchMedia", suiteMatchMedia);
  });

  describe("keys", () => {
    it("should leave F1 to F12 to the control keys of schematics", () => {
      expect(Command.BINDINGS[KEY]).toEqual(["Mod+Shift+F"]);
    });

    // The keys are read once at load, so macOS needs a fresh module.
    it("should use the keys of the platform on macOS", async () => {
      mocks.pinOS("macOS");
      vi.resetModules();
      const { Command: Mac } = await import("@/app/command");
      mocks.pinOS("Windows");
      expect(Mac.BINDINGS[KEY]).toEqual(["Mod+Control+F"]);
    });
  });

  describe("in a browser", () => {
    it("should enter and exit full screen with the keys", async () => {
      const page = installFullScreen();
      await renderHandlers();
      await press();
      expect(page.isOn()).toBe(true);
      await press();
      expect(page.isOn()).toBe(false);
    });

    it("should enter again after a person leaves with Esc", async () => {
      const page = installFullScreen();
      await renderHandlers();
      await press();
      act(() => page.leave());
      await press();
      expect(page.isOn()).toBe(true);
      expect(page.request).toHaveBeenCalledTimes(2);
    });

    it("should enter again when the page has not yet heard that it left", async () => {
      const page = installFullScreen();
      await renderHandlers();
      await press();
      page.leaveBeforeEvent();
      await press();
      expect(page.isOn()).toBe(true);
    });

    it("should name what the command does now", async () => {
      const page = installFullScreen();
      await renderCommands("full screen");
      fireEvent.click(await screen.findByText("Enter full screen"), { detail: 1 });
      await screen.findByText("Exit full screen");
      expect(screen.queryByText("Enter full screen")).toBeNull();
      act(() => page.leave());
      await screen.findByText("Enter full screen");
    });

    // Settings and the shortcut sheet show "Toggle full screen".
    it.each(["enter full screen", "toggle full screen", "fullscreen"])(
      "should find only the command by %s",
      async (term) => {
        installFullScreen();
        await renderCommands(term);
        await screen.findByText("Enter full screen");
        await waitFor(() => expect(screen.queryByText("Toggle tab focus")).toBeNull());
      },
    );

    it("should say why the browser refused", async () => {
      const { request } = installFullScreen();
      request.mockRejectedValueOnce(new TypeError("Permissions check failed"));
      const { messages } = await renderHandlers();
      await press();
      await waitFor(() => expect(messages).toContain("Failed to enter full screen"));
    });

    // Each page shows "Log out", so its presence proves that the list has loaded.
    it.each([
      ["the browser allows no full screen", { enabled: false }],
      ["the person made the browser itself full screen", { byBrowser: true }],
    ])("should not offer the command when %s", async (_, options) => {
      installFullScreen(options);
      await renderCommands("");
      await screen.findByText("Log out");
      expect(screen.queryByText("Enter full screen")).toBeNull();
      expect(screen.queryByText("Exit full screen")).toBeNull();
    });
  });

  describe("in the desktop app", () => {
    const isFullScreen = (store: TestStore): boolean | undefined =>
      Drift.selectWindow(store.getState())?.fullscreen;

    beforeEach(() => {
      mocks.ref.engine = "tauri";
    });

    it("should enter and exit full screen with the keys", async () => {
      const { store } = await renderHandlers();
      await press();
      expect(isFullScreen(store)).toBe(true);
      await press();
      expect(isFullScreen(store)).toBe(false);
    });

    it("should enter again after a person leaves with the window's own button", async () => {
      const { store } = await renderHandlers();
      await press();
      act(() => {
        store.dispatch(Drift.setWindowProps({ fullscreen: false }));
      });
      await press();
      expect(isFullScreen(store)).toBe(true);
    });
  });
});
