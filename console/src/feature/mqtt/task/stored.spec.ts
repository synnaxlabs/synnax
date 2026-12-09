// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { MQTT } from "@/feature/mqtt";

const BINDINGS = {
  reads: [
    {
      type: "plain" as const,
      topic: "plant/a#b",
      message: "m1",
      pointer: "/temp",
      index: 10,
      channel: 11,
    },
    {
      type: "sparkplug" as const,
      group: "plant",
      edgeNode: "line1",
      device: "",
      tag: "zone 1/temp",
      index: 20,
      channel: 21,
    },
  ],
  writes: [
    { type: "plain" as const, topic: "plant/set", field: "f1", channel: 31 },
    {
      type: "sparkplug" as const,
      group: "plant",
      edgeNode: "line1",
      device: "ovenA",
      tag: "setpoint",
      channel: 32,
    },
  ],
  edgeCommands: [{ group: "plant", edgeNode: "line1", tag: "mode", channel: 41 }],
};

const propertiesOf = (bindings: typeof BINDINGS) =>
  MQTT.Task.storedBrokerOf({ key: "b", name: "Broker", rack: 1, ...bindings })
    .properties;

describe("MQTT.Task stored bindings", () => {
  it("should key the bindings of a broker as the task forms read them", () => {
    expect(propertiesOf(BINDINGS)).toEqual({
      read: {
        "plant/a#b#m1": { index: 10, channels: { "/temp": 11 } },
        "spBv1.0/plant/line1//zone 1/temp": { index: 20, channels: { "": 21 } },
      },
      write: { "plant/set#f1": 31, "spBv1.0/plant/line1/ovenA/setpoint": 32 },
      edge: { "spBv1.0/plant/line1//mode": 41 },
    });
  });

  it("should turn stored channels back into the same bindings", () => {
    expect(MQTT.Task.bindingsOf(propertiesOf(BINDINGS))).toEqual(BINDINGS);
  });

  it("should leave out a read with no index and a binding with no channel", () => {
    expect(
      MQTT.Task.bindingsOf({
        read: {
          "plant/a#m1": { index: 0, channels: { "/x": 5 } },
          "plant/b#m2": { index: 7, channels: { "/x": 0 } },
          "plant/c": { index: 7, channels: { "/x": 8 } },
        },
        write: { "plant/set#f1": 0 },
        edge: { "spBv1.0/plant/line1//mode": 0 },
      }),
    ).toEqual({ reads: [], writes: [], edgeCommands: [] });
  });
});

describe("MQTT.Task.nextBindings", () => {
  const twoIndexes = {
    ...BINDINGS,
    reads: [
      ...BINDINGS.reads,
      { ...BINDINGS.reads[0], pointer: "/hum", index: 50, channel: 51 },
    ],
  };

  it("should keep the reads of a message on another index when a deploy leaves it alone", () => {
    const before = propertiesOf(twoIndexes);
    const after = { ...before, write: { ...before.write, "plant/set#f2": 33 } };
    expect(MQTT.Task.nextBindings(twoIndexes, before, after)).toEqual({
      ...twoIndexes,
      writes: [
        ...twoIndexes.writes,
        { type: "plain", topic: "plant/set", field: "f2", channel: 33 },
      ],
    });
  });

  it("should replace every read of a message that a deploy changes", () => {
    const before = propertiesOf(twoIndexes);
    const after = {
      ...before,
      read: {
        ...before.read,
        "plant/a#b#m1": { index: 60, channels: { "/temp": 61, "/hum": 62 } },
      },
    };
    expect(MQTT.Task.nextBindings(twoIndexes, before, after).reads).toEqual([
      BINDINGS.reads[1],
      { ...BINDINGS.reads[0], index: 60, channel: 61 },
      { ...BINDINGS.reads[0], pointer: "/hum", index: 60, channel: 62 },
    ]);
  });
});
