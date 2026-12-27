// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { websocket } from "@/websocket";

const SERVER = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "Telemetry feed",
  address: { host: "feed.example.com" },
} as const;

const SECRET = "33333333-3333-4333-8333-333333333333";

describe("serverZ", () => {
  it("should parse a server and apply the defaults", () => {
    expect(websocket.server.serverZ.parse(SERVER)).toEqual({
      ...SERVER,
      transport: { type: "tls", serverTrust: { type: "system_roots" } },
      path: "",
      query: [],
      auth: { type: "none" },
      headers: [],
      maxMessageSize: 16 * 1024 * 1024,
      reads: {},
      writes: {},
    });
  });

  it("should keep the URL parts, the login, and the headers", () => {
    const fields = {
      transport: { type: "plaintext" },
      address: { host: "10.0.0.5", port: 8765 },
      path: "/stream",
      query: [{ parameter: "topic", value: "temps" }],
      auth: { type: "api_key_query_param", key: SECRET, parameter: "token" },
      headers: [{ name: "Sec-WebSocket-Protocol", value: "graphql-transport-ws" }],
      maxMessageSize: 1024,
    } as const;
    expect(websocket.server.serverZ.parse({ ...SERVER, ...fields })).toMatchObject(
      fields,
    );
  });

  it("should keep the keys of the reads and writes as they are", () => {
    const reads = { "a#m": { channels: { "/y": 4 } } };
    const writes = { "t#f": { channel: 9 } };
    expect(websocket.server.serverZ.parse({ ...SERVER, reads, writes })).toMatchObject({
      reads,
      writes,
    });
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty host", { address: { host: "" } }],
    ["port 0", { address: { host: "feed.example.com", port: 0 } }],
    ["an unknown transport", { transport: { type: "ftp" } }],
    ["a plaintext token", { auth: { type: "bearer", token: "hunter2" } }],
    ["an API key with no header", { auth: { type: "api_key_header", key: SECRET } }],
    ["a header with no name", { headers: [{ name: "", value: "v" }] }],
    ["a query parameter with no name", { query: [{ parameter: "", value: "v" }] }],
    ["a maximum message size of 0", { maxMessageSize: 0 }],
    ["a maximum message size over 256 MiB", { maxMessageSize: 256 * 1024 * 1024 + 1 }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(websocket.server.serverZ.safeParse({ ...SERVER, ...change }).success).toBe(
      false,
    );
  });
});

describe("statusDetailsZ", () => {
  it("should default connected to false", () => {
    expect(
      websocket.server.statusDetailsZ.parse({ rack: SERVER.rack, server: SERVER.key }),
    ).toEqual({ rack: SERVER.rack, server: SERVER.key, connected: false });
  });
});

describe("actionZ", () => {
  it("should parse a set on the path of a server", () => {
    const action = websocket.server.set({ path: ["path"], value: "/v2/stream" });
    expect(websocket.server.actionZ.parse(action)).toEqual(action);
  });

  it("should reject an unknown action type", () => {
    expect(websocket.server.actionZ.safeParse({ type: "update" }).success).toBe(false);
  });
});

describe("resourceID", () => {
  it("should name the WebSocket server type", () => {
    expect(websocket.server.resourceID(SERVER.key)).toEqual({
      type: "websocket_server",
      key: SERVER.key,
    });
  });
});

describe("readConfigZ", () => {
  it("should default to no device and no entries", () => {
    const config = websocket.readConfigZ.parse({});
    expect(config.device).toBeUndefined();
    expect(config.entries).toEqual([]);
  });

  it("should keep the start request of an entry", () => {
    const subscribe = { message: SECRET, bindings: [] };
    const config = websocket.readConfigZ.parse({
      device: SERVER.key,
      entries: [{ icd: SECRET, startRequest: subscribe, messages: [] }],
    });
    expect(config.entries[0].startRequest).toEqual(subscribe);
  });

  it("should keep the requests of an entry", () => {
    const request = {
      key: "status",
      message: { message: SECRET, bindings: [] },
      rate: 5,
    };
    const config = websocket.readConfigZ.parse({
      device: SERVER.key,
      entries: [{ icd: SECRET, requests: [request], messages: [] }],
    });
    expect(config.entries[0].requests).toEqual([request]);
  });
});

describe("writeConfigZ", () => {
  it("should default to no device and no targets", () => {
    const config = websocket.writeConfigZ.parse({});
    expect(config.device).toBeUndefined();
    expect(config.targets).toEqual([]);
  });
});
