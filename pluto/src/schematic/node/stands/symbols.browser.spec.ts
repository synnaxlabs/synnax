// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/schematic/Schematic.css";
import "@xyflow/react/dist/base.css";

import { computed, resolve } from "@synnaxlabs/lyra/styletest";
import { describe, expect, it, vi } from "vitest";

import { Node } from "@/schematic/node";
import { resolveBuiltin } from "@/schematic/node/symbol/resolve";
import { active, draw, find, renderOnPipe } from "@/schematic/node/symboltest";
import { Tube } from "@/schematic/tube";

/** shape finds the first shape of the part that selector selects. A look shows or
 * hides each shape in a group that its part selects. */
const shape = async (container: Element, selector: string): Promise<SVGElement> =>
  await find(container, `${selector} path, path${selector}`);

const shown = (el: Element): boolean => computed(el, "display") !== "none";

/** INWARD points from a handle on each side into its body. */
const INWARD: Record<string, [x: number, y: number]> = {
  top: [0, 1],
  bottom: [0, -1],
  left: [1, 0],
  right: [-1, 0],
};

/** MOUTH is how deep a port's mouth is checked: the fillet where its pipe's walls turn
 * into the body's, and as far again. */
const MOUTH = 6;

interface Port {
  key: string;
  position: { x: number; y: number };
  orientation: string;
}

/** mouths returns the drawing of the built-in name, and the points of each of its
 * ports from its handle MOUTH deep into its body, in the units of the drawing. */
const mouths = async (
  name: string,
): Promise<{ svg: SVGSVGElement; points: Array<[key: string, DOMPoint[]]> }> => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const container = await draw(name, new Map());
  const svg = await vi.waitUntil(() =>
    container.querySelector<SVGSVGElement>("svg[viewBox]"),
  );
  const shift = svg
    .querySelector<SVGGElement>("g[transform]")
    ?.transform.baseVal.consolidate()?.matrix;
  if (shift == null) throw new Error("expected the drawing to place its origin");
  const { width, height } = svg.viewBox.baseVal;
  const steps = Array.from({ length: MOUTH * 4 + 1 }, (_, i) => i / 4);
  const along = ({ position, orientation }: Port): DOMPoint[] => {
    const [dx, dy] = INWARD[orientation];
    const [x, y] = [position.x * width - shift.e, position.y * height - shift.f];
    return steps.map((d) => new DOMPoint(x + dx * d, y + dy * d));
  };
  return { svg, points: spec.handles.map((h) => [h.key, along(h)]) };
};

/** PORTED are the parts whose lines meet their bodies. A bottle's line leaves its boss
 * or its valve, which is steel, not a wall. */
const PORTED = [
  "thruster",
  "injector",
  "igniter",
  "gas_generator",
  "turbopump",
  "solid_rocket_motor",
  "hybrid_rocket_motor",
  "vent_stack",
  "flare_stack",
  "linear_actuator",
  "environmental_chamber",
  "temperature_bath",
  "chiller",
  "electric_machine",
  "dynamometer",
];

