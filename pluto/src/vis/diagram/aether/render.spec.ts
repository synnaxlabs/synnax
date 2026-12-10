// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, color, TimeSpan, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { mountCanvas } from "@/testutil/internal";
import { diagram } from "@/vis/diagram/aether";
import { gauge } from "@/vis/gauge/aether";
import { scale } from "@/vis/scale/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const VALUES = 100;
const REGION = box.construct(0, 0, 1000, 1000);
const KEY = `${diagram.Diagram.TYPE}-diagram`;
const STATE = { position: xy.ZERO, zoom: 1, region: REGION, visible: true };
const STALE = color.construct("#ff0000");
const STALENESS_TIMEOUT = TimeSpan.seconds(1);

// mount draws a diagram of 100 values on the real canvas and loop, then clears the
// stats of its first frame.
const mount = () => {
  const m = mountCanvas({
    region: REGION,
    registry: { ...diagram.REGISTRY, ...value.REGISTRY },
  });
  const path = [...m.path, "diagram"];
  m.stack.driver.update(path, diagram.Diagram.TYPE, STATE);
  const sources = Array.from({ length: VALUES }, (_, i) => {
    const source = telemTest.source<string>("0");
    m.stack.driver.update([...path, `value-${i}`], value.Value.TYPE, {
      box: box.construct((i % 10) * 100, Math.floor(i / 10) * 100, 80, 20),
      telem: telemTest.stringSourceSpec(source),
      stalenessTimeout: STALENESS_TIMEOUT.nanoseconds,
      stalenessColor: STALE,
    });
    return source;
  });
  m.frame();
  m.stats();
  m.recorder.clear();
  return {
    ...m,
    sources,
    hide: () =>
      m.stack.driver.update(path, diagram.Diagram.TYPE, { ...STATE, visible: false }),
    remove: () => m.stack.driver.delete(path),
    // A WebGL restore rebuilds the 2D canvases, which wipes them.
    restore: () => {
      m.glCanvas.dispatchEvent(new Event("webglcontextlost", { cancelable: true }));
      m.glCanvas.dispatchEvent(new Event("webglcontextrestored"));
    },
  };
};

const countGlyphs = (calls: { op: string }[]): number =>
  calls.filter((c) => c.op === "drawImage").length;

const fillStyles = (calls: { op: string; args: unknown[] }[]): unknown[] =>
  calls.filter((c) => c.op === "set:fillStyle").map((c) => c.args[0]);

const clears = (calls: { op: string; args: unknown[] }[]): box.Box[] =>
  calls
    .filter((c) => c.op === "clearRect")
    .map(({ args }) => {
      const [x, y, width, height] = args as number[];
      return box.construct(x, y, width, height);
    });

// Each source returns the telemetry of a new element, and a function that changes its
// value.
const stringSource = () => {
  const source = telemTest.source<string>("0");
  return {
    telem: telemTest.stringSourceSpec(source),
    change: () => source.setValue("1"),
  };
};

const numberSource = () => {
  const source = telemTest.source<number>(0);
  return {
    telem: telemTest.numberSourceSpec(source),
    change: () => source.setValue(50),
  };
};

