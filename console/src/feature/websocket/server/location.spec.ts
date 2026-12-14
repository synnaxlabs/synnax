// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { formatLocation } from "@/feature/websocket/server/location";

const TLS = { type: "tls", serverTrust: { type: "system_roots" } } as const;

describe("formatLocation", () => {
  it("should use wss over TLS and ws in plain text", () => {
    const address = { host: "feed.example.com" };
    expect(formatLocation({ transport: TLS, address, path: "" })).toBe(
      "wss://feed.example.com",
    );
    expect(
      formatLocation({ transport: { type: "plaintext" }, address, path: "" }),
    ).toBe("ws://feed.example.com");
  });

  it("should keep the port and the path", () => {
    expect(
      formatLocation({
        transport: { type: "plaintext" },
        address: { host: "10.0.0.5", port: 8765 },
        path: "/stream",
      }),
    ).toBe("ws://10.0.0.5:8765/stream");
  });

  it("should put a path with no leading slash after one", () => {
    expect(
      formatLocation({ transport: TLS, address: { host: "h" }, path: "v2/stream" }),
    ).toBe("wss://h/v2/stream");
  });

  it("should put an IPv6 host in brackets", () => {
    expect(
      formatLocation({
        transport: TLS,
        address: { host: "fe80::1", port: 443 },
        path: "",
      }),
    ).toBe("wss://[fe80::1]:443");
  });
});
