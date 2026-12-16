// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  act,
  render as rtlRender,
  renderHook,
  screen,
  waitFor,
} from "@testing-library/react";
import { createRef, StrictMode } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import * as z from "zod";

import { Aether } from "@/aether";
import { aether } from "@/aether/aether";
import { Alamos } from "@/alamos";
import { alamos } from "@/alamos/aether";
import { Status } from "@/status";
import { status } from "@/status/aether";
import { createAetherProvider, render, stubResizeObserver } from "@/testutil";
import { Theming } from "@/theming";
import { theming } from "@/theming/aether";
import { Canvas } from "@/vis/canvas";
import { canvas } from "@/vis/canvas/aether";
import { render as visRender } from "@/vis/render";
import { canvasTest } from "@/vis/render/testutil";

const Probe = () => <span>{Canvas.useGPUMissing() ? "missing" : "present"}</span>;

const offscreen = (context: unknown) =>
  Object.assign(new EventTarget(), { width: 0, height: 0, getContext: () => context });

// The canvas transfers its gl, upper 2D, and lower 2D canvases in that order.
const installOffscreen = (contexts: unknown[]) =>
  Object.defineProperty(HTMLCanvasElement.prototype, "transferControlToOffscreen", {
    configurable: true,
    value: () => offscreen(contexts.shift()),
  });

const findCanvas = (node: aether.Component): canvas.Canvas | null => {
  if (node instanceof canvas.Canvas) return node;
  if (!(node instanceof aether.Composite)) return null;
  for (const child of node.children) {
    const found = findCanvas(child);
    if (found != null) return found;
  }
  return null;
};

const probeStateZ = z.object({});
const probeUpdated = vi.fn();

// Stands in for a component that draws with the render context.
class RenderProbe extends aether.Leaf<typeof probeStateZ> {
  static readonly TYPE = "RenderProbe";
  override schema = probeStateZ;

  override afterUpdate(ctx: aether.Context): void {
    visRender.Context.use(ctx);
    probeUpdated();
  }
}

const Drawn = (): null => {
  Aether.use({ type: RenderProbe.TYPE, schema: probeStateZ, initialState: {} });
  return null;
};

const settle = () => new Promise((resolve) => setTimeout(resolve, 50));

const renderCanvas = (handoff?: Canvas.Handoff) =>
  render(
    <Canvas.Canvas resizeDebounce={0} handoff={handoff}>
      <Probe />
    </Canvas.Canvas>,
    { registry: canvas.REGISTRY },
  );

