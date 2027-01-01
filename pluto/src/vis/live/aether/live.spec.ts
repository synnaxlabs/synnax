// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { theme } from "@synnaxlabs/lyra/theme";
import { box, TimeSpan, xy } from "@synnaxlabs/x";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { aether } from "@/aether/aether";
import { telem } from "@/telem/aether";
import { telemTest } from "@/telem/aether/testutil";
import { renderAether } from "@/testutil/internal";
import { bandStrip } from "@/vis/bandStrip/aether";
import { diagram } from "@/vis/diagram/aether";
import { fade } from "@/vis/fade/aether";
import { gauge } from "@/vis/gauge/aether";
import type { live } from "@/vis/live/aether";
import { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";
import { level } from "@/vis/level/aether";
import { stringValue } from "@/vis/stringValue/aether";
import { value } from "@/vis/value/aether";

const THEME: theme.Theme = theme.themeZ.parse(theme.SYNNAX_DARK);
const REGION = box.construct({ x: 0, y: 0 }, { width: 400, height: 400 });
const BOX = box.construct({ x: 0, y: 0 }, { width: 200, height: 200 });
const REDLINE = { bands: [{ key: "a", threshold: 0, color: "#ff0000" }] };

interface Part {
  type: string;
  registry: aether.ComponentRegistry;
  /** No sample, then two that differ. */
  samples: [string | number, string | number, string | number];
  /** The field of the state that holds the source. */
  field?: string;
  state?: Record<string, unknown>;
}

const NUMBERS: Part["samples"] = [NaN, 1, 2];

const PARTS: Array<[string, Part]> = [
  ["a value", { type: value.Value.TYPE, registry: value.REGISTRY, samples: NUMBERS }],
  [
    "a string value",
    {
      type: stringValue.StringValue.TYPE,
      registry: stringValue.REGISTRY,
      samples: ["", "IDLE", "ARMED"],
    },
  ],
  [
    "a gauge",
    {
      type: gauge.Gauge.TYPE,
      registry: gauge.REGISTRY,
      samples: NUMBERS,
      state: {
        track: { variant: "round", shape: "two_thirds" },
        size: "medium",
        scale: REDLINE,
        position: box.topLeft(BOX),
      },
    },
  ],
  [
    "a level",
    {
      type: level.Level.TYPE,
      registry: level.REGISTRY,
      samples: NUMBERS,
      state: { outline: "M0,0H200V200H0Z" },
    },
  ],
  [
    "a band strip",
    {
      type: bandStrip.BandStrip.TYPE,
      registry: bandStrip.REGISTRY,
      samples: NUMBERS,
      field: "source",
      state: { scale: REDLINE },
    },
  ],
];

const DATA_FRAME = expect.objectContaining({ priority: "low", reason: "data" });

// Mounts a part in a Diagram under the real provider stack, and draws the first frame.
const setup = (
  { type, registry, samples, field = "telem", state: own }: Part,
  state: Record<string, unknown> = {},
) => {
  const source = telemTest.source<string | number>(samples[0]);
  const recorder = canvasTest.record();
  const h = renderAether(diagram.Diagram, {
    state: { position: xy.ZERO, zoom: 1, region: REGION, visible: true },
    theming: { theme: THEME, fontURLs: [] },
    render: recorder,
    registry,
    children: {
      p: {
        type,
        state: {
          box: BOX,
          stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
          [field]: {
            type: telemTest.TestSource.TYPE,
            props: { testId: source.id },
            variant: "source",
            valueType: typeof samples[0],
          },
          ...own,
          ...state,
        },
      },
    },
  });
  const part = h.child<aether.Leaf<typeof live.stateZ>>("p");
  h.component.render();
  recorder.clear();
  // Returns the frames asked for since the last call.
  const frames = (): unknown[] => {
    const asked = recorder.loopCalls.map(({ args }) => args[0]);
    recorder.clear();
    return asked;
  };
  return { h, part, source, recorder, frames };
};

describe.each(PARTS)("Live under %s", (_, part) => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  const [, first, second] = part.samples;

  it("should draw at the strength of a faded part", () => {
    const { h, source, recorder } = setup(part, { faded: true });
    source.setValue(first);
    h.component.render();
    const alphas = [recorder.upper2d, recorder.lower2d]
      .flatMap(({ calls }) => calls)
      .filter(({ op }) => op === "set:globalAlpha");
    expect(alphas.map(({ args }) => args[0])).toContain(fade.STRENGTH);
  });

  it("should ask for one low frame for each new value", () => {
    const { source, frames } = setup(part);
    source.setValue(first);
    expect(frames()).toEqual([DATA_FRAME]);
    source.setValue(second);
    expect(frames()).toEqual([DATA_FRAME]);
  });

  it("should count a sample equal to the last, and ask for no frame", () => {
    const { part: leaf, source, frames } = setup(part);
    source.setValue(first);
    frames();
    vi.advanceTimersByTime(800);
    source.setValue(first);
    expect(frames()).toEqual([]);
    vi.advanceTimersByTime(800);
    expect(leaf.state.stale).toBe(false);
  });

  it("should ask for a frame when the channel of an equal value is deleted", () => {
    const { source, frames } = setup(part);
    source.setValue(first);
    frames();
    source.status = telem.DELETED_STATUS;
    source.setValue(first);
    expect(frames()).toEqual([DATA_FRAME]);
  });

  it("should ask for a frame when only the unit of an equal value changes", () => {
    const { source, frames } = setup(part);
    source.setValue(first);
    frames();
    source.setShown({ unit: "psi" });
    expect(frames()).toEqual([DATA_FRAME]);
    source.setShown({ unit: "psi", converted: true });
    expect(frames()).toEqual([DATA_FRAME]);
    source.setShown({ unit: "psi", converted: true });
    expect(frames()).toEqual([]);
  });

  it("should report each staleness transition and draw it", () => {
    const { part: leaf, source, frames } = setup(part);
    source.setValue(first);
    expect(leaf.state.stale).toBe(false);
    frames();
    vi.advanceTimersByTime(1250);
    expect(leaf.state.stale).toBe(true);
    expect(frames()).toEqual([DATA_FRAME]);
    source.setValue(first);
    expect(leaf.state.stale).toBe(false);
    expect(frames()).toEqual([DATA_FRAME]);
  });

  it("should stay live before the source has ever sent", () => {
    const { part: leaf } = setup(part);
    vi.advanceTimersByTime(10_000);
    expect(leaf.state.stale).toBe(false);
  });

  it("should keep its source and listen once after an update", () => {
    const { h, part: leaf, source, frames } = setup(part);
    const cleanup = vi.spyOn(source, "cleanup");
    h.setChildState("p", part.type, { ...leaf.state, faded: true });
    frames();
    source.setValue(first);
    expect(frames()).toEqual([DATA_FRAME]);
    expect(cleanup).not.toHaveBeenCalled();
  });

  // A prop change reads the source again with no new sample behind it, so it must not
  // present a stale value as fresh.
  it("should stay stale across an update that brings no sample", () => {
    const { h, part: leaf, source } = setup(part);
    source.setValue(first);
    vi.advanceTimersByTime(1250);
    h.setChildState("p", part.type, { ...leaf.state, faded: true });
    expect(leaf.state.stale).toBe(true);
  });

  it("should release its source and draw a frame without itself on delete", () => {
    const { h, source, frames } = setup(part);
    source.setValue(first);
    const cleanup = vi.spyOn(source, "cleanup");
    frames();
    h.deleteChild("p");
    expect(cleanup).toHaveBeenCalledTimes(1);
    expect(frames()).toEqual([expect.objectContaining({ reason: "layout" })]);
    source.setValue(second);
    expect(frames()).toEqual([]);
    h.unmount();
    expect(vi.getTimerCount()).toBe(0);
  });
});

