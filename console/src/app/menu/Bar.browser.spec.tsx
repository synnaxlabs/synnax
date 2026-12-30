// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Shortcut } from "@synnaxlabs/lyra/shortcut";
import { Diagram, Panel as PPanel } from "@synnaxlabs/pluto";
import { act, render, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, vi } from "vitest";

// The menu bar shows on macOS alone.
await vi.hoisted(async () => {
  const { pinOS } = await import("@/testutil/pinOS");
  pinOS("macOS");
});

const mocks = vi.hoisted((): { engine: "web" | "tauri" } => ({ engine: "tauri" }));

vi.mock("@/session/runtime", async (importOriginal) => {
  const { mockRuntimeEngine } = await import("@/testutil/runtime");
  return await mockRuntimeEngine(importOriginal, mocks);
});

import { Command } from "@/app/command";
import { Menu } from "@/app/menu";
import { item, mockMenus, type Native } from "@/app/menu/testutil";
import { Command as FeatureCommand } from "@/feature/command";
import { Panel } from "@/feature/panel";
import { Session } from "@/session";
import { createConsoleWrapper } from "@/testutil";

const Window = ({ children }: PropsWithChildren): ReactElement => {
  const menu = Menu.useCommandKeys();
  return (
    <>
      <Command.Handlers menu={menu} />
      <Menu.Bar />
      {children}
    </>
  );
};

/** @param keys - The keys a person set in Settings, by command. */
const mountWindow = async (
  children?: ReactElement,
  keys: Record<string, string[]> = {},
) => {
  const menus = mockMenus();
  const { wrapper } = await createConsoleWrapper({
    client: null,
    bindings: Command.resolveBindings({ keys }),
    os: "macOS",
  });
  return { ...menus, ...render(<Window>{children}</Window>, { wrapper }) };
};

/**
 * Mounts the window and waits until the bar is built. The items exist before the bar,
 * and the bar listens for the focus only once it is built, so the wait is on the first
 * keys it shows.
 */
const renderWindow = async (
  children?: ReactElement,
  keys: Record<string, string[]> = {},
) => {
  const mounted = await mountWindow(children, keys);
  await waitFor(() =>
    expect(item(mounted.created(), "Show keyboard shortcuts").accelerator).toEqual(
      "Cmd+/",
    ),
  );
  return mounted;
};

// Gives the shortcuts the keys a person sets in Settings, as Pluto.Context does.
const StoredKeys = ({ children }: PropsWithChildren): ReactElement => (
  <Shortcut.Provider bindings={Command.useBindings()} os="macOS">
    {children}
  </Shortcut.Provider>
);

const isBuilt = (created: Native[]): boolean =>
  created.some(({ kind }) => kind === "Menu");

const open = (created: Native[]): Native[] => created.filter(({ closed }) => !closed);

const Provides = ({ command, handler }: { command: string; handler: () => void }) => {
  Shortcut.useCommand(command, handler);
  return null;
};

const ZoomToFit = ({ handler = () => {} }: { handler?: () => void }): ReactElement => (
  <Shortcut.Area active name="Schematic">
    <Provides command={Diagram.ZOOM_COMMANDS.fit} handler={handler} />
  </Shortcut.Area>
);

const Tab = (): ReactElement => (
  <Shortcut.Area active>
    <Provides command={PPanel.CREATE_TAB_COMMAND} handler={() => {}} />
    <Provides command={Panel.CLOSE_TAB_COMMAND} handler={() => {}} />
  </Shortcut.Area>
);

