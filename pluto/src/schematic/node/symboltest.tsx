// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { computed, renderThemed, resolve } from "@synnaxlabs/lyra/styletest";
import { color, type location } from "@synnaxlabs/x";
import { type NodeTypes, ReactFlow, ReactFlowProvider } from "@xyflow/react";
import type { ReactElement } from "react";
import { vi } from "vitest";

import { CSS } from "@/css";
import { Node } from "@/schematic/node";
import { createReadings } from "@/schematic/node/common/custom/testutil";
import { resolveBuiltin } from "@/schematic/node/symbol/resolve";
import { createSynnaxWrapper } from "@/testutil";
import { symbolNode } from "@/vis/symbolNode/aether";

const SynnaxWrapper = createSynnaxWrapper({
  client: null,
  additionalRegistry: symbolNode.REGISTRY,
});

const NOOP = (): void => {};

interface NodeFields extends Partial<schematic.SymbolNodeConfig> {
  /** tube is the outer width of the pipe on handle 1, absent for no pipe. */
  tube?: number;
}

/** Renders the built-in as a node of a schematic, and returns the node. */
export const asNode = async (
  name: string,
  { tube, ...fields }: NodeFields = {},
): Promise<HTMLElement> => {
  const SymbolNode = Node.REGISTRY.symbol.Node;
  const config = Node.createConfig({
    variant: "symbol",
    spec: { type: "builtin", name },
    ...fields,
  });
  const nodeTypes: NodeTypes = {
    symbol: ({ id }) => (
      <SymbolNode
        nodeKey={id}
        selected={false}
        config={config}
        name=""
        onNameChange={NOOP}
        onConfigChange={NOOP}
      />
    ),
  };
  const pipe = {
    key: "p",
    source: { node: "s", param: "1" },
    target: { node: "x", param: "1" },
  };
  const occupied = Node.Handle.occupiedOf(
    tube == null ? [] : [{ ...pipe, tube: { width: tube } }],
  );
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <div style={{ width: 600, height: 500 }}>
        <ReactFlowProvider>
          <Node.Handle.OccupiedProvider value={occupied}>
            <ReactFlow
              className={CSS.B("schematic")}
              nodes={[
                { id: "s", type: "symbol", position: { x: 200, y: 100 }, data: {} },
              ]}
              nodeTypes={nodeTypes}
              defaultViewport={{ x: 0, y: 0, zoom: 1 }}
            />
          </Node.Handle.OccupiedProvider>
        </ReactFlowProvider>
      </div>
    </SynnaxWrapper>,
  );
  return await vi.waitUntil(() =>
    container.querySelector<HTMLElement>(".react-flow__node"),
  );
};

/** MEDIUM is the node color that {@link draw} draws a built-in in. */
export const MEDIUM = color.construct("#2bc46b");

interface DrawnProps {
  name: string;
  values: Map<string, number>;
  tubes?: Map<string, number>;
  scale?: number;
}

/** Drawn draws the built-in device with each state at its value, as a node does. */
const Drawn = ({ name, values, tubes, scale }: DrawnProps): ReactElement => {
  const { spec, cycle } = resolveBuiltin(name, tubes, scale);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const readings = createReadings(spec, values);
  const paints = Node.Custom.usePaints(spec, readings, {
    builtin: true,
    nodeColor: MEDIUM,
  });
  return (
    <Node.Custom.MotionProvider>
      <Node.Primitive.Div>
        <Node.Custom.Drawing
          spec={spec}
          scale={scale}
          cycle={cycle}
          builtin
          paints={paints}
          readings={readings}
        />
      </Node.Primitive.Div>
    </Node.Custom.MotionProvider>
  );
};

/**
 * Draws the built-in with each state at its value, for the pipes tubes at scale, and
 * returns the container.
 */
export const draw = async (
  name: string,
  values: Map<string, number>,
  tubes?: Map<string, number>,
  scale?: number,
): Promise<Element> => {
  const { container } = await renderThemed(
    <SynnaxWrapper>
      <Drawn name={name} values={values} tubes={tubes} scale={scale} />
    </SynnaxWrapper>,
  );
  return container;
};

/** INWARD points from a handle on each side into its body. */
const INWARD: Record<location.Outer, [x: number, y: number]> = {
  top: [0, 1],
  bottom: [0, -1],
  left: [1, 0],
  right: [-1, 0],
};

/** IsWall tells if a drawing shows a wall at a point: an opaque paint on top that is
 * not the ground. The point is depth pixels inward from the handle with the key, and
 * offset pixels to a side of the axis of its pipe. */
type IsWall = (key: string, depth: number, offset?: number) => boolean;

/** Draws the built-in for the pipes tubes at scale, and returns where it has walls. */
export const drawWalls = async (
  name: string,
  tubes: Map<string, number>,
  scale: number = 1,
): Promise<IsWall> => {
  const { spec } = resolveBuiltin(name, tubes, scale);
  if (spec == null) throw new Error(`${name} is not a built-in`);
  const container = await draw(name, active(1), tubes, scale);
  const svg = await vi.waitUntil(() =>
    container.querySelector<SVGSVGElement>("svg[viewBox]"),
  );
  const ground = resolve("var(--pluto-gray-l0)", "fill");
  // The top paint comes first: a shape's stroke, its fill, then the shape under it.
  const shapes = [...svg.querySelectorAll<SVGGeometryElement>("path, circle, rect")]
    .filter((el) => computed(el, "display") !== "none")
    .toReversed()
    .map((el) => ({
      el,
      toShape: el.getScreenCTM()!.inverse().multiply(svg.getScreenCTM()!),
    }));
  const { width, height } = svg.viewBox.baseVal;
  return (key, depth, offset = 0) => {
    const handle = spec.handles.find((h) => h.key === key);
    if (handle == null) throw new Error(`expected handle ${key}`);
    const { position, orientation } = handle;
    const [dx, dy] = INWARD[orientation];
    const at = new DOMPoint(
      position.x * width + (dx * depth + dy * offset) / scale,
      position.y * height + (dy * depth - dx * offset) / scale,
    );
    for (const { el, toShape } of shapes) {
      const point = at.matrixTransform(toShape);
      for (const paint of ["stroke", "fill"] as const) {
        const color = computed(el, paint);
        if (color === "none") continue;
        const isPainted =
          paint === "stroke" ? el.isPointInStroke(point) : el.isPointInFill(point);
        if (isPainted)
          return color !== ground && computed(el, `${paint}-opacity`) === "1";
      }
    }
    return false;
  };
};

const SHAPES = "path, circle, ellipse, rect, text";

/** shown returns whether every shape of el shows: el itself, or each shape in it when
 * it is a group, since looks hide shapes and never groups. */
export const shown = (el: Element): boolean => {
  const shapes = el.matches(SHAPES) ? [el] : [...el.querySelectorAll(SHAPES)];
  if (shapes.length === 0) throw new Error("expected shapes to show");
  const showing = shapes.map((s) => computed(s, "display") !== "none");
  if (new Set(showing).size > 1) throw new Error("expected the shapes to show as one");
  return showing[0];
};

/** Waits for the first element of container that matches selector. */
export const find = async (container: Element, selector: string): Promise<SVGElement> =>
  await vi.waitUntil(() => container.querySelector<SVGElement>(selector));

/** @returns the values of a built-in whose active state is value. */
export const active = (value: number): Map<string, number> =>
  new Map([["active", value]]);

/** @returns the center of el on the page. */
export const center = (el: Element): { x: number; y: number } => {
  const { left, top, width, height } = el.getBoundingClientRect();
  return { x: left + width / 2, y: top + height / 2 };
};
