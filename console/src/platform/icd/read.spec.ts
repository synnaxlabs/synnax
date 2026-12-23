// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import { uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

const jsonFieldOf = (fields: Record<string, unknown>) =>
  icd.jsonFieldZ.parse({ key: uuid.create(), name: "j", pointer: "/j", ...fields });

const textField = icd.textFieldZ.parse({
  key: uuid.create(),
  name: "t",
  encoding: "delimited",
  position: 1,
});

const binaryField = icd.binaryFieldZ.parse({
  key: uuid.create(),
  name: "b",
  kind: "unsigned",
  bitLength: 16,
});

const level = icd.jsonFieldZ.parse({
  key: uuid.create(),
  name: "level",
  pointer: "/level",
  type: "float",
  scale: 1,
  offset: 0,
});

describe("ICD", () => {
  describe("writeFields", () => {
    const messageOf = (payload: icd.Message["payload"]): icd.Message => ({
      key: uuid.create(),
      name: "command",
      payload,
      replies: [],
    });

    it("should give each field of a text message", () => {
      expect(
        ICD.writeFields(
          messageOf(icd.textPayloadZ.parse({ format: "text", fields: [textField] })),
        ),
      ).toEqual([textField]);
    });

    it("should leave out the identifier field of a binary message", () => {
      const id = icd.binaryFieldZ.parse({
        key: uuid.create(),
        name: "id",
        kind: "unsigned",
        bitLength: 8,
      });
      expect(
        ICD.writeFields(
          messageOf({
            format: "binary",
            identifier: {
              type: "field",
              field: id.key,
              value: { type: "unsigned", value: "4" },
            },
            fields: [id, binaryField],
          }),
        ),
      ).toEqual([binaryField]);
    });

    it("should give no fields of a missing message", () => {
      expect(ICD.writeFields(null)).toEqual([]);
    });
  });

  describe("withTime", () => {
    const stamp = jsonFieldOf({ type: "timestamp", timeFormat: "unix_ms" });
    const other = jsonFieldOf({ type: "timestamp", timeFormat: "unix_ms" });

    it("should bind a new time field to no channel when the read binds nothing else", () => {
      const message = uuid.create();
      expect(ICD.withTime({ message, bindings: [] }, stamp.key, false)).toEqual({
        message,
        time: stamp.key,
        bindings: [{ field: stamp.key, channel: 0 }],
      });
    });

    it("should drop the binding of the new time field to no channel", () => {
      const message = uuid.create();
      const bindings = [
        { field: stamp.key, channel: 0 },
        { field: level.key, channel: 10 },
      ];
      expect(ICD.withTime({ message, bindings }, stamp.key, false)).toEqual({
        message,
        time: stamp.key,
        bindings: [{ field: level.key, channel: 10 }],
      });
    });

    it("should keep the data channel of a field picked as the time field", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        bindings: [
          { field: stamp.key, channel: 9 },
          { field: other.key, channel: 12, dataType: "timestamp" },
        ],
      };
      expect(ICD.withTime(read, other.key, true)).toEqual({
        message,
        time: other.key,
        bindings: [{ field: other.key, channel: 12, dataType: "timestamp" }],
      });
    });

    it("should keep the data channel of the old time field", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        bindings: [{ field: stamp.key, channel: 12 }],
      };
      expect(ICD.withTime(read, other.key, false)).toEqual({
        message,
        time: other.key,
        bindings: [{ field: stamp.key, channel: 12 }],
      });
    });

    it("should drop the index channel of the old time field", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        bindings: [
          { field: stamp.key, channel: 9 },
          { field: level.key, channel: 10 },
        ],
      };
      expect(ICD.withTime(read, other.key, true).bindings).toEqual([
        { field: level.key, channel: 10 },
      ]);
    });

    it("should drop the binding of the old time field to no channel", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        bindings: [{ field: stamp.key, channel: 0 }],
      };
      expect(ICD.withTime(read, other.key, false).bindings).toEqual([
        { field: other.key, channel: 0 },
      ]);
    });

    it("should take the time on arrival and drop the index channel of the old time field", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        bindings: [
          { field: stamp.key, channel: 9 },
          { field: level.key, channel: 10 },
        ],
      };
      expect(ICD.withTime(read, undefined, true)).toEqual({
        message,
        bindings: [{ field: level.key, channel: 10 }],
      });
    });
  });

  describe("fieldsToBind", () => {
    const [time, temp] = [{ key: uuid.create() }, { key: uuid.create() }];

    it("should leave out the time field", () => {
      expect(ICD.fieldsToBind([time, temp], time.key)).toEqual([temp]);
    });

    it("should bind a time field that comes alone", () => {
      expect(ICD.fieldsToBind([time], time.key)).toEqual([time]);
    });

    it("should bind every field of a message with no time field", () => {
      expect(ICD.fieldsToBind([time, temp])).toEqual([time, temp]);
    });
  });

  describe("mostRead", () => {
    it("should return undefined when no source reads an ICD", () => {
      expect(ICD.mostRead([])).toBeUndefined();
    });

    it("should return the ICD that the most sources read", () => {
      expect(ICD.mostRead([{ icd: "a" }, { icd: "b" }, { icd: "b" }])).toBe("b");
    });

    it("should return the first ICD that a source reads when counts tie", () => {
      expect(
        ICD.mostRead([{ icd: "a" }, { icd: "b" }, { icd: "b" }, { icd: "a" }]),
      ).toBe("a");
    });
  });

  describe("isReadable", () => {
    it.each([
      [
        "a JSON bytes field with no pointer",
        jsonFieldOf({ type: "bytes", pointer: "" }),
        false,
      ],
      ["a JSON bytes field with a pointer", jsonFieldOf({ type: "bytes" }), true],
      ["a text field", textField, true],
      ["a binary field", binaryField, true],
    ] as const)("should report whether the Core reads %s", (_, field, expected) => {
      expect(ICD.isReadable(field)).toBe(expected);
      expect(ICD.treeFieldOf(field).readable).toBe(expected);
    });
  });

  describe("givesTime", () => {
    it("should report that a read takes no time from no field", () => {
      expect(ICD.givesTime(undefined)).toBe(false);
    });
  });

  describe("readFields", () => {
    it("should give no channel to a time field with no binding", () => {
      const stamp = jsonFieldOf({ type: "timestamp", timeFormat: "unix_ms" });
      expect(
        ICD.readFields([stamp, level], {
          bindings: [{ field: level.key, channel: 10 }],
        }),
      ).toEqual([level]);
    });

    it.each([
      { name: "no channel beside another field", ch: 0, alone: false, kept: false },
      { name: "a channel beside another field", ch: 11, alone: false, kept: true },
      { name: "no channel and no other field", ch: 0, alone: true, kept: true },
    ])("should read a bound time field with $name: $kept", ({ ch, alone, kept }) => {
      const stamp = jsonFieldOf({ type: "timestamp", timeFormat: "unix_ms" });
      const others = alone ? [] : [level];
      expect(
        ICD.readFields([stamp, level], {
          time: stamp.key,
          bindings: [stamp, ...others].map(({ key }) => ({
            field: key,
            channel: key === stamp.key ? ch : 10,
          })),
        }),
      ).toEqual([...(kept ? [stamp] : []), ...others]);
    });
  });
});
