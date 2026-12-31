// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { schematic } from "@synnaxlabs/client";
import { useInitializerRef, useSyncedRef } from "@synnaxlabs/lyra/hooks";
import { color } from "@synnaxlabs/x";
import { type RefCallback, useLayoutEffect, useRef } from "react";

import { CSS } from "@/css";
import type { Cycle } from "@/schematic/node/common/custom/builtin";
import {
  CycleMotion,
  Motion,
  type MotionParams,
  moves,
} from "@/schematic/node/common/custom/motion";
import type { Paint } from "@/schematic/node/common/custom/paint";
import { Region } from "@/schematic/node/common/region";

const ORIGINAL_FILL_ATTRIBUTE = "data-original-fill";
const ORIGINAL_DISPLAY_ATTRIBUTE = "data-original-display";
const SVG_NAMESPACE = "http://www.w3.org/2000/svg";
const XMLNS_NAMESPACE = "http://www.w3.org/2000/xmlns/";
// Primitive.SVG sizes the drawing, and the symbol CSS overrides the fill and stroke of
// the root, so these root attributes stay behind.
const ROOT_ONLY_ATTRIBUTES = new Set([
  "width",
  "height",
  "viewBox",
  "x",
  "y",
  "preserveAspectRatio",
  "fill",
  "stroke",
]);

const iterElements = (
  paints: Paint[],
  drawing: Element,
  fn: (el: SVGElement, paint: Paint) => void,
) => {
  for (const paint of paints) {
    const elements =
      paint.selectors == null
        ? Region.allGraphics(drawing)
        : Region.graphics(drawing, paint.selectors);
    for (const el of elements) fn(el, paint);
  }
};

// Paint colors arrive in the theme band, so the stroke takes the color as it is.
const setStroke = (el: SVGElement, strokeColor: color.Color | undefined) => {
  if (strokeColor == null) el.style.removeProperty("stroke");
  else el.style.setProperty("stroke", color.hex(strokeColor));
};

const setFill = (el: SVGElement, fillColor: color.Color | undefined) => {
  // An empty original marks an element with no fill of its own, such as a <use>.
  const original =
    el.getAttribute(ORIGINAL_FILL_ATTRIBUTE) ?? el.getAttribute("fill") ?? "";
  el.setAttribute(ORIGINAL_FILL_ATTRIBUTE, original);
  if (fillColor != null) el.setAttribute("fill", color.hex(fillColor));
  else if (original === "") el.removeAttribute("fill");
  else el.setAttribute("fill", original);
};

// The drawing can store an inline display, such as a part that its markup hides, so a
// paint that goes puts that display back.
const originalDisplay = (el: SVGElement): string => {
  const original = el.getAttribute(ORIGINAL_DISPLAY_ATTRIBUTE) ?? el.style.display;
  el.setAttribute(ORIGINAL_DISPLAY_ATTRIBUTE, original);
  return original;
};

const setDisplay = (el: SVGElement, display: string) => {
  if (display === "") el.style.removeProperty("display");
  else el.style.setProperty("display", display);
};

const setHidden = (el: SVGElement, hidden: boolean) => {
  originalDisplay(el);
  setDisplay(el, hidden ? "none" : "");
};

const clearPaint = (el: SVGElement) => {
  setStroke(el, undefined);
  setFill(el, undefined);
  setDisplay(el, originalDisplay(el));
};

const isStoredStrokeHidden = (el: Element): boolean => {
  const stroke = el.getAttribute("stroke");
  if (stroke == null) return false;
  if (stroke === "none") return true;
  const parsed = color.colorZ.safeParse(stroke);
  return parsed.success && color.opacity(parsed.data) === 0;
};

// A whole-drawing stroke skips a shape whose markup hides its stroke. A part stroke
// does not.
const strokeOf = (
  el: Element,
  { stroke, selectors }: Paint,
): color.Color | undefined =>
  stroke == null || (selectors == null && isStoredStrokeHidden(el))
    ? undefined
    : stroke;

// A later paint wins on each field that it sets.
const applyPaints = (drawing: Element, paints: Paint[], prevPaints: Paint[]) => {
  iterElements(prevPaints, drawing, clearPaint);
  iterElements(paints, drawing, (el, paint) => {
    const stroke = strokeOf(el, paint);
    if (stroke != null) setStroke(el, stroke);
    if (paint.fill != null) setFill(el, paint.fill);
    if (paint.hidden != null) setHidden(el, paint.hidden);
  });
};

