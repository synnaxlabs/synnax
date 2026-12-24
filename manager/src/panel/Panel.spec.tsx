// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { fireEvent, render, screen } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import { Native } from "@/native";
import { pretend, pretendSnapshot } from "@/native/testutil";
import { Panel } from "@/panel";

const renderPanel = (snapshot: Core.Snapshot) => {
  const spies = {
    change: vi.fn(),
    check: vi.fn(),
    closePanel: vi.fn(),
    hideIcon: vi.fn(),
    openConsole: vi.fn(),
    openWindow: vi.fn(),
  };
  render(
    <Native.Provider bridge={pretend(snapshot, spies)}>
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
        "Restart Core…",
        "Stop Core…",
        "Open Synnax Core",
        "Hide this iconCore keeps running",
      ],
    ],
    ["starting", ["Open Synnax Core", "Hide this icon"]],
    ["stopping", ["Open Synnax Core", "Hide this icon"]],
    ["held", ["Start Core", "Open Synnax Core", "Hide this icon"]],
    ["stopped", ["Start Core", "Open Synnax Core", "Hide this icon"]],
    ["crashed", ["Start Core", "Open Synnax Core", "Hide this icon"]],
    [
      "failed",
      ["Try again", "See how to fix it", "Open Synnax Core", "Hide this icon"],
    ],
    ["unknown", ["Open Console", "Check again", "Open Synnax Core", "Hide this icon"]],
  ])("should offer what fits a Core that is %s", (condition, names) => {
    renderPanel(pretendSnapshot(condition));
    expect(itemNames()).toEqual(names);
  });

  it("should show the address, what records, and for how long", () => {
    renderPanel(pretendSnapshot());
    expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
    expect(screen.getByText("Tank pressures")).toBeTruthy();
    expect(screen.getByText("Valve control")).toBeTruthy();
    expect(screen.getByText("1d 3h")).toBeTruthy();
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

  it("should mark a stop and a restart as an administrator's", () => {
    renderPanel(pretendSnapshot());
    const locked = screen
      .getAllByLabelText("Needs an administrator")
      .map((lock) => lock.closest("button")?.textContent);
    expect(locked).toEqual(["Restart Core…", "Stop Core…"]);
  });

  it("should start a stopped Core at once, with no administrator", () => {
    const { change } = renderPanel(pretendSnapshot("stopped"));
    expect(screen.queryByLabelText("Needs an administrator")).toBeNull();
    fireEvent.click(item("Start Core"));
    expect(change).toHaveBeenCalledExactlyOnceWith({ type: "start" });
  });

  it("should mark the start of a Core on hold as an administrator's", () => {
    renderPanel(pretendSnapshot("held"));
    expect(screen.getByLabelText("Needs an administrator")).toBeTruthy();
  });

  it("should open the window with the fix for a Core that cannot start", () => {
    const { closePanel, openWindow } = renderPanel(pretendSnapshot("failed"));
    fireEvent.click(item("See how to fix it"));
    expect(openWindow).toHaveBeenCalledExactlyOnceWith();
    expect(closePanel).toHaveBeenCalledOnce();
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

  it("should start with no item in focus each time that it opens", () => {
    renderPanel(pretendSnapshot());
    const menu = screen.getByRole("menu");
    expect(document.activeElement).toBe(menu);
    fireEvent.keyDown(menu, { key: "ArrowDown" });
    expect(document.activeElement).toBe(item("Open Console"));
    fireEvent.focus(window);
    expect(document.activeElement).toBe(menu);
  });

  it("should move through its items with the arrow keys, and close on Escape", () => {
    const { closePanel } = renderPanel(pretendSnapshot("stopped"));
    const panel = screen.getByRole("menu", { name: "Synnax Core: Stopped" });
    fireEvent.keyDown(panel, { key: "ArrowDown" });
    expect(document.activeElement).toBe(item("Start Core"));
    fireEvent.keyDown(panel, { key: "ArrowDown" });
    expect(document.activeElement).toBe(item("Open Synnax Core"));
    fireEvent.keyDown(panel, { key: "Escape" });
    expect(closePanel).toHaveBeenCalledOnce();
  });
});
