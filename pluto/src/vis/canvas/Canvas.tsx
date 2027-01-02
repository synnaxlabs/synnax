// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/vis/canvas/Canvas.css";

import {
  useCombinedRefs,
  useResize,
  type UseResizeHandler,
  type UseResizeOpts,
} from "@synnaxlabs/lyra/hooks";
import { box, type CrudeTimeSpan, runtime, TimeSpan } from "@synnaxlabs/x";
import {
  type CanvasHTMLAttributes,
  createContext,
  type DetailedHTMLProps,
  type ReactElement,
  type Ref,
  type RefCallback,
  use,
  useEffect,
  useImperativeHandle,
  useRef,
} from "react";
import type { z } from "zod";

import { Aether } from "@/aether";
import { CSS } from "@/css";
import { canvas } from "@/vis/canvas/aether";
import { Pointer, useToCanvas } from "@/vis/canvas/Pointer";
import type { render } from "@/vis/render";

type State = z.infer<typeof canvas.canvasStateZ>;

type HTMLDivProps = DetailedHTMLProps<
  CanvasHTMLAttributes<HTMLDivElement>,
  HTMLDivElement
>;

// The render context needs an OS, so a user agent that names none draws as Windows.
const getOS = (): runtime.OS => runtime.getOS() ?? "Windows";

const ZERO_PROPS = { region: box.ZERO, dpr: 1, os: getOS() };

interface Canvases extends Record<render.CanvasVariant, HTMLCanvasElement | null> {
  bootstrapped: boolean;
}

const ZERO_CANVASES: Canvases = {
  gl: null,
  lower2d: null,
  upper2d: null,
  overlay2d: null,
  bootstrapped: false,
};

/**
 * How the worker hands its frames to the page. In "canvas", the worker draws on the
 * page's canvases. In "bitmap", it posts each frame as bitmaps, for browsers that crash
 * when a worker draws on a page's canvas.
 */
export type Handoff = "canvas" | "bitmap";

const VARIANTS: render.CanvasVariant[] = ["gl", "lower2d", "upper2d", "overlay2d"];

const receiveFrames = (
  els: Record<render.CanvasVariant, HTMLCanvasElement | null>,
  port: MessagePort,
): void => {
  const targets = VARIANTS.flatMap((variant) => {
    const el = els[variant];
    if (el == null) return [];
    const ctx = el.getContext("bitmaprenderer");
    if (ctx == null) throw new Error("Could not get bitmap renderer context");
    return [{ variant, el, ctx }];
  });
  port.onmessage = ({ data }: MessageEvent<render.Frame>) => {
    targets.forEach(({ variant, el, ctx }) => {
      const bitmap = data[variant];
      if (bitmap == null) return;
      if (el.width !== bitmap.width) el.width = bitmap.width;
      if (el.height !== bitmap.height) el.height = bitmap.height;
      ctx.transferFromImageBitmap(bitmap);
    });
    // The worker posts no other frame until it gets this acknowledgement.
    port.postMessage(null);
  };
};

const Context = createContext(false);
Context.displayName = "Canvas.Context";

/** @returns true when the enclosing canvas has no GPU to draw visualizations with. */
export const useGPUMissing = (): boolean => use(Context);

const withRegion = (p: State, region: box.Box): State => ({
  ...p,
  region,
  dpr: window.devicePixelRatio,
  os: getOS(),
});

const DEFAULT_RESIZE_DEBOUNCE = TimeSpan.milliseconds(100);

/** Ref handle exposed by Canvas for imperative access. */
export interface CanvasRef {
  /**
   * Turns render stats on or off, and returns what they recorded. Stats stay off until
   * a call turns them on. Returns null before the canvas can draw.
   */
  renderStats: (options: RenderStatsOptions) => Promise<render.StatsReport | null>;
}

export interface RenderStatsOptions {
  enabled?: boolean;
  /** Clears the stats after the read. */
  reset?: boolean;
}

export interface CanvasProps extends Omit<HTMLDivProps, "ref"> {
  resizeDebounce?: CrudeTimeSpan;
  /** Read once, when the canvas mounts. Defaults to "canvas". */
  handoff?: Handoff;
  /**
   * When false, the canvas has only its 2D canvases, and a line plot in it throws.
   * Browsers keep only a few WebGL contexts, and drop the oldest for a new one, so a
   * canvas that opens over another sets this. Read once, when the canvas mounts.
   * Defaults to true.
   */
  webgl?: boolean;
  ref?: Ref<CanvasRef>;
}

