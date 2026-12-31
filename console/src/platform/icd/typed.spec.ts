// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { icd } from "@synnaxlabs/client";
import type { payload } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

const UNSAFE_INTEGER_ERROR =
  "Integers must be from -9007199254740991 to 9007199254740991. Set a larger one " +
  "in the ICD editor.";

const NON_FINITE_ERROR = "Numbers must be finite, as JSON holds no NaN or Infinity";

/** @returns the payload that text parses to, failing the spec when it is refused. */
const parsed = (format: payload.Format, text: string): icd.Payload => {
  const result = ICD.parseTyped(format, text);
  if ("error" in result) throw new Error(result.error);
  return result.value;
};

/** @returns the error that refuses text, failing the spec when text parses. */
const refused = (format: payload.Format, text: string): string => {
  const result = ICD.parseTyped(format, text);
  if ("value" in result) throw new Error(`parsed ${text}`);
  return result.error;
};

/** @returns the fields of a JSON payload. */
const jsonFields = (p: icd.Payload): icd.JSONField[] => {
  if (p.format !== "json") throw new Error(`a ${p.format} payload`);
  return p.fields;
};

describe("ICD.parseTyped", () => {
  describe("text", () => {
    it("should make a payload whose prefix is the text, with escapes read", () => {
      expect(parsed("text", "READ?\\r\\n")).toMatchObject({
        format: "text",
        prefix: "READ?\r\n",
        fields: [],
      });
    });

    it("should refuse an unknown escape", () => {
      expect(refused("text", "a\\q")).toBe(
        "Text must use escapes such as \\n or \\x1F",
      );
    });
  });

  describe("binary", () => {
    it("should make an unsigned byte field for each byte, with the byte as its default", () => {
      expect(parsed("binary", "01 0A")).toMatchObject({
        format: "binary",
        fields: [
          { name: "byte 1", kind: "unsigned", startBit: 0, bitLength: 8, default: "1" },
          {
            name: "byte 2",
            kind: "unsigned",
            startBit: 8,
            bitLength: 8,
            default: "10",
          },
        ],
      });
    });

    it.each(["", "1", "GG"])("should refuse %j", (text) => {
      expect(refused("binary", text)).toBe(
        "Bytes must be pairs of hex digits, such as 01 03",
      );
    });
  });

  describe("json", () => {
    it("should make a field at the pointer of each value of nested objects", () => {
      const fields = jsonFields(
        parsed("json", '{"op":"read","args":{"n":2,"gain":1.5,"fast":true}}'),
      );
      expect(fields).toMatchObject([
        { name: "op", pointer: "/op", type: "string", default: "read" },
        { name: "args_n", pointer: "/args/n", type: "integer", default: "2" },
        { name: "args_gain", pointer: "/args/gain", type: "float", default: 1.5 },
        { name: "args_fast", pointer: "/args/fast", type: "boolean", default: true },
      ]);
    });

    it("should escape a key with a slash or a tilde in its pointer", () => {
      const fields = jsonFields(parsed("json", '{"a/b":1,"c~d":2}'));
      expect(fields.map(({ pointer }) => pointer)).toEqual(["/a~1b", "/c~0d"]);
    });

    it("should make one JSON field of an array, null, or an empty object", () => {
      const fields = jsonFields(parsed("json", '{"ids":[1,2],"none":null,"opts":{}}'));
      expect(fields).toMatchObject([
        { pointer: "/ids", type: "json", default: "[1,2]" },
        { pointer: "/none", type: "json", default: "null" },
        { pointer: "/opts", type: "json", default: "{}" },
      ]);
    });

    it("should keep the largest integer that a number holds", () => {
      const fields = jsonFields(
        parsed("json", '{"max":9007199254740991,"min":-9007199254740991}'),
      );
      expect(fields).toMatchObject([
        { type: "integer", default: "9007199254740991" },
        { type: "integer", default: "-9007199254740991" },
      ]);
    });

    it.each([
      '{"id":9007199254740993}',
      '{"id":-9007199254740992}',
      '{"ids":[1,9007199254740993]}',
    ])("should refuse an integer that a number cannot hold in %s", (text) => {
      expect(refused("json", text)).toBe(UNSAFE_INTEGER_ERROR);
    });

    it("should keep the digits of a string that looks like a large integer", () => {
      const fields = jsonFields(parsed("json", '{"id":"9007199254740993"}'));
      expect(fields).toMatchObject([{ type: "string", default: "9007199254740993" }]);
    });

    it("should read a large number with an exponent as a float", () => {
      const fields = jsonFields(parsed("json", '{"gain":1e20}'));
      expect(fields).toMatchObject([{ type: "float", default: 1e20 }]);
    });

    it.each(['{"gain":1e400}', '{"gain":[1e400]}', '{"a":[{"b":-1e400}]}'])(
      "should refuse a number past the largest float in %j",
      (text) => {
        expect(refused("json", text)).toBe(NON_FINITE_ERROR);
      },
    );

    it("should accept a large number inside a string", () => {
      expect(parsed("json", '{"gain":"1e400"}').fields).toMatchObject([
        { type: "string", default: "1e400" },
      ]);
    });

    it.each(["not json", "[1]", "1", '"op"', "{}"])("should refuse %j", (text) => {
      expect(refused("json", text)).toBe(
        'JSON must be an object, such as {"op":"read"}',
      );
    });
  });
});