/** RenderMotion moves the parts of a drawing by its looks, or by a cycle. */
export interface RenderMotion extends MotionParams {
  cycle?: Cycle;
}

export interface UseRenderParams {
  spec?: schematic.symbol.Spec;
  /** paints are the paints that the drawing shows, from usePaints. */
  paints?: Paint[];
  /** Called with the <g> that holds the drawing each time the drawing mounts. */
  onMount?: (drawing: SVGGElement) => void;
  /** Marks markup that ships with Pluto, which mounts without the sanitizer. */
  builtin?: boolean;
  /** motion moves the parts of the drawing. With none, nothing moves. */
  motion?: RenderMotion;
  /**
   * mirrored turns each text of the drawing back, for a drawing that a parent flips
   * across its vertical axis.
   */
  mirrored?: boolean;
}

interface RenderState {
  drawing: SVGGElement | null;
  // The markup of the mounted drawing, or of markup that failed to parse.
  prevSvg: string | undefined;
  // The paints on the drawing, so the next paints can undo them.
  prevPaints: Paint[];
  motion: Motion | CycleMotion | null;
}

const NO_PAINTS: Paint[] = [];

const createRenderState = (): RenderState => ({
  drawing: null,
  prevSvg: undefined,
  prevPaints: NO_PAINTS,
  motion: null,
});

const stopMotion = (state: RenderState) => {
  state.motion?.stop();
  state.motion = null;
};

const applyMotion = (
  spec: schematic.symbol.Spec,
  params: RenderMotion | undefined,
  state: RenderState,
) => {
  const { drawing } = state;
  if (drawing == null) return;
  const cycle = params?.cycle;
  if (
    params == null ||
    state.motion?.loop !== params.loop ||
    (state.motion instanceof CycleMotion ? state.motion.cycle : undefined) !== cycle
  )
    stopMotion(state);
  if (params == null) return;
  if (state.motion == null && cycle != null)
    state.motion = new CycleMotion(params.loop, drawing, cycle);
  if (state.motion == null) {
    if (!spec.looks.some(moves)) return;
    const box = Region.measure(spec.drawing.markup);
    if (box == null) return;
    state.motion = new Motion(params.loop, drawing, box);
  }
  state.motion.update(spec, params);
};

/**
 * @returns whether svg is markup the renderer can mount. See {@link Region.measure}.
 */
export const isValidSVG = (svg: string): boolean => Region.measure(svg) != null;

// Motion writes these as presentation attributes, which inline declarations outrank.
const MOTION_PROPERTIES = ["opacity", "stroke-dashoffset"];

const moveMotionStyles = (drawing: SVGGElement) => {
  for (const el of [drawing, ...drawing.querySelectorAll<SVGElement>("[style]")])
    for (const property of MOTION_PROPERTIES) {
      const value = el.style.getPropertyValue(property);
      if (value === "") continue;
      el.setAttribute(property, value);
      el.style.removeProperty(property);
    }
};

// buildDrawing moves the contents of root into one new <g> in the host. The <g> takes
// the other root attributes, such as stroke-width. The caller re-applies state colors
// and stroke scaling afterwards.
const buildDrawing = (
  host: Element,
  state: RenderState,
  root: SVGSVGElement,
  onMount?: (drawing: SVGGElement) => void,
) => {
  stopMotion(state);
  state.drawing?.remove();
  const drawing = root.ownerDocument.createElementNS(SVG_NAMESPACE, "g");
  for (const { namespaceURI, name, value } of Array.from(root.attributes))
    if (namespaceURI !== XMLNS_NAMESPACE && !ROOT_ONLY_ATTRIBUTES.has(name))
      drawing.setAttributeNS(namespaceURI, name, value);
  // The view box of the host starts at zero, so the drawing moves its own view box
  // there.
  const { x, y } = Region.origin(root);
  if (x !== 0 || y !== 0) {
    const shift = `translate(${-x} ${-y})`;
    const own = drawing.getAttribute("transform");
    drawing.setAttribute("transform", own == null ? shift : `${own} ${shift}`);
  }
  while (root.firstChild != null) drawing.appendChild(root.firstChild);
  moveMotionStyles(drawing);
  host.appendChild(drawing);
  state.drawing = drawing;
  onMount?.(drawing);
};

