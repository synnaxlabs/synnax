// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color } from "@synnaxlabs/client";
import { color as xcolor, uuid } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { MultiEdit } from "@/platform/multiedit";

const SCHEMAS = {
  gauge: z.object({
    variant: z.literal("gauge"),
    fillColor: color.refZ.optional(),
    strokeColor: color.refZ.optional(),
    precision: z.number(),
  }),
  label: z.object({ variant: z.literal("label"), text: z.string() }),
};

type Config = z.infer<(typeof SCHEMAS)[keyof typeof SCHEMAS]>;

const FIELDS = MultiEdit.fieldsByVariant(SCHEMAS);

const RED = xcolor.construct("#ff0000");
const BLUE = xcolor.construct("#0000ff");
const FIXED_RED: color.Ref = { type: "fixed", value: RED };
const FIXED_BLUE: color.Ref = { type: "fixed", value: BLUE };
const NAMED_KEY = uuid.create();
const NAMED: color.Ref = { type: "named", key: NAMED_KEY };

const create = (configs: Array<[string, Config]>) => {
  const updates: Array<Array<[string, Config]>> = [];
  const selection = MultiEdit.selection<Config>({
    configs: new Map(configs),
    fields: FIELDS,
    onChange: (u) => updates.push(u.map(({ key, next }) => [key, next])),
  });
  return { selection, updates };
};

describe("selection", () => {
  const { selection, updates } = create([
    [
      "a",
      { variant: "gauge", fillColor: FIXED_RED, strokeColor: FIXED_RED, precision: 2 },
    ],
    ["b", { variant: "label", text: "hi" }],
    ["c", { variant: "gauge", precision: 4 }],
  ]);

  it("should report the fields some element declares", () => {
    expect(selection.has("precision")).toBe(true);
    expect(selection.has("text")).toBe(true);
  });

  it("should report the fields every element declares", () => {
    expect(selection.every("precision")).toBe(false);
    expect(selection.every("variant")).toBe(true);
  });

  it("should report no field that every element declares when none is selected", () => {
    expect(create([]).selection.every("variant")).toBe(false);
  });

  it("should read the first element that declares a field", () => {
    expect(selection.first("precision")).toBe(2);
    expect(selection.first("text")).toBe("hi");
  });

  it("should read the value of each element that declares a field", () => {
    expect(selection.values("precision")).toEqual([2, 4]);
    expect(selection.values("fillColor")).toEqual([FIXED_RED, undefined]);
  });

  it("should read the color and fallback of each element that declares a field", () => {
    expect(
      selection.colors("fillColor", (c) => (c.variant === "gauge" ? BLUE : RED)),
    ).toEqual([
      { value: FIXED_RED, fallback: BLUE },
      { value: undefined, fallback: BLUE },
    ]);
  });

  it("should store a reference in a field that holds references", () => {
    updates.length = 0;
    selection.setColor("fillColor", NAMED);
    expect(updates[0].map(([, c]) => c.variant === "gauge" && c.fillColor)).toEqual([
      NAMED,
      NAMED,
    ]);
  });

  it("should set a field only on elements that declare it", () => {
    updates.length = 0;
    selection.set("precision", 3);
    expect(updates).toEqual([
      [
        [
          "a",
          {
            variant: "gauge",
            fillColor: FIXED_RED,
            strokeColor: FIXED_RED,
            precision: 3,
          },
        ],
        ["c", { variant: "gauge", precision: 3 }],
      ],
    ]);
  });

  it("should remove a field set to undefined", () => {
    updates.length = 0;
    selection.set("fillColor", undefined);
    expect(updates[0][0]).toEqual([
      "a",
      { variant: "gauge", strokeColor: FIXED_RED, precision: 2 },
    ]);
  });

  it("should update a field from each element's own value", () => {
    updates.length = 0;
    selection.update("precision", (p) => (p ?? 0) + 1);
    expect(updates[0].map(([, c]) => c)).toEqual([
      { variant: "gauge", fillColor: FIXED_RED, strokeColor: FIXED_RED, precision: 3 },
      { variant: "gauge", precision: 5 },
    ]);
  });

  it("should set every referenced color", () => {
    updates.length = 0;
    selection.setColors(
      [
        { key: "a", path: "fillColor", value: FIXED_RED },
        { key: "a", path: "strokeColor", value: FIXED_RED },
      ],
      FIXED_BLUE,
    );
    expect(updates).toEqual([
      [
        [
          "a",
          {
            variant: "gauge",
            fillColor: FIXED_BLUE,
            strokeColor: FIXED_BLUE,
            precision: 2,
          },
        ],
      ],
    ]);
  });

  it("should write every color an element holds in one update", () => {
    const schema = z.object({
      variant: z.literal("state"),
      fillColor: color.refZ,
      options: z.array(z.object({ color: color.refZ })),
    });
    const config: z.infer<typeof schema> = {
      variant: "state",
      fillColor: FIXED_RED,
      options: [{ color: FIXED_RED }],
    };
    const updates: Array<Array<[string, z.infer<typeof schema>]>> = [];
    MultiEdit.selection({
      configs: new Map([["a", config]]),
      fields: MultiEdit.fieldsByVariant({ state: schema }),
      onChange: (u) => updates.push(u.map(({ key, next }) => [key, next])),
    }).setColors(
      [
        { key: "a", path: "fillColor", value: FIXED_RED },
        { key: "a", path: "options.0.color", value: FIXED_RED },
      ],
      FIXED_BLUE,
    );
    expect(updates).toEqual([
      [
        [
          "a",
          { variant: "state", fillColor: FIXED_BLUE, options: [{ color: FIXED_BLUE }] },
        ],
      ],
    ]);
    expect(config.options[0].color).toEqual(FIXED_RED);
  });

  it("should report the config that each update starts from", () => {
    const base: Config = { variant: "gauge", precision: 2 };
    const updates: Array<MultiEdit.Update<Config>> = [];
    MultiEdit.selection<Config>({
      configs: new Map([["a", base]]),
      fields: FIELDS,
      onChange: (u) => updates.push(...u),
    }).set("precision", 3);
    expect(updates).toEqual([
      { key: "a", base, next: { variant: "gauge", precision: 3 } },
    ]);
  });

  it("should not call onChange when no element declares the field", () => {
    const { selection: labels, updates: none } = create([
      ["b", { variant: "label", text: "hi" }],
    ]);
    labels.set("precision", 3);
    expect(none).toEqual([]);
  });

  it("should throw when a reference names an element outside the selection", () => {
    expect(() =>
      selection.setColors(
        [{ key: "z", path: "fillColor", value: FIXED_RED }],
        FIXED_BLUE,
      ),
    ).toThrow("[multiedit] - no config for z");
  });

  it("should throw when a variant has no schema", () => {
    const { selection: unknown } = create([
      ["x", { variant: "dial", precision: 1 } as unknown as Config],
    ]);
    expect(() => unknown.has("precision")).toThrow("[multiedit] - no schema for dial");
  });
});

describe("common", () => {
  it("should return the value that every entry holds", () => {
    expect(MultiEdit.common([{ a: 1 }, { a: 1 }])).toEqual({ a: 1 });
  });

  it("should return undefined when two entries differ", () => {
    expect(MultiEdit.common([1, 2])).toBeUndefined();
  });

  it("should return undefined for no entries", () => {
    expect(MultiEdit.common([])).toBeUndefined();
  });
});
