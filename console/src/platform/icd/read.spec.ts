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

const bindingOf = (binding: Partial<icd.ReadBinding>): icd.ReadBinding =>
  icd.readBindingZ.parse(binding);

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
      expect(
        ICD.withTime({ message, bindings: [], disabledBindings: [] }, stamp.key),
      ).toEqual({
        message,
        time: stamp.key,
        bindings: [bindingOf({ field: stamp.key, channel: 0 })],
        disabledBindings: [],
      });
    });

    it("should drop the binding of the new time field to no channel", () => {
      const message = uuid.create();
      const bindings = [
        bindingOf({ field: stamp.key, channel: 0 }),
        bindingOf({ field: level.key, channel: 10 }),
      ];
      const off = bindingOf({ field: other.key, channel: 14 });
      expect(
        ICD.withTime({ message, bindings, disabledBindings: [off] }, stamp.key),
      ).toEqual({
        message,
        time: stamp.key,
        bindings: [bindingOf({ field: level.key, channel: 10 })],
        disabledBindings: [off],
      });
    });

    it("should keep the data channel of a field picked as the time field", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        disabledBindings: [],
        bindings: [
          bindingOf({ field: stamp.key, channel: 0 }),
          bindingOf({ field: other.key, channel: 12, dataType: "timestamp" }),
        ],
      };
      expect(ICD.withTime(read, other.key)).toEqual({
        message,
        time: other.key,
        bindings: [bindingOf({ field: other.key, channel: 12, dataType: "timestamp" })],
        disabledBindings: [],
      });
    });

    it("should keep the data channel of the old time field", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        disabledBindings: [],
        bindings: [bindingOf({ field: stamp.key, channel: 12 })],
      };
      expect(ICD.withTime(read, other.key)).toEqual({
        message,
        time: other.key,
        bindings: [bindingOf({ field: stamp.key, channel: 12 })],
        disabledBindings: [],
      });
    });

    it("should drop the binding of the old time field to no channel", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        disabledBindings: [],
        bindings: [bindingOf({ field: stamp.key, channel: 0 })],
      };
      expect(ICD.withTime(read, other.key).bindings).toEqual([
        bindingOf({ field: other.key, channel: 0 }),
      ]);
    });

    it("should take the time on arrival and keep the channel of the old time field", () => {
      const message = uuid.create();
      const read = {
        message,
        time: stamp.key,
        disabledBindings: [],
        bindings: [
          bindingOf({ field: stamp.key, channel: 9 }),
          bindingOf({ field: level.key, channel: 10 }),
        ],
      };
      expect(ICD.withTime(read, undefined)).toEqual({
        message,
        bindings: read.bindings,
        disabledBindings: [],
      });
    });
  });

  describe("switches", () => {
    const message = uuid.create();
    const other = bindingOf({ field: uuid.create(), channel: 11 });
    const scaled = bindingOf({
      field: level.key,
      channel: 10,
      dataType: "float32",
      scale: uuid.create(),
      raw: { channel: 12 },
    });
    const createRead = (
      bindings: icd.ReadBinding[],
      disabledBindings: icd.ReadBinding[] = [],
    ): icd.ReadMessage => ({ message, bindings, disabledBindings });

    describe("withRead", () => {
      it("should keep the whole binding of a field that it switches off and on", () => {
        const on = createRead([scaled, other]);
        const off = ICD.withRead(on, level.key, false);
        expect(off).toEqual(createRead([other], [scaled]));
        expect(ICD.withRead(off, level.key, true)).toEqual(createRead([other, scaled]));
      });

      it("should put a field with no binding on a new channel", () => {
        expect(ICD.withRead(createRead([other]), level.key, true)).toEqual(
          createRead([other, bindingOf({ field: level.key, channel: 0 })]),
        );
      });

      it("should drop a time field on no channel once another field comes on", () => {
        const time = level.key;
        const read = { ...createRead([bindingOf({ field: time, channel: 0 })]), time };
        expect(ICD.withRead(read, other.field, true)).toEqual({
          ...createRead([bindingOf({ field: other.field, channel: 0 })]),
          time,
        });
      });

      it("should keep the channel of a time field when another field comes on", () => {
        const time = level.key;
        const read = { ...createRead([scaled]), time };
        expect(ICD.withRead(read, other.field, true).bindings).toEqual([
          scaled,
          bindingOf({ field: other.field, channel: 0 }),
        ]);
      });

      it.each([
        ["on", true, createRead([scaled])],
        ["off", false, createRead([other], [scaled])],
      ])("should leave a field that is %s already alone", (_, on, read) => {
        expect(ICD.withRead(read, level.key, on)).toBe(read);
      });
    });

    describe("withoutField", () => {
      it.each([
        ["on", createRead([scaled, other])],
        ["off", createRead([other], [scaled])],
      ])("should drop a field that is %s", (_, read) => {
        expect(ICD.withoutField(read, level.key)).toEqual(createRead([other]));
      });

      it("should leave a read with no time when the time field goes", () => {
        const read = { ...createRead([other]), time: level.key };
        expect(ICD.withoutField(read, level.key)).toEqual(createRead([other]));
        expect(ICD.withoutField(read, other.field).time).toBe(level.key);
      });
    });

    describe("moveBindings", () => {
      const messageOf = (...fields: icd.JSONField[]): icd.Message => ({
        key: uuid.create(),
        name: "m",
        payload: { format: "json", fields },
        replies: [],
      });
      const copyOf = (field: icd.JSONField, rest: Partial<icd.JSONField> = {}) =>
        icd.jsonFieldZ.parse({ ...field, key: uuid.create(), ...rest });

      it("should move a whole binding to the field at the same pointer", () => {
        const next = copyOf(level, { name: "renamed" });
        expect(
          ICD.moveBindings(
            [scaled],
            messageOf(level),
            messageOf(jsonFieldOf({ type: "float" }), next),
          ),
        ).toEqual([{ ...scaled, field: next.key }]);
      });

      it("should move the binding of a number field to one of another number type", () => {
        const next = copyOf(level, { type: "integer" });
        expect(ICD.moveBindings([scaled], messageOf(level), messageOf(next))).toEqual([
          { ...scaled, field: next.key },
        ]);
      });

      it.each([
        ["no field at the pointer", copyOf(level, { pointer: "/other" })],
        ["a text field at the pointer", copyOf(level, { type: "string" })],
      ])("should drop a binding when the message has %s", (_, next) => {
        expect(ICD.moveBindings([scaled], messageOf(level), messageOf(next))).toEqual(
          [],
        );
      });

      it("should drop a binding whose field the message before lacks", () => {
        expect(ICD.moveBindings([other], messageOf(level), messageOf(level))).toEqual(
          [],
        );
      });
    });

    describe("unbindMessage", () => {
      it("should put each field, on or off, on a new channel and keep its scale", () => {
        const { bindings, disabledBindings } = ICD.unbindMessage(
          createRead([other], [scaled]),
        );
        expect(bindings).toEqual([bindingOf({ field: other.field, channel: 0 })]);
        expect(disabledBindings).toEqual([
          { ...scaled, channel: 0, raw: { channel: 0 } },
        ]);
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
});
