// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { describe, expect, it } from "vitest";

import { DIAGRAM } from "@/components/sdks/EcosystemDiagram";
import {
  ALARM_DIAGRAM,
  AUTOMATE_ALARM_DIAGRAM,
  CONVERSION_DIAGRAM,
  type DiagramDef,
  FFT_DIAGRAM,
  MASSFLOW_DIAGRAM,
  MIXTURE_DIAGRAM,
  stack,
  VOTING_DIAGRAM,
} from "@/components/stream/diagrams";

type NodeDef = DiagramDef["nodes"][number];

// The room for a diagram on a phone 360 px wide.
const PHONE_WIDTH = 332;
const MIN_TEXT_SIZE = 10;
// The smallest text in a node: a schematic label, or the description under a pill.
const SMALLEST_TEXT = { schematic: 12, pill: 11 };

const DIAGRAMS = Object.entries({
  ALARM_DIAGRAM,
  AUTOMATE_ALARM_DIAGRAM,
  CONVERSION_DIAGRAM,
  DIAGRAM,
  FFT_DIAGRAM,
  MASSFLOW_DIAGRAM,
  MIXTURE_DIAGRAM,
  VOTING_DIAGRAM,
}) satisfies Array<[string, DiagramDef]>;

const overlap = (a: NodeDef, b: NodeDef): boolean =>
  Math.abs(a.x - b.x) < (a.w + b.w) / 2 && Math.abs(a.y - b.y) < (a.h + b.h) / 2;

describe("stack", () => {
  describe.each(DIAGRAMS)("%s", (_, def: DiagramDef) => {
    const { nodes, edges, viewBox } = stack(def);
    const [, , width, height] = viewBox.split(" ").map(Number);
    const get = (id: string): NodeDef => nodes.find((n) => n.id === id)!;

    it("should keep its text readable on a phone", () => {
      const scale = Math.min(1, PHONE_WIDTH / width);
      const size = SMALLEST_TEXT[def.variant ?? "schematic"];
      expect(size * scale).toBeGreaterThanOrEqual(MIN_TEXT_SIZE);
    });

    it("should run every edge from top to bottom", () => {
      for (const { from, to } of edges) expect(get(from).y).toBeLessThan(get(to).y);
    });

    it("should keep every node inside the view box", () => {
      expect(nodes).toHaveLength(def.nodes.length);
      for (const n of nodes) {
        expect(n.x - n.w / 2).toBeGreaterThanOrEqual(0);
        expect(n.y - n.h / 2).toBeGreaterThanOrEqual(0);
        expect(n.x + n.w / 2).toBeLessThanOrEqual(width);
        expect(n.y + n.h / 2).toBeLessThanOrEqual(height);
      }
    });

    it("should not overlap two nodes", () => {
      for (const [i, a] of nodes.entries())
        for (const b of nodes.slice(i + 1)) expect(overlap(a, b)).toBe(false);
    });
  });
});
