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
import { pretendSnapshot } from "@/native/testutil";

const listChecks = (state: Partial<installation.State>): Core.Check[] =>
  Core.listChecks(pretendSnapshot("failed", { state }).state as installation.State);

describe("Core.listChecks", () => {
  it("should pass each step before the one that failed, and skip each one after", () => {
    const cause = { type: "other", message: "raw" } as const;
    expect(listChecks({ step: "services", cause })).toEqual([
      { label: "Settings", result: "Read", outcome: "passed" },
      { label: "Data", result: "Opened", outcome: "passed" },
      { label: "Channels and users", result: "Failed", outcome: "failed" },
      { label: "Port", result: "Not reached", outcome: "skipped" },
      { label: "Driver", result: "Not reached", outcome: "skipped" },
    ]);
  });

  it.each([
    ["nginx.exe", "Used by nginx.exe"],
    [undefined, "Used by another program"],
  ])("should name the port and the program %s that holds it", (program, result) => {
    const cause = { type: "port_in_use", message: "raw", port: 9090, program } as const;
    expect(listChecks({ step: "port", cause })).toContainEqual({
      label: "Port 9090",
      result,
      outcome: "failed",
    });
  });
});
