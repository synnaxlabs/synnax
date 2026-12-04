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
import type { Channel } from "@tauri-apps/api/core";
import { clearMocks, mockIPC } from "@tauri-apps/api/mocks";
import { act, render, waitFor } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { beforeEach, describe, expect, it, onTestFinished, vi } from "vitest";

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
import { Panel } from "@/feature/panel";
import { createConsoleWrapper } from "@/testutil";

// What the Console asked Tauri to build: a menu, a submenu, or an item.
interface Native {
  kind: string;
  id?: string;
  text?: string;
  enabled?: boolean;
  accelerator?: string | null;
  items: (Native | string)[];
  click?: () => void;
}

interface Options {
  id?: string;
  text?: string;
  enabled?: boolean;
  accelerator?: string;
  items?: unknown[];
}

// Stands in for Tauri's menu plugin, and keeps what the Console built.
const mockMenus = (): { app: () => Native | undefined; created: () => Native[] } => {
  const byRid = new Map<number, Native>();
  let app: number | undefined;
  mockIPC((cmd, payload) => {
    const args = payload as Record<string, unknown>;
    const target = byRid.get(args.rid as number);
    switch (cmd) {
      case "plugin:menu|new": {
        const rid = byRid.size + 1;
        const options = (args.options ?? {}) as Options;
        const handler = args.handler as Channel<string>;
        byRid.set(rid, {
          kind: args.kind as string,
          id: options.id,
          text: options.text,
          enabled: options.enabled,
          accelerator: options.accelerator ?? null,
          items: (options.items ?? []).map((item) =>
            Array.isArray(item)
              ? (byRid.get(item[0] as number) as Native)
              : String((item as { item: unknown }).item),
          ),
          click: () => handler.onmessage(String(rid)),
        });
        return [rid, String(rid)];
      }
      case "plugin:menu|set_enabled":
        if (target != null) target.enabled = args.enabled as boolean;
        return null;
      case "plugin:menu|set_accelerator":
        if (target != null) target.accelerator = args.accelerator as string | null;
        return null;
      case "plugin:menu|set_as_app_menu":
        app = args.rid as number;
        return null;
      default:
        return null;
    }
  });
  onTestFinished(clearMocks);
  return {
    app: () => (app == null ? undefined : byRid.get(app)),
    created: () => [...byRid.values()],
  };
};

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

const renderWindow = async (children?: ReactElement) => {
  const menus = mockMenus();
  const { wrapper } = await createConsoleWrapper({
    client: null,
    bindings: Command.BINDINGS,
  });
  const result = render(<Window>{children}</Window>, { wrapper });
  // The bar is ready once it names the shortcut sheet.
  await waitFor(() =>
    expect(item(menus.created(), "Show keyboard shortcuts")).toBeTruthy(),
  );
  return { ...menus, ...result };
};

const item = (created: Native[], text: string): Native => {
  const found = created.find((n) => n.kind === "MenuItem" && n.text === text);
  if (found == null) throw new Error(`no item ${text}`);
  return found;
};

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
      "Synnax",
      "File",
      "Edit",
      "View",
      "Window",
      "Help",
    ]);
    const edit = created().find(
      ({ kind, text }) => kind === "Submenu" && text === "Edit",
    );
    expect(edit?.items).toContain("Copy");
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
    await waitFor(() => expect(item(created(), "Open settings").enabled).toBe(true));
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
