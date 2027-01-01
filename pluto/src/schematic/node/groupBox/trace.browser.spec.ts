// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { afterEach, describe, expect, it } from "vitest";

import { GroupBox } from "@/schematic/node/groupBox";

const hosts: HTMLElement[] = [];

afterEach(() => {
  for (const h of hosts.splice(0)) h.remove();
});

/** draw mounts shapes in an svg 300 by 200 pixels that stretches a view box 150 by
 * 100 to fill it, as a container stretches its custom outline, under a zoom. */
const draw = (shapes: string, zoom: number = 1): SVGSVGElement => {
  const host = document.createElement("div");
  host.style.cssText = `transform: scale(${zoom}); transform-origin: 0 0`;
  host.innerHTML =
    '<svg xmlns="http://www.w3.org/2000/svg" width="300" height="200" ' +
    `viewBox="0 0 150 100" preserveAspectRatio="none">${shapes}</svg>`;
  document.body.appendChild(host);
  hosts.push(host);
  return host.querySelector("svg")!;
};

const ELLIPSE =
  '<ellipse cx="75" cy="50" rx="60" ry="40" fill="none" stroke="#888" ' +
  'stroke-width="2" vector-effect="non-scaling-stroke"/>';

describe("GroupBox.traceOf", () => {
  it("should follow an ellipse in the units of its drawing", () => {
    const trace = GroupBox.traceOf(draw(ELLIPSE));
    expect(trace?.size).toEqual({ width: 150, height: 100 });
    expect(trace?.rings).toHaveLength(1);
    const [ring] = trace!.rings;
    expect(ring.points.length).toBeGreaterThan(50);
    for (const { x, y } of ring.points)
      expect(((x - 75) / 60) ** 2 + ((y - 50) / 40) ** 2).toBeCloseTo(1, 1);
    expect(ring.halves.every((h) => h === 1)).toBe(true);
  });

  it("should trace the same edge at any zoom", () => {
    const near = GroupBox.traceOf(draw(ELLIPSE, 1));
    const far = GroupBox.traceOf(draw(ELLIPSE, 2.5));
    expect(far?.rings[0].points.length).toBeGreaterThan(0);
    for (const [i, p] of far!.rings[0].points.entries()) {
      expect(p.x).toBeCloseTo(near!.rings[0].points[i].x, 0);
      expect(p.y).toBeCloseTo(near!.rings[0].points[i].y, 0);
    }
  });

  it("should trace each part of a path that jumps as its own ring", () => {
    const trace = GroupBox.traceOf(
      draw('<path d="M10 10H140V90H10ZM60 40H90V60H60Z" fill="#888"/>'),
    );
    expect(trace?.rings).toHaveLength(2);
    const [outer, inner] = trace!.rings;
    expect(Math.min(...outer.points.map((p) => p.x))).toBeCloseTo(10, 0);
    expect(Math.max(...outer.points.map((p) => p.x))).toBeCloseTo(140, 0);
    expect(Math.min(...inner.points.map((p) => p.x))).toBeCloseTo(60, 0);
    expect(Math.max(...inner.points.map((p) => p.x))).toBeCloseTo(90, 0);
  });

  it("should place the shapes of a group by its transform", () => {
    const trace = GroupBox.traceOf(
      draw(
        '<g transform="translate(20 10) scale(2)">' +
          '<rect x="0" y="0" width="30" height="20" fill="#888"/></g>',
      ),
    );
    const { points } = trace!.rings[0];
    expect(Math.min(...points.map((p) => p.x))).toBeCloseTo(20, 0);
    expect(Math.max(...points.map((p) => p.x))).toBeCloseTo(80, 0);
    expect(Math.min(...points.map((p) => p.y))).toBeCloseTo(10, 0);
    expect(Math.max(...points.map((p) => p.y))).toBeCloseTo(50, 0);
  });

  it("should give a shape with no stroke a wall 1.5 wide", () => {
    const trace = GroupBox.traceOf(
      draw('<polygon points="0,50 75,0 150,50 75,100" fill="#888"/>'),
    );
    expect(trace?.rings[0].halves.every((h) => h === 0.75)).toBe(true);
  });

  it("should trace nothing for an svg that is not on the page", () => {
    const svg = document.createElementNS("http://www.w3.org/2000/svg", "svg");
    svg.setAttribute("viewBox", "0 0 10 10");
    expect(GroupBox.traceOf(svg)).toBeNull();
  });
});
