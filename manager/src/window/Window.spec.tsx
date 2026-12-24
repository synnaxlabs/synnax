// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import { Native } from "@/native";
import { pretend, pretendSnapshot } from "@/native/testutil";
import { Window } from "@/window";

const renderWindow = (
  snapshot: Core.Snapshot,
  platform?: Native.Bridge["platform"],
) => {
  let setCore: (snapshot: Core.Snapshot) => void = () => {};
  let ask: (question: Core.Question) => void = () => {};
  const spies = {
    change: vi.fn(),
    check: vi.fn(),
    closeWindow: vi.fn(),
    minimizeWindow: vi.fn(),
    openConsole: vi.fn(),
    showIcon: vi.fn(),
  };
  const bridge = pretend(snapshot, {
    ...spies,
    ...(platform != null && { platform }),
    watchCore: (onChange) => {
      setCore = onChange;
      onChange(snapshot);
      return () => {};
    },
    watchQuestion: (onAsk) => {
      ask = onAsk;
      return () => {};
    },
  });
  render(
    <Native.Provider bridge={bridge}>
      <Window />
    </Native.Provider>,
  );
  return {
    ...spies,
    setCore: (next: Core.Snapshot) => act(() => setCore(next)),
    ask: (question: Core.Question) => act(() => ask(question)),
  };
};

const button = (name: string | RegExp): HTMLElement =>
  screen.getByRole("button", { name });

// The buttons that copy a value have an icon and no words.
const buttonNames = (): string[] =>
  screen
    .queryAllByRole("button")
    .map(({ textContent }) => textContent.trim())
    .filter((name) => name.length > 0);

