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

describe("processes", () => {
  describe("Core.listProcesses", () => {
    it("should list none for a Core that only works", () => {
      expect(Core.listProcesses(pretendSnapshot())).toEqual([]);
    });

    it("should say how far an update is", () => {
      expect(Core.listProcesses(pretendSnapshot("updating"))).toEqual([
        {
          key: "update",
          progress: { value: 62.5, label: "Step 3 of 4: installing" },
        },
      ]);
    });

    it("should say how far a move is", () => {
      const snapshot = pretendSnapshot("running", {
        snapshot: { move: pretendMove() },
      });
      const [process, ...others] = Core.listProcesses(snapshot);
      expect(others).toEqual([]);
      expect(process.key).toBe("move");
      expect(process.progress?.value).toBe(25);
      expect(process.progress?.label).toMatch(/^12 GB of 48 GB copied/);
    });

    it("should say in one line that an update and a move failed", () => {
      const snapshot = pretendSnapshot("running", {
        snapshot: {
          update: pretendUpdate({ phase: "failed", error: "raw" }),
          move: pretendMove({ phase: "failed", error: "raw" }),
        },
      });
      expect(Core.listProcesses(snapshot)).toEqual([
        { key: "update", failure: "Failed to update to 0.64.0" },
        { key: "move", failure: "Failed to move the data" },
      ]);
    });

    it("should list no move that is done", () => {
      const move = pretendMove({ phase: "done" });
      const snapshot = pretendSnapshot("running", { snapshot: { move } });
      expect(Core.listProcesses(snapshot)).toEqual([]);
    });
  });
});
