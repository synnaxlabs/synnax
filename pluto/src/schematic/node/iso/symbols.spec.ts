// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { location } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Iso } from "@/schematic/node/iso";

type Handles = Record<string, location.Outer>;

const specOf = (name: string) => {
  const definition = Iso.DEFINITIONS[name];
  if (definition == null) throw new Error(`${name} is not an ISO symbol`);
  return definition.spec;
};

const sides = (name: string): Handles =>
  Object.fromEntries(specOf(name).handles.map((h) => [h.key, h.orientation]));

const parse = (markup: string): Document =>
  new DOMParser().parseFromString(markup, "image/svg+xml");

/**
 * SHIPPED are the ISO symbols that a stable release shipped before the set, with the
 * handles that stored lines attach to.
 */
const SHIPPED: Record<string, Handles> = {
  iso_check_valve: { "1": "left", "2": "right" },
  iso_cap: { "1": "left" },
  iso_filter: { "1": "left", "2": "right" },
  iso_burst_disc: { "1": "left" },
};

const VESSELS = ["iso_tank", "iso_cylinder", "iso_horizontal_cylinder"];

describe("Iso", () => {
  const grouped = Iso.GROUPS.flatMap((g) => g.symbols);

  it("should hold the 79 symbols of the board, each in one group", () => {
    expect(grouped).toHaveLength(79);
    expect(new Set(grouped).size).toBe(79);
    expect([...grouped].sort()).toEqual(Object.keys(Iso.DEFINITIONS).sort());
  });

  it("should name every symbol of the set with the iso_ prefix", () => {
    expect(grouped.filter((name) => !name.startsWith("iso_"))).toEqual([]);
  });

  it("should list its groups in the order of their twins in the full set", () => {
    expect(Iso.GROUPS.map((g) => g.name)).toEqual([
      "Vessels",
      "Valves",
      "Pumps and compressors",
      "Fittings",
      "Flowmeters",
      "Safety",
      "Heat exchangers",
      "Mixers and agitators",
    ]);
    const full = Node.SET_GROUPS.full.map((g) => g.key);
    const twins = Iso.GROUPS.map((g) => full.indexOf(g.key.slice(Iso.PREFIX.length)));
    expect(twins).toEqual([...twins].sort((a, b) => a - b));
  });

  it("should name and draw each group as its twin in the full set", () => {
    for (const { key, name, Icon } of Iso.GROUPS) {
      const twin = Node.SET_GROUPS.full.find(
        (g) => g.key === key.slice(Iso.PREFIX.length),
      );
      expect({ key, name, Icon }).toEqual({ key, name: twin?.name, Icon: twin?.Icon });
    }
  });

  it("should key each group as its twin in the full set, after the prefix", () => {
    const full = new Set(Node.SET_GROUPS.full.map((g) => g.key));
    for (const { key } of Iso.GROUPS)
      expect({ key, twin: full.has(key.slice(Iso.PREFIX.length)) }).toEqual({
        key,
        twin: true,
      });
  });

  it.each(Object.entries(SHIPPED))(
    "should keep the stored name and the handles of %s",
    (name, handles) => {
      expect(sides(name)).toEqual(handles);
      expect(Node.BUILTINS.get(name)).toBe(specOf(name));
    },
  );

  it.each([
    ["iso_check_valve", "Check", "Check valve"],
    ["iso_cap", "Cap", "Cap"],
    ["iso_filter", "Filter", "Filter"],
    ["iso_burst_disc", "Burst disc", "Burst disc"],
  ])("should name %s without ISO", (name, toolbar, label) => {
    expect(Node.builtinName(name)).toBe(toolbar);
    expect(Node.builtinLabel(name)).toBe(label);
  });

  it("should never call a symbol ISO or standard", () => {
    const words = Object.values(Iso.DEFINITIONS).flatMap(({ name, label = name }) => [
      name,
      label,
    ]);
    expect(words.filter((w) => /\b(ISO|standard)\b/i.test(w))).toEqual([]);
  });

  it("should leave the full set's groups free of ISO symbols", () => {
    const full = Node.SET_GROUPS.full.flatMap((g) => g.symbols);
    expect(full.filter((name) => name.startsWith("iso_"))).toEqual([]);
  });

  describe("spring loaded relief valve", () => {
    it("should put both ports on the axis of its body", () => {
      // The body's two cones meet at y 55 of the drawing's 76 units.
      const [inlet, outlet] = specOf("iso_spring_loaded_relief_valve").handles;
      expect(inlet.position.y).toBeCloseTo(55 / 76, 5);
      expect(outlet.position.y).toBe(inlet.position.y);
    });
  });

  describe("look", () => {
    const STATEFUL = Object.entries(Iso.DEFINITIONS)
      .filter(([, { spec }]) => spec.states.some((s) => s.key === "active"))
      .map(([name]) => name);
    const shapes = (name: string, selector: string): Element[] => [
      ...parse(specOf(name).drawing.markup).querySelectorAll(selector),
    ];

    it("should fill the body of a symbol with no state with the ground", () => {
      const body = shapes("iso_flowmeter_general", ".pluto-iso__body");
      expect(body.length).toBeGreaterThan(0);
      for (const el of body)
        expect(el.getAttribute("fill")).toBe("var(--pluto-gray-l0)");
    });

    it.each(STATEFUL)(
      "should tint the body of %s at 40% over a copy that holds the ground",
      (name) => {
        const body = shapes(name, ".pluto-iso__body");
        expect(body.length).toBeGreaterThan(0);
        for (const el of body) {
          expect(el.getAttribute("fill")).toBe("none");
          expect(el.getAttribute("fill-opacity")).toBe("0.4");
          const ground = el.previousElementSibling;
          expect(ground?.tagName).toBe(el.tagName);
          expect(ground?.getAttribute("d")).toBe(el.getAttribute("d"));
          expect(ground?.getAttribute("fill")).toBe("var(--pluto-gray-l0)");
          expect(ground?.getAttribute("stroke")).toBe("none");
          expect(ground?.hasAttribute("class")).toBe(false);
        }
      },
    );

    it.each(STATEFUL)("should fill %s in ink, then in the symbol color", (name) => {
      const fills = specOf(name).looks.filter((l) => l.when != null);
      expect(fills.length).toBeGreaterThan(0);
      expect(fills.map((l) => l.fill)).toEqual(
        fills.map((_, i) =>
          i % 2 === 0 ? { type: "theme", role: "key" } : { type: "node" },
        ),
      );
    });

    it.each(Object.keys(Iso.DEFINITIONS))(
      "should fill only the parts of %s that bound an area",
      (name) => {
        for (const el of shapes(name, '[fill="var(--pluto-gray-l0)"]')) {
          expect(el.tagName).not.toBe("polyline");
          if (el.tagName !== "path") continue;
          const subpaths = (el.getAttribute("d") ?? "")
            .split(/(?=[Mm])/)
            .map((sub) => sub.trim())
            .filter((sub) => sub !== "");
          for (const sub of subpaths) {
            const n = sub.match(/-?\d*\.?\d+/g)?.map(Number) ?? [];
            const returns = n[0] === n.at(-2) && n[1] === n.at(-1);
            expect(/[Zz]$/.test(sub) || returns, `${name}: ${sub}`).toBe(true);
          }
        }
      },
    );

    it.each(
      Object.entries(Iso.DEFINITIONS)
        .filter(([, { spec }]) => spec.commands.length > 0)
        .map(([name]) => name),
    )("should paint a shape of %s to show its state", (name) => {
      const spec = specOf(name);
      const state = spec.looks.filter((l) => l.when != null);
      expect(state.length).toBeGreaterThan(0);
      for (const look of state) {
        if (look.part == null) continue;
        const part = spec.parts.find((p) => p.key === look.part);
        expect(part, `${name}: ${look.part}`).toBeDefined();
        expect(shapes(name, part?.selectors.join(", ") ?? "").length).toBeGreaterThan(
          0,
        );
      }
    });

    it("should fill a compressor's casing and keep the lines on it as strokes", () => {
      expect(shapes("iso_compressor", ".pluto-iso__body").length).toBeGreaterThan(0);
      const strokes = shapes("iso_compressor", "path:not([fill])");
      expect(strokes.length).toBeGreaterThan(0);
    });

    it.each(Object.keys(Iso.DEFINITIONS))(
      "should keep the strokes of %s in the symbol color in every state",
      (name) => {
        const state = specOf(name).looks.filter((l) => l.when != null);
        expect(state.filter((l) => l.stroke != null)).toEqual([]);
      },
    );

    it("should leave the shaft of an agitator unfilled", () => {
      const strokes = shapes("iso_agitator", "path").filter(
        (el) => !/[Zz]\s*$/.test(el.getAttribute("d") ?? ""),
      );
      expect(strokes.length).toBeGreaterThan(0);
      for (const el of strokes) expect(el.getAttribute("fill")).toBeNull();
    });

    it("should put each shape that it fills in the body, keeping its classes", () => {
      const [body] = shapes("iso_normally_open_solenoid_valve", "path.pluto-iso__body");
      expect(body.getAttribute("class")).toBe("pluto-iso__body pluto-body");
      expect(shapes("iso_pump", ".pluto-iso__body").map((el) => el.tagName)).toEqual([
        "circle",
      ]);
    });

    it("should leave a solid shape in the symbol color, out of the body", () => {
      const [solid] = shapes("iso_needle_valve", ".pluto--solid");
      expect(solid.getAttribute("fill")).toBe("var(--pluto-symbol-display)");
      expect(solid.classList.contains("pluto-iso__body")).toBe(false);
    });

    it("should leave detail lines unfilled", () => {
      const details = shapes("iso_pump", ".pluto--detail");
      expect(details).toHaveLength(2);
      for (const el of details) expect(el.hasAttribute("fill")).toBe(false);
    });

    it("should keep Pluto's F mark on a flowmeter", () => {
      const [mark] = shapes("iso_flowmeter_general", "text");
      expect(mark.textContent).toBe("F");
    });
  });

  describe.each(VESSELS)("%s", (name) => {
    it("should keep a tank's eight default points, keyed as a tank keys them", () => {
      expect(sides(name)).toEqual({
        "1": "top",
        "2": "top",
        "3": "top",
        "4": "bottom",
        "5": "bottom",
        "6": "bottom",
        "7": "left",
        "8": "right",
      });
    });

    it("should hold its level in one number state that fills its liquid", () => {
      const spec = specOf(name);
      expect(spec.states).toEqual([
        {
          type: "number",
          key: "value",
          name: "Value",
          bounds: { lower: 0, upper: 100 },
        },
      ]);
      expect(spec.looks.find((l) => l.part === "level")?.motion).toEqual({
        type: "level",
        state: "value",
        side: "bottom",
      });
    });

    it("should put the middle of each side on the wall", () => {
      const at = Object.fromEntries(
        specOf(name).handles.map((h) => [h.key, h.position]),
      );
      expect(at["1"].x).toBe(0.5);
      expect(at["4"].x).toBe(0.5);
      expect(at["7"].y).toBe(0.5);
      expect(at["8"].y).toBe(0.5);
      expect(at["1"].y).toBeCloseTo(1 - at["4"].y, 5);
      expect(at["7"].x).toBeCloseTo(1 - at["8"].x, 5);
    });
  });

  it("should set the quarter points of a standing cylinder on its domes", () => {
    const [mid, quarter] = specOf("iso_cylinder").handles;
    // The outline sits 2 units in from each side of a box 132 units wide.
    expect(quarter.position.x).toBeCloseTo(34 / 132, 3);
    expect(quarter.position.y).toBeGreaterThan(mid.position.y);
  });
});
