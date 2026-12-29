// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { Size, TimeSpan, TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import { pretendMove, pretendSnapshot, pretendUpdate } from "@/native/testutil";

const withMove = (phase: installation.MovePhase): Core.Snapshot =>
  pretendSnapshot("running", { snapshot: { move: pretendMove({ phase }) } });

describe("move", () => {
  describe("Core.isMoving", () => {
    it.each<[installation.MovePhase, boolean]>([
      ["waiting", true],
      ["copying", true],
      ["switching", true],
      ["done", false],
      ["failed", false],
    ])("should tell whether a move that is %s goes on: %s", (phase, moves) => {
      expect(Core.isMoving(withMove(phase))).toBe(moves);
    });

    it("should not tell of a move when there is none", () => {
      expect(Core.isMoving(pretendSnapshot())).toBe(false);
    });
  });

  describe("Core.isSettled", () => {
    it.each<[Core.Condition, boolean]>([
      ["running", true],
      ["held", true],
      ["stopped", true],
      ["crashed", true],
      ["failed", true],
      ["starting", false],
      ["stopping", false],
      ["updating", false],
      ["moving", false],
      ["unknown", false],
    ])("should tell whether a Core that is %s can change now: %s", (c, can) => {
      expect(Core.isSettled(pretendSnapshot(c))).toBe(can);
    });

    it("should wait for a move that goes on, not for one that ended", () => {
      expect(Core.isSettled(withMove("copying"))).toBe(false);
      expect(Core.isSettled(withMove("failed"))).toBe(true);
      expect(Core.isSettled(withMove("done"))).toBe(true);
    });

    it("should wait for an update that the tool gets, not for one that waits", () => {
      const withUpdate = (phase: installation.UpdatePhase): Core.Snapshot =>
        pretendSnapshot("running", { snapshot: { update: pretendUpdate({ phase }) } });
      expect(Core.isSettled(withUpdate("running"))).toBe(false);
      expect(Core.isSettled(withUpdate("waiting"))).toBe(true);
    });
  });

  describe("Core.measureMove", () => {
    const measure = (
      copied: number,
      elapsed: TimeSpan,
      rest: Partial<installation.Move> = {},
    ): Core.Progress => {
      const started = TimeStamp.now();
      return Core.measureMove(
        pretendMove({
          copied: Size.gigabytes(copied),
          total: Size.gigabytes(48),
          started,
          updated: started.add(elapsed),
          ...rest,
        }),
      );
    };

    it("should say how much is copied, and about how long the rest takes", () => {
      expect(measure(12, TimeSpan.minutes(3))).toEqual({
        value: 25,
        label: "12 GB of 48 GB copied, about 9min left",
      });
    });

    it("should round the time up, so that it never says that none is left", () => {
      expect(measure(47, TimeSpan.minutes(3)).label).toMatch(/, about 1min left$/);
    });

    it.each([
      ["in the first seconds", 1, TimeSpan.seconds(9)],
      ["before the first byte", 0, TimeSpan.minutes(1)],
      ["once all is copied", 48, TimeSpan.minutes(12)],
    ])("should not guess the time %s", (_, copied, elapsed) => {
      expect(measure(copied, elapsed).label).toMatch(/ of 48 GB copied$/);
    });

    it("should say that the copy did not start before the size is known", () => {
      const waiting = { phase: "waiting", total: Size.bytes(0) } as const;
      expect(measure(0, TimeSpan.seconds(1), waiting)).toEqual({
        value: 0,
        label: "Getting ready to copy",
      });
    });

    it("should be full while the Core changes to the new folder", () => {
      // The last part of the copy can add data that the total did not have.
      expect(measure(12, TimeSpan.minutes(3), { phase: "switching" })).toEqual({
        value: 100,
        label: "Changing the Core to the new folder",
      });
      const older = { phase: "switching", older: true } as const;
      expect(measure(12, TimeSpan.minutes(3), older).label).toBe(
        "Starting this Core with the data",
      );
    });
  });
});
