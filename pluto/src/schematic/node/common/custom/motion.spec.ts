// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { describe, expect, it } from "vitest";

import { Custom } from "@/schematic/node/common/custom";

type LevelSpec = Parameters<typeof Custom.levelIssues>[0];

const createSpec = (overrides: Partial<LevelSpec>): LevelSpec => ({
  drawing: { type: "svg", markup: "<svg/>" },
  parts: [
    { key: "body", name: "Body", selectors: ["#body"] },
    { key: "seat", name: "Seat", selectors: ["#seat"] },
  ],
  looks: [],
  ...overrides,
});

describe("Custom.levelIssues", () => {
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
    expect(Custom.levelIssues(spec)).toEqual(new Map([["body", "clip"]]));
  });

  it("should skip a level motion on a look of no value", () => {
    const spec = createSpec({
      drawing: createDrawing('<rect id="body" clip-path="url(#c)"/>'),
      looks: [
        {
          key: "a",
          part: "body",
          when: { type: "equals", state: "active", values: [] },
          motion: LEVEL,
        },
      ],
    });
    expect(Custom.levelIssues(spec)).toEqual(new Map());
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
    expect(Custom.levelIssues(spec)).toEqual(new Map([["body", "clip"]]));
  });

  it("should count a clip-path in the style of a shape", () => {
    const spec = createSpec({
      drawing: createDrawing(
        '<rect id="body" style="fill: red; clip-path: inset(0)"/>',
      ),
      looks: [{ key: "a", part: "body", motion: LEVEL }],
    });
    expect(Custom.levelIssues(spec)).toEqual(new Map([["body", "clip"]]));
  });

  it("should not count a clip-path of none", () => {
    const spec = createSpec({
      drawing: createDrawing(
        '<rect id="body" clip-path="none" style="clip-path: none; fill: red"/>',
      ),
      looks: [{ key: "a", part: "body", motion: LEVEL }],
    });
    expect(Custom.levelIssues(spec)).toEqual(new Map());
  });

  it("should return a part with a level motion and more than one shape", () => {
    const spec = createSpec({
      drawing: createDrawing('<rect id="body"/>'),
      parts: [{ key: "body", name: "Body", selectors: ["#body", "#seat"] }],
      looks: [{ key: "a", part: "body", motion: LEVEL }],
    });
    expect(Custom.levelIssues(spec)).toEqual(new Map([["body", "shapes"]]));
  });

  it("should count a shape that two selectors match once", () => {
    const spec = createSpec({
      drawing: createDrawing('<rect id="body" class="tank"/>'),
      parts: [{ key: "body", name: "Body", selectors: ["#body", ".tank"] }],
      looks: [{ key: "a", part: "body", motion: LEVEL }],
    });
    expect(Custom.levelIssues(spec).size).toBe(0);
  });

  it("should count a group of shapes as one shape", () => {
    const spec = createSpec({
      drawing: createDrawing('<g id="body"><rect/><rect/></g>'),
      looks: [{ key: "a", part: "body", motion: LEVEL }],
    });
    expect(Custom.levelIssues(spec).size).toBe(0);
  });

  it("should count only the outermost shapes of a part", () => {
    const spec = createSpec({
      drawing: createDrawing(
        '<g id="body"><rect id="inner" clip-path="url(#c)"/><rect/></g>',
      ),
      parts: [{ key: "body", name: "Body", selectors: ["#body", "#inner"] }],
      looks: [{ key: "a", part: "body", motion: LEVEL }],
    });
    expect(Custom.levelIssues(spec).size).toBe(0);
  });

  it("should return no part when the clipped part has no level motion", () => {
    const spec = createSpec({
      drawing: createDrawing('<rect id="body" clip-path="url(#c)"/>'),
      looks: [
        { key: "a", part: "body", motion: { type: "spin", rate: 1 } },
        { key: "b", part: "seat", motion: LEVEL },
      ],
    });
    expect(Custom.levelIssues(spec).size).toBe(0);
  });
});
