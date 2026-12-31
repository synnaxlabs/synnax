// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Log } from "@/log";

describe("Log.filterNewChannels", () => {
  it("should keep only the channels that the log does not hold", () => {
    expect(Log.filterNewChannels([1, 2], [2, 3])).toEqual([3]);
  });

  it("should keep each new channel once", () => {
    expect(Log.filterNewChannels([], [4, 4, 5])).toEqual([4, 5]);
  });
});