const viewZ = z.object({ name: z.string() });

// Takes the frame requests below it with a new controller in each update.
class View extends aether.Composite<typeof viewZ> {
  static readonly TYPE = "View";
  static readonly z = viewZ;
  override schema = viewZ;
  readonly asked: string[] = [];

  override afterUpdate(ctx: aether.Context): void {
    const { name } = this.state;
    render.control(ctx, (reason) => this.asked.push(`${name} ${reason}`));
  }
}

describe("Live", () => {
  beforeEach(() => vi.useFakeTimers());
  afterEach(() => vi.useRealTimers());

  // The staleness registration outlives an update, and the requestor does not.
  it("should ask the newest requestor for a frame when it goes stale", () => {
    const source = telemTest.source(0);
    const state = {
      box: BOX,
      stalenessTimeout: TimeSpan.seconds(1).nanoseconds,
      telem: telemTest.numberSourceSpec(source),
    };
    const h = renderAether(View, {
      state: { name: "first" },
      render: canvasTest.record(),
      registry: value.REGISTRY,
      children: { v: { type: value.Value.TYPE, state } },
    });
    h.setState({ name: "second" });
    h.setChildState("v", value.Value.TYPE, { ...state, faded: true });
    source.setValue(1);
    h.component.asked.length = 0;
    vi.advanceTimersByTime(1250);
    expect(h.component.asked).toEqual(["second data"]);
  });
});
