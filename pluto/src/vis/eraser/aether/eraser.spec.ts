// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box } from "@synnaxlabs/x";
import { describe, expect, it } from "vitest";

import { renderAether } from "@/testutil/internal";
import { eraser } from "@/vis/eraser/aether";
import { canvasTest } from "@/vis/render/testutil";

const REGION = box.construct(10, 20, 100, 50);

const mount = (enabled: boolean) => {
  const recorder = canvasTest.record();
  const h = renderAether(eraser.Eraser, {
    state: { region: REGION, enabled },
    render: recorder,
  });
  const key = `${eraser.Eraser.TYPE}-${h.component.key}`;
  return { h, recorder, key };
};

describe("Eraser", () => {
  it("should ask the loop to clear its region on every canvas while enabled", () => {
    const { recorder, key } = mount(true);
    expect(recorder.loopCalls.map((c) => c.args[0])).toEqual([
      expect.objectContaining({
        key,
        region: REGION,
        canvases: ["gl", "lower2d", "upper2d", "overlay2d"],
      }),
    ]);
  });

  it("should draw nothing", () => {
    const { recorder } = mount(true);
    recorder.clear();
    for (const {
      args: [req],
    } of recorder.loopCalls)
      req.render([req.region]);
    expect(recorder.upper2d.calls).toEqual([]);
    expect(recorder.lower2d.calls).toEqual([]);
    expect(recorder.gl.calls).toEqual([]);
  });

  it("should leave the loop while turned off", () => {
    const { h, recorder, key } = mount(true);
    recorder.clear();
    h.setState((p) => ({ ...p, enabled: false }));
    expect(recorder.loopCalls).toEqual([]);
    expect(recorder.removeCalls).toEqual([key]);
  });

  it("should leave the loop on delete", () => {
    const { h, recorder, key } = mount(true);
    recorder.clear();
    h.unmount();
    expect(recorder.removeCalls).toEqual([key]);
  });

  it("should do nothing without a render context", () => {
    const h = renderAether(eraser.Eraser, { state: { region: REGION, enabled: true } });
    expect(() => h.setState((p) => ({ ...p, enabled: false }))).not.toThrow();
    expect(() => h.unmount()).not.toThrow();
  });
});
