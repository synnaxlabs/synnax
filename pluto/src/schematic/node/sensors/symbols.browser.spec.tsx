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

import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { color } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { describe, expect, it, vi } from "vitest";
import { page } from "vitest/browser";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { asNode, center, renderOnPipe } from "@/schematic/node/symboltest";
import { Tube } from "@/schematic/tube";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const NOOP = (): void => {};
const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});
const MEDIUM = color.construct("#2bc46b");

interface DrawnProps {
  name: string;
  values: Map<string, number>;
}

/** Drawn draws the built-in sensor with each state at its value, as a node does. */
const Drawn = ({ name, values }: DrawnProps): ReactElement => {
  const spec = Node.BUILTINS.get(name);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const paints = Node.Custom.usePaints(spec, values, {
    builtin: true,
    nodeColor: MEDIUM,
  });
  const readings = Object.fromEntries(
    [...values].map(([key, value]) => [key, { value }]),
  );
  return (
    <Node.Primitive.Div>
      <Node.Custom.Drawing spec={spec} builtin paints={paints} readings={readings} />
    </Node.Primitive.Div>
  );
};

const draw = async (name: string, values: Map<string, number>): Promise<Element> => {
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <Drawn name={name} values={values} />
    </SynnaxWrapper>,
  );
  return container;
};

const find = async (container: Element, selector: string): Promise<SVGElement> =>
  await vi.waitUntil(() => container.querySelector<SVGElement>(selector));

