// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { udp } from "@/udp";

const SOCKET = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "Telemetry downlink",
  local: { port: 5020 },
  remote: { host: "10.0.0.5", port: 6000 },
} as const;

describe("socketZ", () => {
  it("should parse a socket and leave the local host absent", () => {
    const socket = udp.socket.socketZ.parse(SOCKET);
    expect(socket.local.host).toBeUndefined();
    expect(socket.remote).toEqual(SOCKET.remote);
  });

  it("should parse a send-only socket with no local bind address", () => {
    const { local: _, ...sendOnly } = SOCKET;
    expect(udp.socket.socketZ.parse(sendOnly).local).toEqual({});
  });

  it("should parse a null local host and port as absent", () => {
    const socket = udp.socket.socketZ.parse({
      ...SOCKET,
      local: { host: null, port: null },
    });
    expect(socket.local).toEqual({});
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty local host", { local: { host: "", port: 5020 } }],
    ["a host name as the local host", { local: { host: "localhost", port: 5020 } }],
    ["local port zero", { local: { port: 0 } }],
    ["a remote with an empty host", { remote: { host: "", port: 6000 } }],
    ["a remote with no port", { remote: { host: "10.0.0.5" } }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(udp.socket.socketZ.safeParse({ ...SOCKET, ...change }).success).toBe(false);
  });
});

describe("retrieveRequestZ", () => {
  it.each(["searchTerm", "includeStatus"])(
    "should refuse a null %s, which no path action clears",
    (field) => {
      expect(udp.socket.retrieveRequestZ.safeParse({ [field]: null }).success).toBe(
        false,
      );
    },
  );
});

describe("actionZ", () => {
  it("should parse a set on the remote port of a socket", () => {
    const action = udp.socket.actionZ.parse({
      type: "set",
      set: { path: ["remote", "port"], value: 7000 },
    });
    expect(action).toMatchObject({
      type: "set",
      set: { path: ["remote", "port"], value: 7000 },
    });
  });
});

describe("resourceID", () => {
  it("should name the UDP socket type", () => {
    expect(udp.socket.resourceID(SOCKET.key)).toEqual({
      type: "udp_socket",
      key: SOCKET.key,
    });
  });
});