describe("ICD.parseTyped with a CAN identifier", () => {
  const can = (text: string): icd.Payload => {
    const result = ICD.parseTyped("binary", text, "can");
    if ("error" in result) throw new Error(result.error);
    return result.value;
  };

  it("should make a payload with the CAN ID of the text and a field for each byte", () => {
    expect(can("7df#02 01 0D")).toMatchObject({
      format: "binary",
      identifier: { type: "can", id: 0x7df, extended: false, fd: false },
      fields: [{ default: "2" }, { default: "1" }, { default: "13" }],
    });
  });

  it("should read 8 hex digits as an extended ID", () => {
    expect(can("18DB33F1#02")).toMatchObject({
      identifier: { id: 0x18db33f1, extended: true },
    });
  });

  it.each<[string, boolean]>([
    ["7DF##1 02", true],
    ["7DF##0 02", false],
  ])("should read %j as a CAN FD frame", (text, bitrateSwitched) => {
    expect(can(text)).toMatchObject({ identifier: { fd: true, bitrateSwitched } });
  });

  it.each<[string, string]>([
    ["02 01 0D", "A CAN frame must be an ID and bytes, such as 7DF#02 01 0D"],
    ["7DF#", "A CAN frame must be an ID and bytes, such as 7DF#02 01 0D"],
    ["7DF0#01", "A CAN ID must be 3 hex digits, or 8 for an extended ID"],
    ["800#01", "An 11-bit CAN ID is at most 7FF"],
    ["20000000#01", "A 29-bit CAN ID is at most 1FFFFFFF"],
    ["7DF#00 00 00 00 00 00 00 00 00", "A classic CAN frame holds at most 8 bytes"],
    [`7DF##0 ${"00 ".repeat(65)}`, "A CAN FD frame holds at most 64 bytes"],
  ])("should refuse %j", (text, error) => {
    const result = ICD.parseTyped("binary", text, "can");
    expect(result).toEqual({ error });
  });
});

