// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { RTSP } from "@/feature/rtsp";

describe("RTSP.Camera.formatLocation", () => {
  it("should use rtsps over TLS and rtsp in plain text", () => {
    const address = { host: "camera.example.com" };
    expect(
      RTSP.Camera.formatLocation({
        transport: { type: "tls", serverTrust: { type: "system_roots" } },
        address,
      }),
    ).toBe("rtsps://camera.example.com");
    expect(
      RTSP.Camera.formatLocation({ transport: { type: "plaintext" }, address }),
    ).toBe("rtsp://camera.example.com");
  });

  it("should put an IPv6 host in brackets and keep its port", () => {
    expect(
      RTSP.Camera.formatLocation({
        transport: { type: "plaintext" },
        address: { host: "fe80::1", port: 8554 },
      }),
    ).toBe("rtsp://[fe80::1]:8554");
  });
});
