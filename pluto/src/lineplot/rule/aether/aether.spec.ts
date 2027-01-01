// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, scale } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { rule } from "@/lineplot/rule/aether";
import { renderAether } from "@/testutil/internal";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const DARK = theme.themeZ.parse(theme.SYNNAX_DARK);
const RULE_KEY = "rule";
const PLOT = box.construct(0, 0, 100, 100);

/** Supplies the render requestor the rule reads, which production gets from the plot.
 * The test drives each frame itself. */
class Requestor extends aether.Composite<typeof Requestor.stateZ> {
  static readonly TYPE = "rule-test-requestor";
  static readonly stateZ = z.object({});
  override schema = Requestor.stateZ;

  override afterUpdate(ctx: aether.Context): void {
    render.control(ctx, () => {});
  }
}

// Pixel 10 of the 100 pixel plot is the value 1.
const PROPS: rule.RuleProps = {
  location: "left",
  decimalToDataScale: scale.Transform.scale<number>(0, 1).scale(0, 10),
  plot: PLOT,
  container: PLOT,
};

const CTX: rule.LayoutContext = {
  ...PROPS,
  region: PLOT,
  canvases: ["upper2d"],
  pointer: null,
};

const mount = (state: Partial<z.input<typeof rule.ruleStateZ>> = { position: 2 }) => {
  const h = renderAether(Requestor, {
    state: {},
    theming: { theme: DARK, fontURLs: [] },
    render: canvasTest.record(),
    registry: { [rule.Rule.TYPE]: rule.Rule },
    children: {
      [RULE_KEY]: { type: rule.Rule.TYPE, state: { color: "#ff0000", ...state } },
    },
  });
  const component = h.child<rule.Rule>(RULE_KEY);
  // Main writes only these fields, so each update is a partial state as main sends it.
  const send = (s: Partial<z.input<typeof rule.ruleStateZ>>): void =>
    h.setChildState(RULE_KEY, rule.Rule.TYPE, s);
  const draw = (): void => {
    canvasTest.frame(component, CTX);
  };
  return { component, send, draw };
};

describe("Rule", () => {
  it("should lay out its pixel and set no state", () => {
    const { component } = mount();
    const layout = component.layout(CTX);
    expect(layout.pixel).toBe(20);
    expect(layout.clearValue).toBe(false);
    expect(component.state.pixelPosition).toBeUndefined();
  });

  it("should draw at the position that main stores", () => {
    const { component, draw } = mount();
    draw();
    expect(component.state.pixelPosition).toBe(20);
    expect(component.state.value).toBeNull();
    expect(component.state.proposal).toBeNull();
  });

  it("should propose the value at the last drag offset when the drag ends", () => {
    const { component, send, draw } = mount();
    draw();
    send({ drag: 5 });
    send({ drag: 10 });
    send({ drag: null });
    draw();
    expect(component.state.proposal).toEqual({ key: 1, position: 1 });
    expect(component.state.position).toBe(2);
    draw();
    expect(component.state.proposal).toEqual({ key: 1, position: 1 });
  });

  it("should give two equal proposals different keys", () => {
    const { component, send, draw } = mount();
    send({ drag: 10 });
    send({ drag: null });
    draw();
    send({ drag: 10 });
    send({ drag: null });
    draw();
    expect(component.state.proposal).toEqual({ key: 2, position: 1 });
  });

  it("should draw at the proposal until main's position changes", () => {
    const { component, send, draw } = mount();
    send({ drag: 10 });
    send({ drag: null });
    draw();
    draw();
    expect(component.state.pixelPosition).toBe(10);
    expect(component.state.value).toBe(1);
    send({ position: 3 });
    draw();
    expect(component.state.pixelPosition).toBeCloseTo(30);
    expect(component.state.value).toBeNull();
  });

  it("should draw at the drag offset during a drag", () => {
    const { component, send, draw } = mount();
    send({ drag: 42 });
    draw();
    expect(component.state.pixelPosition).toBe(42);
  });

  it("should update the value at most once per 3 pixels during a drag", () => {
    const { component, send, draw } = mount();
    send({ drag: 10 });
    draw();
    expect(component.state.value).toBe(1);
    send({ drag: 12 });
    draw();
    expect(component.state.value).toBe(1);
    send({ drag: 13 });
    draw();
    expect(component.state.value).toBeCloseTo(1.3);
  });

  it("should propose the middle when the position is null", () => {
    const { component, draw } = mount({});
    draw();
    expect(component.state.proposal).toEqual({ key: 1, position: 5 });
    expect(component.state.pixelPosition).toBe(50);
    draw();
    expect(component.state.proposal).toEqual({ key: 1, position: 5 });
  });
});
