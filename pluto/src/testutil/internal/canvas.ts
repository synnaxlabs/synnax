// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { box, type runtime, TimeSpan } from "@synnaxlabs/x";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

import { aetherTest } from "@/aether/testutil";
import {
  buildStack,
  type BuiltStack,
  type ProviderOptions,
} from "@/testutil/providers";
import { canvas } from "@/vis/canvas/aether";
import type { render } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

/** Stands in for a transferred canvas, which jsdom does not provide. */
class FakeCanvas extends EventTarget {
  height = 0;
  private _width = 0;
  private readonly context: unknown;
  private readonly calls: canvasTest.Call[];

  constructor(context: unknown, calls: canvasTest.Call[] = []) {
    super();
    this.context = context;
    this.calls = calls;
  }

  get width(): number {
    return this._width;
  }

  set width(value: number) {
    this._width = value;
    this.calls.push({ op: "set:width", args: [value] });
  }

  getContext(): unknown {
    return this.context;
  }
}

/**
 * Options for {@link mountCanvas}. The provider toggles come from
 * {@link ProviderOptions}.
 */
export interface MountCanvasOptions extends Omit<ProviderOptions, "render"> {
  /** Makes the GL canvas give no WebGL context, as on a machine with no GPU. */
  gpuMissing?: boolean;
  os?: runtime.OS;
  /** The region of the canvas, in CSS pixels. */
  region?: box.Box;
  /**
   * Replaces the return values of the recording GL context's methods, by name, from
   * the mount on. See {@link MountedCanvas.returns}.
   */
  returns?: Record<string, (...args: unknown[]) => unknown>;
}

/** Handle returned by {@link mountCanvas}. */
export interface MountedCanvas {
  readonly stack: BuiltStack;
  /** The path of the canvas. Views mount under it. */
  readonly path: string[];
  readonly canvas: canvas.Canvas;
  /** The GL canvas, which dispatches the WebGL context loss and restore events. */
  readonly glCanvas: EventTarget;
  /** Every call to the recording GL context. */
  readonly calls: canvasTest.Call[];
  /** Replaces the return values of the recording GL context's methods, by name. */
  readonly returns: Record<string, (...args: unknown[]) => unknown>;
  /** Records the calls to the 2D canvases. */
  readonly recorder: canvasTest.Recorder;
  /** Moves the canvas to the given region, in CSS pixels. */
  resize: (region: box.Box) => void;
  /** Loses and restores the WebGL context, which rebuilds and wipes the 2D canvases. */
  restore: () => void;
  /** Draws the given number of animation frames. Needs a fake requestAnimationFrame. */
  frame: (count?: number) => void;
  /** Reads the render stats and clears them. Turns them on if they are off. */
  stats: () => render.StatsReport;
}

const pendingTeardowns = new Set<() => void>();

afterEach(() => {
  for (const teardown of pendingTeardowns) teardown();
  pendingTeardowns.clear();
});

/**
 * Mounts the real canvas component, with its render context and loop, in a provider
 * stack. Its GL context records each call, and its 2D canvases record into a
 * {@link canvasTest.Recorder}. It stubs the 2D canvas globals that jsdom lacks. The
 * mount and the stubs are torn down after each test.
 */
