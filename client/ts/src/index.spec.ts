// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Timestamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

describe("index", () => {
  it("should export TimeStamp as Timestamp", async () => {
    const legacy: Record<string, unknown> = await import("@/index");
    expect(legacy.TimeStamp).toBe(Timestamp);
  });
});