const TEXT_CLASS = CSS.BE("symbol", "text");

// A text turns back inside a group of its own, because the CSS transform that turns it
// would replace the transform of the text, which places it and which motion writes.
const applyMirrored = (drawing: SVGGElement, mirrored: boolean) => {
  if (!mirrored) {
    for (const group of drawing.querySelectorAll(`.${TEXT_CLASS}`))
      group.replaceWith(...group.childNodes);
    return;
  }
  for (const text of Region.allGraphics(drawing)) {
    if (text.localName !== "text" || text.parentElement?.classList.contains(TEXT_CLASS))
      continue;
    const group = drawing.ownerDocument.createElementNS(SVG_NAMESPACE, "g");
    group.classList.add(TEXT_CLASS);
    text.replaceWith(group);
    group.appendChild(text);
  }
};

const applyStrokeScaled = (drawing: Element, strokeScaled: boolean) => {
  const pathElements = drawing.querySelectorAll(
    "path, circle, rect, line, ellipse, polygon, polyline",
  );
  if (!strokeScaled) {
    for (const el of pathElements)
      el.setAttribute("vector-effect", "non-scaling-stroke");
  } else for (const el of pathElements) el.removeAttribute("vector-effect");
};

const runRender = (host: Element, params: UseRenderParams, state: RenderState) => {
  const {
    spec,
    paints = NO_PAINTS,
    onMount,
    builtin = false,
    mirrored = false,
  } = params;
  if (spec == null) return;
  const { markup } = spec.drawing;
  if (state.prevSvg !== markup) {
    state.prevSvg = markup;
    state.prevPaints = NO_PAINTS;
    const root = builtin ? Region.parseTrusted(markup) : Region.parseSVG(markup);
    if (root == null) {
      stopMotion(state);
      state.drawing?.remove();
      state.drawing = null;
      return;
    }
    buildDrawing(host, state, root, onMount);
  }
  const { drawing } = state;
  // Markup that failed to parse mounts nothing until it changes.
  if (drawing == null) return;
  applyPaints(drawing, paints, state.prevPaints);
  state.prevPaints = paints;
  applyStrokeScaled(drawing, spec.strokeScaled);
  applyMirrored(drawing, mirrored);
  applyMotion(spec, params.motion, state);
};

/**
 * useRender returns a ref callback that mounts the drawing of a custom symbol into the
 * element it attaches to, as one <g>, and keeps its paints and strokes applied.
 * Attach it inside an <svg> that sizes and turns the drawing, such as Primitive.SVG.
 * The returned callback is stable across renders. When the element detaches, the
 * drawing is removed and internal state is cleared so the next attach re-creates it
 * cleanly (including after a Missing→Resolved→Missing→Resolved cycle and under
 * StrictMode's simulated remount). The drawing updates when a param it draws changes
 * identity, so copy the spec on change and never change it in place.
 */
export const useRender = (params: UseRenderParams): RefCallback<Element> => {
  const { spec, paints, motion, mirrored } = params;
  const hostRef = useRef<Element | null>(null);
  const paramsRef = useSyncedRef(params);
  const stateRef = useInitializerRef<RenderState>(createRenderState);

  useLayoutEffect(() => {
    if (hostRef.current != null)
      runRender(hostRef.current, paramsRef.current, stateRef.current);
  }, [paramsRef, stateRef, spec?.drawing.markup, spec?.strokeScaled, paints, mirrored]);

  useLayoutEffect(() => {
    const { spec, motion } = paramsRef.current;
    if (spec != null) applyMotion(spec, motion, stateRef.current);
  }, [
    paramsRef,
    stateRef,
    spec?.looks,
    spec?.parts,
    spec?.states,
    spec?.drawing,
    motion,
  ]);

  return (el) => {
    if (el == null) {
      stopMotion(stateRef.current);
      stateRef.current.drawing?.remove();
      stateRef.current = createRenderState();
      hostRef.current = null;
      return;
    }
    hostRef.current = el;
    runRender(el, paramsRef.current, stateRef.current);
  };
};
