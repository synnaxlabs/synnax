// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { TimeStamp } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

const fieldOf = (type: icd.JSONField["type"], extra: object = {}): icd.JSONField =>
  icd.jsonFieldZ.parse({
    name: "value",
    pointer: "/value",
    type,
    ...(type === "timestamp" ? { timeFormat: "unix_ms" } : {}),
    ...extra,
  });

const UUID = "4a0e9f6c-2b8e-4c3d-9f1a-6d2e8b7c5a10";

describe("ICD.parseDefault", () => {
  it.each([
    ["float", "2.5", 2.5],
    ["float", "-1e3", -1000],
    ["integer", "-12", "-12"],
    ["unsigned", "7", "7"],
    ["string", " idle ", " idle "],
    ["bytes", "AQI=", "AQI="],
    ["boolean", "True", true],
    ["boolean", "false", false],
    ["uuid", UUID, { type: "constant", value: UUID }],
    ["json", '{"a":1}', '{"a":1}'],
  ] as const)(
    "should give a %s field the default that %j spells",
    (type, text, value) => {
      expect(ICD.parseDefault(fieldOf(type), text).default).toEqual(value);
    },
  );

  it("should give a timestamp field a constant default from a date", () => {
    const field = ICD.parseDefault(fieldOf("timestamp"), "2026-01-02T03:04:05Z");
    expect(field.default).toEqual({
      type: "constant",
      value: new TimeStamp("2026-01-02T03:04:05Z"),
    });
  });

  it("should give a string field the value of a label", () => {
    const field = fieldOf("string", {
      enumValues: [
        { label: "idle", value: "stopped" },
        { label: "running", value: "active" },
      ],
    });
    expect(ICD.parseDefault(field, "running").default).toBe("active");
    expect(ICD.parseDefault(field, "paused").default).toBe("paused");
  });

  describe("a field with words", () => {
    const ENTRIES = [
      { key: "a1", value: 0, name: "Off", abnormal: false },
      { key: "b2", value: 2, name: "On", abnormal: false },
    ];
    const field = fieldOf("integer", {
      states: {
        enumeration: UUID,
        words: [
          { text: "OFF", entry: "a1" },
          { text: "1", entry: "b2" },
        ],
      },
    });

    it("should give the value of the entry whose word the text is", () => {
      expect(ICD.parseDefault(field, "OFF", ENTRIES).default).toBe("0");
      // A word that spells a number still names its entry, not the number.
      expect(ICD.parseDefault(field, "1", ENTRIES).default).toBe("2");
    });

    it("should refuse a text that is no word", () => {
      expect(() => ICD.parseDefault(field, "2", ENTRIES)).toThrow(
        "Enter one of: OFF, 1.",
      );
    });

    it("should throw for a word whose entry is not given", () => {
      expect(() => ICD.parseDefault(field, "OFF", ENTRIES.slice(1))).toThrow(
        "No entry has the word OFF.",
      );
    });
  });

  it("should keep a field as it is for empty text", () => {
    const field = fieldOf("float");
    expect(ICD.parseDefault(field, "")).toBe(field);
  });

  it.each([
    ["float", "warm", "Enter a number."],
    ["float", " ", "Enter a number."],
    ["integer", "1.5", "Enter a whole number."],
    ["unsigned", "-1", "Enter a whole number of 0 or more."],
    ["bytes", "not base64", "Enter base64."],
    ["boolean", "yes", "Enter true or false."],
    ["timestamp", "soon", "Enter a date."],
    // A read fills only from a constant, so the text never spells a generated default.
    ["timestamp", "now", "Enter a date."],
    ["timestamp", "2026", "Enter a date."],
    ["timestamp", "1781000060000000003", "Enter a date."],
    ["uuid", "pump", "Enter a UUID."],
    ["uuid", "Random", "Enter a UUID."],
    ["json", "{", "Enter JSON."],
  ] as const)("should refuse a %s field the text %j", (type, text, message) => {
    expect(() => ICD.parseDefault(fieldOf(type), text)).toThrow(message);
  });
});
