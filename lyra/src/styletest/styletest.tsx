// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement, ReactNode } from "react";
import { afterEach, beforeAll, beforeEach } from "vitest";
import { userEvent } from "vitest/browser";
import { render, type RenderResult } from "vitest-browser-react";

import { Theming } from "@/theming";

// Every host sets border-box on every element (console/src/app/App.css), and Lyra's
// layout depends on it.
const HOST_RULES = "* { box-sizing: border-box; }";

// A spec reads a computed style at once, so a transition would leave it mid-way.
const MOTION_RULES =
  "*, *::before, *::after { transition: none !important; animation: none !important; }";

const MOTION_ATTRIBUTE = "data-styletest-motion";

const PARKED_KEY = "__styletestPointerParked";

interface Position {
  x: number;
  y: number;
}

interface PointerPage extends Window {
  [PARKED_KEY]?: Position;
}

// WebKit runs the reactions of a promise that it settles outside a script, such as a
// read of a Blob or a fetch body, only when the next script ends. When that script is
// a ResizeObserver callback, a render that the reactions start resizes elements that
// the observers measured, and WebKit reports a ResizeObserver loop. The callbacks of a
// frame run before its observers, so a callback in each frame runs the reactions
// before layout. It holds the browser's own requestAnimationFrame, so fake timers do
// not stop it.
const runReactionsBeforeObservers = (): void => {
  const requestFrame = window.requestAnimationFrame.bind(window);
  const run = (): void => {
    requestFrame(run);
  };
  requestFrame(run);
};

// The browser loads a font only when text first uses it, and draws that text in a
// fallback font until then. The late swap would move the layout during a spec.
const loadFonts = async (): Promise<void> => {
  const { family, codeFamily } = Theming.SYNNAX_LIGHT.typography;
  await Promise.all([family, codeFamily].map((f) => document.fonts.load(`1em ${f}`)));
};

/**
 * Prepares the document for style specs. Call it once from a Vitest browser setup file.
 */
export const setupBrowser = (): void => {
  const host = document.createElement("style");
  host.textContent = HOST_RULES;
  const motion = document.createElement("style");
  motion.setAttribute(MOTION_ATTRIBUTE, "");
  motion.textContent = MOTION_RULES;
  document.head.append(host, motion);
  runReactionsBeforeObservers();
  beforeAll(loadFonts);
  // The pointer stays where a spec left it, so the next spec's element would render
  // hovered. WebKit answers a hover only after its next frame and can draw none for
  // seconds, so the pointer moves only when a spec moved it. The pointer also stays
  // between spec files, and the top window, which outlives the frame of each file,
  // tells the next file where it is parked. A hover waits on the Vitest server, which a
  // cold module load of another page can hold for longer than the hook timeout. When
  // the element under the parked pointer changes, WebKit sends a pointerout from the
  // parked position, so an event there does not count as a move.
  const page: PointerPage = window.top ?? window;
  let pointerMoved = page[PARKED_KEY] == null;
  let pointerAt: Position | undefined;
  const onPointer = (e: Event): void => {
    if (!e.isTrusted || !(e instanceof PointerEvent)) return;
    pointerAt = { x: e.clientX, y: e.clientY };
    const parkedAt = page[PARKED_KEY];
    // Browsers can round the coordinates of a pointer event to whole pixels.
    const atParked =
      parkedAt != null &&
      Math.abs(parkedAt.x - pointerAt.x) <= 1 &&
      Math.abs(parkedAt.y - pointerAt.y) <= 1;
    if (pointerMoved || atParked) return;
    pointerMoved = true;
    page[PARKED_KEY] = undefined;
  };
  for (const type of ["pointermove", "pointerdown", "pointerout"])
    window.addEventListener(type, onPointer, { capture: true });
  let spec = 0;
  beforeEach(() => {
    spec++;
  });
  afterEach(async () => {
    if (!pointerMoved) return;
    const parked = spec;
    pointerAt = undefined;
    const corner = document.createElement("div");
    // The id keeps the selector of the hover unique while a late render adds elements.
    corner.id = "styletest-corner";
    corner.style.cssText =
      "position: fixed; right: 0; bottom: 0; width: 1px; height: 1px";
    document.body.appendChild(corner);
    const box = corner.getBoundingClientRect();
    try {
      await userEvent.hover(corner, { force: true });
    } finally {
      corner.remove();
    }
    // WebKit can draw no frames for seconds after the first pointer move, and a forced
    // hover does not wait for them. The next spec then waits on a frame that is late.
    await scheduler.nextFrame();
    // A park that outlives its hook timeout ends during a later spec.
    if (spec !== parked) return;
    pointerMoved = false;
    // A hover to where the pointer already is can send no event. The hover then goes
    // to the center of the corner.
    page[PARKED_KEY] = pointerAt ?? {
      x: box.left + box.width / 2,
      y: box.top + box.height / 2,
    };
  });
};

