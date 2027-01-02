// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { assertDefined } from "@synnaxlabs/x/testutil";
import { describe, expect, it } from "vitest";

import { ICD } from "@/platform/icd";

describe("ICD inferred formats", () => {
  describe("createFields", () => {
    it("should create a timestamp field with the inferred time format", () => {
      const [field] = ICD.createFields([
        { pointer: "/time", kind: "timestamp", timeFormat: "unix_ns" },
      ]);
      expect(field).toMatchObject({
        name: "time",
        pointer: "/time",
        type: "timestamp",
        timeFormat: "unix_ns",
      });
    });

    it.each(["integer", "unsigned", "float", "boolean", "string"] as const)(
      "should create a %s field with no time format",
      (kind) => {
        const [field] = ICD.createFields([{ pointer: "/v", kind }]);
        expect(field).toMatchObject({ name: "v", pointer: "/v", type: kind });
        expect(field).not.toHaveProperty("timeFormat");
      },
    );

    it("should give each field its own key", () => {
      const inferred = { pointer: "/v", kind: "float" } as const;
      const [a, b] = ICD.createFields([inferred, inferred]);
      expect(a.key).not.toEqual(b.key);
    });

    it("should keep the kind of a string field with enum labels", () => {
      const labeled = {
        pointer: "/mode",
        kind: "string" as const,
        enumLabels: ["auto", "manual"],
      };
      const [field] = ICD.createFields([labeled]);
      expect(field).toMatchObject({ pointer: "/mode", type: "string", enumValues: [] });
    });

    it("should name each field after its pointer", () => {
      const fields = ICD.createFields([
        { pointer: "/motor/speed", kind: "float" },
        { pointer: "/time", kind: "timestamp", timeFormat: "unix_ns" },
      ]);
      expect(fields).toMatchObject([
        { name: "motor_speed", pointer: "/motor/speed", type: "float" },
        { name: "time", pointer: "/time", type: "timestamp", timeFormat: "unix_ns" },
      ]);
    });
  });

  describe("readKind", () => {
    it.each([
      ["the inferred kind for no labels", [], "string"],
      ["an integer for labels that spell no numbers", ["OFF", "ON"], "integer"],
      ["an integer for labels that spell integers", ["-1", "2", "10"], "integer"],
      ["a float for labels that spell a fraction", ["1", "2.5"], "float"],
      ["an integer for labels that mix numbers and words", ["1", "ON"], "integer"],
    ] as const)("should give %s", (_, labels, kind) => {
      expect(ICD.readKind({ kind: "string", enumLabels: [...labels] })).toEqual(kind);
    });
  });

  describe("createReadField", () => {
    it("should link each enum label to an entry of a new enumeration at its position", () => {
      const { field, enumeration } = ICD.createReadField(
        { pointer: "/state", kind: "string", enumLabels: ["OFF", "ON"] },
        "state",
      );
      if (enumeration == null) throw new Error("expected a new enumeration");
      const [off, on] = enumeration.entries;
      expect(enumeration.entries).toMatchObject([
        { name: "OFF", value: 0, abnormal: false },
        { name: "ON", value: 1, abnormal: false },
      ]);
      expect(field).toMatchObject({
        name: "state",
        pointer: "/state",
        type: "integer",
        states: {
          enumeration: enumeration.key,
          words: [
            { text: "OFF", entry: off.key },
            { text: "ON", entry: on.key },
          ],
        },
      });
    });

    it.each([
      ["integer", ["1", "2", "10"]],
      ["float", ["1", "2.5"]],
    ] as const)(
      "should read enum labels that spell numbers as a %s field with no enumeration",
      (type, labels) => {
        const { field, enumeration } = ICD.createReadField(
          { pointer: "/mode", kind: "string", enumLabels: [...labels] },
          "mode",
        );
        expect(enumeration).toBeUndefined();
        expect(field).toMatchObject({ name: "mode", pointer: "/mode", type });
        expect(field).not.toHaveProperty("states.enumeration");
      },
    );

    it("should create a field of the inferred kind for no enum labels", () => {
      const { field, enumeration } = ICD.createReadField(
        { pointer: "/time", kind: "timestamp", timeFormat: "unix_ns", enumLabels: [] },
        "time",
      );
      expect(enumeration).toBeUndefined();
      expect(field).toMatchObject({
        name: "time",
        pointer: "/time",
        type: "timestamp",
        timeFormat: "unix_ns",
      });
    });
  });

  describe("nameEnumerations", () => {
    const state = () =>
      ICD.createReadField(
        { pointer: "/state", kind: "string", enumLabels: ["OFF", "ON"] },
        "state",
      );

    it("should name the new enumeration of each field after the ICD and the field", () => {
      const { field, enumeration: created } = state();
      if (created == null) throw new Error("state links no new enumeration");
      const speed = ICD.createReadField(
        { pointer: "/speed", kind: "float", enumLabels: [] },
        "speed",
      );
      const named = ICD.nameEnumerations(
        "Oven",
        [field, speed.field],
        new Map([[created.key, created]]),
      );
      expect(named).toEqual([{ ...created, name: "Oven: state" }]);
    });

    it("should name no enumeration that the add did not create", () => {
      expect(ICD.nameEnumerations("Oven", [state().field], new Map())).toEqual([]);
    });
  });

  describe("mergeFields", () => {
    it("should give the field at a pointer the sorted labels of every shape", () => {
      expect(
        ICD.mergeFields([
          { pointer: "/state", kind: "string", enumLabels: ["OFF", "ON"] },
          { pointer: "/speed", kind: "float", enumLabels: [] },
          { pointer: "/state", kind: "string", enumLabels: ["FAULT", "OFF"] },
        ]),
      ).toEqual([
        { pointer: "/state", kind: "string", enumLabels: ["FAULT", "OFF", "ON"] },
        { pointer: "/speed", kind: "float", enumLabels: [] },
      ]);
    });

    it.each([
      ["first", [[], ["OFF", "ON"]]],
      ["second", [["OFF", "ON"], []]],
    ])("should give no labels when the %s shape has none", (_, labels) => {
      const fields = labels.map((l) => ({
        pointer: "/state",
        kind: "string" as const,
        enumLabels: l,
      }));
      expect(ICD.mergeFields(fields)).toEqual([
        { pointer: "/state", kind: "string", enumLabels: [] },
      ]);
    });

    it.each([
      ["integer", "float", "float"],
      ["float", "integer", "float"],
      ["unsigned", "float", "float"],
      ["integer", "unsigned", "float"],
      ["unsigned", "unsigned", "unsigned"],
      ["boolean", "integer", "integer"],
      ["unsigned", "boolean", "unsigned"],
      ["boolean", "float", "float"],
      ["string", "float", "string"],
      ["integer", "string", "string"],
      ["boolean", "string", "string"],
      ["timestamp", "string", "timestamp"],
    ] as const)(
      "should widen the %s and %s kinds of a pointer to %s",
      (first, second, kind) => {
        const fields = [first, second].map((k) => ({
          pointer: "/v",
          kind: k,
          enumLabels: [],
        }));
        expect(ICD.mergeFields(fields)).toEqual([
          { pointer: "/v", kind, enumLabels: [] },
        ]);
      },
    );

    it("should widen a boolean and two number kinds to float", () => {
      expect(
        ICD.mergeFields([
          { pointer: "/v", kind: "boolean", enumLabels: [] },
          { pointer: "/v", kind: "integer", enumLabels: [] },
          { pointer: "/v", kind: "unsigned", enumLabels: [] },
        ]),
      ).toEqual([{ pointer: "/v", kind: "float", enumLabels: [] }]);
    });
  });

  describe("kindName", () => {
    it("should name the message of a kind after its present field", () => {
      expect(ICD.kindName("plant/pump", "/status/rpm")).toEqual(
        "plant/pump status_rpm",
      );
    });

    it("should keep the name of a source with one kind", () => {
      expect(ICD.kindName("plant/pump")).toEqual("plant/pump");
    });
  });

  describe("createMessage", () => {
    const [field] = ICD.createFields([{ pointer: "/v", kind: "float" }]);

    it("should create a JSON message of the fields with the name", () => {
      expect(ICD.createMessage("plant/oven", [field], [])).toMatchObject({
        name: "plant/oven",
        payload: { format: "json", fields: [field] },
      });
    });

    it("should number a name that a taken message holds", () => {
      const first = ICD.createMessage("plant/oven", [], []);
      const second = ICD.createMessage("plant/oven", [], [first]);
      expect(second.name).toEqual("plant/oven 2");
      expect(ICD.createMessage("plant/oven", [], [first, second]).name).toEqual(
        "plant/oven 3",
      );
    });

    it("should name a message with an empty name Untitled", () => {
      expect(ICD.createMessage("", [], []).name).toEqual("Untitled");
    });
  });

  describe("namedBy", () => {
    it.each([
      ["plant/oven", "plant/oven"],
      ["plant/oven 2", "plant/oven"],
      ["Untitled", ""],
      ["Untitled 3", ""],
    ])("should accept %j as a name for %j", (name, base) => {
      expect(ICD.namedBy(name, base)).toBe(true);
    });

    it.each([
      ["Oven", "plant/oven"],
      ["plant/oven 2a", "plant/oven"],
      ["plant/oven2", "plant/oven"],
      ["plant/oven ", "plant/oven"],
      ["Untitled", "plant/oven"],
    ])("should reject %j as a name for %j", (name, base) => {
      expect(ICD.namedBy(name, base)).toBe(false);
    });
  });

  describe("nameEnumerations", () => {
    it("should leave out a space at the end of the name of a field", () => {
      const { field, enumeration } = ICD.createReadField(
        { pointer: "/mode", kind: "string", enumLabels: ["auto", "manual"] },
        "mode ",
      );
      assertDefined(enumeration);
      const created = new Map([[enumeration.key, enumeration]]);
      expect(ICD.nameEnumerations("Plant", [field], created)).toEqual([
        { ...enumeration, name: "Plant: mode" },
      ]);
    });
  });
});
