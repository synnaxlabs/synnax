// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { render } from "@testing-library/react";
import type { ReactElement } from "react";
import { describe, expect, it } from "vitest";

import { EcosystemDiagram } from "@/components/sdks/EcosystemDiagram";
import { ZERO_CALC_STATE } from "@/components/stream/calcTimeline";
import {
  ALARM_DIAGRAM,
  AUTOMATE_ALARM_DIAGRAM,
  CONVERSION_DIAGRAM,
  Diagram,
  type DiagramDef,
  FFT_DIAGRAM,
  MASSFLOW_DIAGRAM,
  MIXTURE_DIAGRAM,
  VOTING_DIAGRAM,
} from "@/components/stream/diagrams";

// The room for a diagram on a phone 360 px wide.
const PHONE_WIDTH = 332;
const MIN_TEXT_SIZE = 10;

const draw = (def: DiagramDef): ReactElement => (
  <Diagram def={def} state={ZERO_CALC_STATE} />
);

// Each diagram, with the size of its smallest text: a schematic label, or the
// description under a pill.
const DIAGRAMS: Array<[string, ReactElement, number]> = [
  ["alarm", draw(ALARM_DIAGRAM), 12],
  ["alarm monitoring", draw(AUTOMATE_ALARM_DIAGRAM), 12],
  ["conversion", draw(CONVERSION_DIAGRAM), 12],
  ["FFT", draw(FFT_DIAGRAM), 12],
  ["mass flow", draw(MASSFLOW_DIAGRAM), 12],
  ["mixture", draw(MIXTURE_DIAGRAM), 12],
  ["voting", draw(VOTING_DIAGRAM), 12],
  ["ecosystem", <EcosystemDiagram key="ecosystem" />, 11],
];

interface Box {
  x: number;
  y: number;
  width: number;
  height: number;
}

const box = (el: Element): Box => {
  const get = (name: string): number => Number(el.getAttribute(name));
  return { x: get("x"), y: get("y"), width: get("width"), height: get("height") };
};

const overlap = (a: Box, b: Box): boolean =>
  a.x < b.x + b.width &&
  b.x < a.x + a.width &&
  a.y < b.y + b.height &&
  b.y < a.y + a.height;

describe("narrow layout", () => {
  describe.each(DIAGRAMS)("%s", (_, diagram, textSize) => {
    const setup = (): { svg: Element; size: Box; nodes: Box[] } => {
      const { container } = render(diagram);
      const svg = container.querySelector(".flow-diagram__svg--narrow")!;
      const nodes = [...svg.querySelectorAll("foreignObject")].map(box);
      return { svg, size: box(svg), nodes };
    };

    it("should keep its text readable on a phone", () => {
      const scale = Math.min(1, PHONE_WIDTH / setup().size.width);
      expect(textSize * scale).toBeGreaterThanOrEqual(MIN_TEXT_SIZE);
    });

    it("should run every trace from top to bottom", () => {
      const paths = [...setup().svg.querySelectorAll("path[id]")];
      expect(paths.length).toBeGreaterThan(0);
      for (const path of paths) {
        const points = [...path.getAttribute("d")!.matchAll(/[\d.]+,([\d.]+)/g)];
        expect(Number(points[0][1])).toBeLessThan(Number(points.at(-1)![1]));
      }
    });

    it("should keep every node inside the view box", () => {
      const { nodes, size } = setup();
      expect(nodes.length).toBeGreaterThan(0);
      for (const { x, y, width, height } of nodes) {
        expect(x).toBeGreaterThanOrEqual(0);
        expect(y).toBeGreaterThanOrEqual(0);
        expect(x + width).toBeLessThanOrEqual(size.width);
        expect(y + height).toBeLessThanOrEqual(size.height);
      }
    });

    it("should not overlap two nodes", () => {
      const { nodes } = setup();
      for (const [i, a] of nodes.entries())
        for (const b of nodes.slice(i + 1)) expect(overlap(a, b)).toBe(false);
    });
  });
});
