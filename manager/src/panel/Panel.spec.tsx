// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import { Native } from "@/native";
import {
  pretend,
  PRETEND_NEW,
  pretendCopy,
  pretendMove,
  pretendSnapshot,
  pretendUpdate,
} from "@/native/testutil";
import { Panel } from "@/panel";

const renderPanel = (
  snapshot: Core.Snapshot,
  platform: Native.Bridge["platform"] = "macos",
) => {
  const spies = {
    change: vi.fn(),
    check: vi.fn(),
    closePanel: vi.fn(),
    hideIcon: vi.fn(),
    openConsole: vi.fn(),
    openWindow: vi.fn(),
  };
  render(
    <Native.Provider bridge={pretend(snapshot, { ...spies, platform })}>
      <Panel />
    </Native.Provider>,
  );
  return spies;
};

const item = (name: string | RegExp): HTMLElement =>
  screen.getByRole("menuitem", { name });

const itemNames = (): string[] =>
  screen.getAllByRole("menuitem").map(({ textContent }) => textContent);

describe("Panel", () => {
  it.each<[Core.Condition, string[]]>([
    [
      "running",
      [
        "Open Console",
        "Restart Core",
        "Stop Core",
        "Open Core Manager",
        "Remove from Menu Bar",
      ],
    ],
    ["starting", ["Open Core Manager", "Remove from Menu Bar"]],
    ["stopping", ["Open Core Manager", "Remove from Menu Bar"]],
    ["updating", ["Open Core Manager", "Remove from Menu Bar"]],
    ["moving", ["Open Core Manager", "Remove from Menu Bar"]],
    ["held", ["Start Core", "Open Core Manager", "Remove from Menu Bar"]],
    ["stopped", ["Start Core", "Open Core Manager", "Remove from Menu Bar"]],
    ["crashed", ["Start Core", "Open Core Manager", "Remove from Menu Bar"]],
    [
      "failed",
      ["Try again", "See how to fix it", "Open Core Manager", "Remove from Menu Bar"],
    ],
    [
      "unknown",
      ["Open Console", "Check again", "Open Core Manager", "Remove from Menu Bar"],
    ],
  ])("should offer what fits a Core that is %s", (condition, names) => {
    renderPanel(pretendSnapshot(condition));
    expect(itemNames()).toEqual(names);
  });

  it("should show the version, the address, what records, and for how long", () => {
    renderPanel(pretendSnapshot("running", { state: { version: "0.63.2" } }));
    expect(screen.getByText("Synnax Core 0.63.2")).toBeTruthy();
    expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
    expect(screen.getByText("Tank pressures")).toBeTruthy();
    expect(screen.getByText("Valve control")).toBeTruthy();
    expect(screen.getByText("1d 3h")).toBeTruthy();
  });

  it("should say that a full disk saves nothing, and what to do", () => {
    renderPanel(pretendSnapshot("running", { state: { diskFull: true } }));
    expect(screen.getByText("Data is not being saved")).toBeTruthy();
    expect(screen.queryByText("Running")).toBeNull();
    expect(screen.getByText(/^The disk that holds/).textContent).toContain(
      "The disk that holds /Library/Application Support/synnax-core/data is full.",
    );
    const items = within(screen.getByRole("list", { name: "Not being saved" }))
      .getAllByRole("listitem")
      .map(({ textContent }) => textContent);
    expect(items).toEqual([
      "Tank pressuresNot saved",
      "Load cellsNot saved",
      "Valve controlNot saved",
    ]);
  });

  it("should say when nothing records", () => {
    renderPanel(pretendSnapshot("running", { state: { activities: [] } }));
    expect(screen.getByText("Nothing recording")).toBeTruthy();
  });

  it("should still offer its actions for a Core with no details", () => {
    renderPanel({ ...pretendSnapshot(), state: undefined });
    expect(screen.getByText("Running")).toBeTruthy();
    expect(screen.queryByText("Nothing recording")).toBeNull();
    expect(item("Open Console")).toBeTruthy();
  });

  it.each([
    [/Restart Core/, "restart"],
    [/Stop Core/, "stop"],
  ])("should ask in the window before %s, and change nothing", (name, question) => {
    const { change, closePanel, openWindow } = renderPanel(pretendSnapshot());
    fireEvent.click(item(name));
    expect(openWindow).toHaveBeenCalledExactlyOnceWith(question);
    expect(closePanel).toHaveBeenCalledOnce();
    expect(change).not.toHaveBeenCalled();
  });

  it("should name the place of the icon as Windows does", () => {
    const { hideIcon } = renderPanel(pretendSnapshot(), "windows");
    fireEvent.click(item("Remove from system tray"));
    expect(hideIcon).toHaveBeenCalledOnce();
  });

  it("should not mark an item that only opens a question", () => {
    renderPanel(pretendSnapshot(), "windows");
    expect(screen.queryByLabelText("Needs an administrator")).toBeNull();
  });

  it("should start a stopped Core at once, with no administrator", () => {
    const { change } = renderPanel(pretendSnapshot("stopped"), "windows");
    expect(screen.queryByLabelText("Needs an administrator")).toBeNull();
    fireEvent.click(item("Start Core"));
    expect(change).toHaveBeenCalledExactlyOnceWith({ type: "start" });
  });

  it("should mark the start of a Core on hold on Windows only", () => {
    renderPanel(pretendSnapshot("held"));
    expect(screen.queryByLabelText("Needs an administrator")).toBeNull();
    cleanup();
    renderPanel(pretendSnapshot("held"), "windows");
    expect(
      within(item(/Start Core/)).getByLabelText("Needs an administrator"),
    ).toBeTruthy();
  });

  it("should open the window with the fix for a Core that cannot start", () => {
    const { closePanel, openWindow } = renderPanel(pretendSnapshot("failed"));
    fireEvent.click(item("See how to fix it"));
    expect(openWindow).toHaveBeenCalledExactlyOnceWith();
    expect(closePanel).toHaveBeenCalledOnce();
  });

  it("should finish the setup in the window", () => {
    const { closePanel, openWindow } = renderPanel(
      pretendSnapshot("running", {
        state: { setup: { username: "synnax", shared: false } },
      }),
    );
    expect(screen.getByText("One step left: finish the setup")).toBeTruthy();
    expect(itemNames().slice(0, 2)).toEqual(["Finish setup", "Open Console"]);
    fireEvent.click(item("Finish setup"));
    expect(openWindow).toHaveBeenCalledExactlyOnceWith();
    expect(closePanel).toHaveBeenCalledOnce();
  });

  it("should offer to finish the setup under a full disk", () => {
    const state = { diskFull: true, setup: { username: "synnax", shared: false } };
    renderPanel(pretendSnapshot("running", { state }));
    expect(screen.getByText("Data is not being saved")).toBeTruthy();
    expect(screen.getByText(/^The disk that holds/)).toBeTruthy();
    expect(screen.queryByText("One step left: finish the setup")).toBeNull();
    expect(item("Finish setup")).toBeTruthy();
  });

  it("should offer no second change while one waits", () => {
    const { change } = renderPanel(
      pretendSnapshot("stopped", {
        snapshot: { request: { change: { type: "start" } } },
      }),
    );
    fireEvent.click(item("Start Core"));
    expect(change).not.toHaveBeenCalled();
  });

  it("should say that the last change failed", () => {
    renderPanel(
      pretendSnapshot("running", {
        snapshot: { request: { change: { type: "stop" }, error: "raw" } },
      }),
    );
    expect(screen.getByText("Failed to stop the Core")).toBeTruthy();
    expect(screen.queryByText("raw")).toBeNull();
  });

  describe("updates", () => {
    it("should offer a new version, and ask in the window before it installs", () => {
      const { change, openWindow } = renderPanel(
        pretendSnapshot("running", { snapshot: { latest: "0.64.0" } }),
      );
      expect(itemNames().slice(0, 2)).toEqual(["Open Console", "Update to 0.64.0"]);
      fireEvent.click(item("Update to 0.64.0"));
      expect(openWindow).toHaveBeenCalledExactlyOnceWith("update");
      expect(change).not.toHaveBeenCalled();
    });

    it("should not offer a version that the Core refuses", () => {
      const update = pretendUpdate({ phase: "failed", refused: true });
      const snapshot = { latest: "0.64.0", refused: "0.64.0", update };
      renderPanel(pretendSnapshot("running", { snapshot }));
      expect(screen.getByText("Failed to update to 0.64.0")).toBeTruthy();
      expect(screen.queryByText(/^Update to/)).toBeNull();
    });

    it("should cancel an update that waits, and offer no second one", () => {
      const { change } = renderPanel(
        pretendSnapshot("running", {
          snapshot: { latest: "0.65.0", update: pretendUpdate({ phase: "waiting" }) },
        }),
        "windows",
      );
      expect(screen.queryByText(/Update to/)).toBeNull();
      const cancel = item(/^Cancel update to 0\.64\.0/);
      expect(cancel.textContent).not.toContain("…");
      expect(within(cancel).getByLabelText("Needs an administrator")).toBeTruthy();
      fireEvent.click(cancel);
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "cancel_update" });
    });

    it("should show how far an update is", () => {
      renderPanel(pretendSnapshot("updating"));
      expect(screen.getByText("Updating to 0.64.0")).toBeTruthy();
      expect(screen.getByText("Step 3 of 4: installing")).toBeTruthy();
      const bar = screen.getByRole("progressbar");
      expect(bar.getAttribute("aria-valuenow")).toBe("62.5");
    });

    it("should say that an update failed, with no detail", () => {
      const update = pretendUpdate({ phase: "failed", error: "raw" });
      renderPanel(pretendSnapshot("running", { snapshot: { update } }));
      expect(screen.getByText("Failed to update to 0.64.0")).toBeTruthy();
      expect(screen.queryByText(/raw/i)).toBeNull();
    });
  });

  describe("a move of the data", () => {
    it("should show how far it is while the Core works, and allow no restart", () => {
      renderPanel(pretendSnapshot("running", { snapshot: { move: pretendMove() } }));
      expect(screen.getByText("Running")).toBeTruthy();
      expect(screen.getByText(/^12 GB of 48 GB copied/)).toBeTruthy();
      expect(screen.getByRole("progressbar").getAttribute("aria-valuenow")).toBe("25");
      expect(item("Restart Core").getAttribute("aria-disabled")).toBe("true");
      expect(item("Stop Core").getAttribute("aria-disabled")).not.toBe("true");
    });

    it("should offer to start a Core that stopped during the copy", () => {
      renderPanel(pretendSnapshot("stopped", { snapshot: { move: pretendMove() } }));
      expect(item("Start Core").getAttribute("aria-disabled")).not.toBe("true");
      expect(screen.getByText(/^12 GB of 48 GB copied/)).toBeTruthy();
    });

    it("should say that it failed, with no detail, and nothing once it is done", () => {
      const withMove = (phase: "failed" | "done"): Core.Snapshot =>
        pretendSnapshot("running", {
          snapshot: { move: pretendMove({ phase, error: "raw" }) },
        });
      renderPanel(withMove("failed"));
      expect(screen.getByText("Failed to move the data")).toBeTruthy();
      expect(screen.queryByText(/raw/i)).toBeNull();
      cleanup();
      renderPanel(withMove("done"));
      expect(screen.queryByText(/data/i)).toBeNull();
    });
  });

  it("should start with no item in focus each time that it opens", () => {
    renderPanel(pretendSnapshot());
    const menu = screen.getByRole("menu");
    expect(document.activeElement).toBe(menu);
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(document.activeElement).toBe(item("Open Console"));
    fireEvent.focus(window);
    expect(document.activeElement).toBe(menu);
  });

  describe("a copy of older data", () => {
    it("should show how far it is, and offer no setup before it ends", () => {
      renderPanel(
        pretendSnapshot("running", {
          state: PRETEND_NEW,
          snapshot: { move: pretendCopy() },
        }),
      );
      expect(screen.getByText("Copying data")).toBeTruthy();
      expect(screen.getByText(/^12 GB of 48 GB copied/)).toBeTruthy();
      expect(itemNames()).not.toContain("Finish setup");
    });

    it("should name it when it fails", () => {
      const move = pretendCopy({ phase: "failed", error: "raw" });
      renderPanel(pretendSnapshot("running", { snapshot: { move } }));
      expect(screen.getByText("Failed to use the older data")).toBeTruthy();
    });
  });

  it("should move through its items with the arrow keys, and close on Escape", () => {
    const { closePanel } = renderPanel(pretendSnapshot("stopped"));
    const panel = screen.getByRole("menu", { name: "Synnax Core Manager: Stopped" });
    fireEvent.keyDown(panel, { key: "ArrowDown" });
    expect(document.activeElement).toBe(item("Start Core"));
    fireEvent.keyDown(panel, { key: "ArrowDown" });
    expect(document.activeElement).toBe(item("Open Core Manager"));
    fireEvent.keyDown(panel, { key: "Escape" });
    expect(closePanel).toHaveBeenCalledOnce();
  });
});