describe("Menu.Bar", () => {
  beforeEach(() => {
    mocks.engine = "tauri";
  });

  it("should build the menus of a macOS menu bar", async () => {
    const { created } = await renderWindow();
    const menu = created().find(({ kind }) => kind === "Menu");
    expect(menu?.items.map((s) => (typeof s === "string" ? s : s.text))).toEqual([
      "Synnax Console",
      "File",
      "Edit",
      "View",
      "Window",
      "Help",
    ]);
  });

  it("should fill the Edit menu with the text items that macOS runs", async () => {
    const { created } = await renderWindow();
    const edit = created().find(
      ({ kind, text }) => kind === "Submenu" && text === "Edit",
    );
    expect(edit?.items).toEqual([
      "Undo",
      "Redo",
      "Separator",
      "Cut",
      "Copy",
      "Paste",
      "PasteAndMatchStyle",
      "Delete",
      "SelectAll",
      "Separator",
      "StartDictation",
      "EmojiAndSymbols",
    ]);
  });

  it("should give macOS the Window and Help menus to fill", async () => {
    const { created } = await renderWindow();
    const submenu = (text: string) =>
      created().find((n) => n.kind === "Submenu" && n.text === text);
    // Tauri hands the submenus with these ids to macOS each time the bar shows.
    expect(submenu("Window")?.id).toEqual("__tauri_window_menu__");
    expect(submenu("Help")?.id).toEqual("__tauri_help_menu__");
  });

  it("should show the keys that run a command beside its item", async () => {
    const { created } = await renderWindow();
    await waitFor(() =>
      expect(item(created(), "Show commands").accelerator).toEqual("Cmd+Shift+P"),
    );
    expect(item(created(), "Show keyboard shortcuts").accelerator).toEqual("Cmd+/");
    expect(item(created(), "Zoom in").accelerator).toEqual("Cmd+=");
  });

  it("should show no keys that would reach an item while a person types", async () => {
    const { created } = await renderWindow(<ZoomToFit />);
    await waitFor(() => expect(item(created(), "Zoom to fit").enabled).toBe(true));
    expect(item(created(), "Zoom to fit").accelerator).toBeNull();
  });

  // A text field keeps these keys, so the menu would run the item while a person types.
  it.each([
    { kind: "a Control key", key: "Control+K" },
    { kind: "a function key", key: "F13" },
    { kind: "the select all key of a field", key: "Mod+A" },
    { kind: "a key that moves the caret", key: "Mod+ArrowLeft" },
  ])("should show no accelerator for $kind", async ({ key }) => {
    const { created } = await renderWindow(undefined, {
      [FeatureCommand.SHEET_COMMAND]: [key, "Mod+/"],
    });
    await waitFor(() =>
      expect(item(created(), "Show keyboard shortcuts").accelerator).toEqual("Cmd+/"),
    );
  });

  it("should show the next key of a command whose first key runs another", async () => {
    const { created } = await renderWindow(<Tab />, {
      window_close: ["Mod+W", "Mod+Shift+Q"],
    });
    await waitFor(() =>
      expect(item(created(), "Close tab").accelerator).toEqual("Cmd+W"),
    );
    await waitFor(() =>
      expect(item(created(), "Close window").accelerator).toEqual("Cmd+Shift+Q"),
    );
  });

  it("should gray an item while no active area provides its command", async () => {
    const { created, rerender } = await renderWindow();
    expect(item(created(), "Zoom to fit").enabled).toBe(false);
    rerender(
      <Window>
        <ZoomToFit />
      </Window>,
    );
    await waitFor(() => expect(item(created(), "Zoom to fit").enabled).toBe(true));
    rerender(<Window />);
    await waitFor(() => expect(item(created(), "Zoom to fit").enabled).toBe(false));
  });

  it("should enable a window command that has no keys", async () => {
    const { created } = await renderWindow();
    await waitFor(() =>
      expect(item(created(), "Change color theme").enabled).toBe(true),
    );
  });

  it("should run the command of the item a person clicks", async () => {
    const handler = vi.fn();
    const { created } = await renderWindow(<ZoomToFit handler={handler} />);
    await waitFor(() => expect(item(created(), "Zoom to fit").enabled).toBe(true));
    act(() => item(created(), "Zoom to fit").click?.());
    expect(handler).toHaveBeenCalledOnce();
  });

  it("should show a key on the item that the key runs now", async () => {
    const { created, rerender } = await renderWindow();
    await waitFor(() =>
      expect(item(created(), "Close window").accelerator).toEqual("Cmd+W"),
    );
    expect(item(created(), "Close tab").accelerator).toBeNull();
    rerender(
      <Window>
        <Tab />
      </Window>,
    );
    await waitFor(() =>
      expect(item(created(), "Close tab").accelerator).toEqual("Cmd+W"),
    );
    expect(item(created(), "Close window").accelerator).toBeNull();
    expect(item(created(), "Create component").accelerator).toEqual("Cmd+T");
  });

  it("should keep the key of a gray item that no command takes", async () => {
    const { created } = await renderWindow();
    await waitFor(() =>
      expect(item(created(), "Create component").accelerator).toEqual("Cmd+T"),
    );
    expect(item(created(), "Create component").enabled).toBe(false);
  });

  it("should show the menu bar of the window that takes the focus", async () => {
    const { app, created } = await renderWindow();
    act(() => void window.dispatchEvent(new FocusEvent("focus")));
    await waitFor(() =>
      expect(app()).toBe(created().find(({ kind }) => kind === "Menu")),
    );
  });

  it("should show the keys a person sets in Settings", async () => {
    const { created } = mockMenus();
    const { wrapper, store } = await createConsoleWrapper({ client: null });
    render(
      <StoredKeys>
        <Window />
      </StoredKeys>,
      { wrapper },
    );
    await waitFor(() =>
      expect(item(created(), "Show keyboard shortcuts").accelerator).toEqual("Cmd+/"),
    );
    act(() => {
      store.dispatch(
        Session.Shortcut.setKeys({
          command: FeatureCommand.SHEET_COMMAND,
          keys: ["Alt+F2"],
        }),
      );
    });
    await waitFor(() =>
      expect(item(created(), "Show keyboard shortcuts").accelerator).toEqual("Alt+F2"),
    );
  });

  it("should close each menu and item when the window closes", async () => {
    const { created, unmount } = await renderWindow();
    // An item gets its keys once the bar is built.
    await waitFor(() =>
      expect(item(created(), "Show commands").accelerator).toEqual("Cmd+Shift+P"),
    );
    unmount();
    await waitFor(() => expect(open(created())).toEqual([]));
  });

  it("should close the menu bar that the window closes before it is built", async () => {
    const { created, unmount } = await mountWindow();
    expect(isBuilt(created())).toBe(false);
    unmount();
    await waitFor(() => expect(isBuilt(created())).toBe(true));
    await waitFor(() => expect(open(created())).toEqual([]));
  });

  it("should build no menu bar in a browser", async () => {
    mocks.engine = "web";
    const menus = mockMenus();
    const { wrapper } = await createConsoleWrapper({
      client: null,
      bindings: Command.BINDINGS,
    });
    render(<Window />, { wrapper });
    await act(
      async () => await new Promise<void>((r) => requestAnimationFrame(() => r())),
    );
    expect(menus.created()).toEqual([]);
  });
});