describe("Sensors", () => {
  describe("display", () => {
    it.each([
      ["pressure_transmitter", 50, "inset(0px 50% 0px 0px)"],
      ["gas_detector", 25, "inset(0px 75% 0px 0px)"],
      ["gas_analyzer", 100, "inset(0px 0% 0px 0px)"],
    ])(
      "should fill the display of %s from the left to its value of %d",
      async (name, value, clip) => {
        const container = await draw(name, new Map([["value", value]]));
        const bar = await find(container, ".pluto-sensor__reading");
        await vi.waitFor(() => expect(computed(bar, "clip-path")).toBe(clip));
      },
    );

    it("should show only the quiet track while no value arrives", async () => {
      const container = await draw("temperature_transmitter", new Map());
      const bar = await find(container, ".pluto-sensor__reading");
      await vi.waitFor(() =>
        expect(computed(bar, "clip-path")).toBe("inset(0px 100% 0px 0px)"),
      );
    });

    it("should draw the bar in the node color over a quiet track", async () => {
      const container = await draw("pressure_transmitter", new Map([["value", 50]]));
      const bar = await find(container, ".pluto-sensor__reading");
      const track = bar.previousElementSibling;
      if (track == null) throw new Error("expected the track under the bar");
      await vi.waitFor(() =>
        expect(computed(bar, "stroke")).not.toBe(
          resolve("var(--pluto-symbol-display)", "stroke"),
        ),
      );
      expect(computed(track, "stroke")).toBe(resolve("var(--pluto-gray-l7)", "stroke"));
    });
  });

  describe("process switch", () => {
    it.each([
      [0, "open"],
      [1, "closed"],
    ])("should show its contact at %d as %s", async (value, shown) => {
      const container = await draw("process_switch", new Map([["active", value]]));
      const open = await find(container, ".pluto-sensor__open");
      const closed = await find(container, ".pluto-sensor__closed");
      await vi.waitFor(() => {
        expect(computed(open, "display") !== "none").toBe(shown === "open");
        expect(computed(closed, "display") !== "none").toBe(shown === "closed");
      });
    });
  });

  describe("position switch", () => {
    it("should light its light only while made", async () => {
      const quiet = resolve("var(--pluto-gray-l7)", "fill");
      const made = await draw("position_switch", new Map([["active", 1]]));
      const lit = await find(made, ".pluto-sensor__light");
      await vi.waitFor(() => expect(computed(lit, "fill")).not.toBe(quiet));
      const open = await draw("position_switch", new Map([["active", 0]]));
      expect(computed(await find(open, ".pluto-sensor__light"), "fill")).toBe(quiet);
    });
  });

  describe("displacement sensor", () => {
    it.each([
      [0, -4],
      [50, 0],
      [100, 4],
    ])("should move its core at %d by %d pixels", async (value, offset) => {
      const container = await draw("displacement_sensor", new Map([["value", value]]));
      const core = await find(container, ".pluto-sensor__core");
      const at = (): number => {
        const m = (core as SVGGraphicsElement).transform.baseVal.consolidate();
        return m?.matrix.e ?? 0;
      };
      await vi.waitFor(() => expect(at()).toBeCloseTo(offset, 1));
    });
  });

  describe("on a pipe", () => {
    it.each([
      "pressure_transmitter",
      "process_switch",
      "level_transmitter",
      "differential_pressure_transmitter",
    ])(
      "should raise the %s head without moving its ports or enlarging its display",
      async (name) => {
        const measure = async (mountingHeight: number) => {
          const node = await asNode(name, {
            mountingHeight,
            scale: 1.5,
            mirrored: true,
          });
          const display = await find(
            node,
            name === "process_switch"
              ? ".pluto-sensor__open"
              : ".pluto-sensor__reading",
          );
          const frame = node.getBoundingClientRect();
          const ports = [...node.querySelectorAll(".react-flow__handle")].map((el) => {
            const point = center(el);
            return { x: point.x - frame.left, y: point.y - frame.top };
          });
          expect(ports).toHaveLength(name === "level_transmitter" ? 1 : 2);
          return {
            ports,
            width: display.getBoundingClientRect().width,
            y: center(display).y - frame.top,
          };
        };
        const low = await measure(30);
        const high = await measure(55);
        expect(low.y - high.y).toBeCloseTo(37.5, 1);
        expect(low.width).toBeGreaterThan(0);
        expect(high.width).toBeCloseTo(low.width, 1);
        high.ports.forEach((port, i) => {
          expect(port.x).toBeCloseTo(low.ports[i].x, 1);
          expect(port.y).toBeCloseTo(low.ports[i].y, 1);
        });
      },
    );

    it("should spread both ports symmetrically after a quarter turn", async () => {
      const node = await asNode("differential_pressure_transmitter", {
        portSpacing: 80,
        mountingHeight: 40,
        orientation: "top",
        mirrored: true,
        scale: 2,
      });
      const reading = center(await find(node, ".pluto-sensor__reading"));
      const ports = [...node.querySelectorAll(".react-flow__handle")].map(center);
      expect(ports).toHaveLength(2);
      expect(ports[0].x).toBeCloseTo(ports[1].x, 1);
      expect(Math.abs(ports[0].y - ports[1].y)).toBeCloseTo(160, 1);
      expect((ports[0].y + ports[1].y) / 2).toBeCloseTo(reading.y, 1);
    });

    it.each([0.35, 0.6, 1, 2])(
      "should draw a single bend and meet the other handle at scale %d",
      async (scale) => {
        const node = await renderOnPipe("differential_pressure_transmitter", 20, scale);
        const tube = await vi.waitUntil(() =>
          node.querySelector<SVGPathElement>(".pluto-sensor__tube"),
        );
        const left = await find(node, '.react-flow__handle[data-handleid="1"]');
        const right = await find(node, '.react-flow__handle[data-handleid="2"]');
        const port = left.getBoundingClientRect();
        const wall = node.querySelector<SVGPathElement>(".pluto--solid");
        if (wall == null) throw new Error("expected a bend at the pipe");
        const frame = node.getBoundingClientRect();
        const bend = wall.getBoundingClientRect();
        expect(bend.bottom).toBeCloseTo(port.top + port.height / 2 + 10, 0);
        expect(bend.right).toBeLessThan(frame.left + frame.width / 2);
        const handle = right.getBoundingClientRect();
        expect(tube.getBoundingClientRect().right).toBeCloseTo(
          handle.left + handle.width / 2,
          0,
        );
      },
    );

    it("should move the reading of a sensor placed on the canvas", async () => {
      const node = await renderOnPipe("pressure_transmitter", 10);
      const bar = await find(node, ".pluto-sensor__reading");
      await vi.waitFor(() =>
        expect(computed(bar, "clip-path")).toBe("inset(0px 100% 0px 0px)"),
      );
    });

    it("should draw the thumbnail of a sensor still", async () => {
      const { Preview } = Node.REGISTRY.symbol;
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "pressure_transmitter" },
      });
      const { container } = await renderThemed(
        <SynnaxWrapper>
          <Preview {...config} />
        </SynnaxWrapper>,
      );
      const bar = await find(container, ".pluto-sensor__reading");
      expect(computed(bar, "clip-path")).toBe("none");
    });

    it.each([0.5, 1, 2, 4])(
      "should fit the level transmitter flange to the pipe at scale %d",
      async (scale) => {
        for (const width of Tube.WIDTHS) {
          const node = await renderOnPipe("level_transmitter", width, scale);
          const ring = await vi.waitUntil(() =>
            node.querySelector("svg .pluto--solid"),
          );
          expect(ring.getBoundingClientRect().width).toBeCloseTo(width + 6 * scale, 1);
        }
      },
    );

    it.each([
      "pressure_transmitter",
      "temperature_transmitter",
      "process_switch",
      "humidity_transmitter",
    ])(
      "should stand %s on the wall of its pipe across widths and scales",
      async (name) => {
        for (const scale of [0.6, 1, 2]) {
          const heights: number[] = [];
          for (const tube of [6, 20]) {
            const node = await renderOnPipe(name, tube, scale);
            const fitting = await vi.waitUntil(() =>
              node.querySelector<SVGGraphicsElement>(
                name === "humidity_transmitter"
                  ? ".pluto-sensor__reading"
                  : ".pluto--solid",
              ),
            );
            const handle = node.querySelector(".react-flow__handle");
            if (handle == null) throw new Error("expected a handle");
            const axis = handle.getBoundingClientRect();
            const bounds = fitting.getBoundingClientRect();
            const center = axis.top + axis.height / 2;
            heights.push(center - bounds.top);
            if (name === "pressure_transmitter" || name === "process_switch") {
              const inside = center - tube / 2 + Tube.WALL;
              const bore = fitting.nextElementSibling!.getBoundingClientRect();
              expect(bounds.bottom).toBeCloseTo(inside, 1);
              expect(bore.bottom).toBeGreaterThan(inside);
            }
          }
          // A wider pipe raises the fitting by the change in radius at every scale.
          expect(heights[1] - heights[0]).toBeCloseTo(7, 0);
        }
      },
    );
  });

  describe("instrument bubble", () => {
    /** rgbOf returns the red, green, and blue of a color the browser computed. */
    const rgbOf = (css: string): number[] =>
      [...css.matchAll(/[\d.]+/g)].slice(0, 3).map(([v]) => Number(v));

    /**
     * nearest returns how close the screen comes to want in the box of el: the least,
     * over its pixels, of the largest gap in one channel.
     */
    const nearest = async (el: Element, want: number[]): Promise<number> => {
      const shot = await page.screenshot({ element: el, save: false });
      const blob = await (await fetch(`data:image/png;base64,${shot}`)).blob();
      const image = await createImageBitmap(blob);
      const canvas = new OffscreenCanvas(image.width, image.height);
      const ctx = canvas.getContext("2d");
      if (ctx == null) throw new Error("no 2D canvas context");
      ctx.drawImage(image, 0, 0);
      const { data } = ctx.getImageData(0, 0, image.width, image.height);
      let least = Infinity;
      for (let i = 0; i < data.length; i += 4) {
        const gaps = want.map((c, j) => Math.abs(data[i + j] - c));
        least = Math.min(least, Math.max(...gaps));
      }
      return least;
    };

    /** Renders a field bubble with its tag inside, as a new bubble starts. */
    const renderBubble = async (editable: boolean): Promise<Element> => {
      const SymbolNode = Node.REGISTRY.symbol.Node;
      const config = Node.createConfig({
        variant: "symbol",
        spec: { type: "builtin", name: "instrument_bubble" },
        label: { label: "PT 101", orientation: "center" },
      });
      const nodeTypes: NodeTypes = {
        symbol: ({ id }) => (
          <SymbolNode
            nodeKey={id}
            selected={false}
            config={config}
            onConfigChange={NOOP}
          />
        ),
      };
      const { container } = await renderThemed(
        <SynnaxWrapper>
          <div style={{ width: 400, height: 400 }}>
            <ReactFlowProvider>
              <ReactFlow
                className={CSS.cls(CSS.B("schematic"), CSS.editable(editable))}
                nodes={[
                  { id: "s", type: "symbol", position: { x: 100, y: 100 }, data: {} },
                ]}
                nodeTypes={nodeTypes}
                defaultViewport={{ x: 0, y: 0, zoom: 1 }}
              />
            </ReactFlowProvider>
          </div>
        </SynnaxWrapper>,
      );
      await find(container, ".pluto-symbol__drawing path");
      return await vi.waitUntil(() => container.querySelector(".pluto-symbol__label"));
    };

    it.each([
      ["viewed", false],
      ["edited", true],
    ])(
      "should paint the tag over the face while the schematic is %s",
      async (_, on) => {
        const label = await renderBubble(on);
        const ink = rgbOf(getComputedStyle(label).color);
        // The tag paints once its font loads and the next frame draws, so wait for
        // both and read the screen once, instead of polling against a clock.
        await document.fonts.ready;
        for (let i = 0; i < 2; i++)
          await new Promise((resolve) => requestAnimationFrame(resolve));
        // The face fills with the ground, so a covered tag leaves no ink in its box.
        expect(await nearest(label, ink)).toBeLessThan(48);
      },
    );
  });
});