export const mountCanvas = ({
  gpuMissing = false,
  os = "macOS",
  region = box.construct(0, 0, 100, 100),
  returns = {},
  ...options
}: MountCanvasOptions = {}): MountedCanvas => {
  canvasTest.stubCanvas2D();
  pendingTeardowns.add(() => vi.unstubAllGlobals());
  const { gl, calls } = canvasTest.createGL(returns);
  const glCanvas = new FakeCanvas(gpuMissing ? null : gl);
  const recorder = canvasTest.record();
  const stack = buildStack({
    ...options,
    registry: { ...canvas.REGISTRY, ...options.registry },
  });
  pendingTeardowns.add(() => stack.driver.delete([aetherTest.ROOT_KEY]));
  const path = [...stack.basePath, "canvas"];
  const props = {
    bootstrap: true,
    glCanvas,
    lower2dCanvas: new FakeCanvas(recorder.lower2d.raw, recorder.lower2d.calls),
    upper2dCanvas: new FakeCanvas(recorder.upper2d.raw, recorder.upper2d.calls),
    overlay2dCanvas: new FakeCanvas(recorder.overlay2d.raw, recorder.overlay2d.calls),
    dpr: 1,
    os,
  };
  const resize = (next: box.Box): void =>
    stack.driver.update(path, canvas.Canvas.TYPE, { ...props, region: next });
  resize(region);
  const c = stack.driver.find<canvas.Canvas>(path);
  const read = (): render.StatsReport => {
    const report = c.renderStats({ enabled: true, reset: true });
    if (report == null) throw new Error("the canvas has no render context");
    return report;
  };
  return {
    stack,
    path,
    canvas: c,
    glCanvas,
    calls,
    returns,
    recorder,
    resize,
    restore: () => {
      glCanvas.dispatchEvent(new Event("webglcontextlost", { cancelable: true }));
      glCanvas.dispatchEvent(new Event("webglcontextrestored"));
    },
    frame: (count = 1) => {
      for (let i = 0; i < count; i++) vi.advanceTimersToNextFrame();
    },
    stats: read,
  };
};

/** A canvas that draws text values, as {@link specTextRedraws} mounts it. */
export interface MountedText extends MountedCanvas {
  sources: Array<{ setValue: (value: number) => void }>;
  hide: () => void;
  remove: () => void;
}

export interface SpecTextRedrawsParams {
  /** Mounts the host with count values, drawn once, and its stats cleared. */
  mount: () => MountedText;
  /** The key of the render request of the host. */
  key: string;
  count: number;
  /** The word for one value in the names of the specs. */
  noun: string;
  /** A region that resizes the canvas past the host. */
  resized: box.Box;
}

/**
 * Specs the redraws that each host of text values shares: a value change, a restore of
 * the 2D canvases, and a resize. Call it inside a describe block. It fakes the frame
 * timers for each spec.
 */
export const specTextRedraws = ({
  mount,
  key,
  count,
  noun,
  resized,
}: SpecTextRedrawsParams): void => {
  beforeEach(() => {
    vi.useFakeTimers({
      toFake: ["requestAnimationFrame", "setInterval", "clearInterval"],
    });
  });

  afterEach(() => {
    vi.useRealTimers();
  });

  it(`should draw only the changed ${noun} when one ${noun} changes`, () => {
    const m = mount();
    m.sources[0].setValue(1);
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(requests[key]).toMatchObject({ renders: 1, text: 1 });
    expect(requests[key].passes).toEqual({
      upper2d: { renders: 1, cpu: expect.any(Number), text: 1 },
    });
    // Each value is one glyph, which the text atlas copies onto the canvas.
    expect(canvasTest.countGlyphs(m.recorder.upper2d.calls)).toBe(1);
  });

  it(`should draw every ${noun} again when the 2D canvases restore`, () => {
    const m = mount();
    m.restore();
    m.recorder.clear();
    m.frame();
    const { requests } = m.stats();
    expect(requests[key]).toMatchObject({ renders: 1, text: count });
    expect(canvasTest.countGlyphs(m.recorder.upper2d.calls)).toBe(count);
  });

  it.each([
    ["while hidden", (m: MountedText) => m.hide()],
    ["after a delete", (m: MountedText) => m.remove()],
  ])("should ask for no render when the 2D canvases restore %s", (_, leave) => {
    const m = mount();
    leave(m);
    m.frame();
    m.stats();
    m.restore();
    m.frame();
    expect(m.stats().requests[key]).toBeUndefined();
  });

  it(`should draw every ${noun} once when the canvas resizes`, () => {
    const m = mount();
    m.resize(resized);
    m.frame();
    const { frames, requests } = m.stats();
    expect(frames).toHaveLength(1);
    expect(requests[key]).toMatchObject({ renders: 1, text: count });
    expect(canvasTest.countGlyphs(m.recorder.upper2d.calls)).toBe(count);
  });

  it("should draw no frame and ask for none while nothing changes", () => {
    const m = mount();
    vi.advanceTimersByTime(TimeSpan.seconds(2).milliseconds);
    const { frames, idleFrames } = m.stats();
    expect(frames).toHaveLength(0);
    expect(idleFrames).toBe(0);
  });
};
