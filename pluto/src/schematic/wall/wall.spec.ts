// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import type { xy } from "@synnaxlabs/x";
import type { InternalNode } from "@xyflow/react";
import { describe, expect, it } from "vitest";

import { Edge } from "@/schematic/edge";
import { Node } from "@/schematic/node";
import { wall } from "@/schematic/wall";

const TANK = "tank";

/** POINT is where the nozzles a and b meet pipes, on the tank's left wall. */
const POINT: xy.XY = { x: 0, y: 50 };

/** The tank stores two nozzles at one point: the handles a and b are one port. */
const CONFIG = Node.createConfig({
  variant: "tank",
  dimensions: { width: 40, height: 200 },
  nozzles: { a: { edge: "left", at: 0.25 }, b: { edge: "left", at: 0.25 } },
});

const handle = (id: string) => ({
  id,
  position: "left",
  x: POINT.x,
  y: POINT.y - 4,
  width: 8,
  height: 8,
});

const NODE = {
  id: TANK,
  measured: { width: 40, height: 200 },
  internals: {
    positionAbsolute: { x: 0, y: 0 },
    handleBounds: { source: [handle("a"), handle("b")], target: [] },
  },
} as unknown as InternalNode;

/** pipeOn returns a pipe from a pump, strokeWidth wide, that ends on the handle param
 * of the tank. */
const pipeOn = (param: string, strokeWidth: number = 1): schematic.Edge => ({
  key: `${param}-${strokeWidth}`,
  source: { node: "pump", param: "1" },
  target: { node: TANK, param },
  zIndex: 0,
  name: "",
  config: { ...Edge.REGISTRY.pipe.defaultConfig(), strokeWidth },
});

/** nearestAt returns where a pipe end from a valve, half wide on each side, joins the
 * tank's wall, from a point 2 units outside the wall, distance below POINT. */
const nearestAt = (
  pipes: schematic.Edge[],
  half: number,
  distance: number,
  moving?: schematic.Edge,
) =>
  wall.nearest({
    nodes: [NODE],
    configs: new Map([[TANK, CONFIG]]),
    edges: pipes,
    source: "valve",
    cursor: { x: POINT.x - 2, y: POINT.y + distance },
    pulled: moving == null ? undefined : { pipe: moving.key, handle: moving.target },
    zoom: 1,
    snap: { disabled: true, mode: "partner" },
    half,
  });

describe("nearest", () => {
  describe("when a pipe end leaves a shared port", () => {
    const moving = pipeOn("b", 4);
    const half = wall.halfOf(moving);

    it("should let the end return to the port it left", () => {
      expect(nearestAt([moving], half, 0, moving)?.handle?.free).toBe(true);
    });

    it("should keep the wider end's clearance when another pipe holds the port", () => {
      const thin = pipeOn("a");
      const between =
        (Node.Tank.clearance(half, wall.halfOf(thin)) +
          Node.Tank.clearance(half, half)) /
        2;
      const near = nearestAt([moving, thin], half, between, moving);
      expect(near?.handle?.free).toBe(false);
    });
  });

  describe("near a port that a thin pipe holds, for a wide pipe", () => {
    const held = wall.halfOf(pipeOn("a"));
    const half = held + 6;
    // A new nozzle keeps clear of the fillets of the thin pipe, not of its own width.
    const clear = Node.Tank.clearance(half, held);

    it.each(["a", "b"])(
      "should form a new nozzle past the thin pipe's clearance when it ends on %s",
      (param) => {
        const near = nearestAt([pipeOn(param)], half, clear + 3);
        expect(near?.tank).toBe(TANK);
        expect(near?.handle).toBeNull();
      },
    );

    it.each(["a", "b"])(
      "should join the pipe within its clearance when it ends on %s",
      (param) => {
        const near = nearestAt([pipeOn(param)], half, clear - 3);
        expect(near?.handle?.free).toBe(false);
        expect(near?.handle?.port.position).toEqual(POINT);
      },
    );
  });

  // An old or pasted schematic can hold a pipe on each handle at one point.
  describe("near a port that a thin and a wide pipe hold", () => {
    const thin = pipeOn("a");
    const wide = pipeOn("b", 13);
    const half = wall.halfOf(thin);
    const between =
      (Node.Tank.clearance(half, wall.halfOf(thin)) +
        Node.Tank.clearance(half, wall.halfOf(wide))) /
      2;

    it("should keep a new nozzle clear of the wide pipe, whatever the order", () => {
      expect(wall.halfOf(wide) - wall.halfOf(thin)).toBeGreaterThan(4);
      for (const pipes of [
        [thin, wide],
        [wide, thin],
      ]) {
        const near = nearestAt(pipes, half, between);
        expect(near?.handle?.free).toBe(false);
        expect(near?.handle?.port.position).toEqual(POINT);
      }
    });
  });
});
