// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { task } from "@/task";

describe("readConfigZ", () => {
  it("should lower a default stream rate above the sample rate to the sample rate", () => {
    expect(task.readConfigZ.parse({ sampleRate: 2 }).streamRate).toBe(2);
  });

  it("should lower a stream rate above the sample rate to the sample rate", () => {
    expect(task.readConfigZ.parse({ sampleRate: 2, streamRate: 40 }).streamRate).toBe(
      2,
    );
  });

  it("should keep a stream rate at or below the sample rate", () => {
    expect(task.readConfigZ.parse({ sampleRate: 100 }).streamRate).toBe(5);
  });

  it("should reject a stream rate above 1 GHz instead of lowering it", () => {
    const result = task.readConfigZ.safeParse({ sampleRate: 10, streamRate: 2e9 });
    expect(result.error?.issues).toContainEqual(
      expect.objectContaining({ path: ["streamRate"] }),
    );
  });
});
