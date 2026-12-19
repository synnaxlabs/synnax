// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { schematic } from "@synnaxlabs/client";
import { color } from "@synnaxlabs/x";
import { render } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { Scale } from "@/schematic/node/general/scale";

const renderPreview = (levelHidden: boolean): SVGSVGElement => {
  const config = schematic.scaleNodeConfigZ.parse({
    variant: "scale",
    levelHidden,
    axisColor: { type: "fixed", value: color.construct("#FF0000") },
  });
  const { container } = render(<Scale.spec.Preview {...config} />);
  const svg = container.querySelector("svg");
  assert(svg != null);
  return svg;
};

const axisLines = (svg: SVGSVGElement): Element[] =>
  [...svg.querySelectorAll("line")].filter(
    (l) => l.getAttribute("x1") === l.getAttribute("x2"),
  );

describe("Scale.spec.Preview", () => {
  it("should draw the bar and its level when the level shows", () => {
    const svg = renderPreview(false);
    expect(svg.querySelectorAll("rect")).toHaveLength(2);
    expect(axisLines(svg)).toHaveLength(0);
  });

  it("should draw only an axis line in the axis color when the level is hidden", () => {
    const svg = renderPreview(true);
    expect(svg.querySelectorAll("rect")).toHaveLength(0);
    const axis = axisLines(svg);
    expect(axis).toHaveLength(1);
    expect(axis[0].getAttribute("y1")).toBe("3");
    expect(axis[0].getAttribute("y2")).toBe("45");
    expect(axis[0].getAttribute("stroke")).toBe("#ff0000");
  });
});
