// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { Node } from "@/schematic/node";
import { Iso } from "@/schematic/node/iso";

const specOf = (name: string) => {
  const definition = Iso.DEFINITIONS[name];
  if (definition == null) throw new Error(`${name} is not an ISO symbol`);
  return definition.spec;
};

const parse = (markup: string): Document =>
  new DOMParser().parseFromString(markup, "image/svg+xml");

describe("Iso", () => {
  const grouped = Iso.GROUPS.flatMap((g) => g.symbols);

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

    it.each(STATEFUL)(
      "should fill %s in the default color, then in its own",
      (name) => {
        const fills = specOf(name).looks.filter((l) => l.when != null);
        expect(fills.length).toBeGreaterThan(0);
        expect(fills.map((l) => l.fill)).toEqual(
          fills.map((_, i) =>
            i % 2 === 0 ? { type: "theme", role: "text" } : { type: "node" },
          ),
        );
      },
    );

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
});