const Themed = ({ children }: PropsWithChildren): ReactElement => (
  <Theming.Provider theme={Theming.SYNNAX_LIGHT}>{children}</Theming.Provider>
);

/**
 * Renders the element in a real browser under the light theme, which sets every theme
 * token on the document root, as the Console does.
 */
export const renderThemed = (element: ReactNode): Promise<RenderResult> =>
  render(element, { wrapper: Themed });

/**
 * @returns the computed value of a CSS property set to the value, such as a theme
 * token. Compare it with a computed style, so that a spec pins which token applies and
 * not the token's current value.
 */
export const resolve = (value: string, property: string = "color"): string => {
  const probe = document.createElement("div");
  probe.style.setProperty(property, value);
  document.body.appendChild(probe);
  const computed = getComputedStyle(probe).getPropertyValue(property);
  probe.remove();
  return computed;
};

/** How strongly a drop target shows that it can take the current drag. */
export type DropHighlight = "none" | "light" | "strong";

/**
 * @returns the drop highlight that the element shows, as an overlay or as a tint over
 * its own fill.
 * @throws {Error} if the theme does not tell the light and strong highlights apart.
 */
export const dropHighlight = (el: Element): DropHighlight => {
  const light = resolve("var(--haul-background)", "background-color");
  const strong = resolve("var(--haul-over-background)", "background-color");
  if (light === strong) throw new Error("the drop highlight tokens are not set");
  const fills = [getComputedStyle(el, "::before"), getComputedStyle(el)].flatMap(
    (s) => [
      s.getPropertyValue("background-color"),
      s.getPropertyValue("background-image"),
    ],
  );
  if (fills.some((f) => f.includes(strong))) return "strong";
  if (fills.some((f) => f.includes(light))) return "light";
  return "none";
};

/** @returns the computed value of a CSS property on the element. */
export const computed = (el: Element, property: string): string =>
  getComputedStyle(el).getPropertyValue(property);

/**
 * Resolves once a floating dialog shows. The frame shows it only once a resize
 * observation places it, and WebKit can draw no frame, and so observe nothing, for
 * longer than a poll waits. Only the spec timeout limits the wait.
 */
export const placed = async (dialog: Element): Promise<void> => {
  while (computed(dialog, "opacity") !== "1") await scheduler.nextFrame();
};

/** A text treatment: Inter, Inter with tabular digits, or monospace. */
export type Treatment = "prose" | "numeric" | "code";

/**
 * @returns the text treatment the element renders with.
 * @throws {Error} if the theme sets one font for prose and code, or if the element
 * uses neither.
 */
export const treatment = (el: Element): Treatment => {
  const prose = resolve("var(--pluto-font-family)", "font-family");
  const code = resolve("var(--pluto-code-font-family)", "font-family");
  if (prose === code) throw new Error("The theme sets one font for prose and code");
  const family = computed(el, "font-family");
  if (family === code) return "code";
  if (family !== prose) throw new Error(`Unknown font family ${family}`);
  return computed(el, "font-variant-numeric") === "tabular-nums" ? "numeric" : "prose";
};

