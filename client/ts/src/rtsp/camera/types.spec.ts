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

const CAMERA = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "Test Stand Camera",
  address: { host: "camera.example.com" },
} as const;

const SECRET = "33333333-3333-4333-8333-333333333333";

describe("cameraZ", () => {
  it("should parse a camera and apply the defaults", () => {
    const camera = rtsp.camera.cameraZ.parse(CAMERA);
    expect(camera.address.port).toBeUndefined();
    expect(camera.transport).toEqual({ type: "plaintext" });
    expect(camera.auth).toEqual({ type: "none" });
    expect(camera.reads).toEqual([]);
  });

  it("should parse a user name auth that names its password by secret", () => {
    const auth = { type: "username", username: "viewer", password: SECRET };
    expect(rtsp.camera.cameraZ.parse({ ...CAMERA, auth }).auth).toEqual(auth);
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["an empty host", { address: { host: "" } }],
    ["port 0", { address: { host: "camera.example.com", port: 0 } }],
    ["an unknown transport", { transport: { type: "udp" } }],
    [
      "a plaintext password",
      { auth: { type: "username", username: "a", password: "x" } },
    ],
    ["a read path with no leading slash", { reads: [{ path: "live", channel: 2 }] }],
    ["a read path with a space", { reads: [{ path: "/live 1", channel: 2 }] }],
    ["a read path with a fragment", { reads: [{ path: "/live#1", channel: 2 }] }],
    ["a read path with a quote", { reads: [{ path: '/live"', channel: 2 }] }],
    ["a read path that is not ASCII", { reads: [{ path: "/caméra", channel: 2 }] }],
    ["a read path with a line break", { reads: [{ path: "/a\r\nb", channel: 2 }] }],
    ["a read with no channel", { reads: [{ path: "/live", channel: 0 }] }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(rtsp.camera.cameraZ.safeParse({ ...CAMERA, ...change }).success).toBe(false);
  });
});
