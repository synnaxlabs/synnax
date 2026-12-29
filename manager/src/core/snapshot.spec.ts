// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { installation } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Core } from "@/core";
import { pretendMove, pretendSnapshot, pretendUpdate } from "@/native/testutil";

describe("snapshot", () => {
  it("should wait while the system works on a change, and not once it failed", () => {
    const change = { type: "stop" } as const;
    expect(Core.isWaiting(pretendSnapshot())).toBe(false);
    const asked = pretendSnapshot("running", { snapshot: { request: { change } } });
    expect(Core.isWaiting(asked)).toBe(true);
    const failed = pretendSnapshot("running", {
      snapshot: { request: { change, error: "raw" } },
    });
    expect(Core.isWaiting(failed)).toBe(false);
  });

  it("should read the update of an older updater, which writes no refusal", () => {
    const update = { ...pretendUpdate(), refused: undefined };
    const snapshot = Core.snapshotZ.parse({ ...pretendSnapshot(), update });
    expect(snapshot.update).toEqual({ ...update, refused: false });
  });

  it("should read a move from the native side, which sends sizes and times as text", () => {
    const move = pretendMove();
    const sent = {
      ...pretendSnapshot(),
      move: {
        ...move,
        copied: Number(move.copied.valueOf()),
        total: Number(move.total.valueOf()),
        started: move.started.valueOf().toString(),
        updated: move.updated.valueOf().toString(),
      },
    };
    expect(Core.snapshotZ.parse(sent).move).toEqual(move);
  });

  it.each<[Core.Condition, installation.Setup | undefined, boolean]>([
    ["running", { username: "synnax", shared: false }, true],
    ["running", undefined, false],
    // A Core that does not serve cannot take a password.
    ["stopped", { username: "synnax", shared: false }, false],
    ["updating", { username: "synnax", shared: false }, false],
  ])(
    "should tell if a Core that is %s with %o needs a setup",
    (condition, setup, left) => {
      expect(Core.isSetupLeft(pretendSnapshot(condition, { state: { setup } }))).toBe(
        left,
      );
    },
  );

  it("should need an administrator only for a change that lasts", () => {
    const start = { type: "start" } as const;
    expect(Core.needsAdministrator(start, pretendSnapshot("stopped"))).toBe(false);
    expect(Core.needsAdministrator(start, pretendSnapshot("crashed"))).toBe(false);
    expect(Core.needsAdministrator(start, pretendSnapshot("failed"))).toBe(false);
    expect(Core.needsAdministrator(start, pretendSnapshot("held"))).toBe(true);
    const changes: Core.Change[] = [
      { type: "stop" },
      { type: "set", port: 9091 },
      { type: "set", consoleUpdates: true },
      { type: "move" },
      { type: "use_data", path: "/Users/ana/synnax-data", stop: true },
      { type: "cancel_move" },
      { type: "update", version: "0.64.0", whenIdle: true },
      { type: "update_file", whenIdle: false },
      { type: "resume_update" },
      { type: "cancel_update" },
      { type: "retry_update" },
      { type: "go_back" },
      { type: "setup" },
      { type: "keep_password" },
      { type: "uninstall" },
    ];
    for (const change of changes)
      expect(Core.needsAdministrator(change, pretendSnapshot())).toBe(true);
    for (const type of ["restart", "log", "support_file"] as const)
      expect(Core.needsAdministrator({ type }, pretendSnapshot())).toBe(false);
  });
});
