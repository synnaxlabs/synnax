// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { TimeSpan, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { http } from "@/http";

const SERVER = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "Weather API",
  address: { host: "api.example.com" },
} as const;

const SECRET = "33333333-3333-4333-8333-333333333333";

describe("serverZ", () => {
  it("should parse a server and apply the defaults", () => {
    const server = http.server.serverZ.parse(SERVER);
    expect(server.transport).toEqual({
      type: "tls",
      serverTrust: { type: "system_roots" },
    });
    expect(server.address.port).toBeUndefined();
    expect(server.basePath).toEqual("");
    expect(server.timeout).toEqual(TimeSpan.SECOND.nanoseconds);
    expect(server.maxConcurrentRequests).toEqual(6);
    expect(server.auth).toEqual({ type: "none" });
    expect(server.healthCheck.method).toEqual("GET");
    expect(server.healthCheck.response).toBeUndefined();
  });

  it("should parse an API key that names its key by secret", () => {
    const server = http.server.serverZ.parse({
      ...SERVER,
      auth: { type: "api_key_header", key: SECRET, header: "X-Key" },
    });
    expect(server.auth).toEqual({
      type: "api_key_header",
      key: SECRET,
      header: "X-Key",
    });
  });

  it.each([
    ["with a password", { type: "digest", username: "admin", password: SECRET }],
    ["with no password", { type: "digest", username: "admin" }],
  ])("should round trip a Digest login %s", (_, auth) => {
    const server = http.server.serverZ.parse({ ...SERVER, auth });
    expect(server.auth).toEqual(auth);
    const encoded: unknown = JSON.parse(JSON.stringify(server.auth));
    expect(http.auth.authZ.parse(encoded)).toEqual(auth);
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty host", { address: { host: "" } }],
    ["an unknown transport", { transport: { type: "ftp" } }],
    ["port 0", { address: { host: "api.example.com", port: 0 } }],
    ["a timeout under 10 ms", { timeout: TimeSpan.milliseconds(9).nanoseconds }],
    ["more than 64 concurrent requests", { maxConcurrentRequests: 65 }],
    ["a plaintext token", { auth: { type: "bearer", token: "hunter2" } }],
    ["an API key with no header", { auth: { type: "api_key_header", key: SECRET } }],
    ["a Digest login with no user name", { auth: { type: "digest" } }],
    [
      "a Digest login with a nil password key",
      { auth: { type: "digest", username: "admin", password: uuid.ZERO } },
    ],
    [
      "an API key with no parameter",
      { auth: { type: "api_key_query_param", key: SECRET } },
    ],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(http.server.serverZ.safeParse({ ...SERVER, ...change }).success).toBe(false);
  });
});
