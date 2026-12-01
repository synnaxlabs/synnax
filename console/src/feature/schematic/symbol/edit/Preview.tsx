// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/feature/schematic/symbol/edit/Edit.css";

import type { schematic } from "@synnaxlabs/client";
import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { Form } from "@synnaxlabs/lyra/form";
import { useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { Icon } from "@synnaxlabs/lyra/icon";
import { Text } from "@synnaxlabs/lyra/text";
import { Theming as Base } from "@synnaxlabs/lyra/theming";
import { Triggers } from "@synnaxlabs/lyra/triggers";
import { Schematic, Theming } from "@synnaxlabs/pluto";
import { bounds, type color, deep, dimensions, TimeSpan, type xy } from "@synnaxlabs/x";
import {
  type CSSProperties,
  type ReactElement,
  useEffect,
  useRef,
  useState,
} from "react";

import { FileDrop } from "@/feature/schematic/symbol/edit/FileDrop";
import { HandleOverlay } from "@/feature/schematic/symbol/edit/Handles";
import {
  FLATTENED_ZOOM_TRIGGERS,
  ZOOM_TRIGGERS,
} from "@/feature/schematic/symbol/edit/triggers";
import { Spec } from "@/feature/schematic/symbol/spec";
import { CSS } from "@/platform/css";

const path = Schematic.Symbol.formPath;

const ZOOM_OUT_TOOLTIP = (
  <Triggers.Text trigger={ZOOM_TRIGGERS.modes.out[0]} level="small">
    Zoom out
  </Triggers.Text>
);

const ZOOM_IN_TOOLTIP = (
  <Triggers.Text trigger={ZOOM_TRIGGERS.modes.in[0]} level="small">
    Zoom in
  </Triggers.Text>
);

const FIT_TOOLTIP = (
  <Triggers.Text trigger={ZOOM_TRIGGERS.modes.reset[0]} level="small">
    Fit drawing
  </Triggers.Text>
);

// The share of the preview that a fit drawing fills.
const FIT_SHARE = 0.6;

const MIN_ZOOM = 0.1;
const MAX_ZOOM = 5;
const ZOOM_STEP = 1.2;
const ZOOM_REPEAT = TimeSpan.milliseconds(70);

// gridSize returns the spacing of the canvas dots: five units of the drawing, doubled
// or halved until the dots sit 12 to 48 pixels apart.
const gridSize = (zoom: number): number => {
  let size = 5 * zoom;
  while (size < 12) size *= 2;
  while (size > 48) size /= 2;
  return size;
};

type Viewport = NonNullable<schematic.symbol.Spec["previewViewport"]>;

// A stored symbol can have no preview viewport, so the preview starts from this one.
const DEFAULT_VIEWPORT: Viewport = { zoom: 1, position: { x: 0, y: 0 } };

const SELECTED_CLASS = CSS.BEM("schematic", "svg-region", "selected");
const HOVERED_CLASS = CSS.BEM("schematic", "svg-region", "hovered");
const FOCUS_CLASS = CSS.BEM("schematic", "svg-region", "focus");
const FOCUSED_CLASS = CSS.BEM("schematic", "drawing", "focused");
const CONTROLS_CLASS = CSS.BE("symbol-editor", "controls");
const ZOOM_CLASS = CSS.BE("symbol-editor", "zoom");
const HANDLE_CLASS = CSS.BE("schematic", "handle-preview");
const LABEL_CLASS = CSS.BE("symbol-editor", "shape-label");
// LABEL_OFFSET keeps the label of a shape clear of the pointer.
const LABEL_OFFSET = { x: 12, y: 16 };
const BOXES_CLASS = CSS.BE("symbol-editor", "hit-boxes");
const BOX_CLASS = CSS.BE("symbol-editor", "hit-box");
const BOX_FOCUSED_CLASS = CSS.M("focused");
// A shape drawn smaller than HIT_SIZE pixels gets a box of that size, which the pointer
// picks as the shape. The box shows while the shape is in focus.
const HIT_SIZE = 10;
// A press that moves the pointer further than PAN_SLOP pixels pans, so it selects
// nothing.
const PAN_SLOP = 3;

/** Click is how a click on the canvas picks. */
export interface Click {
  /** detail counts the clicks of a double click, as a mouse event does. */
  detail: number;
  /** additive is true when a modifier key adds to the selection or takes from it. */
  additive: boolean;
}

const clickOf = (e: React.MouseEvent): Click => ({
  detail: e.detail,
  additive: e.shiftKey || e.metaKey || e.ctrlKey,
});

interface PreviewProps {
  /** value holds the state values. A state with no value draws at its default. */
  value: Schematic.Node.Custom.StateValues;
  /** unscoped draws only the looks of every state, with no state value in scope. */
  unscoped?: boolean;
  selectedHandle?: string;
  /** selected is a selector list of the selected shapes, which the preview marks. */
  selected?: string;
  /** hovered is a selector list of shapes that a list hover lights. */
  hovered?: string;
  /**
   * onShapeHover receives the selector of the part that holds the shape under the
   * pointer, or undefined.
   */
  onShapeHover?: (selector?: string) => void;
  /** onBackgroundClick receives a click on the canvas outside the drawing. */
  onBackgroundClick?: (click: Click) => void;
  /** onElementClick receives the selector of the name of the clicked shape. */
  onElementClick: (shape: string, click: Click) => void;
  /**
   * onShapeContextMenu receives a right click on the canvas, with the selector of the
   * name of the shape under the pointer, or null off the drawing.
   */
  onShapeContextMenu?: (shape: string | null, event: React.MouseEvent) => void;
  onContentsChange: (contents: string) => void;
  onHandleSelect: (handleKey: string) => void;
  onHandlePlace: (handleKey: string, position: { x: number; y: number }) => void;
}

interface DrawingProps {
  spec: schematic.symbol.Spec;
  value: Schematic.Node.Custom.StateValues;
  nodeColor: color.Crude;
  onMount: (drawing: SVGGElement) => void;
}

// Drawing renders inside the preview's theme provider, so its paints band in the
// preview theme.
const Drawing = ({ spec, value, nodeColor, onMount }: DrawingProps): ReactElement => {
  const paints = Schematic.Node.Custom.usePaints(spec, value, { nodeColor });
  const setDrawing = Schematic.Node.Custom.useRender({ spec, paints, onMount });
  return <g ref={setDrawing} />;
};

// useMark adds className to the shapes of drawing that selectors match.
const useMark = (drawing: Element | null, selectors: string, className: string) =>
  useEffect(() => {
    if (drawing == null || selectors === "") return;
    const shapes = Array.from(drawing.querySelectorAll(selectors));
    for (const el of shapes) el.classList.add(className);
    return () => {
      for (const el of shapes) el.classList.remove(className);
    };
  }, [drawing, selectors, className]);

export const Preview = ({
  value,
  unscoped = false,
  selectedHandle,
  selected = "",
  hovered = "",
  onShapeHover,
  onBackgroundClick,
  onElementClick,
  onShapeContextMenu,
  onContentsChange,
  onHandlePlace,
  onHandleSelect,
}: PreviewProps): ReactElement | null => {
  const containerRef = useRef<HTMLDivElement>(null);
  const [drawingEl, setDrawingEl] = useState<SVGGElement | null>(null);
  const svgWrapperRef = useRef<HTMLDivElement>(null);
  // State, not a ref: the theme provider takes the element as a prop, and a ref filled
  // after the first render would never re-render it into place.
  const [themeContainer, setThemeContainer] = useState<HTMLDivElement | null>(null);
  const spec = Form.useFieldValue(path.data);
  const viewport =
    Form.useFieldValue(path.data.previewViewport, { optional: true }) ??
    DEFAULT_VIEWPORT;
  const [isDragging, setIsDragging] = useState(false);
  const [dragStart, setDragStart] = useState({ x: 0, y: 0 });
  const { dark: isDark, colors } = Base.use();
  // The toggle holds until the app theme changes.
  const [darkMode, setDarkMode] = useState({ app: isDark, dark: isDark });
  if (darkMode.app !== isDark) setDarkMode({ app: isDark, dark: isDark });
  const isDarkMode = darkMode.dark;

  const [svg, setSVG] = useState<SVGSVGElement | null>(null);
  const form = Form.useContext();

  // A held chord steps on an interval, so a change reads the live viewport from the
  // form rather than the one captured when the hold started.
  const setViewport = (change: (current: Viewport) => Partial<Viewport>) => {
    const current =
      form.get(path.data.previewViewport, { optional: true })?.value ??
      DEFAULT_VIEWPORT;
    form.set(path.data.previewViewport, { ...current, ...change(current) });
  };

  // Fit zooms so the drawing fills a share of the preview, at its center. It reads the
  // size of the drawing itself, which a zoom still in transition does not change.
  const fit = () => {
    if (svg == null || themeContainer == null) return;
    const width = svg.width.baseVal.value;
    const height = svg.height.baseVal.value;
    if (width === 0 || height === 0) return;
    const room = themeContainer.getBoundingClientRect();
    const scale = Math.min(
      (room.width * FIT_SHARE) / width,
      (room.height * FIT_SHARE) / height,
    );
    form.set(path.data.previewViewport, {
      zoom: bounds.clamp({ lower: MIN_ZOOM, upper: MAX_ZOOM }, scale),
      position: { x: 0, y: 0 },
    });
  };

  // A drawing that opens at the default view fits the preview instead.
  const opened = useRef(false);
  useEffect(() => {
    if (opened.current || svg == null || themeContainer == null) return;
    opened.current = true;
    const stored = form.get(path.data.previewViewport, { optional: true })?.value;
    if (stored == null || deep.equal(stored, DEFAULT_VIEWPORT)) fit();
  }, [svg, themeContainer]);

  const stepZoom = (factor: number) =>
    setViewport(({ zoom }) => ({
      zoom: bounds.clamp({ lower: MIN_ZOOM, upper: MAX_ZOOM }, zoom * factor),
    }));

  const handleZoomIn = () => stepZoom(ZOOM_STEP);
  const handleZoomOut = () => stepZoom(1 / ZOOM_STEP);
  const handleFit = () => fit();

  const handleWheel = (e: React.WheelEvent) => {
    e.preventDefault();
    stepZoom(e.deltaY > 0 ? 0.9 : 1.1);
  };

  // Where the last press started, so a click that ends a Shift+drag pan picks nothing.
  const pressRef = useRef<xy.XY | null>(null);
  const panned = (e: React.MouseEvent): boolean =>
    pressRef.current != null &&
    Math.hypot(e.clientX - pressRef.current.x, e.clientY - pressRef.current.y) >
      PAN_SLOP;
  const handleMouseDown = (e: React.MouseEvent) => {
    pressRef.current = { x: e.clientX, y: e.clientY };
    if (e.button === 1 || (e.button === 0 && e.shiftKey)) {
      e.preventDefault();
      setIsDragging(true);
      setDragStart({
        x: e.clientX - viewport.position.x,
        y: e.clientY - viewport.position.y,
      });
    }
  };

  const boxesRef = useRef<HTMLDivElement>(null);
  // The shapes that own the boxes, in the order of the boxes.
  const boxedRef = useRef<Element[]>([]);
  const boxed = (target: Element): Element | undefined =>
    target.classList.contains(BOX_CLASS)
      ? boxedRef.current[Number((target as HTMLElement).dataset.index)]
      : undefined;
  // shapeAt returns the shape that a press on target picks, or null off the drawing.
  // The box of a small shape picks the shape, and the spans of a text pick the text.
  const shapeAt = (target: Element): Element | null => {
    const shape = boxed(target);
    if (shape != null) return shape;
    if (drawingEl == null || target === drawingEl || !drawingEl.contains(target))
      return null;
    return target.closest("text") ?? target;
  };

  // The shape under the pointer. Its label follows the pointer through a style write,
  // so a move renders only when the shape changes.
  const [pointed, setPointed] = useState<Element | null>(null);
  const held = pointed == null ? undefined : Spec.holding(spec.parts, pointed);
  const point = (shape: Element | null) => {
    if (shape === pointed) return;
    setPointed(shape);
    const selector =
      shape == null ? undefined : Spec.holding(spec.parts, shape)?.selector;
    if (selector !== held?.selector) onShapeHover?.(selector);
  };
  const labelRef = useRef<HTMLDivElement>(null);
  const handleMouseMove = (e: React.MouseEvent) => {
    if (isDragging)
      setViewport(() => ({
        position: { x: e.clientX - dragStart.x, y: e.clientY - dragStart.y },
      }));
    const box = themeContainer?.getBoundingClientRect();
    if (box != null && labelRef.current != null) {
      const { style } = labelRef.current;
      const x = e.clientX - box.left + LABEL_OFFSET.x;
      const y = e.clientY - box.top + LABEL_OFFSET.y;
      style.setProperty("--console-symbol-editor-label-x", `${x}px`);
      style.setProperty("--console-symbol-editor-label-y", `${y}px`);
    }
    point(isDragging ? null : shapeAt(e.target as Element));
  };

  const handleMouseUp = () => setIsDragging(false);
  const handleMouseLeave = () => {
    setIsDragging(false);
    point(null);
  };

  const repeat = useRef<ReturnType<typeof setInterval>>(null);
  const stopRepeat = () => {
    if (repeat.current == null) return;
    clearInterval(repeat.current);
    repeat.current = null;
  };
  useEffect(() => stopRepeat, [stopRepeat]);

  Triggers.use({
    triggers: FLATTENED_ZOOM_TRIGGERS,
    enabled: spec.drawing.markup.length > 0,
    callback: ({ triggers, stage }: Triggers.UseEvent) => {
      if (stage === "end") return stopRepeat();
      if (stage !== "start") return;
      const mode = Triggers.determineMode(ZOOM_TRIGGERS, triggers);
      if (mode === "reset") return handleFit();
      if (mode !== "in" && mode !== "out") return;
      const step = mode === "in" ? handleZoomIn : handleZoomOut;
      step();
      // A held chord keeps zooming, the way a held arrow key keeps scrolling.
      stopRepeat();
      repeat.current = setInterval(step, ZOOM_REPEAT.milliseconds);
    },
  });

  const onMount = (drawing: SVGGElement) => {
    setDrawingEl(drawing);
    const addInteractivity = (el: Element) => {
      if (!(el instanceof SVGElement) || el.tagName === "svg") return;
      el.classList.add(CSS.BEM("schematic", "svg-region", "hoverable"));
      // The CSS filter of a hover or a selection replaces the filter of the drawing.
      const own = el.style.filter || el.getAttribute("filter");
      el.style.removeProperty("filter");
      if (own != null && own !== "" && own !== "none")
        el.style.setProperty("--console-schematic-own-filter", own);
      if (
        el.tagName === "line" ||
        el.tagName === "polyline" ||
        (el.tagName === "path" && el.getAttribute("fill") === "none")
      ) {
        const originalStrokeWidth = el.getAttribute("stroke-width") || "1";
        el.setAttribute("data-original-stroke-width", originalStrokeWidth);
        const currentWidth = parseFloat(originalStrokeWidth);
        if (currentWidth < 5) {
          el.setAttribute("stroke-width", "5");
          el.style.strokeOpacity = "0.3";
        }
      }
      // The spans of a text are part of its shape.
      if (el.tagName !== "text") Array.from(el.children).forEach(addInteractivity);
    };
    Array.from(drawing.children).forEach(addInteractivity);
  };

  useMark(drawingEl, selected, SELECTED_CLASS);
  useMark(drawingEl, hovered, HOVERED_CLASS);
  // The hovered shapes, else the selected shapes, dim the shapes outside them.
  const focused = hovered !== "" ? hovered : selected;
  useMark(drawingEl, focused, FOCUS_CLASS);
  useEffect(() => {
    if (drawingEl == null || focused === "") return;
    drawingEl.classList.add(FOCUSED_CLASS);
    return () => drawingEl.classList.remove(FOCUSED_CLASS);
  }, [drawingEl, focused]);
  const focusedRef = useSyncedRef(focused);
  const markFocus = () => {
    const boxes = boxesRef.current;
    if (drawingEl == null || boxes == null) return;
    const shown = focusedRef.current;
    const inFocus = new Set<Element>(
      shown === "" ? [] : Schematic.Node.Region.graphics(drawingEl, [shown]),
    );
    boxedRef.current.forEach((el, i) =>
      boxes.children[i]?.classList.toggle(BOX_FOCUSED_CLASS, inFocus.has(el)),
    );
  };
  // The boxes zoom and pan with the drawing, so only a new drawing or the end of a zoom
  // draws them again.
  useEffect(() => {
    const boxes = boxesRef.current;
    const wrapper = svgWrapperRef.current;
    if (drawingEl == null || boxes == null || wrapper == null) return;
    const draw = () => {
      const origin = boxes.getBoundingClientRect();
      // A zoom in transition has not reached viewport.zoom yet.
      const { a: scale } = new DOMMatrixReadOnly(getComputedStyle(wrapper).transform);
      const small = Schematic.Node.Region.allGraphics(drawingEl)
        .map((el) => ({ el, b: el.getBoundingClientRect() }))
        .filter(({ b }) => b.width + b.height > 0)
        .filter(({ b }) => Math.max(b.width, b.height) < HIT_SIZE);
      boxedRef.current = small.map(({ el }) => el);
      boxes.replaceChildren(
        ...small.map(({ b }, i) => {
          const box = document.createElement("div");
          box.className = BOX_CLASS;
          box.dataset.index = String(i);
          const x = (b.left + b.width / 2 - origin.left) / scale;
          const y = (b.top + b.height / 2 - origin.top) / scale;
          box.style.setProperty("--console-symbol-editor-hit-x", `${x}px`);
          box.style.setProperty("--console-symbol-editor-hit-y", `${y}px`);
          return box;
        }),
      );
      markFocus();
    };
    const handleTransitionEnd = (e: TransitionEvent) => {
      if (e.target === wrapper) draw();
    };
    // The observer draws once when it starts, and again when the drawing resizes.
    const observer = new ResizeObserver(draw);
    observer.observe(boxes);
    wrapper.addEventListener("transitionend", handleTransitionEnd);
    return () => {
      observer.disconnect();
      wrapper.removeEventListener("transitionend", handleTransitionEnd);
      boxes.replaceChildren();
      boxedRef.current = [];
    };
  }, [drawingEl]);
  useEffect(markFocus, [drawingEl, focused]);

  // A click on a shape, or on the box of a small shape, picks the shape. A click on the
  // canvas outside the shapes, handles, and controls goes to onBackgroundClick.
  const handleClick = (e: React.MouseEvent) => {
    if (panned(e)) return;
    const target = e.target as Element;
    const shape = shapeAt(target);
    if (shape != null)
      return onElementClick(Schematic.Node.Region.nameOf(shape), clickOf(e));
    if (target instanceof SVGElement && target.tagName !== "svg") return;
    if (target.closest(`.${CONTROLS_CLASS}, .${HANDLE_CLASS}`) != null) return;
    onBackgroundClick?.(clickOf(e));
  };

  const handleContextMenu = (e: React.MouseEvent) => {
    const shape = shapeAt(e.target as Element);
    onShapeContextMenu?.(shape == null ? null : Schematic.Node.Region.nameOf(shape), e);
  };

  // A schematic node gives the node color, so the preview draws a sample of it.
  const nodeColor = colors.primary.z;
  const dims = Schematic.Node.Region.measure(spec.drawing.markup);

  const handleContentsChange = (contents: string, filename?: string) => {
    const processedSVG = Schematic.Node.Region.normalizeSVG(contents);
    if (containerRef.current == null) return;
    onContentsChange(processedSVG);

    if (filename != null && form.get(path.name).value === "")
      form.set(path.name, filename);

    const parser = new DOMParser();
    const svgDoc = parser.parseFromString(processedSVG, "image/svg+xml");
    const svgElement = svgDoc.documentElement as unknown as SVGElement;
    // The drawing keeps its own colors, so its parts need no looks.
    const parts = Schematic.Node.Region.extract(svgElement).map(
      ({ key, name, selectors }) => ({ key, name, selectors }),
    );
    form.set(path.data.parts, parts);
    form.set(path.data.looks, []);
  };

  const fileDropEnabled = spec.drawing.markup.length === 0;

  const boxesStyle = {
    "--console-symbol-editor-hit-size": `${HIT_SIZE}px`,
    "--console-symbol-editor-zoom": viewport.zoom,
  } as CSSProperties;

  const svgWrapperStyle = {
    transform:
      `translate(${viewport.position.x}px, ${viewport.position.y}px) ` +
      `scale(${viewport.zoom})`,
    transition: isDragging ? "none" : "transform 0.2s ease-out",
    cursor: isDragging ? "grabbing" : "default",
  };

  return (
    <FileDrop
      onContentsChange={handleContentsChange}
      grow={1}
      enabled={fileDropEnabled}
      style={
        {
          "--console-grid-size": `${gridSize(viewport.zoom)}px`,
          "--console-grid-x": `calc(50% + ${viewport.position.x}px)`,
          "--console-grid-y": `calc(50% + ${viewport.position.y}px)`,
        } as CSSProperties
      }
    >
      <Theming.Provider
        el={themeContainer}
        theme={Base.SYNNAX_THEMES[isDarkMode ? "synnaxDark" : "synnaxLight"]}
      >
        <Flex.Box
          ref={setThemeContainer}
          className={CSS.cls(
            CSS.B("schematic-preview-theme-container"),
            fileDropEnabled && CSS.M("hidden"),
          )}
          onWheel={handleWheel}
          onMouseDown={handleMouseDown}
          onMouseMove={handleMouseMove}
          onMouseUp={handleMouseUp}
          onMouseLeave={handleMouseLeave}
          onClick={handleClick}
          onContextMenu={handleContextMenu}
        >
          <Flex.Box
            ref={labelRef}
            className={CSS.cls(LABEL_CLASS, pointed == null && CSS.M("hidden"))}
          >
            <Text.Text level="small" weight={350} color={held == null ? 9 : undefined}>
              {held?.part.name ?? "No part"}
            </Text.Text>
          </Flex.Box>
          {spec.drawing.markup.length > 0 && (
            <Flex.Box
              x
              align="center"
              gap="small"
              role="toolbar"
              className={CONTROLS_CLASS}
            >
              <Text.Text level="small" color={9} className={ZOOM_CLASS}>
                {Math.round(viewport.zoom * 100)}%
              </Text.Text>
              <Button.Button
                size="small"
                onClick={() => setDarkMode({ app: isDark, dark: !isDarkMode })}
                tooltip={isDarkMode ? "Preview in light mode" : "Preview in dark mode"}
              >
                {isDarkMode ? <Icon.DarkMode /> : <Icon.LightMode />}
              </Button.Button>
              <Flex.Box pack x>
                <Button.Button
                  onClick={handleZoomOut}
                  size="small"
                  tooltip={ZOOM_OUT_TOOLTIP}
                >
                  <Icon.Subtract />
                </Button.Button>
                <Button.Button
                  onClick={handleZoomIn}
                  size="small"
                  tooltip={ZOOM_IN_TOOLTIP}
                >
                  <Icon.Add />
                </Button.Button>
                <Button.Button onClick={handleFit} size="small" tooltip={FIT_TOOLTIP}>
                  <Icon.Expand />
                </Button.Button>
              </Flex.Box>
            </Flex.Box>
          )}
          <Flex.Box
            center
            ref={svgWrapperRef}
            className={CSS.B("schematic-preview-svg-wrapper")}
            style={svgWrapperStyle}
          >
            <div className={CSS.B("schematic-preview-svg-wrapper-inner")}>
              <HandleOverlay
                handles={spec.handles}
                selectedHandle={selectedHandle}
                svg={svg}
                onSelect={onHandleSelect}
                onDrag={onHandlePlace}
              />
              <div ref={containerRef} className={CSS.B("preview")}>
                {dims != null && (
                  <svg
                    ref={setSVG}
                    className={Schematic.Node.Custom.DRAWING_CLASS}
                    xmlns="http://www.w3.org/2000/svg"
                    viewBox={dimensions.svgViewBox(dims)}
                    {...dimensions.scale(
                      dims,
                      Schematic.Node.Primitive.resolveScale(spec.scale),
                    )}
                  >
                    <Drawing
                      spec={
                        unscoped
                          ? { ...spec, looks: spec.looks.filter((l) => l.when == null) }
                          : spec
                      }
                      value={value}
                      nodeColor={nodeColor}
                      onMount={onMount}
                    />
                  </svg>
                )}
              </div>
              <div ref={boxesRef} className={BOXES_CLASS} style={boxesStyle} />
            </div>
          </Flex.Box>
        </Flex.Box>
      </Theming.Provider>
    </FileDrop>
  );
};
