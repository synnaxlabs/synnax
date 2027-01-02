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

describe("name", () => {
  describe("valid names", () => {
    const validNames = [
      ["temperature", "lowercase letters"],
      ["Pressure", "capitalized word"],
      ["sensor1", "letters followed by digit"],
      ["sensor_temp", "letters with underscore"],
      ["temp123", "letters followed by digits"],
      ["Sensor_temp", "capitalized with underscore"],
      ["temp123_sensor_temp", "complex valid name"],
      ["_private", "underscore prefix"],
      ["__double", "double underscore prefix"],
      ["a", "single letter"],
      ["A", "single capital letter"],
      ["_", "single underscore"],
      ["_1", "underscore followed by digit"],
    ];
    validNames.forEach(([name, description]) => {
      it(`should accept ${name} (${description})`, () => {
        expect(channel.payloadZ.shape.name.validate(name)).toBe(true);
      });
    });
  });

  describe("invalid names", () => {
    it("should reject empty string", () => {
      const result = channel.payloadZ.shape.name.safeParse("");
      expect(result.success).toBe(false);
      expect(result.error?.issues[0].message).toContain("Name is required");
    });
  });
});

describe("schema validation", () => {
  const validNewChannel: channel.New = {
    name: "temperature_sensor",
    dataType: DataType.FLOAT32,
    virtual: true,
  };

  describe("name validation", () => {
    it("should accept valid channel names", () => {
      expect(channel.payloadZ.validate(validNewChannel)).toBe(true);
    });

    it("should reject empty name", () => {
      expect(channel.payloadZ.validate({ ...validNewChannel, name: "" })).toBe(false);
    });

    it("should accept name with underscores", () => {
      const result = channel.payloadZ.safeParse({
        ...validNewChannel,
        name: "sensor_temp_123",
      });
      expect(result.success).toBe(true);
    });

    it("should accept name starting with underscore", () => {
      const result = channel.payloadZ.safeParse({
        ...validNewChannel,
        name: "_private_sensor",
      });
      expect(result.success).toBe(true);
    });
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
    const ch = new channel.Channel({ name: "pressure", dataType: DataType.FLOAT32 });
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
      name: "pressure",
      dataType: DataType.FLOAT32,
    });
    expect(channel.paramsZ.parse(["time", payload, 12])).toEqual(["time", 7, 12]);
  });

  it("should refuse a payload with no key", () => {
    const payload = { name: "pressure", dataType: DataType.FLOAT32 };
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
