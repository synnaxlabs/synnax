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
import { pretendSnapshot, pretendUpdate } from "@/native/testutil";

describe("Core.listUpdateSteps", () => {
  const list = (update: Partial<installation.Update>): [string, string][] =>
    Core.listUpdateSteps(pretendUpdate(update)).map(({ label, outcome }) => [
      label,
      outcome,
    ]);

  it("should pass each step before the one that is on", () => {
    expect(list({ step: "install" })).toEqual([
      ["Get the new version and check its signature", "passed"],
      ["Stop the Core", "passed"],
      ["Install the new version", "active"],
      ["Back up and update the settings", "skipped"],
    ]);
  });

  it("should show that the new version failed while the old one comes back", () => {
    expect(list({ step: "restore" }).slice(2)).toEqual([
      ["Install the new version", "passed"],
      ["Back up and update the settings", "failed"],
      ["Put 0.63.0 back", "active"],
    ]);
  });

  it("should have its own steps for an undo", () => {
    expect(list({ undo: true, to: "0.62.1", step: "stop" })).toEqual([
      ["Stop the Core", "active"],
      ["Put 0.62.1 and its settings back", "skipped"],
      ["Start the Core", "skipped"],
    ]);
    expect(list({ undo: true, to: undefined, step: "start" })).toEqual([
      ["Stop the Core", "passed"],
      ["Put the earlier version and its settings back", "passed"],
      ["Start the Core", "active"],
    ]);
  });
});

describe("Core.measureUpdate", () => {
  it.each<[Partial<installation.Update>, Core.Progress]>([
    [
      { step: "download" },
      { value: 12.5, label: "Step 1 of 4: getting the new version" },
    ],
    [{ step: "stop" }, { value: 37.5, label: "Step 2 of 4: stopping the Core" }],
    [{ step: "restore" }, { value: 90, label: "Step 5 of 5: putting 0.63.0 back" }],
    [
      { undo: true, to: "0.62.1", step: "install" },
      { value: 50, label: "Step 2 of 3: installing 0.62.1" },
    ],
  ])("should tell how far the update %o is", (update, progress) => {
    expect(Core.measureUpdate(pretendUpdate(update))).toEqual(progress);
  });
});

describe("Core.canUpdate", () => {
  it.each<[Core.Condition, boolean]>([
    ["running", true],
    ["stopped", true],
    ["crashed", true],
    ["failed", true],
    ["starting", false],
    ["stopping", false],
    ["updating", false],
    // The updater refuses to end the hold of an administrator.
    ["held", false],
    ["unknown", false],
  ])("should tell whether a Core that is %s can update", (condition, can) => {
    expect(Core.canUpdate(pretendSnapshot(condition))).toBe(can);
  });

  it("should not start a second update during the download of one that then waits", () => {
    const withUpdate = (overrides: Partial<installation.Update>): Core.Snapshot =>
      pretendSnapshot("running", { snapshot: { update: pretendUpdate(overrides) } });
    const download = { step: "download", whenIdle: true } as const;
    expect(Core.canUpdate(withUpdate(download))).toBe(false);
    expect(Core.canUpdate(withUpdate({ ...download, phase: "waiting" }))).toBe(true);
    expect(Core.canUpdate(withUpdate({ phase: "failed" }))).toBe(true);
  });
});

describe("Core.describeUpdateFailure", () => {
  it.each<[Partial<installation.Update>, string]>([
    [{}, "Failed to update to 0.64.0"],
    // The updater did not read the version of a file.
    [{ to: undefined }, "Failed to update the Core"],
    [{ undo: true, to: "0.62.1" }, "Failed to go back to 0.62.1"],
    [{ undo: true, to: undefined }, "Failed to go back"],
  ])("should name what the update %o did not do", (update, message) => {
    expect(Core.describeUpdateFailure(pretendUpdate(update))).toBe(message);
  });
});
