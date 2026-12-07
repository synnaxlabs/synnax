// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { HTTP } from "@/feature/http";

describe("connectionOf", () => {
  const props = {
    ...HTTP.Device.ZERO_PROPERTIES,
    timeoutMs: 250,
    verifySsl: false,
    auth: { type: "bearer", token: "abc" },
    maxResponseSize: 1024,
  } as const;

  it("should reach a secure server over HTTPS", () => {
    expect(HTTP.Device.connectionOf("10.0.0.5:8080", props)).toEqual({
      baseUrl: "https://10.0.0.5:8080",
      timeoutMs: 250,
      verifySsl: false,
      auth: { type: "bearer", token: "abc" },
      maxConcurrentRequests: 6,
      maxResponseSize: 1024,
    });
  });

  it("should reach a server that is not secure over HTTP", () => {
    expect(
      HTTP.Device.connectionOf("10.0.0.5", { ...props, secure: false }).baseUrl,
    ).toBe("http://10.0.0.5");
  });
});