describe("diagram render counts", () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ["requestAnimationFrame", "setInterval", "clearInterval"],
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should draw only the changed value when one value changes", () => {
    const m = mount();
    m.sources[0].setValue("1");
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(requests[KEY]).toMatchObject({ renders: 1, text: 1 });
    expect(requests[KEY].passes).toEqual({
      upper2d: { renders: 1, cpu: expect.any(Number), text: 1 },
    });
    // Each value is one glyph, which the text atlas copies onto the canvas.
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(1);
  });

  it("should draw every value when the diagram pans", () => {
    const m = mount();
    m.stack.driver.update([...m.path, "diagram"], diagram.Diagram.TYPE, {
      ...STATE,
      position: { x: 10, y: 0 },
    });
    m.frame();
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ renders: 1, text: VALUES });
    expect(requests[KEY].passes).toEqual({
      upper2d: { renders: 1, cpu: expect.any(Number), text: VALUES },
    });
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(VALUES);
  });

  // Each element asks for a frame with its own key, so the frame clears only near it.
  it.each([
    [value.Value.TYPE, stringSource],
    [stringValue.StringValue.TYPE, stringSource],
    [gauge.Gauge.TYPE, stringSource],
    [scale.Scale.TYPE, numberSource],
  ])("should clear only near a %s that changes", (type, source) => {
    const m = mountCanvas({
      region: REGION,
      registry: {
        ...diagram.REGISTRY,
        ...value.REGISTRY,
        ...stringValue.REGISTRY,
        ...gauge.REGISTRY,
        ...scale.REGISTRY,
      },
    });
    const path = [...m.path, "diagram"];
    const other = box.construct(500, 500, 100, 100);
    m.stack.driver.update(path, diagram.Diagram.TYPE, STATE);
    const changed = source();
    m.stack.driver.update([...path, "changed"], type, {
      box: box.construct(0, 0, 100, 100),
      telem: changed.telem,
    });
    m.stack.driver.update([...path, "other"], type, {
      box: other,
      telem: source().telem,
    });
    m.frame();
    m.stats();
    m.recorder.clear();
    changed.change();
    m.frame();
    expect(m.stats().requests[KEY]).toMatchObject({ renders: 1 });
    const cleared = [
      ...clears(m.recorder.upper2d.calls),
      ...clears(m.recorder.lower2d.calls),
    ];
    expect(cleared.length).toBeGreaterThan(0);
    cleared.forEach((c) =>
      expect(box.areaIsZero(box.intersection(c, other))).toBe(true),
    );
  });

  it("should clear the box of a deleted value and draw no other value", () => {
    const m = mount();
    m.stack.driver.delete([...m.path, "diagram", "value-0"]);
    m.frame();
    expect(m.stats().requests[KEY]).toMatchObject({ renders: 1, text: 0 });
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(0);
    const cleared = clears(m.recorder.upper2d.calls);
    expect(cleared).toHaveLength(1);
    expect(box.contains(box.construct(0, 0, 80, 20), cleared[0])).toBe(true);
  });

  it("should draw every value again when the 2D canvases restore", () => {
    const m = mount();
    m.restore();
    m.recorder.clear();
    m.frame();
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ renders: 1, text: VALUES });
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(VALUES);
  });

  it("should ask for no render when the 2D canvases restore while hidden", () => {
    const m = mount();
    m.hide();
    m.frame();
    m.stats();
    m.restore();
    m.frame();
    expect(m.stats().requests[KEY]).toBeUndefined();
  });

  it("should ask for no render when the 2D canvases restore after a delete", () => {
    const m = mount();
    m.remove();
    m.frame();
    m.stats();
    m.restore();
    m.frame();
    expect(m.stats().requests[KEY]).toBeUndefined();
  });

  it("should draw every value once when the canvas resizes", () => {
    const m = mount();
    m.resize(box.construct(0, 0, 1200, 1000));
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(requests[KEY]).toMatchObject({ renders: 1, text: VALUES });
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(VALUES);
  });

  it("should draw a value in its stale color when it turns stale with no new data", () => {
    vi.useFakeTimers({
      toFake: ["requestAnimationFrame", "setInterval", "clearInterval", "performance"],
    });
    const m = mount();
    m.sources[0].setValue("1");
    m.frame();
    m.stats();
    m.recorder.clear();
    vi.advanceTimersByTime(STALENESS_TIMEOUT.milliseconds * 1.5);
    m.frame();
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ renders: 1 });
    expect(fillStyles(m.recorder.upper2d.calls)).toContain(color.hex(STALE));
  });

  it("should draw no frame and ask for none while nothing changes", () => {
    const m = mount();
    vi.advanceTimersByTime(TimeSpan.seconds(2).milliseconds);
    const { frames, idleFrames } = m.stats();
    expect(frames).toHaveLength(0);
    expect(idleFrames).toBe(0);
  });
});
