// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import { pretendMove, pretendSnapshot, pretendUpdate } from "@/native/testutil";

const find = (snapshot: Core.Snapshot, key: Core.ActionKey): Core.Action => {
  const { main, groups } = Core.listActions(snapshot);
  const action = [...main, ...groups.flat()].find((action) => action.key === key);
  if (action == null) throw new Error(`no action has the key ${key}`);
  return action;
};

const listKeys = (snapshot: Core.Snapshot): string[] => {
  const { main, groups } = Core.listActions(snapshot);
  return [main, ...groups].map((group) => group.map(({ key }) => key).join(" "));
};

describe("actions", () => {
  describe("Core.listActions", () => {
    it.each<[Core.Condition, string[]]>([
      ["running", ["", "console", "restart stop", "window hide"]],
      ["starting", ["", "window hide"]],
      ["stopping", ["", "window hide"]],
      ["updating", ["", "window hide"]],
      ["moving", ["", "window hide"]],
      ["held", ["start", "window hide"]],
      ["stopped", ["start", "window hide"]],
      ["crashed", ["start", "window hide"]],
      ["failed", ["retry fix", "window hide"]],
      ["unknown", ["console", "check", "window hide"]],
    ])("should offer what fits a Core that is %s", (condition, keys) => {
      expect(listKeys(pretendSnapshot(condition))).toEqual(keys);
    });

    it("should put the rest of a setup first", () => {
      const setup = { username: "synnax" };
      const snapshot = pretendSnapshot("running", { state: { setup } });
      expect(listKeys(snapshot)[0]).toBe("setup");
    });

    it("should say on the stop what it interrupts", () => {
      const stop = find(pretendSnapshot(), "stop");
      expect(stop.note).toBe("Interrupts 3 recordings");
      expect(stop.change).toEqual({ type: "stop" });
    });

    it("should say nothing on the stop of a Core that records nothing", () => {
      const snapshot = pretendSnapshot("running", { state: { activities: [] } });
      expect(find(snapshot, "stop").note).toBeUndefined();
    });

    it("should allow no second change while one waits", () => {
      const request = { change: { type: "restart" } } as const;
      const snapshot = pretendSnapshot("running", { snapshot: { request } });
      expect(find(snapshot, "restart").disabled).toBe(true);
      expect(find(snapshot, "stop").disabled).toBe(true);
      expect(find(snapshot, "console").disabled).not.toBe(true);
    });

    it("should allow a stop but no restart while the data moves", () => {
      const snapshot = pretendSnapshot("running", {
        snapshot: { move: pretendMove() },
      });
      expect(find(snapshot, "restart").disabled).toBe(true);
      expect(find(snapshot, "stop").disabled).toBe(false);
    });

    it("should offer a new version, with no change before the question", () => {
      const snapshot = pretendSnapshot("running", { snapshot: { latest: "0.64.0" } });
      const update = find(snapshot, "update");
      expect(update.label).toBe("Update to 0.64.0");
      expect(update.change).toBeUndefined();
    });

    it("should offer to cancel an update that waits, in place of a second one", () => {
      const update = pretendUpdate({ phase: "waiting" });
      const snapshot = pretendSnapshot("running", {
        snapshot: { latest: "0.65.0", update },
      });
      expect(listKeys(snapshot)[1]).toBe("console cancel_update");
      const cancel = find(snapshot, "cancel_update");
      expect(cancel.label).toBe("Cancel update to 0.64.0");
      expect(cancel.change).toEqual({ type: "cancel_update" });
    });
  });
});