/** @returns the rendered height of the element in pixels. */
export const height = (el: Element): number => el.getBoundingClientRect().height;

const motionSheet = (): CSSStyleSheet => {
  const sheet = document.head.querySelector<HTMLStyleElement>(
    `style[${MOTION_ATTRIBUTE}]`,
  )?.sheet;
  if (sheet == null) throw new Error("setupBrowser has not run");
  return sheet;
};

/**
 * Runs fn with transitions and animations on, so that it can read the motion an element
 * declares.
 * @throws {Error} if {@link setupBrowser} has not run.
 */
export const withMotion = <T,>(fn: () => T): T => {
  const sheet = motionSheet();
  sheet.disabled = true;
  try {
    return fn();
  } finally {
    sheet.disabled = false;
  }
};

/**
 * Runs fn with transitions and animations on until the promise it returns settles, so
 * that it can read motion across frames.
 * @throws {Error} if {@link setupBrowser} has not run.
 */
export const withMotionAsync = async <T,>(fn: () => Promise<T>): Promise<T> => {
  const sheet = motionSheet();
  sheet.disabled = true;
  try {
    return await fn();
  } finally {
    sheet.disabled = false;
  }
};

/** Runs fn while the body turns selection off, as the Console does. */
export const withBodySelectionOff = async <T,>(fn: () => Promise<T>): Promise<T> => {
  const { style } = document.body;
  style.setProperty("-webkit-user-select", "none");
  style.setProperty("user-select", "none");
  try {
    return await fn();
  } finally {
    style.removeProperty("-webkit-user-select");
    style.removeProperty("user-select");
  }
};

const SCROLLBAR_RULES = `
  :root { --pluto-scrollbar-width: 1rem; --pluto-scrollbar-overflow: scroll; }
  ::-webkit-scrollbar { width: 1rem; height: 1rem; }
`;

/**
 * Runs fn with the scroll bars of the Console. The headless Chromium hides every scroll
 * bar, so there a bar takes no room.
 */
export const withScrollbars = async <T,>(fn: () => Promise<T>): Promise<T> => {
  const style = document.createElement("style");
  style.textContent = SCROLLBAR_RULES;
  document.head.appendChild(style);
  try {
    return await fn();
  } finally {
    style.remove();
  }
};

/** @returns the room between the element and each side of the box that scrolls it. */
export const sideGaps = (
  el: Element,
  box: Element,
): { left: number; right: number } => {
  const inner = el.getBoundingClientRect();
  const outer = box.getBoundingClientRect();
  return { left: inner.left - outer.left, right: outer.right - inner.right };
};

/**
 * Sizes the box to show all of its content, then to scroll it.
 * @returns the room beside the element in each case.
 */
export const scrollGaps = (
  el: Element,
  box: HTMLElement,
): Record<"fits" | "scrolls", { left: number; right: number }> => {
  box.style.flex = "none";
  box.style.maxHeight = "none";
  box.style.height = `${2 * box.scrollHeight}px`;
  if (box.scrollHeight > box.clientHeight) throw new Error("the box does not fit");
  const fits = sideGaps(el, box);
  box.style.height = `${Math.floor(el.getBoundingClientRect().height / 2)}px`;
  if (box.scrollHeight <= box.clientHeight) throw new Error("the box does not scroll");
  return { fits, scrolls: sideGaps(el, box) };
};

/**
 * @returns the text that a triple click on the element selects while the body turns
 * selection off, as the Console does.
 */
export const selectedByTripleClick = async (el: Element): Promise<string> =>
  await withBodySelectionOff(async () => {
    getSelection()?.removeAllRanges();
    await userEvent.tripleClick(el);
    return getSelection()?.toString() ?? "";
  });
