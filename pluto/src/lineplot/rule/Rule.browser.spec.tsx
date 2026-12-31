// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, location, type sticky } from "@synnaxlabs/x";
import { act, waitFor } from "@testing-library/react";
import { assert, describe, expect, it } from "vitest";

import { LinePlot } from "@/lineplot";
import { lineplot } from "@/lineplot/aether";
import { Rule } from "@/lineplot/rule";
import { rule } from "@/lineplot/rule/aether";
import { aetherTest, render } from "@/testutil";
import { Legend } from "@/vis/legend";

const LEGEND_POSITION: sticky.XY = {
  x: 0,
  y: 0,
  root: location.TOP_LEFT,
  units: { x: "px", y: "px" },
};
const ENTRIES = ["a", "b", "c"].map((key) => ({ key, label: key, color: "#00ff00" }));

describe("Rule", () => {
  it("should draw under the legend", async () => {
    const { container, root } = render(
      <LinePlot.Frame aetherKey="plot" style={{ width: 400, height: 300 }}>
        <Rule.Rule aetherKey="rule" position={1} color="#ff0000" label="Rule" />
        <Legend.Simple data={ENTRIES} position={LEGEND_POSITION} />
        <LinePlot.Viewport />
      </LinePlot.Frame>,
      { render: true, registry: lineplot.REGISTRY },
    );
    const leaf = await waitFor(() => {
      const found = aetherTest.find(root, rule.Rule);
      assert(found != null);
      return found;
    });
    act(() => leaf.setState((p) => ({ ...p, pixelPosition: 20 })));
    const [tag, legend] = await waitFor(() => {
      const found = [".pluto-rule__tag", ".pluto-legend"].map((s) =>
        container.querySelector(s),
      );
      assert(found[0] != null && found[1] != null);
      return found as [Element, Element];
    });
    const { x, y } = box.center(
      box.intersection(box.construct(tag), box.construct(legend)),
    );
    const stack = document.elementsFromPoint(x, y);
    const depth = (el: Element): number => stack.findIndex((e) => el.contains(e));
    expect(depth(tag)).toBeGreaterThan(-1);
    expect(depth(legend)).toBeGreaterThan(-1);
    expect(depth(legend)).toBeLessThan(depth(tag));
  });
});