describe("ICD.formatTyped", () => {
  it.each<[payload.Format, string]>([
    ["text", "READ?\\r\\n"],
    ["binary", "01 0A FF"],
    ["json", '{"op":"read","args":{"n":2,"gain":1.5,"fast":true}}'],
    ["json", '{"a/b":1,"c~d":"x"}'],
    ["json", '{"ids":[1,2],"none":null}'],
  ])("should give back the %s text that parseTyped reads", (format, text) => {
    expect(ICD.formatTyped(parsed(format, text))).toBe(text);
  });

  it.each(["7DF#02 01 0D", "18DB33F1#02 01 0D", "7DF##1 02 01 0D", "7DF##0 02"])(
    "should give back the CAN frame %j that parseTyped reads",
    (text) => {
      const result = ICD.parseTyped("binary", text, "can");
      if ("error" in result) throw new Error(result.error);
      expect(ICD.formatTyped(result.value, "can")).toBe(text);
    },
  );

  it("should give null on a CAN entry for a payload with no CAN ID, or with a mask", () => {
    expect(ICD.formatTyped(parsed("binary", "01"), "can")).toBeNull();
    const result = ICD.parseTyped("binary", "7DF#01", "can");
    if ("error" in result || result.value.format !== "binary")
      throw new Error("not binary");
    const { identifier } = result.value;
    if (identifier?.type !== "can") throw new Error("no CAN ID");
    identifier.mask = 0x7f0;
    expect(ICD.formatTyped(result.value, "can")).toBeNull();
  });

  it("should write the digits of an integer default that a number cannot hold", () => {
    const id = icd.jsonFieldZ.parse({
      name: "id",
      pointer: "/id",
      type: "integer",
      default: "9007199254740993",
    });
    const p = icd.jsonPayloadZ.parse({ format: "json", fields: [id] });
    expect(ICD.formatTyped(p)).toBe('{"id":9007199254740993}');
  });

  it("should give null for a text payload with fields", () => {
    const value = icd.textFieldZ.parse({ name: "value", encoding: "delimited" });
    const p = icd.textPayloadZ.parse({
      format: "text",
      prefix: "SET",
      fields: [value],
    });
    expect(ICD.formatTyped(p)).toBeNull();
  });

  it("should give null for a binary payload with an identifier", () => {
    const p = parsed("binary", "01");
    if (p.format !== "binary") throw new Error("not binary");
    p.identifier = icd.identifierZ.parse({
      type: "field",
      field: p.fields[0].key,
      value: { type: "unsigned", value: "1" },
    });
    expect(ICD.formatTyped(p)).toBeNull();
  });

  it("should give null for a binary field with no default", () => {
    const p = parsed("binary", "01 02");
    if (p.format !== "binary") throw new Error("not binary");
    delete p.fields[1].default;
    expect(ICD.formatTyped(p)).toBeNull();
  });

  it.each(["NaN", "Infinity", "-Infinity"])(
    "should give null for a JSON float field whose default is %s",
    (fallback) => {
      const gain = icd.jsonFieldZ.parse({
        name: "gain",
        pointer: "/gain",
        type: "float",
        default: fallback,
      });
      const p = icd.jsonPayloadZ.parse({ format: "json", fields: [gain] });
      expect(ICD.formatTyped(p)).toBeNull();
    },
  );

  it("should give null for a JSON field with no default", () => {
    const op = icd.jsonFieldZ.parse({ name: "op", pointer: "/op", type: "string" });
    const p = icd.jsonPayloadZ.parse({ format: "json", fields: [op] });
    expect(ICD.formatTyped(p)).toBeNull();
  });
});

describe("ICD.mergeTyped", () => {
  it("should keep the key and name of the binary field at each position", () => {
    const held = parsed("binary", "01 02");
    if (held.format !== "binary") throw new Error("not binary");
    held.fields[0].name = "address";
    const merged = ICD.mergeTyped(held, parsed("binary", "05 06 07"));
    if (merged.format !== "binary") throw new Error("not binary");
    expect(merged.fields.map(({ name }) => name)).toEqual([
      "address",
      "byte 2",
      "byte 3",
    ]);
    expect(merged.fields[0].key).toBe(held.fields[0].key);
    expect(merged.fields[1].key).toBe(held.fields[1].key);
    expect(merged.fields.map(({ default: d }) => d)).toEqual(["5", "6", "7"]);
  });

  it("should take the CAN ID of the typed payload", () => {
    const held = ICD.parseTyped("binary", "7DF#01", "can");
    const typed = ICD.parseTyped("binary", "7E0#02", "can");
    if ("error" in held || "error" in typed) throw new Error("refused");
    expect(ICD.mergeTyped(held.value, typed.value)).toMatchObject({
      identifier: { type: "can", id: 0x7e0 },
    });
  });

  it("should keep the key and name of the JSON field at each pointer", () => {
    const held = parsed("json", '{"n":1,"op":"read"}');
    const [n, op] = jsonFields(held);
    op.name = "operation";
    const merged = jsonFields(ICD.mergeTyped(held, parsed("json", '{"op":"write"}')));
    expect(merged).toMatchObject([
      { key: op.key, name: "operation", pointer: "/op", default: "write" },
    ]);
    expect(merged.map(({ key }) => key)).not.toContain(n.key);
  });

  it("should keep each property of a text payload but its prefix", () => {
    const held = icd.textPayloadZ.parse({
      format: "text",
      delimiter: ";",
      prefix: "A",
    });
    const merged = ICD.mergeTyped(held, parsed("text", "B"));
    expect(merged).toEqual({ ...held, prefix: "B" });
  });

  it("should give the typed payload when the formats differ", () => {
    const typed = parsed("json", '{"op":"read"}');
    expect(ICD.mergeTyped(parsed("text", "A"), typed)).toBe(typed);
  });
});
