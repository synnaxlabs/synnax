// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Spec } from "@/feature/schematic/symbol/spec";

const STATE = Spec.createState().key;
const at = (value: number): Spec.At => ({ state: STATE, value });
const RED = color.construct("#ff0000");
const BLUE = color.construct("#0000ff");
const GREEN = color.construct("#00ff00");

const fixed = (c: color.Color): schematic.symbol.Paint => ({
  type: "color",
  value: { type: "fixed", value: c },
});

const equals = (...values: number[]): schematic.symbol.Condition => ({
  type: "equals",
  state: STATE,
  values,
});

const FAULT: schematic.symbol.State = {
  type: "enumeration",
  key: "fault",
  name: "Fault",
  match: { type: "exact" },
  default: 0,
};

const STATES = [Spec.createState(), FAULT];

const onFault = (...values: number[]): schematic.symbol.Condition => ({
  type: "equals",
  state: FAULT.key,
  values,
});

const createSpec = (
  overrides: Partial<schematic.symbol.Spec> = {},
): schematic.symbol.Spec => ({
  drawing: { type: "svg", markup: "<svg/>" },
  parts: [
    { key: "body", name: "Body", selectors: ["#body"] },
    { key: "seat", name: "Seat", selectors: ["#seat"] },
  ],
  handles: [],
  states: [Spec.createState()],
  commands: [],
  looks: [],
  interactions: [],
  scale: 1,
  strokeScaled: false,
  ...overrides,
});