describe("Test stands", () => {
  describe.each([
    ["thruster", ".pluto-stand__fire"],
    ["solid_rocket_motor", ".pluto-stand__fire"],
    ["igniter", ".pluto-stand__fire"],
    ["flare_stack", ".pluto-stand__fire"],
  ])("%s", (name, selector) => {
    it("should show its fire only while on", async () => {
      const on = await shape(await draw(name, active(1)), selector);
      await vi.waitFor(() => expect(shown(on)).toBe(true));
      const off = await shape(await draw(name, active(0)), selector);
      await vi.waitFor(() => expect(shown(off)).toBe(false));
    });

    it("should show no fire while no source sets its state", async () => {
      const el = await shape(await draw(name, new Map()), selector);
      await vi.waitFor(() => expect(shown(el)).toBe(false));
    });
  });

  describe("quick_disconnect", () => {
    it.each([
      [1, true],
      [0, false],
    ])("should show the halves of its state at %d", async (value, mated) => {
      const container = await draw("quick_disconnect", active(value));
      const m = await shape(container, ".pluto-stand__mated");
      const d = await shape(container, ".pluto-stand__demated");
      await vi.waitFor(() => {
        expect(shown(m)).toBe(mated);
        expect(shown(d)).toBe(!mated);
      });
    });
  });

  describe.each(["turbopump", "axial_fan", "electric_machine", "chiller"])(
    "%s",
    (name) => {
      it("should light its moving part only while it runs", async () => {
        const rest = resolve("var(--pluto-gray-l9)", "stroke");
        const stopped = await find(await draw(name, active(0)), ".pluto-stand__rotor");
        await vi.waitFor(() => expect(computed(stopped, "stroke")).toBe(rest));
        const running = await find(await draw(name, active(1)), ".pluto-stand__rotor");
        await vi.waitFor(() => expect(computed(running, "stroke")).not.toBe(rest));
      });
    },
  );

  describe("linear_actuator", () => {
    it.each([
      [0, -9],
      [50, 0],
      [100, 9],
    ])("should move its rod at %d by %d pixels", async (value, offset) => {
      const container = await draw("linear_actuator", new Map([["value", value]]));
      const rod = await find(container, ".pluto-stand__rod");
      const at = (): number => {
        const m = (rod as SVGGraphicsElement).transform.baseVal.consolidate();
        return m?.matrix.e ?? 0;
      };
      await vi.waitFor(() => expect(at()).toBeCloseTo(offset, 1));
    });
  });

  describe.each(PORTED)("%s", (name) => {
    it("should keep the mouth of each port clear of its walls", async () => {
      const { svg, points } = await mouths(name);
      const walls = [...svg.querySelectorAll<SVGPathElement>(".pluto-stand__wall")];
      const closed = points.filter(([, mouth]) =>
        mouth.some((at) => walls.some((w) => w.isPointInStroke(at))),
      );
      expect(closed.map(([key]) => key)).toEqual([]);
    });
  });

  it.each(["gas_generator", "thruster", "injector"])(
    "should meet both pipe walls at each opening on %s",
    async (name) => {
      const widths = new Map([
        ["1", 6],
        ["2", 10],
        ["3", 14],
        ["4", 20],
      ]);
      if (name === "thruster") widths.delete("2");
      for (const scale of [0.5, 1, 2]) {
        const spec = resolveBuiltin(name, widths, scale).spec!;
        const container = await draw(name, active(1), widths, scale);
        const svg = await vi.waitUntil(() =>
          container.querySelector<SVGSVGElement>("svg[viewBox]"),
        );
        const { width, height } = svg.viewBox.baseVal;
        const matrix = svg
          .querySelector<SVGGElement>("g[transform]")!
          .transform.baseVal.consolidate()!.matrix;
        const paths = [
          ...svg.querySelectorAll<SVGPathElement>('path[stroke-linecap="butt"]'),
        ];
        for (const { key, orientation, position } of spec.handles) {
          const size = widths.get(key);
          if (size == null) continue;
          const [dx, dy] = INWARD[orientation];
          const x = width * position.x - matrix.e;
          const y = height * position.y - matrix.f;
          const r = (size - Tube.WALL) / (2 * scale);
          const covered = (offset: number) =>
            paths.some((path) =>
              path.isPointInStroke(
                new DOMPoint(x + dx * 0.05 + dy * offset, y + dy * 0.05 - dx * offset),
              ),
            );
          expect(covered(-r), `${key} at ${scale}`).toBe(true);
          expect(covered(r), `${key} at ${scale}`).toBe(true);
          expect(covered(0), key).toBe(false);
        }
      }
    },
  );

  describe("spare fuel port of the thruster", () => {
    // Reports whether a wall crosses the axis of the port anywhere in its neck.
    const isClosed = async (port: string, held: string[]): Promise<boolean> => {
      const widths = new Map(held.map((key) => [key, Tube.DEFAULT_WIDTH]));
      const { handles } = resolveBuiltin("thruster", widths, 1).spec!;
      const { orientation, position } = handles.find(({ key }) => key === port)!;
      const container = await draw("thruster", active(1), widths, 1);
      const svg = await vi.waitUntil(() =>
        container.querySelector<SVGSVGElement>("svg[viewBox]"),
      );
      const { width, height } = svg.viewBox.baseVal;
      const { e, f } = svg
        .querySelector<SVGGElement>("g[transform]")!
        .transform.baseVal.consolidate()!.matrix;
      const [dx, dy] = INWARD[orientation];
      const walls = [...svg.querySelectorAll<SVGPathElement>(".pluto-stand__wall")];
      const steps = Array.from({ length: 13 }, (_, i) => i * 0.25);
      return steps.some((step) => {
        const at = new DOMPoint(
          width * position.x - e + dx * step,
          height * position.y - f + dy * step,
        );
        return walls.some((wall) => wall.isPointInStroke(at));
      });
    };

    it.each([
      { held: ["1", "3"], port: "4", closed: true },
      { held: ["1", "3"], port: "3", closed: false },
      { held: ["1", "4"], port: "3", closed: true },
      { held: ["3", "4"], port: "4", closed: false },
      { held: ["1"], port: "3", closed: false },
      { held: ["1"], port: "4", closed: false },
    ])("should be closed = $closed at $port with lines at $held", async (c) => {
      expect(await isClosed(c.port, c.held)).toBe(c.closed);
    });

    it("should keep its handle in place when it closes", () => {
      const at = (held: string[]) =>
        resolveBuiltin(
          "thruster",
          new Map(held.map((key) => [key, Tube.DEFAULT_WIDTH])),
          1,
        ).spec!.handles.find(({ key }) => key === "4")!.position;
      expect(at(["1", "3"])).toEqual(at(["1", "3", "4"]));
    });
  });

  it.each(["gas_generator", "thruster", "injector"])(
    "should join the walls of %s without exposed caps at any zoom",
    async (name) => {
      const container = await renderOnPipe(name, Tube.DEFAULT_WIDTH);
      const wall = await find(container, ".pluto-stand__wall");
      const handle = container.querySelector<HTMLElement>(".react-flow__handle")!;
      const node = container.closest<HTMLElement>(".react-flow__viewport")!;
      for (const zoom of [0.5, 1, 7]) {
        node.style.transform = `scale(${zoom})`;
        const bounds = handle.getBoundingClientRect();
        expect(bounds.width / zoom).toBeCloseTo(3, 1);
        expect(bounds.height / zoom).toBeCloseTo(3, 1);
        expect(computed(wall, "stroke-linecap")).toBe("butt");
      }
    },
  );

  it("should fill each fuel port of the thruster into its manifold", async () => {
    const { svg, points } = await mouths("thruster");
    const fills = [...svg.querySelectorAll<SVGPathElement>("path.pluto--solid")];
    const fuel = points.filter(([key]) => key === "3" || key === "4");
    expect(fuel).toHaveLength(2);
    const gaps = fuel.filter(([, mouth]) =>
      mouth.slice(1).some((at) => !fills.some((f) => f.isPointInFill(at))),
    );
    expect(gaps.map(([key]) => key)).toEqual([]);
  });

  it("should draw the walls of the thruster in the node color", async () => {
    const container = await draw("thruster", active(1));
    const wall = await find(container, ".pluto-stand__wall");
    await vi.waitFor(() =>
      expect(computed(wall, "stroke")).not.toBe(
        resolve("var(--pluto-symbol-display)", "stroke"),
      ),
    );
  });

  describe("on a pipe", () => {
    /** height is the height of the tallest of the shown shapes that match selector. */
    const height = (node: Element, selector: string): number =>
      Math.max(
        ...[...node.querySelectorAll<SVGGraphicsElement>(selector)].map(
          (el) => el.getBoundingClientRect().height,
        ),
      );

    it("should size the collars of a quick disconnect to its pipe", async () => {
      const heights: number[] = [];
      for (const tube of [6, 20]) {
        const node = await renderOnPipe("quick_disconnect", tube);
        await vi.waitUntil(() => node.querySelector(".pluto--solid"));
        heights.push(height(node, ".pluto--solid"));
      }
      // The collars stand out of the coupler's walls, so they span the pipe's width
      // and a fixed height more: the wider pipe adds the change in its width.
      expect(heights[1] - heights[0]).toBeCloseTo(14, 0);
    });

    it("should flange an axial fan to the width of its pipe", async () => {
      const flange = ".pluto--solid:not(.pluto-stand__rest)";
      const heights: number[] = [];
      for (const tube of [6, 20]) {
        const node = await renderOnPipe("axial_fan", tube);
        await vi.waitUntil(() => node.querySelector(flange));
        heights.push(height(node, flange));
      }
      expect(heights[1] - heights[0]).toBeCloseTo(14, 0);
    });
  });
});
