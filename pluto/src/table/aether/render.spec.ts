// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, TimeSpan } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { table } from "@/table/aether";
import { telemTest } from "@/telem/aether/testutil";
import { mountCanvas } from "@/testutil/internal";
import { value } from "@/vis/value/aether";

const ROWS = 10;
const COLUMNS = 2;
const CELLS = ROWS * COLUMNS;
const CELL_WIDTH = 100;
const CELL_HEIGHT = 30;
const REGION = box.construct(0, 0, COLUMNS * CELL_WIDTH, ROWS * CELL_HEIGHT);
const KEY = `${table.Table.TYPE}-table`;

// mount draws a table of 20 value cells on the real canvas and loop, then clears the
// stats of its first frame.
const mount = () => {
  const m = mountCanvas({
    region: REGION,
    registry: { ...table.REGISTRY, ...value.REGISTRY },
  });
  const path = [...m.path, "table"];
  m.stack.driver.update(path, table.Table.TYPE, { region: REGION });
  const sources = Array.from({ length: CELLS }, (_, i) => {
    const source = telemTest.source<string>("0");
    m.stack.driver.update([...path, `cell-${i}`], value.Value.TYPE, {
      box: box.construct(
        (i % COLUMNS) * CELL_WIDTH,
        Math.floor(i / COLUMNS) * CELL_HEIGHT,
        CELL_WIDTH,
        CELL_HEIGHT,
      ),
      telem: telemTest.stringSourceSpec(source),
      clip: true,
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
      m.stack.driver.update(path, table.Table.TYPE, { region: REGION, visible: false }),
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

describe("table render counts", () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ["requestAnimationFrame", "setInterval", "clearInterval"],
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should draw only the changed cell when one cell changes", () => {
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

  it("should draw every cell when the table scrolls", () => {
    const m = mount();
    m.stack.driver.update([...m.path, "table"], table.Table.TYPE, {
      region: REGION,
      scroll: { x: 0, y: 1 },
    });
    m.frame();
    // The scroll moves the last row half out of view, so it still draws.
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ renders: 1, text: CELLS });
    expect(requests[KEY].passes).toEqual({
      upper2d: { renders: 1, cpu: expect.any(Number), text: CELLS },
    });
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(CELLS);
  });

  it("should draw every cell again when the 2D canvases restore", () => {
    const m = mount();
    m.restore();
    m.recorder.clear();
    m.frame();
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ renders: 1, text: CELLS });
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(CELLS);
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

  it("should draw every cell once when the canvas resizes", () => {
    const m = mount();
    m.resize(box.construct(0, 0, 400, 600));
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(requests[KEY]).toMatchObject({ renders: 1, text: CELLS });
    expect(countGlyphs(m.recorder.upper2d.calls)).toBe(CELLS);
  });

  it("should draw no frame and ask for none while nothing changes", () => {
    const m = mount();
    vi.advanceTimersByTime(TimeSpan.seconds(2).milliseconds);
    const { frames, idleFrames } = m.stats();
    expect(frames).toHaveLength(0);
    expect(idleFrames).toBe(0);
  });
});
