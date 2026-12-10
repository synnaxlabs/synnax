// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { tcp } from "@/tcp";

const SERVER = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "Telemetry feed",
  address: { host: "10.0.0.5", port: 5020 },
} as const;

describe("serverZ", () => {
  it("should parse a server with no reads or writes", () => {
    expect(tcp.server.serverZ.parse(SERVER)).toEqual({
      ...SERVER,
      reads: {},
      writes: {},
    });
  });

  it("should keep the keys of the reads and writes as they are", () => {
    const reads = { "a#m": { index: 3, channels: { "/y": 4 } } };
    const writes = { "t#f": { channel: 9 } };
    expect(tcp.server.serverZ.parse({ ...SERVER, reads, writes })).toMatchObject({
      reads,
      writes,
    });
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty host", { address: { host: "", port: 5020 } }],
    ["port zero", { address: { host: "10.0.0.5", port: 0 } }],
    ["no port", { address: { host: "10.0.0.5" } }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(tcp.server.serverZ.safeParse({ ...SERVER, ...change }).success).toBe(false);
  });
});

describe("statusDetailsZ", () => {
  it("should default connected to false", () => {
    expect(
      tcp.server.statusDetailsZ.parse({ rack: SERVER.rack, server: SERVER.key }),
    ).toEqual({ rack: SERVER.rack, server: SERVER.key, connected: false });
  });

  it("should keep a connected server", () => {
    expect(
      tcp.server.statusDetailsZ.parse({
        rack: SERVER.rack,
        server: SERVER.key,
        connected: true,
      }).connected,
    ).toBe(true);
  });
});

describe("actionZ", () => {
  it("should parse a set on the port of a server", () => {
    const action = tcp.server.actionZ.parse({
      type: "set",
      set: { path: ["address", "port"], value: 6000 },
    });
    expect(action).toMatchObject({
      type: "set",
      set: { path: ["address", "port"], value: 6000 },
    });
  });

  it("should reject an unknown action type", () => {
    expect(tcp.server.actionZ.safeParse({ type: "update" }).success).toBe(false);
  });
});

describe("resourceID", () => {
  it("should name the TCP server type", () => {
    expect(tcp.server.resourceID(SERVER.key)).toEqual({
      type: "tcp_server",
      key: SERVER.key,
    });
  });
});
