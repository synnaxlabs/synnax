// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { opcua } from "@/opcua";

const sampleRateIssues = (sampleRate: number) =>
  (opcua.readConfigZ.safeParse({ sampleRate }).error?.issues ?? []).filter(
    (issue) => issue.path[0] === "sampleRate",
  );

describe("readConfigZ", () => {
  it("should refuse a sample rate of 0, which the task config rule forbids", () => {
    expect(sampleRateIssues(0)).toHaveLength(1);
  });

  it("should accept a positive sample rate", () => {
    expect(sampleRateIssues(1)).toHaveLength(0);
  });
});
