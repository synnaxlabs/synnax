// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { sift } from "@/sift";

const API_KEY = "33333333-3333-4333-8333-333333333333";

const ENVIRONMENT = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "Sift Production",
  address: { host: "api.siftstack.com" },
  apiKey: API_KEY,
};

describe("environmentZ", () => {
  it("should parse an environment and apply the defaults", () => {
    const environment = sift.environment.environmentZ.parse(ENVIRONMENT);
    expect(environment.address).toEqual({ host: "api.siftstack.com" });
    expect(environment.transport).toEqual({
      type: "tls",
      serverTrust: { type: "system_roots" },
    });
    expect(environment.apiKey).toEqual(API_KEY);
  });

  it("should parse a plaintext environment with a port", () => {
    const environment = sift.environment.environmentZ.parse({
      ...ENVIRONMENT,
      address: { host: "localhost", port: 50051 },
      transport: { type: "plaintext" },
    });
    expect(environment.address).toEqual({ host: "localhost", port: 50051 });
    expect(environment.transport).toEqual({ type: "plaintext" });
  });

  it("should parse TLS with a CA and a client certificate", () => {
    const transport = {
      type: "tls",
      serverTrust: { type: "certificate_authority", certificate: API_KEY },
      clientCertificate: API_KEY,
    };
    const environment = sift.environment.environmentZ.parse({
      ...ENVIRONMENT,
      transport,
    });
    expect(environment.transport).toEqual(transport);
  });

  it("should parse an environment with no API key", () => {
    const { apiKey: _, ...noKey } = ENVIRONMENT;
    expect(sift.environment.environmentZ.parse(noKey).apiKey).toBeUndefined();
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["no address", { address: undefined }],
    ["an empty host", { address: { host: "" } }],
    ["port 0", { address: { host: "api.siftstack.com", port: 0 } }],
    ["an unknown transport", { transport: { type: "ssl" } }],
    ["a plaintext API key", { apiKey: "sk-123" }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(
      sift.environment.environmentZ.safeParse({ ...ENVIRONMENT, ...change }).success,
    ).toBe(false);
  });
});
