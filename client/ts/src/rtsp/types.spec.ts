// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { rtsp } from "@/rtsp";

describe("rtsp task configs", () => {
  it("should read a null camera as none, and fill in the defaults", () => {
    expect(rtsp.readConfigZ.parse({ device: null })).toMatchObject({
      device: undefined,
      autoStart: false,
      path: "",
    });
  });

  it("should reject a camera that is not a key", () => {
    expect(rtsp.readConfigZ.safeParse({ device: "camera-1" }).success).toBe(false);
  });
});
