// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, TimeSpan, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { mountCanvas } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { value } from "@/vis/value/aether";

const VALUES = 100;
const REGION = box.construct(0, 0, 1000, 1000);
// The interval that the schematic gives its diagram.
const AUTO_RENDER_INTERVAL = TimeSpan.seconds(1);
const KEY = `${diagram.Diagram.TYPE}-diagram`;

// mount draws a diagram of 100 values on the real canvas and loop, then clears the
// stats of its first frame.
const mount = () => {
  const m = mountCanvas({
    region: REGION,
    registry: { ...diagram.REGISTRY, ...value.REGISTRY },
  });
  const path = [...m.path, "diagram"];
  m.stack.driver.update(path, diagram.Diagram.TYPE, {
    position: xy.ZERO,
    zoom: 1,
    region: REGION,
    visible: true,
    autoRenderInterval: AUTO_RENDER_INTERVAL.milliseconds,
  });
  const sources = Array.from({ length: VALUES }, (_, i) => {
    const source = telemTest.source<string>("0");
    m.stack.driver.update([...path, `value-${i}`], value.Value.TYPE, {
      box: box.construct((i % 10) * 100, Math.floor(i / 10) * 100, 80, 20),
      telem: telemTest.stringSourceSpec(source),
    });
    return source;
  });
  m.frame();
  m.stats();
  m.recorder.clear();
  return { ...m, sources };
};

const countGlyphs = (calls: { op: string }[]): number =>
  calls.filter((c) => c.op === "drawImage").length;

describe("diagram render counts", () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ["requestAnimationFrame", "setInterval", "clearInterval"],
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should draw every value in one frame when one value changes", () => {
    const m = mount();
    m.sources[0].setValue("1");
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(requests[KEY]).toMatchObject({ renders: 1, text: VALUES });
    // Each value is one glyph, which the text atlas copies onto the canvas.
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(VALUES);
  });

  it("should draw one frame each second while nothing changes", () => {
    const m = mount();
    vi.advanceTimersByTime(TimeSpan.seconds(2).milliseconds);
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(2);
    expect(requests[KEY]).toMatchObject({ renders: 2, text: 2 * VALUES });
  });
});
