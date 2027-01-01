// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, xy } from "@synnaxlabs/x";
import { assertDefined } from "@synnaxlabs/x/testutil";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

import { telemTest } from "@/telem/aether/testutil";
import { mountCanvas } from "@/testutil/internal";
import { readout } from "@/vis/readout/aether";
import type { canvasTest } from "@/vis/render/testutil";

const CANVAS = box.construct(0, 0, 400, 300);
const REGION = box.construct(40, 60, 200, 100);
const KEY = `${readout.View.TYPE}-view`;

type Calls = canvasTest.Recorder["upper2d"]["calls"];

// The place on the canvas where the text of the value draws, or null for no text.
const textAt = (calls: Calls): xy.XY | null => {
  const i = calls.findIndex((c) => c.op === "drawImage");
  if (i === -1) return null;
  const [dx, dy] = calls[i].args.slice(5) as number[];
  const transform = calls.slice(0, i).findLast((c) => c.op === "setTransform");
  const [, , , , x, y] = (transform?.args ?? []) as number[];
  return xy.construct(dx + x, dy + y);
};

// Draws a view of one value in REGION, then clears the stats of its first frame.
const mount = () => {
  const m = mountCanvas({ region: CANVAS, registry: readout.REGISTRY });
  const path = [...m.path, "view"];
  const setRegion = (region: box.Box): void =>
    m.stack.driver.update(path, readout.View.TYPE, { region });
  setRegion(REGION);
  const source = telemTest.source<number>(0);
  m.stack.driver.update([...path, "value"], readout.Numeric.TYPE, {
    box: box.construct(0, 0, box.width(REGION), box.height(REGION)),
    telem: telemTest.numberSourceSpec(source),
    clip: true,
  });
  m.frame();
  const text = textAt(m.recorder.upper2d.calls);
  m.stats();
  m.recorder.clear();
  return {
    ...m,
    text,
    source,
    setRegion,
    value: m.stack.driver.find<readout.Numeric>([...path, "value"]),
    remove: () => m.stack.driver.delete(path),
  };
};

describe("View", () => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ["requestAnimationFrame", "setInterval", "clearInterval"],
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it("should draw a readout inside its region of the canvas", () => {
    const { text } = mount();
    assertDefined(text);
    expect(box.contains(REGION, text)).toBe(true);
  });

  it("should draw again when its value changes, on the text canvas only", () => {
    const m = mount();
    m.source.setValue(1);
    m.frame();
    const { requests } = m.stats();
    expect(requests[KEY]).toMatchObject({ renders: 1, text: 1 });
    expect(Object.keys(requests[KEY].passes)).toEqual(["upper2d"]);
  });

  it("should draw in its new place when its region moves", () => {
    const m = mount();
    m.setRegion(box.construct(100, 150, 200, 100));
    m.frame();
    const text = textAt(m.recorder.upper2d.calls);
    assertDefined(text);
    assertDefined(m.text);
    expect(xy.sub(text, m.text)).toEqual({ x: 60, y: 90 });
  });

  it("should draw nothing after it goes", () => {
    const m = mount();
    m.source.setValue(1);
    m.remove();
    m.frame();
    expect(textAt(m.recorder.upper2d.calls)).toBeNull();
  });

  it("should report a readout that fails to draw", () => {
    const m = mount();
    vi.spyOn(m.value, "draw").mockImplementation(() => {
      throw new Error("no ink");
    });
    m.source.setValue(1);
    expect(() => m.frame()).not.toThrow();
    expect(m.stack.providers.status?.state.statuses.at(-1)?.message).toBe(
      "Failed to render readout",
    );
  });
});
