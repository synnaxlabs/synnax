// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { ChannelView } from "@/platform/channel-view";

const STORED = { virtual: false, calculated: false, dataType: DataType.FLOAT32 };

describe("ChannelView.of", () => {
  it("should show a stored channel in a plot", () => {
    expect(ChannelView.of(STORED)).toBe("plot");
  });

  it("should show a calculated channel in a plot", () => {
    const calculated = { ...STORED, virtual: true, calculated: true };
    expect(ChannelView.of(calculated)).toBe("plot");
  });

  it("should show a virtual channel that no calculation writes in a log", () => {
    expect(ChannelView.of({ ...STORED, virtual: true })).toBe("log");
  });

  it.each([DataType.TIMESTAMP, DataType.STRING])(
    "should show a %s channel in a log",
    (dataType) => {
      expect(ChannelView.of({ ...STORED, dataType })).toBe("log");
    },
  );

  it("should show a video channel in a video view", () => {
    const camera = { ...STORED, virtual: true, dataType: DataType.VIDEO };
    expect(ChannelView.of(camera)).toBe("video");
  });
});
