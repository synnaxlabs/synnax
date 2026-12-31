// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { DataType } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { channel } from "@/channel";
import { ValidationError } from "@/index";

describe("handleZ", () => {
  it.each([
    ["lowercase letters", "temperature"],
    ["a capital letter", "Pressure"],
    ["digits after a letter", "temp123_sensor"],
    ["an underscore first", "_private"],
    ["a dash", "PT-01"],
    ["one letter", "a"],
    ["128 characters", "a".repeat(128)],
  ])("should accept %s", (_, handle) => {
    expect(channel.handleZ.safeParse(handle).success).toBe(true);
  });

  it.each([
    ["empty text", ""],
    ["a digit first", "1sensor"],
    ["a dash first", "-sensor"],
    ["a space", "inlet pressure"],
    ["a dot", "stand.pt"],
    ["a letter that is not ASCII", "drück"],
    ["129 characters", "a".repeat(129)],
  ])("should refuse %s", (_, handle) => {
    expect(channel.handleZ.safeParse(handle).success).toBe(false);
  });
});

describe("escapeInvalidName", () => {
  it("should escape invalid name", () => {
    const result = channel.escapeInvalidName("sensor-temp");
    expect(result).toBe("sensor_temp");
  });
  it("should escape name starting with digit", () => {
    const result = channel.escapeInvalidName("1sensor");
    expect(result).toBe("_1sensor");
  });
  it("should escape name with spaces", () => {
    const result = channel.escapeInvalidName("my channel");
    expect(result).toBe("my_channel");
  });
  it("should escape name with special characters", () => {
    const result = channel.escapeInvalidName("sensor!");
    expect(result).toBe("sensor_");
  });
  it("should escape name with hyphens", () => {
    const result = channel.escapeInvalidName("sensor-temp");
    expect(result).toBe("sensor_temp");
  });
  it("should escape name with dots", () => {
    const result = channel.escapeInvalidName("sensor.temp");
    expect(result).toBe("sensor_temp");
  });
  it("should allow an empty string by default", () => {
    const result = channel.escapeInvalidName("");
    expect(result).toBe("");
  });
  it("should change empty string to underscore when changeEmptyToUnderscore is true", () => {
    const result = channel.escapeInvalidName("", true);
    expect(result).toBe("_");
  });
});

describe("lookups", () => {
  it("should keep a key as a key", () => {
    expect(channel.lookups(12)).toEqual([12]);
  });

  it("should keep a string as given, digits included, for the Core to read", () => {
    expect(channel.lookups(["12abc", " 12 ", "stand.pt"])).toEqual([
      "12abc",
      " 12 ",
      "stand.pt",
    ]);
  });

  it("should read a payload as its key", () => {
    expect(channel.lookups([{ key: 7 } as channel.Payload])).toEqual([7]);
  });

  it("should refuse a channel that was not created", () => {
    const ch = new channel.Channel({ handle: "pressure", dataType: DataType.FLOAT32 });
    expect(() => channel.lookups(ch)).toThrow(ValidationError);
    expect(() => channel.lookups(ch)).toThrow('channel "pressure" has no key');
  });
});

describe("paramsZ", () => {
  it("should hold keys and paths in one list", () => {
    expect(channel.paramsZ.parse([12, "stand.pt", "12"])).toEqual([
      12,
      "stand.pt",
      "12",
    ]);
  });

  it("should hold lookups and payloads in one list", () => {
    const payload = channel.payloadZ.parse({
      key: 7,
      handle: "pressure",
      dataType: DataType.FLOAT32,
    });
    expect(channel.paramsZ.parse(["time", payload, 12])).toEqual(["time", 7, 12]);
  });

  it("should refuse a payload with no key", () => {
    const payload = { handle: "pressure", dataType: DataType.FLOAT32 };
    expect(() => channel.paramsZ.parse(["time", payload])).toThrow(
      'channel "pressure" has no key',
    );
  });
});

describe("recordLookup", () => {
  it.each([
    ["12", 12],
    ["0012", 12],
    ["4294967295", 4294967295],
    ["4294967296", "4294967296"],
    ["12abc", "12abc"],
    [" 12", " 12"],
    ["stand.pt", "stand.pt"],
  ])("should read %j as %j", (text, lookup) => {
    expect(channel.recordLookup(text)).toEqual(lookup);
  });
});