export const Canvas = ({
  children,
  resizeDebounce: debounce = DEFAULT_RESIZE_DEBOUNCE,
  handoff = "canvas",
  webgl = true,
  className,
  ref,
  ...rest
}: CanvasProps): ReactElement => {
  const [{ path }, { bootstrapped, gpuMissing, dpr }, setState, methods] = Aether.use({
    type: canvas.Canvas.TYPE,
    schema: canvas.canvasStateZ,
    methods: canvas.canvasMethodsZ,
    initialState: { ...ZERO_PROPS, webgl },
  });
  useImperativeHandle(ref, () => ({ renderStats: methods.renderStats }), [
    methods.renderStats,
  ]);

  const canvases = useRef<Canvases>({ ...ZERO_CANVASES });

  // The canvases and the port are detached once sent, so the state must not hold them
  // after the worker takes them: a create sent again would fail to clone them.
  useEffect(() => {
    if (!bootstrapped) return;
    setState((p) => ({
      ...p,
      bootstrap: false,
      glCanvas: undefined,
      lower2dCanvas: undefined,
      upper2dCanvas: undefined,
      overlay2dCanvas: undefined,
      framePort: undefined,
    }));
  }, [bootstrapped]);

  const initialResizeComplete = useRef(false);

  const handleResize = (region: box.Box) => {
    if (canvases.current.bootstrapped) {
      setState((p) => withRegion(p, region));
      initialResizeComplete.current = true;
    }
  };

  const elRef = useRef<HTMLDivElement | null>(null);
  const resizeRef = useResize(handleResize, { debounce });
  const combinedElRef = useCombinedRefs(elRef, resizeRef);

  useEffect(() => {
    // The device pixel ratio changes when the user moves the window to another display.
    const handleChange = (): void => {
      if (
        window.devicePixelRatio === dpr ||
        !canvases.current.bootstrapped ||
        elRef.current == null
      )
        return;
      // Construct the region here, as this callback can race the `useResize` callback
      // and leave a stale region in state.
      setState((p) => withRegion(p, box.construct(elRef.current ?? box.ZERO)));
    };
    const query = window.matchMedia(`(resolution: ${window.devicePixelRatio}dppx)`);
    query.addEventListener("change", handleChange, { once: true });
    return () => query.removeEventListener("change", handleChange);
  }, [dpr]);

  // A focus or blur draws again to wake sleeping render contexts.
  useEffect(() => {
    const handler = () => {
      if (canvases.current.bootstrapped) methods.wake();
    };
    window.addEventListener("focus", handler);
    window.addEventListener("blur", handler);
    return () => {
      window.removeEventListener("focus", handler);
      window.removeEventListener("blur", handler);
    };
  }, [methods]);

  const refCallback = (el: HTMLCanvasElement | null) => {
    if (el == null) return;

    if (el.className.includes("gl")) canvases.current.gl = el;
    else if (el.className.includes("upper2d")) canvases.current.upper2d = el;
    else if (el.className.includes("overlay2d")) canvases.current.overlay2d = el;
    else canvases.current.lower2d = el;
    const { gl, lower2d, upper2d, overlay2d, bootstrapped } = canvases.current;

    if (lower2d == null || upper2d == null || overlay2d == null || bootstrapped) return;
    if (webgl && gl == null) return;

    canvases.current.bootstrapped = true;
    const base = {
      bootstrap: true,
      region: box.construct(lower2d),
      dpr: window.devicePixelRatio,
      os: getOS(),
    };
    if (handoff === "bitmap") {
      const { port1, port2 } = new MessageChannel();
      receiveFrames({ gl, lower2d, upper2d, overlay2d }, port1);
      setState((p) => ({ ...p, ...base, framePort: port2 }), [port2]);
      return;
    }
    const glCanvas = gl?.transferControlToOffscreen();
    const upper2dCanvas = upper2d.transferControlToOffscreen();
    const lower2dCanvas = lower2d.transferControlToOffscreen();
    const overlay2dCanvas = overlay2d.transferControlToOffscreen();
    const canvases2D = [upper2dCanvas, lower2dCanvas, overlay2dCanvas];
    setState(
      (p) => ({
        ...p,
        ...base,
        glCanvas,
        upper2dCanvas,
        lower2dCanvas,
        overlay2dCanvas,
      }),
      glCanvas == null ? canvases2D : [glCanvas, ...canvases2D],
    );
  };

  return (
    <div
      ref={combinedElRef}
      className={CSS.cls(CSS.B("canvas-container"), className)}
      {...rest}
    >
      <canvas
        ref={refCallback}
        className={CSS.cls(CSS.B("canvas"), CSS.BM("canvas", "lower2d"))}
      />
      {webgl && (
        <canvas
          ref={refCallback}
          className={CSS.cls(CSS.B("canvas"), CSS.BM("canvas", "gl"))}
        />
      )}
      <canvas
        ref={refCallback}
        className={CSS.cls(CSS.B("canvas"), CSS.BM("canvas", "upper2d"))}
      />
      <canvas
        ref={refCallback}
        className={CSS.cls(CSS.B("canvas"), CSS.BM("canvas", "overlay2d"))}
      />
      <Context value={gpuMissing}>
        <Aether.Composite path={path}>
          {bootstrapped && <Pointer container={elRef}>{children}</Pointer>}
        </Aether.Composite>
      </Context>
    </div>
  );
};

/**
 * Calls handler with the box of an element in the pixels of the canvas that holds it,
 * each time that box changes size.
 * @returns a ref callback for the element.
 * @throws {Error} if no {@link Canvas} is above the caller.
 */
export const useRegion = (
  handler: UseResizeHandler,
  opts?: UseResizeOpts,
): RefCallback<HTMLDivElement> => {
  const toCanvas = useToCanvas();
  return useResize(
    (b, el) => handler(box.construct(toCanvas(box.topLeft(b)), box.dims(b)), el),
    opts,
  );
};
