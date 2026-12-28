// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";
import * as z from "zod";

import { json } from "@/json";

const field = {
  pointer: "/ts",
  kind: "timestamp",
  type: "number",
  timeFormat: "unix_ms",
  enumLabels: [],
  optional: false,
  sample: "1767323045123",
  constant: false,
};

describe("shapeZ", () => {
  it("should parse the index, the present field, and the kind of each field", () => {
    const shape = json.shapeZ.parse({
      sources: ["tank-1"],
      fields: [field],
      index: "/ts",
      count: 2,
      present: "/ts",
    });
    expect(shape.index).toEqual("/ts");
    expect(shape.present).toEqual("/ts");
    expect(shape.fields[0]?.kind).toEqual("timestamp");
    expect(shape.fields[0]?.timeFormat).toEqual("unix_ms");
  });

  it("should read an absent index or present field as none", () => {
    const shape = json.shapeZ.parse({ sources: [], fields: [field], count: 2 });
    expect(shape.index).toBeUndefined();
    expect(shape.present).toBeUndefined();
  });

  it("should reject a field with a null type", () => {
    expect(() => json.inferredFieldZ.parse({ ...field, type: "null" })).toThrow(
      z.ZodError,
    );
  });

  it.each([true, false])("should keep whether a field is optional: %s", (optional) => {
    expect(json.inferredFieldZ.parse({ ...field, optional }).optional).toBe(optional);
  });

  it("should reject a field that does not say whether it is optional", () => {
    const { optional: _, ...rest } = field;
    expect(() => json.inferredFieldZ.parse(rest)).toThrow(z.ZodError);
  });
});

describe("shapeKey", () => {
  const shape = (pointers: string[], containers: string[] = []) => ({
    fields: pointers.map((pointer) => json.inferredFieldZ.parse({ ...field, pointer })),
    containers: containers.map((pointer) =>
      json.inferredContainerZ.parse({ pointer, optional: false }),
    ),
  });

  it("should give shapes with one set of fields one key, in any order", () => {
    expect(json.shapeKey(shape(["/ts", "/rpm"], ["/a", "/b"]))).toEqual(
      json.shapeKey(shape(["/rpm", "/ts"], ["/b", "/a"])),
    );
  });

  it("should give shapes with other fields other keys", () => {
    expect(json.shapeKey(shape(["/ts", "/rpm"]))).not.toEqual(
      json.shapeKey(shape(["/ts", "/fault"])),
    );
    expect(json.shapeKey(shape(["/a/b"]))).not.toEqual(
      json.shapeKey(shape(["/a", "/b"])),
    );
  });

  it("should give shapes with other containers other keys", () => {
    expect(json.shapeKey(shape(["/ts"], ["/faults"]))).not.toEqual(
      json.shapeKey(shape(["/ts"], ["/alarms"])),
    );
  });

  it("should give a field and a container at one pointer other keys", () => {
    expect(json.shapeKey(shape(["/ts", "/status"]))).not.toEqual(
      json.shapeKey(shape(["/ts"], ["/status"])),
    );
  });
});