describe("symbol editor spec", () => {
  describe("edited", () => {
    it("should not count a zoom or a pan of the preview", () => {
      const spec = createSpec();
      const moved = { ...spec, previewViewport: { zoom: 2, position: { x: 5, y: 9 } } };
      expect(Spec.edited(spec, moved)).toBe(false);
    });

    it("should count a change to the drawing", () => {
      const spec = createSpec();
      expect(Spec.edited(spec, Spec.removePart(spec, "body"))).toBe(true);
    });
  });

  describe("effective", () => {
    it("should return the field that wins for the part at the value", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(0, 1), fill: fixed(RED) },
        { key: "b", part: "body", fill: fixed(BLUE) },
      ];
      expect(Spec.effective({ looks, states: STATES }, "body", "fill", at(0))).toEqual(
        fixed(BLUE),
      );
    });

    it("should count a later look of the whole drawing for a part", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", fill: fixed(BLUE) },
        { key: "b", when: equals(0), fill: fixed(RED) },
      ];
      expect(Spec.effective({ looks, states: STATES }, "body", "fill", at(0))).toEqual(
        fixed(RED),
      );
      expect(Spec.effective({ looks, states: STATES }, "body", "fill", at(1))).toEqual(
        fixed(BLUE),
      );
    });

    it("should return the motion of a part over a later motion of the drawing", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", motion: { type: "spin", rate: 1 } },
        { key: "b", motion: { type: "flow", rate: 2 } },
      ];
      const spec = { looks, states: STATES };
      expect(Spec.effective(spec, "body", "motion", at(0))).toEqual(looks[0].motion);
      expect(Spec.effective(spec, "seat", "motion", at(0))).toEqual(looks[1].motion);
    });

    it("should return the blink of a part over a later blink of the drawing", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(0), blink: { period: 1e9 } },
        { key: "b", blink: { period: 2e9 } },
      ];
      const spec = { looks, states: STATES };
      expect(Spec.effective(spec, "body", "blink", at(0))).toEqual(looks[0].blink);
      expect(Spec.effective(spec, "body", "blink", at(1))).toEqual(looks[1].blink);
    });

    it("should not count the looks of a part for the whole drawing", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", fill: fixed(RED) },
      ];
      expect(
        Spec.effective({ looks, states: STATES }, undefined, "fill", at(0)),
      ).toBeUndefined();
    });

    it("should count a look on another state at the default of that state", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", fill: fixed(BLUE) },
        { key: "b", part: "body", when: onFault(1), fill: fixed(RED) },
      ];
      const spec = { looks, states: STATES };
      expect(Spec.effective(spec, "body", "fill", at(0))).toEqual(fixed(BLUE));
      const fault = { state: FAULT.key, value: 1 };
      expect(Spec.effective(spec, "body", "fill", fault)).toEqual(fixed(RED));
      const faulted = { looks, states: [Spec.createState(), { ...FAULT, default: 1 }] };
      expect(Spec.effective(faulted, "body", "fill", at(0))).toEqual(fixed(RED));
    });

    it("should not count a look on a state that the symbol lacks", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", fill: fixed(BLUE) },
        { key: "b", part: "body", when: onFault(0), fill: fixed(RED) },
      ];
      const spec = { looks, states: [Spec.createState()] };
      expect(Spec.effective(spec, "body", "fill", at(0))).toEqual(fixed(BLUE));
    });
  });

  describe("resolveState", () => {
    it("should keep a state that the symbol has", () => {
      expect(Spec.resolveState(STATES, FAULT.key)).toBe(FAULT.key);
    });

    it("should move to the first enumeration state", () => {
      expect(Spec.resolveState([FAULT], STATE)).toBe(FAULT.key);
    });

    it("should move to STATE when the symbol has no enumeration state", () => {
      const level: schematic.symbol.State = {
        type: "number",
        key: "level",
        name: "Level",
        bounds: { lower: 0, upper: 1 },
      };
      expect(Spec.resolveState([level], FAULT.key)).toBe(STATE);
    });
  });

  describe("setOwn", () => {
    it("should add a look after a later look of another state that covers it", () => {
      const fault = { state: FAULT.key, value: 0 };
      const spec = createSpec({
        states: STATES,
        looks: [
          { key: "own", part: "body", when: onFault(0), fill: fixed(RED) },
          { key: "base", part: "body", when: equals(0), fill: fixed(GREEN) },
        ],
      });
      const next = Spec.setOwn(spec, "body", "fill", fixed(BLUE), fault);
      expect(Spec.effective(next, "body", "fill", fault)).toEqual(fixed(BLUE));
    });

    it("should add a drawing look after its last hider, not after every look", () => {
      const spec = createSpec({
        looks: [
          { key: "a", part: "body", when: equals(0), fill: fixed(RED) },
          { key: "b", fill: fixed(BLUE) },
          { key: "c", part: "seat", when: equals(0), fill: fixed(RED) },
        ],
      });
      const next = Spec.setOwn(spec, undefined, "fill", fixed(GREEN), at(0));
      expect(next.looks.map((l) => l.key)).toEqual(["a", "b", expect.any(String), "c"]);
    });

    it("should change the motion of a part that a whole drawing motion follows", () => {
      const spec = createSpec({
        looks: [
          {
            key: "a",
            part: "body",
            when: equals(0),
            motion: { type: "spin", rate: 1 },
          },
          { key: "b", when: equals(0), motion: { type: "flow", rate: 1 } },
        ],
      });
      const flow: schematic.symbol.Motion = { type: "flow", rate: 2 };
      expect(Spec.setOwn(spec, "body", "motion", flow, at(0)).looks).toEqual([
        { ...spec.looks[0], motion: flow },
        spec.looks[1],
      ]);
    });

    it("should change the blink of a part that a whole drawing blink follows", () => {
      const spec = createSpec({
        looks: [
          { key: "a", part: "body", when: equals(0), blink: { period: 1e9 } },
          { key: "b", when: equals(0), blink: { period: 2e9 } },
        ],
      });
      const blink: schematic.symbol.Blink = { period: 3e9 };
      expect(Spec.setOwn(spec, "body", "blink", blink, at(0)).looks).toEqual([
        { ...spec.looks[0], blink },
        spec.looks[1],
      ]);
    });

    it("should clear a field at every value and keep it on single values", () => {
      const spec = createSpec({
        looks: [
          { key: "a", part: "body", fill: fixed(RED), stroke: fixed(BLUE) },
          { key: "b", part: "body", fill: fixed(RED) },
          { key: "c", part: "body", when: equals(1), fill: fixed(BLUE) },
        ],
      });
      expect(Spec.setOwn(spec, "body", "fill", undefined).looks).toEqual([
        { key: "a", part: "body", stroke: fixed(BLUE) },
        spec.looks[2],
      ]);
    });

    it("should set the field on the look of the part for the value alone", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(0), fill: fixed(BLUE) },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "stroke", fixed(RED), at(0)).looks,
      ).toEqual([{ ...looks[0], stroke: fixed(RED) }]);
    });

    it("should set a field that is not a paint", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(1), fill: fixed(BLUE) },
      ];
      const blink = { period: 1e9 };
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "blink", blink, at(1)).looks,
      ).toEqual([{ ...looks[0], blink }]);
    });

    it("should add a look when the part has none for the value", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(1), stroke: fixed(BLUE) },
      ];
      const { looks: next } = Spec.setOwn(
        createSpec({ looks }),
        "body",
        "stroke",
        fixed(RED),
        at(0),
      );
      expect(next).toEqual([
        looks[0],
        {
          key: expect.any(String),
          part: "body",
          when: equals(0),
          stroke: fixed(RED),
        },
      ]);
    });

    it("should split a look on several values when it sets the field at one", () => {
      const entry: schematic.symbol.Look = {
        key: "entry",
        part: "body",
        when: equals(0, 1),
        fill: fixed(BLUE),
        stroke: { type: "entry", state: STATE },
      };
      expect(
        Spec.setOwn(createSpec({ looks: [entry] }), "body", "stroke", fixed(RED), at(0))
          .looks,
      ).toEqual([
        { ...entry, when: equals(1) },
        { ...entry, key: expect.any(String), when: equals(0), stroke: fixed(RED) },
      ]);
    });

    it("should add a look at the end when a later look on every value wins", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(0), stroke: fixed(BLUE) },
        { key: "b", part: "body", stroke: fixed(BLUE) },
      ];
      const { looks: next } = Spec.setOwn(
        createSpec({ looks }),
        "body",
        "stroke",
        fixed(RED),
        at(0),
      );
      expect(next).toEqual([
        looks[1],
        { key: expect.any(String), part: "body", when: equals(0), stroke: fixed(RED) },
      ]);
    });

    it("should take an old motion of another kind off the owned look", () => {
      const spin = {
        key: "a",
        part: "body",
        when: equals(0),
        motion: { type: "spin" as const, rate: 1 },
      };
      const flow = {
        key: "b",
        part: "body",
        motion: { type: "flow" as const, rate: 1 },
      };
      const spec = createSpec({ looks: [{ ...spin, stroke: fixed(RED) }, flow] });
      const next = Spec.setOwn(spec, "body", "motion", flow.motion, at(0));
      expect(next.looks).toEqual([
        { key: "a", part: "body", when: equals(0), stroke: fixed(RED) },
        flow,
        { key: expect.any(String), part: "body", when: equals(0), motion: flow.motion },
      ]);
    });

    it("should take an old motion off an earlier owned look", () => {
      const spin = {
        key: "a",
        part: "body",
        when: equals(0),
        motion: { type: "spin" as const, rate: 1 },
      };
      const stroke = { key: "b", part: "body", stroke: fixed(BLUE) };
      const first = Spec.setOwn(
        createSpec({ looks: [spin, stroke] }),
        "body",
        "stroke",
        fixed(RED),
        at(0),
      );
      const flow = { type: "flow" as const, rate: 1 };
      expect(Spec.setOwn(first, "body", "motion", flow, at(0)).looks).toEqual([
        stroke,
        {
          key: expect.any(String),
          part: "body",
          when: equals(0),
          stroke: fixed(RED),
          motion: flow,
        },
      ]);
    });

    it("should set the field on the look of the part for every value", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", fill: fixed(BLUE) },
        { key: "b", part: "body", when: equals(0), stroke: fixed(BLUE) },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "stroke", fixed(RED)).looks,
      ).toEqual([{ ...looks[0], stroke: fixed(RED) }, looks[1]]);
    });

    it("should add a look on every value before the looks on one value", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(0), hidden: false },
      ];
      expect(Spec.setOwn(createSpec({ looks }), "body", "hidden", true).looks).toEqual([
        { key: expect.any(String), part: "body", hidden: true },
        looks[0],
      ]);
    });

    it("should add a look of the whole drawing before the looks of the parts", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", fill: fixed(BLUE) },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), undefined, "fill", fixed(RED)).looks,
      ).toEqual([
        { key: expect.any(String), part: undefined, fill: fixed(RED) },
        looks[0],
      ]);
    });

    it("should add a look of a part after the drawing looks on one value", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", when: equals(0), fill: fixed(BLUE) },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "fill", fixed(RED)).looks,
      ).toEqual([
        looks[0],
        { key: expect.any(String), part: "body", fill: fixed(RED) },
      ]);
    });

    it("should add a look at the end when a later drawing look wins", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", fill: fixed(BLUE) },
        { key: "b", fill: fixed(BLUE) },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "fill", fixed(RED)).looks,
      ).toEqual([
        looks[1],
        { key: expect.any(String), part: "body", fill: fixed(RED) },
      ]);
    });

    it("should clear the field and drop a look that then sets nothing", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "a", part: "body", when: equals(0), stroke: fixed(RED) },
        { key: "b", part: "seat", when: equals(0), stroke: fixed(RED) },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "stroke", undefined, at(0)).looks,
      ).toEqual([looks[1]]);
    });

    it("should keep the other fields of a look when it clears one", () => {
      const looks: schematic.symbol.Look[] = [
        {
          key: "a",
          part: "body",
          when: equals(0),
          stroke: fixed(RED),
          fill: fixed(BLUE),
        },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "stroke", undefined, at(0)).looks,
      ).toEqual([{ ...looks[0], stroke: undefined }]);
    });

    it("should narrow a look on several values when it clears one of them", () => {
      const entry: schematic.symbol.Look = {
        key: "entry-body-fill",
        part: "body",
        when: equals(0, 1),
        fill: { type: "entry", state: STATE },
      };
      expect(
        Spec.setOwn(createSpec({ looks: [entry] }), "body", "fill", undefined, at(1))
          .looks,
      ).toEqual([{ ...entry, when: equals(0) }]);
    });

    it("should clear the field on every look of the part at the value", () => {
      const looks: schematic.symbol.Look[] = [
        {
          key: "entry-body-fill",
          part: "body",
          when: equals(0, 1),
          fill: { type: "entry", state: STATE },
        },
        { key: "a", part: "body", when: equals(1), fill: fixed(RED) },
      ];
      expect(
        Spec.setOwn(createSpec({ looks }), "body", "fill", undefined, at(1)).looks,
      ).toEqual([{ ...looks[0], when: equals(0) }]);
    });

    it("should keep the other fields at the value when it splits a look", () => {
      const look: schematic.symbol.Look = {
        key: "a",
        part: "body",
        when: equals(0, 1),
        stroke: fixed(RED),
        fill: fixed(BLUE),
      };
      expect(
        Spec.setOwn(createSpec({ looks: [look] }), "body", "stroke", undefined, at(1))
          .looks,
      ).toEqual([
        { ...look, when: equals(0) },
        {
          key: expect.any(String),
          part: "body",
          when: equals(1),
          stroke: undefined,
          fill: fixed(BLUE),
        },
      ]);
    });
  });

  describe("setOwn on a spec with no state", () => {
    it("should add the state with a look on a value", () => {
      const next = Spec.setOwn(
        createSpec({ states: [] }),
        "body",
        "stroke",
        fixed(RED),
        at(0),
      );
      expect(next.states).toEqual([Spec.createState()]);
      expect(next.looks).toEqual([
        expect.objectContaining({ part: "body", when: equals(0), stroke: fixed(RED) }),
      ]);
    });

    it("should keep the other states", () => {
      const other: schematic.symbol.State = { ...Spec.createState(), key: "other" };
      const next = Spec.setOwn(
        createSpec({ states: [other] }),
        "body",
        "fill",
        fixed(RED),
        at(0),
      );
      expect(next.states).toEqual([other, Spec.createState()]);
    });

    it("should not add the state for a look on every value", () => {
      const next = Spec.setOwn(createSpec({ states: [] }), "body", "fill", fixed(RED));
      expect(next.states).toEqual([]);
    });

    it("should keep the spec when it clears a field that no look sets", () => {
      const spec = createSpec({ states: [] });
      expect(Spec.setOwn(spec, "body", "stroke", undefined, at(0))).toBe(spec);
    });
  });

  describe("levelIssues", () => {
    const LEVEL: schematic.symbol.Motion = {
      type: "level",
      state: "fill",
      side: "bottom",
    };
    const createDrawing = (shape: string): schematic.symbol.Spec["drawing"] => ({
      type: "svg",
      markup: `<svg xmlns="http://www.w3.org/2000/svg">${shape}<rect id="seat"/></svg>`,
    });

    it("should return a part with a level motion and a shape with a clip-path", () => {
      const spec = createSpec({
        drawing: createDrawing('<rect id="body" clip-path="url(#c)"/>'),
        looks: [{ key: "a", part: "body", motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec)).toEqual(new Map([["body", "clip"]]));
    });

    it("should skip a level motion on a look of no value", () => {
      const spec = createSpec({
        drawing: createDrawing('<rect id="body" clip-path="url(#c)"/>'),
        looks: [{ key: "a", part: "body", when: equals(), motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec)).toEqual(new Map());
    });

    it("should count a level motion on a value of another state", () => {
      const spec = createSpec({
        drawing: createDrawing('<rect id="body" clip-path="url(#c)"/>'),
        looks: [
          {
            key: "a",
            part: "body",
            when: { type: "equals", state: "other", values: [0] },
            motion: LEVEL,
          },
        ],
      });
      expect(Spec.levelIssues(spec)).toEqual(new Map([["body", "clip"]]));
    });

    it("should count a clip-path in the style of a shape", () => {
      const spec = createSpec({
        drawing: createDrawing(
          '<rect id="body" style="fill: red; clip-path: inset(0)"/>',
        ),
        looks: [{ key: "a", part: "body", motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec)).toEqual(new Map([["body", "clip"]]));
    });

    it("should not count a clip-path of none", () => {
      const spec = createSpec({
        drawing: createDrawing(
          '<rect id="body" clip-path="none" style="clip-path: none; fill: red"/>',
        ),
        looks: [{ key: "a", part: "body", motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec)).toEqual(new Map());
    });

    it("should return a part with a level motion and more than one shape", () => {
      const spec = createSpec({
        drawing: createDrawing('<rect id="body"/>'),
        parts: [{ key: "body", name: "Body", selectors: ["#body", "#seat"] }],
        looks: [{ key: "a", part: "body", motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec)).toEqual(new Map([["body", "shapes"]]));
    });

    it("should count a shape that two selectors match once", () => {
      const spec = createSpec({
        drawing: createDrawing('<rect id="body" class="tank"/>'),
        parts: [{ key: "body", name: "Body", selectors: ["#body", ".tank"] }],
        looks: [{ key: "a", part: "body", motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec).size).toBe(0);
    });

    it("should count a group of shapes as one shape", () => {
      const spec = createSpec({
        drawing: createDrawing('<g id="body"><rect/><rect/></g>'),
        looks: [{ key: "a", part: "body", motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec).size).toBe(0);
    });

    it("should count only the outermost shapes of a part", () => {
      const spec = createSpec({
        drawing: createDrawing(
          '<g id="body"><rect id="inner" clip-path="url(#c)"/><rect/></g>',
        ),
        parts: [{ key: "body", name: "Body", selectors: ["#body", "#inner"] }],
        looks: [{ key: "a", part: "body", motion: LEVEL }],
      });
      expect(Spec.levelIssues(spec).size).toBe(0);
    });

    it("should return no part when the clipped part has no level motion", () => {
      const spec = createSpec({
        drawing: createDrawing('<rect id="body" clip-path="url(#c)"/>'),
        looks: [
          { key: "a", part: "body", motion: { type: "spin", rate: 1 } },
          { key: "b", part: "seat", motion: LEVEL },
        ],
      });
      expect(Spec.levelIssues(spec).size).toBe(0);
    });
  });

  describe("nextPartName", () => {
    it("should take the lowest number that no part has", () => {
      const parts = [
        { key: "a", name: "Part 2", selectors: [] },
        { key: "b", name: "Part 3", selectors: [] },
      ];
      expect(Spec.nextPartName(parts)).toBe("Part 1");
      expect(
        Spec.nextPartName([...parts, { key: "c", name: "Part 1", selectors: [] }]),
      ).toBe("Part 4");
    });
  });

  describe("removePart", () => {
    it("should remove the part and the looks and clicks on it", () => {
      const spec = createSpec({
        looks: [
          { key: "a", part: "body", stroke: fixed(RED) },
          { key: "b", part: "seat", stroke: fixed(RED) },
        ],
        interactions: [
          { type: "fire", key: "c", part: "body", command: "go" },
          { type: "fire", key: "d", command: "go" },
        ],
      });
      const next = Spec.removePart(spec, "body");
      expect(next.parts.map((p) => p.key)).toEqual(["seat"]);
      expect(next.looks.map((l) => l.key)).toEqual(["b"]);
      expect(next.interactions.map((i) => i.key)).toEqual(["d"]);
    });
  });

  describe("addState", () => {
    it("should add an enumeration state named State 2", () => {
      const [spec, key] = Spec.addState(createSpec());
      expect(spec.states[1]).toEqual({ ...Spec.createState(), key, name: "State 2" });
    });

    it("should give a new state a key other than that of a removed state", () => {
      const [added, removedKey] = Spec.addState(createSpec());
      const [removed] = Spec.removeState(added, removedKey);
      const [, key] = Spec.addState(removed);
      expect(key).not.toBe(removedKey);
    });

    it("should skip a name that a state has", () => {
      const spec = createSpec({
        states: [Spec.createState(), { ...FAULT, name: "State 2" }],
      });
      expect(Spec.addState(spec)[0].states[2]).toMatchObject({ name: "State 3" });
    });
  });

  describe("addCommand", () => {
    it("should add a command named Command 1 that sends 0", () => {
      const [spec, key] = Spec.addCommand(createSpec());
      expect(spec.commands).toEqual([
        { key, name: "Command 1", value: { type: "fixed", value: 0 } },
      ]);
    });

    it("should give a new command a key other than that of a removed command", () => {
      const [added, removedKey] = Spec.addCommand(createSpec());
      const [removed] = Spec.removeCommand(added, removedKey);
      const [, key] = Spec.addCommand(removed);
      expect(key).not.toBe(removedKey);
    });
  });

  describe("removeCommand", () => {
    it("should remove the command and the clicks that send it", () => {
      const send = (key: string): schematic.symbol.Command => ({
        key,
        name: key,
        value: { type: "fixed", value: 1 },
      });
      const kept: schematic.symbol.Interaction = {
        type: "fire",
        key: "c",
        part: "seat",
        command: "b",
      };
      const spec = createSpec({
        commands: [send("a"), send("b")],
        interactions: [
          { type: "fire", key: "x", part: "body", command: "a" },
          { type: "next", key: "y", commands: ["a", "b"] },
          kept,
        ],
      });
      const [next, removed] = Spec.removeCommand(spec, "a");
      expect(next.commands).toEqual([send("b")]);
      expect(next.interactions).toEqual([kept]);
      expect(removed).toEqual({ looks: [], commands: [], interactions: ["x", "y"] });
    });
  });

  describe("clicks", () => {
    const send = (
      key: string,
      value: number,
      state?: string,
    ): schematic.symbol.Command => ({
      key,
      name: key,
      state,
      value: { type: "fixed", value },
    });

    it("should pair a command with others on its state that send other values", () => {
      const spec = createSpec({
        commands: [
          send("off", 0, STATE),
          send("on", 1, STATE),
          send("again", 0, STATE),
          send("trip", 1, FAULT.key),
          { key: "ask", name: "Ask", state: STATE, value: { type: "ask" } },
        ],
      });
      expect(Spec.nextPartners(spec, "off").map((c) => c.key)).toEqual(["on"]);
    });

    it("should pair commands whose values differ after a within match", () => {
      const active: schematic.symbol.State = {
        type: "enumeration",
        key: STATE,
        name: "Active",
        match: { type: "within", bounds: { lower: 0.9, upper: 1.1 } },
        default: 0,
      };
      const spec = createSpec({
        states: [active],
        commands: [
          send("off", 0, STATE),
          send("on", 1, STATE),
          send("near", 1.05, STATE),
          send("half", 0.5, STATE),
        ],
      });
      expect(Spec.nextPartners(spec, "off").map((c) => c.key)).toEqual(["on", "near"]);
      expect(Spec.nextPartners(spec, "on").map((c) => c.key)).toEqual(["off", "half"]);
    });
  });

  describe("removeState", () => {
    const onEntry: schematic.symbol.Paint = { type: "entry", state: FAULT.key };

    it("should remove the looks on the state and each paint that reads it", () => {
      const kept: schematic.symbol.Look = {
        key: "d",
        part: "seat",
        when: equals(1),
        fill: fixed(GREEN),
      };
      const spec = createSpec({
        states: [Spec.createState(), FAULT],
        looks: [
          { key: "a", part: "body", when: onFault(1), fill: fixed(RED) },
          { key: "b", part: "body", fill: onEntry, stroke: fixed(BLUE) },
          { key: "c", part: "seat", fill: onEntry },
          kept,
        ],
      });
      const [next, removed] = Spec.removeState(spec, FAULT.key);
      expect(next.states).toEqual([Spec.createState()]);
      expect(next.looks).toEqual([
        { key: "b", part: "body", stroke: fixed(BLUE) },
        kept,
      ]);
      expect(removed.looks).toEqual(["a", "b", "c"]);
    });

    it("should remove a motion that reads the state", () => {
      const level: schematic.symbol.State = {
        type: "number",
        key: "level",
        name: "Level",
        bounds: { lower: 0, upper: 100 },
      };
      const spec = createSpec({
        states: [Spec.createState(), level],
        looks: [
          {
            key: "a",
            part: "body",
            motion: { type: "level", state: "level", side: "bottom" },
          },
        ],
      });
      const [next, removed] = Spec.removeState(spec, "level");
      expect(next.looks).toEqual([]);
      expect(removed.looks).toEqual(["a"]);
    });

    it("should remove the commands on the state and their clicks", () => {
      const reset: schematic.symbol.Command = {
        key: "reset",
        name: "Reset",
        value: { type: "fixed", value: 0 },
      };
      const resets: schematic.symbol.Interaction = {
        type: "fire",
        key: "c",
        part: "seat",
        command: "reset",
      };
      const spec = createSpec({
        states: [Spec.createState(), FAULT],
        commands: [
          {
            key: "trip",
            name: "Trip",
            state: FAULT.key,
            value: { type: "fixed", value: 1 },
          },
          reset,
        ],
        interactions: [
          { type: "fire", key: "a", part: "body", command: "trip" },
          { type: "next", key: "b", commands: ["reset", "trip"] },
          resets,
        ],
      });
      const [next, removed] = Spec.removeState(spec, FAULT.key);
      expect(next.commands).toEqual([reset]);
      expect(next.interactions).toEqual([resets]);
      expect(removed).toEqual({
        looks: [],
        commands: ["trip"],
        interactions: ["a", "b"],
      });
    });
  });

  describe("owner", () => {
    const spec = createSpec({
      drawing: {
        type: "svg",
        markup:
          '<svg xmlns="http://www.w3.org/2000/svg">' +
          '<g id="g"><rect id="body"/><rect id="c"/></g><rect id="d"/></svg>',
      },
      parts: [
        { key: "group", name: "Group", selectors: ["#g"] },
        { key: "body", name: "Body", selectors: ["#body"] },
      ],
    });

    it("should return the part that holds the shape itself", () => {
      expect(Spec.owner(spec, "#body")?.key).toBe("body");
    });

    it("should return the part that holds the group around the shape", () => {
      expect(Spec.owner(spec, "#c")?.key).toBe("group");
    });

    it("should return the part that holds a span of a text", () => {
      const text = createSpec({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg">' +
            '<text id="t"><tspan id="s">Tank</tspan></text></svg>',
        },
        parts: [{ key: "label", name: "Label", selectors: ["#s"] }],
      });
      expect(Spec.owner(text, "#t")?.key).toBe("label");
    });

    it("should return undefined for a shape that no part holds", () => {
      expect(Spec.owner(spec, "#d")).toBeUndefined();
    });

    it("should not return the part of a shape inside a group", () => {
      expect(Spec.owner({ ...spec, parts: [spec.parts[1]] }, "#g")).toBeUndefined();
    });
  });

  describe("parentGroup", () => {
    const spec = createSpec({
      drawing: {
        type: "svg",
        markup:
          '<svg xmlns="http://www.w3.org/2000/svg"><g id="o">' +
          '<g id="g"><rect id="c"/><rect id="d"/></g><g id="h"><rect id="e"/></g>' +
          '</g><rect id="f"/></svg>',
      },
    });

    it.each([
      { name: "the group around a shape", selectors: ["#c"], group: "g" },
      { name: "the group around every shape", selectors: ["#c", "#d"], group: "g" },
      {
        name: "the nearest group around shapes at two depths",
        selectors: ["#c", "#e"],
        group: "o",
      },
      { name: "the group around a group", selectors: ["#g"], group: "o" },
      { name: "no group for a shape in no group", selectors: ["#f"], group: undefined },
      {
        name: "no group for shapes that no group holds",
        selectors: ["#c", "#f"],
        group: undefined,
      },
      {
        name: "no group for a selector of no shape",
        selectors: ["#x"],
        group: undefined,
      },
    ])("should return $name", ({ selectors, group }) => {
      expect(Spec.parentGroup(spec, selectors)?.id).toBe(group);
    });
  });

  describe("holdings", () => {
    const spec = createSpec({
      drawing: {
        type: "svg",
        markup:
          '<svg xmlns="http://www.w3.org/2000/svg">' +
          '<g id="g"><rect id="c"/></g><rect id="d"/><rect id="e"/></svg>',
      },
      parts: [
        { key: "group", name: "Group", selectors: ["#g"] },
        { key: "d", name: "D", selectors: ["#d"] },
      ],
    });

    it("should return how a part holds each shape", () => {
      const found = Spec.holdings(spec, ["#c", "#d", "#e"]);
      expect(found.map((h) => h?.part.key)).toEqual(["group", "d", undefined]);
      expect(found.map((h) => h?.selector)).toEqual(["#g", "#d", undefined]);
    });
  });

  // labeled has a text with a span, and Body holds both.
  const labeled = createSpec({
    drawing: {
      type: "svg",
      markup:
        '<svg xmlns="http://www.w3.org/2000/svg">' +
        '<text id="t"><tspan id="s">Tank</tspan></text><rect id="seat"/></svg>',
    },
    parts: [
      { key: "body", name: "Body", selectors: ["#s", "#t"] },
      { key: "seat", name: "Seat", selectors: ["#seat"] },
    ],
  });

  // grouped holds a group around the shapes of Body and Seat.
  const grouped = createSpec({
    drawing: {
      type: "svg",
      markup:
        '<svg xmlns="http://www.w3.org/2000/svg">' +
        '<g id="g"><rect id="body"/><rect id="seat"/></g></svg>',
    },
  });

  // heldGroup is grouped with Body holding the group.
  const heldGroup = createSpec({
    drawing: grouped.drawing,
    parts: [
      { key: "body", name: "Body", selectors: ["#g"] },
      { key: "seat", name: "Seat", selectors: [] },
    ],
  });

  // nested holds a group inside a group, and Body holds the outer group.
  const nested = createSpec({
    drawing: {
      type: "svg",
      markup:
        '<svg xmlns="http://www.w3.org/2000/svg"><g id="o">' +
        '<g id="g"><rect id="a"/><rect id="b"/></g><rect id="c"/></g>' +
        '<rect id="seat"/></svg>',
    },
    parts: [
      { key: "body", name: "Body", selectors: ["#o"] },
      { key: "seat", name: "Seat", selectors: ["#seat"] },
    ],
  });

  describe("moveInto", () => {
    const drawing = {
      type: "svg" as const,
      markup:
        '<svg xmlns="http://www.w3.org/2000/svg">' +
        '<rect id="body"/><rect id="seat"/><rect id="stem"/></svg>',
    };

    it("should move shapes into the part from their parts", () => {
      const spec = createSpec({ drawing });
      const next = Spec.moveInto(spec, "body", {
        parts: [],
        shapes: ["#seat", "#stem"],
      });
      expect(next.parts).toEqual([
        { key: "body", name: "Body", selectors: ["#body", "#seat", "#stem"] },
        { key: "seat", name: "Seat", selectors: [] },
      ]);
    });

    it("should merge parts into the part and drop their looks", () => {
      const spec = createSpec({
        drawing,
        looks: [
          { key: "kept", part: "body", hidden: true },
          { key: "dropped", part: "seat", hidden: true },
        ],
      });
      const next = Spec.moveInto(spec, "body", { parts: ["seat"], shapes: [] });
      expect(next.parts).toEqual([
        { key: "body", name: "Body", selectors: ["#body", "#seat"] },
      ]);
      expect(next.looks.map((l) => l.key)).toEqual(["kept"]);
    });

    it("should drop the clicks of a merged part", () => {
      const spec = createSpec({
        drawing,
        commands: [],
        interactions: [
          { type: "fire", key: "kept", part: "body", command: "go" },
          { type: "fire", key: "dropped", part: "seat", command: "go" },
        ],
      });
      const next = Spec.moveInto(spec, "body", { parts: ["seat"], shapes: [] });
      expect(next.interactions.map((i) => i.key)).toEqual(["kept"]);
    });

    it("should merge parts and move shapes in one edit", () => {
      const spec = createSpec({
        drawing,
        parts: [
          { key: "body", name: "Body", selectors: ["#body"] },
          { key: "seat", name: "Seat", selectors: ["#seat"] },
          { key: "stem", name: "Stem", selectors: ["#stem"] },
        ],
      });
      const next = Spec.moveInto(spec, "seat", {
        parts: ["body"],
        shapes: ["#stem"],
      });
      expect(next.parts).toEqual([
        { key: "seat", name: "Seat", selectors: ["#seat", "#body", "#stem"] },
        { key: "stem", name: "Stem", selectors: [] },
      ]);
    });

    it("should move the spans of a text with the text", () => {
      const next = Spec.moveInto(labeled, "seat", { parts: [], shapes: ["#t"] });
      expect(next.parts).toEqual([
        { key: "body", name: "Body", selectors: [] },
        { key: "seat", name: "Seat", selectors: ["#seat", "#t"] },
      ]);
    });

    it("should put a group in place of the shapes of every part inside it", () => {
      const next = Spec.moveInto(grouped, "body", { parts: [], shapes: ["#g"] });
      expect(next.parts).toEqual([
        { key: "body", name: "Body", selectors: ["#g"] },
        { key: "seat", name: "Seat", selectors: [] },
      ]);
    });

    it("should take a shape out of a group that another part holds", () => {
      const next = Spec.moveInto(heldGroup, "seat", { parts: [], shapes: ["#seat"] });
      expect(next.parts).toEqual([
        { key: "body", name: "Body", selectors: ["#body"] },
        { key: "seat", name: "Seat", selectors: ["#seat"] },
      ]);
    });

    it("should take a shape out of two groups that another part holds", () => {
      const next = Spec.moveInto(nested, "seat", { parts: [], shapes: ["#a"] });
      expect(next.parts).toEqual([
        { key: "body", name: "Body", selectors: ["#b", "#c"] },
        { key: "seat", name: "Seat", selectors: ["#seat", "#a"] },
      ]);
    });

    it("should give a new part a shape in a group of another part", () => {
      const lamp = { key: "lamp", name: "Lamp", selectors: [] };
      const spec = { ...nested, parts: [...nested.parts, lamp] };
      const next = Spec.moveInto(spec, "lamp", { parts: [], shapes: ["#b"] });
      expect(next.parts).toEqual([
        { key: "body", name: "Body", selectors: ["#a", "#c"] },
        { key: "seat", name: "Seat", selectors: ["#seat"] },
        { ...lamp, selectors: ["#b"] },
      ]);
    });
  });

  describe("release", () => {
    it("should take shapes out of their parts", () => {
      const spec = createSpec({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg">' +
            '<rect id="body"/><rect id="seat"/></svg>',
        },
      });
      expect(Spec.release(spec, ["#seat"]).parts).toEqual([
        { key: "body", name: "Body", selectors: ["#body"] },
        { key: "seat", name: "Seat", selectors: [] },
      ]);
    });

    it("should take the spans of a text out with the text", () => {
      expect(Spec.release(labeled, ["#t"]).parts[0].selectors).toEqual([]);
    });

    it("should take a text out of a part that holds only its span", () => {
      const parts = [{ key: "body", name: "Body", selectors: ["#s"] }];
      expect(Spec.release({ ...labeled, parts }, ["#t"]).parts).toEqual([
        { key: "body", name: "Body", selectors: [] },
      ]);
    });

    it("should keep the other shapes of a group in its part", () => {
      expect(Spec.release(heldGroup, ["#seat"]).parts).toEqual([
        { key: "body", name: "Body", selectors: ["#body"] },
        { key: "seat", name: "Seat", selectors: [] },
      ]);
    });

    it("should keep the other shapes of two groups in their part", () => {
      expect(Spec.release(nested, ["#a"]).parts).toEqual([
        { key: "body", name: "Body", selectors: ["#b", "#c"] },
        { key: "seat", name: "Seat", selectors: ["#seat"] },
      ]);
    });

    it("should keep only the drawn shapes of a child that is no shape or group", () => {
      const spec = createSpec({
        drawing: {
          type: "svg",
          markup:
            '<svg xmlns="http://www.w3.org/2000/svg"><g id="o">' +
            '<title id="name">Tank</title><defs id="d"><rect id="clip"/></defs>' +
            '<a id="link"><rect id="a"/><rect id="b"/></a><rect id="c"/></g></svg>',
        },
        parts: [{ key: "body", name: "Body", selectors: ["#o"] }],
      });
      expect(Spec.release(spec, ["#c"]).parts).toEqual([
        { key: "body", name: "Body", selectors: ["#a", "#b"] },
      ]);
    });
  });

  describe("pasteLooks", () => {
    it("should replace the looks of each part with copies", () => {
      const spec = createSpec({
        looks: [
          { key: "body", part: "body", hidden: true },
          { key: "seat", part: "seat", hidden: false },
          { key: "whole", hidden: true },
        ],
      });
      const next = Spec.pasteLooks(spec, [spec.looks[0]], ["seat"]);
      const pasted = next.looks.filter((l) => l.part === "seat");
      expect(pasted.map((l) => l.hidden)).toEqual([true]);
      expect(pasted[0].key).not.toBe("body");
      expect(next.looks.filter((l) => l.part !== "seat").map((l) => l.key)).toEqual([
        "body",
        "whole",
      ]);
    });

    it("should drop the uses of a state that the spec lacks", () => {
      const looks: schematic.symbol.Look[] = [
        { key: "on", part: "body", when: onFault(1), hidden: true },
        {
          key: "reads",
          part: "body",
          fill: { type: "entry", state: FAULT.key },
          stroke: fixed(BLUE),
        },
        { key: "kept", part: "body", when: equals(1), fill: fixed(RED) },
      ];
      expect(Spec.pasteLooks(createSpec(), looks, ["seat"]).looks).toEqual([
        { key: expect.any(String), part: "seat", stroke: fixed(BLUE) },
        { key: expect.any(String), part: "seat", when: equals(1), fill: fixed(RED) },
      ]);
    });
  });
});
