// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { act, render } from "@testing-library/react";
import { TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import type { Core } from "@/core";
import { Menu } from "@/menu";
import { Native } from "@/native";
import { pretend, pretendSnapshot, pretendUpdate } from "@/native/testutil";

const renderMenu = (snapshot: Core.Snapshot) => {
  const showMenu = vi.fn<Native.Bridge["showMenu"]>();
  const change = vi.fn<Native.Bridge["change"]>();
  let setCore: (snapshot: Core.Snapshot) => void = () => {};
  let pick: (key: Core.ActionKey) => void = () => {};
  const bridge = pretend(snapshot, {
    showMenu,
    change,
    watchCore: (onChange) => {
      setCore = onChange;
      onChange(snapshot);
      return () => {};
    },
    watchMenu: (onPick) => {
      pick = onPick;
      return () => {};
    },
  });
  const { container } = render(
    <Native.Provider bridge={bridge}>
      <Menu />
    </Native.Provider>,
  );
  return {
    change,
    container,
    showMenu,
    pick: (key: Core.ActionKey) => pick(key),
    setCore: (next: Core.Snapshot) => act(() => setCore(next)),
  };
};

/** @returns the menu as a person reads it, one string for each item. */
const readMenu = (snapshot: Core.Snapshot): string[] => {
  const [entries] = renderMenu(snapshot).showMenu.mock.lastCall ?? [[]];
  return entries.map((entry) => {
    switch (entry.type) {
      case "state":
        return `${entry.name} | ${entry.title}`;
      case "note":
      case "recording":
        return entry.end == null ? entry.text : `${entry.text} | ${entry.end}`;
      case "progress":
        return `${entry.value}% ${entry.label}`;
      case "title":
        return entry.text;
      case "separator":
        return "---";
      case "action":
        return entry.note == null ? entry.label : `${entry.label} (${entry.note})`;
    }
  });
};

describe("Menu", () => {
  it("should show the state, what records, and the actions of a Core", () => {
    expect(readMenu(pretendSnapshot("running", { state: { version: "0.63.2" } }))).toEqual(
      [
        "Synnax Core | Running",
        "Version 0.63.2 | 1d 3h",
        "---",
        "Recording",
        "Load cells | 1h 42min",
        "Tank pressures | 1h 42min",
        "Valve control | 12min",
        "---",
        "Open Console",
        "Copy Address (test-cell-2:9090)",
        "---",
        "Restart Core",
        "Stop Core (Interrupts 3 recordings)",
        "---",
        "Open Core Manager",
        "Remove from Menu Bar",
      ],
    );
  });

  it("should draw nothing in the page itself", () => {
    expect(renderMenu(pretendSnapshot()).container.innerHTML).toBe("");
  });

  it("should leave out the recordings when there are none", () => {
    const lines = readMenu(pretendSnapshot("running", { state: { activities: [] } }));
    expect(lines).not.toContain("Recording");
    expect(lines).toContain("Stop Core");
  });

  it.each([
    [5, 5, undefined],
    [6, 4, "and 2 more"],
    [24, 4, "and 20 more"],
  ])("should keep %i recordings short", (count, named, rest) => {
    const activities = Array.from({ length: count }, (_, i) => ({
      type: "writer" as const,
      name: `Rack ${i}`,
      started: TimeStamp.now(),
    }));
    const lines = readMenu(pretendSnapshot("running", { state: { activities } }));
    expect(lines.filter((line) => line.startsWith("Rack"))).toHaveLength(named);
    expect(lines.find((line) => line.startsWith("and "))).toBe(rest);
  });

  it("should say that a full disk saves nothing, with no code marks", () => {
    const lines = readMenu(pretendSnapshot("running", { state: { diskFull: true } }));
    expect(lines[0]).toBe("Synnax Core | Data is not being saved");
    expect(lines).toContain("Not being saved");
    const fix = lines.find((line) => line.startsWith("The disk that holds"));
    expect(fix).toContain("/Library/Application Support/synnax-core/data");
    expect(fix).not.toContain("`");
  });

  it.each<[Core.Condition, string[]]>([
    ["stopped", ["Start Core"]],
    ["failed", ["Try Again", "See How to Fix It"]],
    ["unknown", ["Open Console", "---", "Check Again"]],
  ])("should put first what fits a Core that is %s", (condition, actions) => {
    const lines = readMenu(pretendSnapshot(condition));
    const start = lines.indexOf("---") + 1;
    expect(lines.slice(start, start + actions.length)).toEqual(actions);
  });

  it("should name the update that it cancels in title case", () => {
    const update = pretendUpdate({ phase: "waiting" });
    const lines = readMenu(pretendSnapshot("running", { snapshot: { update } }));
    expect(lines).toContain("Cancel Update to 0.64.0 (Waiting)");
  });

  it("should show how far an update is", () => {
    const lines = readMenu(pretendSnapshot("updating"));
    expect(lines).toContain("62.5% Step 3 of 4: installing");
  });

  it("should say that the last change failed, with no detail", () => {
    const request = { change: { type: "stop" }, error: "raw" } as const;
    const lines = readMenu(pretendSnapshot("running", { snapshot: { request } }));
    expect(lines).toContain("Failed to stop the Core");
    expect(lines.join(" ")).not.toContain("raw");
  });

  it("should do what a person picks, for the Core as it is now", () => {
    const { change, pick, setCore } = renderMenu(pretendSnapshot());
    setCore(pretendSnapshot("running", { state: { activities: [] } }));
    pick("restart");
    expect(change).toHaveBeenCalledExactlyOnceWith({ type: "restart" });
  });

  it("should send the menu again only when it changes", () => {
    vi.useFakeTimers();
    try {
      const started = TimeStamp.now().sub(TimeSpan.days(2));
      const quiet = (): Core.Snapshot =>
        pretendSnapshot("running", { state: { activities: [], started } });
      const { showMenu, setCore } = renderMenu(quiet());
      const count = showMenu.mock.calls.length;
      setCore(quiet());
      act(() => vi.advanceTimersByTime(3000));
      expect(showMenu).toHaveBeenCalledTimes(count);
      setCore(pretendSnapshot("stopped"));
      expect(showMenu).toHaveBeenCalledTimes(count + 1);
    } finally {
      vi.useRealTimers();
    }
  });
});
