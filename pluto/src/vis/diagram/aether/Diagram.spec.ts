// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { describe, expect, it, vi } from "vitest";

import { aetherTest } from "@/aether/testutil";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { canvasTest } from "@/vis/render/testutil";
import { value } from "@/vis/value/aether";

const REGION = box.construct({ x: 0, y: 0 }, { x: 100, y: 100 });

describe("Diagram", () => {
  it("enqueues a render on initial mount", () => {
    const recorder = canvasTest.record();
    renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      render: recorder,
    });
    expect(recorder.loopCalls.length).toBeGreaterThan(0);
    expect(recorder.loopCalls[0].args[0]).toMatchObject({
      key: expect.stringContaining(diagram.Diagram.TYPE),
      priority: "high",
    });
  });

  it("asks the loop for a frame on a state change", () => {
    const recorder = canvasTest.record();
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      render: recorder,
    });
    recorder.clear();
    h.setState((p) => ({ ...p, zoom: 2 }));
    expect(recorder.loopCalls.length).toBeGreaterThan(0);
  });

  it("skips view-scale recomputation when visible stays false across updates", () => {
    const recorder = canvasTest.record();
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: false },
      render: recorder,
    });
    recorder.clear();
    h.setState((p) => ({ ...p, position: { x: 10, y: 10 } }));
    expect(recorder.loopCalls).toHaveLength(0);
  });

  it("asks the loop to clear its region, grown by 5 px, on the 2D canvases", () => {
    const recorder = canvasTest.record();
    renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      render: recorder,
    });
    expect(recorder.loopCalls.at(-1)?.args[0]).toMatchObject({
      region: REGION,
      overscan: { x: 5, y: 5 },
      canvases: ["upper2d", "lower2d"],
    });
  });

  it("draws no background over what the loop cleared", () => {
    const recorder = canvasTest.record();
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      render: recorder,
    });
    recorder.clear();
    h.component.render();
    expect(recorder.lower2d.raw.calls.filter((c) => c.op === "fillRect")).toEqual([]);
  });

  it("leaves the canvas when it hides", () => {
    const recorder = canvasTest.record();
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      render: recorder,
    });
    recorder.clear();
    h.setState((p) => ({ ...p, visible: false }));
    expect(recorder.removeCalls).toEqual([
      `${diagram.Diagram.TYPE}-${h.component.key}`,
    ]);
    expect(recorder.loopCalls).toEqual([]);
  });

  it("leaves the canvas on delete", () => {
    const recorder = canvasTest.record();
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      render: recorder,
    });
    recorder.clear();
    h.unmount();
    expect(recorder.removeCalls).toEqual([
      `${diagram.Diagram.TYPE}-${h.component.key}`,
    ]);
  });

  it("renders registered children when its render closure is invoked", () => {
    const recorder = canvasTest.record();
    const h = renderAether(diagram.Diagram, {
      state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
      render: recorder,
      children: {
        e1: { type: aetherTest.Composite.TYPE, state: {} },
      },
    });
    expect(h.child<aetherTest.Composite>("e1").updateCalls).toHaveLength(1);
  });

  it.each([
    ["data", "low"],
    ["layout", "high"],
  ] as const)(
    "asks for a %s render from a child at %s priority",
    (reason, priority) => {
      const recorder = canvasTest.record();
      const h = renderAether(diagram.Diagram, {
        state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
        render: recorder,
        registry: { [canvasTest.Requester.TYPE]: canvasTest.Requester },
        children: { r: { type: canvasTest.Requester.TYPE, state: {} } },
      });
      recorder.clear();
      h.setChildState("r", canvasTest.Requester.TYPE, { reason });
      expect(recorder.loopCalls.at(-1)?.args[0]).toMatchObject({ priority, reason });
    },
  );

  it.each([
    ["the view's requestor", false],
    ["its own requestor", true],
  ] as const)(
    "asks for a tool render at the low priority that a child asks for through %s",
    (_, keyed) => {
      const recorder = canvasTest.record();
      const h = renderAether(diagram.Diagram, {
        state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
        render: recorder,
        registry: { [canvasTest.Requester.TYPE]: canvasTest.Requester },
        children: { r: { type: canvasTest.Requester.TYPE, state: {} } },
      });
      recorder.clear();
      h.setChildState("r", canvasTest.Requester.TYPE, {
        reason: "tool",
        priority: "low",
        keyed,
      });
      expect(recorder.loopCalls.at(-1)?.args[0]).toMatchObject({
        priority: "low",
        reason: "tool",
      });
    },
  );

  describe("elements", () => {
    // A value with no text draws nothing, so each value shows one.
    const valueAt = (y: number) => ({
      type: value.Value.TYPE,
      state: {
        box: box.construct({ x: 0, y }, { width: 60, height: 30 }),
        telem: telemTest.stringSourceSpec(telemTest.source<string>("1")),
      },
    });

    const mount = (children: Parameters<typeof renderAether>[1]["children"]) => {
      const recorder = canvasTest.record();
      const h = renderAether(diagram.Diagram, {
        state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
        render: recorder,
        registry: {
          ...value.REGISTRY,
          [aetherTest.Composite.TYPE]: aetherTest.Composite,
        },
        children,
      });
      return { h, recorder };
    };

    it("should draw the elements after one that fails", () => {
      const { h } = mount({ a: valueAt(0), b: valueAt(40) });
      vi.spyOn(h.child<value.Value>("a"), "draw").mockImplementation(() => {
        throw new Error("element blew up");
      });
      const next = vi.spyOn(h.child<value.Value>("b"), "draw");
      h.component.render();
      expect(next).toHaveBeenCalled();
      expect(h.providers.status?.state.statuses.at(-1)?.message).toEqual(
        "Failed to render diagram",
      );
    });

    it("should skip a child that is not an element", () => {
      const { h, recorder } = mount({
        c: { type: aetherTest.Composite.TYPE, state: {} },
      });
      recorder.clear();
      expect(() => h.component.render()).not.toThrow();
      expect(recorder.upper2d.calls).toHaveLength(0);
      expect(h.providers.status?.state.statuses ?? []).toHaveLength(0);
    });

    it("should run each element's afterDraw after every element draws", () => {
      const { h } = mount({ a: valueAt(0), b: valueAt(40) });
      const order: string[] = [];
      for (const key of ["a", "b"]) {
        const el = h.child<value.Value>(key);
        const draw = el.draw.bind(el);
        const afterDraw = el.afterDraw.bind(el);
        vi.spyOn(el, "draw").mockImplementation((...args) => {
          order.push(`${key}.draw`);
          draw(...args);
        });
        vi.spyOn(el, "afterDraw").mockImplementation((...args) => {
          order.push(`${key}.afterDraw`);
          afterDraw(...args);
        });
      }
      h.component.render();
      expect(order).toEqual(["a.draw", "b.draw", "a.afterDraw", "b.afterDraw"]);
    });
  });
});
