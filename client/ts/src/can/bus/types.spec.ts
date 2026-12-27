// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { can } from "@/can";

const BUS = {
  key: "22222222-2222-4222-8222-222222222222",
  rack: 1,
  name: "Engine bus",
  adapter: { backend: "socketcan", interface: "can0" },
} as const;

describe("busZ", () => {
  it("should parse a bus and apply the defaults", () => {
    expect(can.bus.busZ.parse(BUS)).toMatchObject({
      adapter: { backend: "socketcan", interface: "can0" },
      bitrate: 500000,
      listenOnly: false,
      reads: {},
      writes: {},
    });
  });

  it("should apply the CAN FD data bitrate default", () => {
    expect(can.bus.busZ.parse({ ...BUS, fd: {} }).fd).toEqual({
      dataBitrate: 2000000,
    });
  });

  it("should parse a bus on a Kvaser adapter", () => {
    const adapter = {
      backend: "kvaser",
      ean: "73-30130-01424-4",
      serial: 21728,
      interface: 1,
    } as const;
    expect(can.bus.busZ.parse({ ...BUS, adapter }).adapter).toEqual(adapter);
  });

  it("should parse a bus on a gs_usb adapter", () => {
    const adapter = {
      backend: "gs_usb",
      serial: "0042002F3033510D35323839",
      interface: 1,
    } as const;
    expect(can.bus.busZ.parse({ ...BUS, adapter }).adapter).toEqual(adapter);
  });

  const INVALID: [string, Record<string, unknown>][] = [
    ["an empty name", { name: "" }],
    ["no adapter", { adapter: undefined }],
    ["an empty interface", { adapter: { backend: "socketcan", interface: "" } }],
    [
      "an EAN with no dashes",
      { adapter: { backend: "kvaser", ean: "7330130014244", serial: 1, interface: 0 } },
    ],
    [
      "a Kvaser adapter with no serial number",
      { adapter: { backend: "kvaser", ean: "73-30130-01424-4", interface: 0 } },
    ],
    [
      "a gs_usb adapter with an empty serial number",
      { adapter: { backend: "gs_usb", serial: "", interface: 0 } },
    ],
    ["a bitrate of zero", { bitrate: 0 }],
    ["a CAN FD data bitrate of zero", { fd: { dataBitrate: 0 } }],
    ["an unknown backend", { adapter: { backend: "pcan", interface: "can0" } }],
  ];
  it.each(INVALID)("should reject %s", (_, change) => {
    expect(can.bus.busZ.safeParse({ ...BUS, ...change }).success).toBe(false);
  });
});

describe("statusDetailsZ", () => {
  const DETAILS = { rack: 1, bus: BUS.key };

  it("should parse details with no health as a closed bus", () => {
    expect(can.bus.statusDetailsZ.parse(DETAILS)).toEqual({
      ...DETAILS,
      connected: false,
      state: "closed",
      errorFrames: 0,
      dropped: 0,
      overruns: 0,
    });
  });

  it("should reject an unknown state", () => {
    const details = { ...DETAILS, state: "sleeping" };
    expect(can.bus.statusDetailsZ.safeParse(details).success).toBe(false);
  });
});

describe("actionZ", () => {
  it("should parse a set on the bitrate of a bus", () => {
    const action = can.bus.actionZ.parse({
      type: "set",
      set: { path: ["bitrate"], value: 250000 },
    });
    expect(action).toMatchObject({
      type: "set",
      set: { path: ["bitrate"], value: 250000 },
    });
  });
});

describe("resourceID", () => {
  it("should name the CAN bus type", () => {
    expect(can.bus.resourceID(BUS.key)).toEqual({
      type: "can_bus",
      key: BUS.key,
    });
  });
});