describe("Window", () => {
  describe("state", () => {
    it.each<[Core.Condition, string[]]>([
      ["running", ["Restart", "Stop", "Open Console"]],
      ["starting", []],
      ["stopping", []],
      ["held", ["Start Core"]],
      ["stopped", ["Start Core"]],
      ["crashed", ["Start Core"]],
      ["failed", ["Use another port", "Try again"]],
      ["unknown", ["Check again", "Open Console"]],
    ])("should offer what fits a Core that is %s", (condition, names) => {
      renderWindow(pretendSnapshot(condition));
      expect(buttonNames()).toEqual([...names, "Log", "Save support file"]);
    });

    it("should show what records, the address, the version, and the data folder", () => {
      renderWindow(pretendSnapshot());
      expect(screen.getByText("test-cell-2, for 1d 3h")).toBeTruthy();
      expect(screen.getByText("Load cells")).toBeTruthy();
      expect(screen.getByText("test-cell-2:9090")).toBeTruthy();
      expect(screen.getByText("0.63.0")).toBeTruthy();
      expect(
        screen.getByText("/Library/Application Support/synnax-core/data"),
      ).toBeTruthy();
    });

    it("should leave out a data folder that the Core does not know", () => {
      renderWindow(pretendSnapshot("running", { state: { data: "" } }));
      expect(screen.getByText("Version")).toBeTruthy();
      expect(screen.queryByText("Data")).toBeNull();
    });

    it.each<[Core.Condition, string[]]>([
      ["running", ["Restart", "Stop"]],
      ["held", ["Start Core"]],
      ["stopped", []],
      ["failed", ["Use another port"]],
    ])("should mark what needs an administrator when it is %s", (condition, names) => {
      renderWindow(pretendSnapshot(condition));
      const locked = screen
        .queryAllByLabelText("Needs an administrator")
        .map((lock) => lock.closest("button")?.textContent.trim());
      expect(locked).toEqual([...names, "Log", "Save support file"]);
    });

    it("should show the start steps of a Core that cannot start", () => {
      renderWindow(pretendSnapshot("failed"));
      expect(screen.getByText("Port 9090")).toBeTruthy();
      expect(screen.getByText("Used by nginx")).toBeTruthy();
      expect(screen.getByText("Not reached")).toBeTruthy();
    });

    it("should show the text of an error that nothing else explains, in full", () => {
      const message = `failed to open ${"a very long path/".repeat(20)}`;
      renderWindow(
        pretendSnapshot("failed", { state: { cause: { type: "other", message } } }),
      );
      expect(screen.getByText(message)).toBeTruthy();
      expect(screen.queryByText("Use another port")).toBeNull();
    });

    it("should say why the last change failed", () => {
      renderWindow(
        pretendSnapshot("running", {
          snapshot: { request: { change: { type: "stop" }, error: "it hangs" } },
        }),
      );
      expect(screen.getByText("Failed to stop the Core")).toBeTruthy();
      expect(screen.getByText("It hangs.")).toBeTruthy();
    });

    it("should offer no second change while one waits", () => {
      renderWindow(
        pretendSnapshot("running", {
          snapshot: { request: { change: { type: "stop" } } },
        }),
      );
      fireEvent.click(button(/^Restart/));
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it.each<[string, Core.Change]>([
      ["Log", { type: "log" }],
      ["Save support file", { type: "support_file" }],
    ])("should ask for a copy on %s", (name, copy) => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button(new RegExp(`^${name}`)));
      expect(change).toHaveBeenCalledExactlyOnceWith(copy);
    });

    it.each<[Core.Change, string]>([
      [{ type: "log" }, "Failed to open the log"],
      [{ type: "support_file" }, "Failed to save the support file"],
    ])("should say why the tool has no copy (%#)", (change, message) => {
      renderWindow(
        pretendSnapshot("running", {
          snapshot: { request: { change, error: "the disk is full" } },
        }),
      );
      expect(screen.getByText(message)).toBeTruthy();
      expect(screen.getByText("The disk is full.")).toBeTruthy();
    });

    it("should bring back an icon that the user hid", () => {
      const { showIcon } = renderWindow(
        pretendSnapshot("running", { snapshot: { iconHidden: true } }),
      );
      fireEvent.click(button("Show icon"));
      expect(showIcon).toHaveBeenCalledOnce();
    });

    it("should say when FileVault holds the start after a power loss", () => {
      const { setCore } = renderWindow(pretendSnapshot());
      expect(screen.queryByText(/FileVault/)).toBeNull();
      setCore(pretendSnapshot("running", { snapshot: { fileVault: true } }));
      expect(screen.getByText(/FileVault is on/)).toBeTruthy();
    });
  });

  describe("questions", () => {
    it.each<[string, Core.Change["type"], string]>([
      ["Stop", "stop", "Stop 3 recordings and the Core?"],
      ["Restart", "restart", "Interrupt 3 recordings to restart the Core?"],
    ])("should ask before %s", (name, type, message) => {
      const { change } = renderWindow(pretendSnapshot());
      fireEvent.click(button(new RegExp(`^${name}`)));
      expect(change).not.toHaveBeenCalled();
      const question = within(screen.getByRole("alertdialog", { name: message }));
      expect(document.activeElement).toBe(
        question.getByRole("button", { name: "Cancel" }),
      );
      fireEvent.click(question.getByRole("button", { name: new RegExp(`^${name}`) }));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type });
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it("should name the tasks that stay stopped, and list them first", () => {
      renderWindow(pretendSnapshot());
      fireEvent.click(button(/^Stop/));
      const items = screen.getAllByRole("listitem").map((el) => el.textContent);
      expect(items[0]).toBe("Load cellsStays stopped");
      expect(items.filter((text) => text.includes("Stays stopped"))).toHaveLength(1);
    });

    it.each([
      ["Cancel", () => fireEvent.click(button("Cancel"))],
      ["Escape", () => fireEvent.keyDown(button("Cancel"), { key: "Escape" })],
    ])("should change nothing on %s", (_, leave) => {
      const { change } = renderWindow(pretendSnapshot());
      fireEvent.click(button(/^Stop/));
      leave();
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(change).not.toHaveBeenCalled();
    });

    it("should ask what the panel hands to it", () => {
      const { ask } = renderWindow(pretendSnapshot());
      ask("restart");
      expect(
        screen.getByRole("alertdialog", { name: /restart the Core/ }),
      ).toBeTruthy();
    });

    it("should drop a question that lost its reason, and not bring it back", () => {
      const { setCore } = renderWindow(pretendSnapshot());
      fireEvent.click(button(/^Stop/));
      setCore(pretendSnapshot("crashed"));
      expect(screen.queryByRole("alertdialog")).toBeNull();
      expect(screen.getByText("Stopped by itself")).toBeTruthy();
      setCore(pretendSnapshot());
      expect(screen.queryByRole("alertdialog")).toBeNull();
    });

    it("should offer the next port, and use the one that the person types", () => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button(/^Use another port/));
      const input = screen.getByRole("textbox");
      expect(document.activeElement).toBe(input);
      expect(button(/^Use port 9091/)).toBeTruthy();
      fireEvent.change(input, { target: { value: "9200" } });
      fireEvent.blur(input);
      fireEvent.click(button(/^Use port 9200/));
      expect(change).toHaveBeenCalledExactlyOnceWith({ type: "set_port", port: 9200 });
    });

    it("should not offer the port that the other program holds", () => {
      const { change } = renderWindow(pretendSnapshot("failed"));
      fireEvent.click(button(/^Use another port/));
      const input = screen.getByRole("textbox");
      fireEvent.change(input, { target: { value: "9090" } });
      fireEvent.blur(input);
      fireEvent.click(button(/^Use port 9090/));
      expect(change).not.toHaveBeenCalled();
    });
  });

  describe("title bar", () => {
    it("should leave the window buttons to macOS", () => {
      renderWindow(pretendSnapshot(), "macos");
      expect(screen.queryByRole("group", { name: "Window controls" })).toBeNull();
    });

    it("should draw the window buttons on Windows, with no maximize", () => {
      const { closeWindow, minimizeWindow } = renderWindow(
        pretendSnapshot(),
        "windows",
      );
      expect(screen.queryByRole("button", { name: "Maximize" })).toBeNull();
      fireEvent.click(button("Minimize"));
      expect(minimizeWindow).toHaveBeenCalledOnce();
      fireEvent.click(button("Close"));
      expect(closeWindow).toHaveBeenCalledOnce();
    });
  });
});