describe("Canvas", () => {
  const resizes = stubResizeObserver();

  afterEach(() => {
    vi.restoreAllMocks();
    Reflect.deleteProperty(HTMLCanvasElement.prototype, "transferControlToOffscreen");
  });

  describe("bitmap handoff", () => {
    const renderer = { transferFromImageBitmap: vi.fn() };
    const transfer = vi.fn();
    const baseGetContext = Object.getOwnPropertyDescriptor(
      HTMLCanvasElement.prototype,
      "getContext",
    );

    // The setup file stubs globals that the canvas needs, so only these are undone.
    const STUBBED = ["MessageChannel", "OffscreenCanvas"];
    const stubbed: unknown[] = [];

    beforeEach(() => {
      STUBBED.forEach((name, i) => (stubbed[i] = Reflect.get(globalThis, name)));
      renderer.transferFromImageBitmap.mockClear();
      transfer.mockClear();
      Object.defineProperty(HTMLCanvasElement.prototype, "getContext", {
        configurable: true,
        value: () => renderer,
      });
      Object.defineProperty(HTMLCanvasElement.prototype, "transferControlToOffscreen", {
        configurable: true,
        value: transfer,
      });
    });

    afterEach(() => {
      STUBBED.forEach((name, i) => vi.stubGlobal(name, stubbed[i]));
      if (baseGetContext != null)
        Object.defineProperty(
          HTMLCanvasElement.prototype,
          "getContext",
          baseGetContext,
        );
    });

    it("should show each frame that the worker posts on its canvas", async () => {
      const recorder = canvasTest.record();
      canvasTest.stubHandoff([
        canvasTest.createGL().gl,
        recorder.lower2d.raw,
        recorder.upper2d.raw,
      ]);
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
        new DOMRect(0, 0, 200, 100),
      );
      const { container } = renderCanvas("bitmap");
      await waitFor(() =>
        expect(renderer.transferFromImageBitmap).toHaveBeenCalledTimes(3),
      );
      container.querySelectorAll("canvas").forEach((el) => {
        expect(el.width).toBe(200);
        expect(el.height).toBe(100);
      });
      expect(transfer).not.toHaveBeenCalled();
    });

    it("should acknowledge each frame so that the worker posts the next", async () => {
      const recorder = canvasTest.record();
      canvasTest.stubHandoff([
        canvasTest.createGL().gl,
        recorder.lower2d.raw,
        recorder.upper2d.raw,
      ]);
      const rect = vi
        .spyOn(HTMLElement.prototype, "getBoundingClientRect")
        .mockReturnValue(new DOMRect(0, 0, 200, 100));
      renderCanvas("bitmap");
      await waitFor(() =>
        expect(renderer.transferFromImageBitmap).toHaveBeenCalledTimes(3),
      );
      rect.mockReturnValue(new DOMRect(0, 0, 300, 100));
      await act(async () => resizes.forEach((resize) => resize()));
      await waitFor(() =>
        expect(renderer.transferFromImageBitmap).toHaveBeenCalledTimes(6),
      );
    });

    it("should turn on render stats and read them through its ref", async () => {
      const recorder = canvasTest.record();
      canvasTest.stubHandoff([
        canvasTest.createGL().gl,
        recorder.lower2d.raw,
        recorder.upper2d.raw,
      ]);
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
        new DOMRect(0, 0, 200, 100),
      );
      const ref = createRef<Canvas.CanvasRef>();
      render(<Canvas.Canvas ref={ref} resizeDebounce={0} handoff="bitmap" />, {
        registry: canvas.REGISTRY,
      });
      await waitFor(() =>
        expect(renderer.transferFromImageBitmap).toHaveBeenCalledTimes(3),
      );
      const report = await ref.current?.renderStats({ enabled: true });
      expect(report?.enabled).toBe(true);
      expect((await ref.current?.renderStats({ enabled: false }))?.enabled).toBe(false);
    });

    it("should read no render stats when the worker has no WebGL", async () => {
      canvasTest.stubHandoff([null]);
      const ref = createRef<Canvas.CanvasRef>();
      render(
        <Canvas.Canvas ref={ref} resizeDebounce={0} handoff="bitmap">
          <Probe />
        </Canvas.Canvas>,
        { registry: canvas.REGISTRY },
      );
      expect(await screen.findByText("missing")).toBeDefined();
      expect(await ref.current?.renderStats({ enabled: true })).toBeNull();
    });

    it("should report a missing GPU when the worker has no WebGL", async () => {
      canvasTest.stubHandoff([null]);
      renderCanvas("bitmap");
      expect(await screen.findByText("missing")).toBeDefined();
      expect(renderer.transferFromImageBitmap).not.toHaveBeenCalled();
    });

    it("should keep showing frames after a StrictMode remount", async () => {
      const recorder = canvasTest.record();
      canvasTest.stubHandoff([
        canvasTest.createGL().gl,
        recorder.lower2d.raw,
        recorder.upper2d.raw,
      ]);
      const rect = vi
        .spyOn(HTMLElement.prototype, "getBoundingClientRect")
        .mockReturnValue(new DOMRect(0, 0, 200, 100));
      // React remounts only what StrictMode wraps on the first commit, which the test
      // harness's providers do not allow, so this test builds its own.
      const Provider = createAetherProvider({
        ...alamos.REGISTRY,
        ...status.REGISTRY,
        ...theming.REGISTRY,
        ...canvas.REGISTRY,
      });
      rtlRender(
        <StrictMode>
          <Provider>
            <Alamos.Provider>
              <Status.Aggregator>
                <Theming.Provider>
                  <Canvas.Canvas resizeDebounce={0} handoff="bitmap" />
                </Theming.Provider>
              </Status.Aggregator>
            </Alamos.Provider>
          </Provider>
        </StrictMode>,
      );
      await waitFor(() =>
        expect(renderer.transferFromImageBitmap).toHaveBeenCalledTimes(3),
      );
      rect.mockReturnValue(new DOMRect(0, 0, 300, 100));
      await act(async () => resizes.forEach((resize) => resize()));
      await waitFor(() =>
        expect(renderer.transferFromImageBitmap).toHaveBeenCalledTimes(6),
      );
    });

    it("should drop the frame port from the state once the worker takes it", async () => {
      const recorder = canvasTest.record();
      canvasTest.stubHandoff([
        canvasTest.createGL().gl,
        recorder.lower2d.raw,
        recorder.upper2d.raw,
      ]);
      const { root } = renderCanvas("bitmap");
      await waitFor(() =>
        expect(findCanvas(root)?.state).toMatchObject({
          bootstrap: false,
          bootstrapped: true,
          framePort: undefined,
        }),
      );
    });

    it("should close the frame port when the worker has no WebGL", async () => {
      const ports = canvasTest.stubHandoff([null]);
      renderCanvas("bitmap");
      await screen.findByText("missing");
      expect(ports.map((p) => p.closed)).toEqual([true]);
    });
  });

  describe("wake", () => {
    it("should draw each component again when the window gains or loses focus", async () => {
      probeUpdated.mockClear();
      const recorder = canvasTest.record();
      installOffscreen([
        canvasTest.createGL().gl,
        recorder.upper2d.raw,
        recorder.lower2d.raw,
      ]);
      render(
        <Canvas.Canvas resizeDebounce={0}>
          <Drawn />
        </Canvas.Canvas>,
        { registry: { ...canvas.REGISTRY, [RenderProbe.TYPE]: RenderProbe } },
      );
      await waitFor(() => expect(probeUpdated).toHaveBeenCalled());
      await act(settle);
      const settled = probeUpdated.mock.calls.length;
      await act(settle);
      expect(probeUpdated).toHaveBeenCalledTimes(settled);
      act(() => {
        window.dispatchEvent(new Event("focus"));
      });
      await waitFor(() => expect(probeUpdated).toHaveBeenCalledTimes(settled + 1));
      act(() => {
        window.dispatchEvent(new Event("blur"));
      });
      await waitFor(() => expect(probeUpdated).toHaveBeenCalledTimes(settled + 2));
    });
  });

  describe("useGPUMissing", () => {
    it("should return false outside a canvas", () => {
      const { result } = renderHook(() => Canvas.useGPUMissing());
      expect(result.current).toBe(false);
    });

    it("should return false when the canvas gets a WebGL context", async () => {
      const recorder = canvasTest.record();
      installOffscreen([
        canvasTest.createGL().gl,
        recorder.upper2d.raw,
        recorder.lower2d.raw,
      ]);
      renderCanvas();
      expect(await screen.findByText("present")).toBeDefined();
    });

    it("should return true when the canvas gets no WebGL context", async () => {
      installOffscreen([null, null, null]);
      renderCanvas();
      expect(await screen.findByText("missing")).toBeDefined();
    });

    it("should drop the canvases from the state once the worker takes them", async () => {
      const recorder = canvasTest.record();
      installOffscreen([
        canvasTest.createGL().gl,
        recorder.upper2d.raw,
        recorder.lower2d.raw,
      ]);
      const { root } = renderCanvas();
      await waitFor(() =>
        expect(findCanvas(root)?.state).toMatchObject({
          bootstrap: false,
          bootstrapped: true,
          glCanvas: undefined,
          lower2dCanvas: undefined,
          upper2dCanvas: undefined,
        }),
      );
    });

    it("should stay true after a resize", async () => {
      installOffscreen([null, null, null]);
      vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockReturnValue(
        new DOMRect(0, 0, 200, 100),
      );
      renderCanvas();
      await screen.findByText("missing");
      await act(async () => {
        resizes.forEach((resize) => resize());
        await new Promise((resolve) => setTimeout(resolve, 10));
      });
      expect(screen.getByText("missing")).toBeDefined();
    });
  });
});
