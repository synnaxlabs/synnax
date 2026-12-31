// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type RefObject, useLayoutEffect } from "react";

import { CSS } from "@/css";
import { prefersReducedMotion } from "@/util";

/**
 * The class of an element in a modal that stacks its children. When the modal changes
 * size, each child moves as one piece.
 */
export const STACK_CLASS = CSS.M("stack");
const STACK = `.${STACK_CLASS}`;

/** Room around a line that is uncovered, so its focus ring is not cut. */
const RING = 6;
/** Under this many pixels, a change is rounding and not a move. */
const MIN_MOVE = 0.5;

interface Line {
  /** The distance from the top of the content. */
  y: number;
  height: number;
}

/** Where a modal draws, in pixels. */
export interface ModalPlace {
  top: number;
  height: number;
}

interface Layout {
  height: number;
  scroll: number;
  /** Whether the body holds more than it shows. */
  overflows: boolean;
  lines: Map<HTMLElement, Line>;
}

/**
 * Holds the content of a body at its top, and draws no scroll bar. An animation wins
 * over every stylesheet, in a layer or not.
 */
const HOLD: PropertyIndexedKeyframes = {
  justifyContent: ["flex-start", "flex-start"],
  "--pluto-scrollbar-thumb": ["transparent", "transparent"],
};

const findLines = (stack: Element): HTMLElement[] =>
  [...stack.children].flatMap((child) => {
    if (!(child instanceof HTMLElement)) return [];
    const { display } = getComputedStyle(child);
    if (display === "none") return [];
    if (display === "contents" || child.matches(STACK)) return findLines(child);
    return [child];
  });

const getHeight = (surface: HTMLElement): number =>
  parseFloat(getComputedStyle(surface).height);

/** A change of size takes as long as the entrance of the modal, in milliseconds. */
const getDuration = (surface: HTMLElement): number =>
  prefersReducedMotion()
    ? 0
    : 1000 * parseFloat(getComputedStyle(surface).animationDuration);

/** Whether the content changes its own height, as a list does. The edge follows it. */
const isTransitioning = (surface: HTMLElement): boolean =>
  surface
    .getAnimations({ subtree: true })
    .some(
      (move) => move instanceof CSSTransition && move.transitionProperty === "height",
    );

const getShift = (el: Element): number => {
  const { transform } = getComputedStyle(el);
  return transform === "none" ? 0 : new DOMMatrixReadOnly(transform).m42;
};

/**
 * Turns each change of the content of a modal into one motion: the lines below the
 * change, the new lines, and the bottom edge start and end together.
 *
 * @param surface - The surface of the modal.
 * @param from - The height that the bottom edge starts at, if not at its own.
 * @returns a function that stops it and returns the height that shows.
 */
const animate = (surface: HTMLElement, from?: number): (() => number) => {
  let moves: Animation[] = [];
  const isMoving = (): boolean =>
    moves.some(({ playState }) => playState !== "finished");

  const getBody = () => surface.querySelector<HTMLElement>(STACK);

  const measure = (): Layout => {
    const body = getBody();
    const modalHeight = getHeight(surface);
    const lines = new Map<HTMLElement, Line>();
    if (body == null)
      return { height: modalHeight, scroll: 0, overflows: false, lines };
    // The entrance animation scales the modal.
    const scale = surface.getBoundingClientRect().height / modalHeight;
    const { top } = body.getBoundingClientRect();
    const { scrollTop: scroll, scrollHeight, clientHeight } = body;
    findLines(body).forEach((el) => {
      const rect = el.getBoundingClientRect();
      lines.set(el, {
        y: (rect.top - top) / scale + scroll,
        height: rect.height / scale,
      });
    });
    const overflows = scrollHeight > clientHeight;
    return { height: modalHeight, scroll, overflows, lines };
  };

  let last = measure();

  const settle = (): void => {
    moves.forEach((move) => move.cancel());
    moves = [];
  };

  const moveEdge = (height: number, options: KeyframeAnimationOptions): Animation[] => {
    if (Math.abs(height - last.height) < MIN_MOVE) return [];
    const edge = surface.animate(
      { height: [`${height}px`, `${last.height}px`] },
      options,
    );
    const body = getBody();
    // The body is taller or shorter than its content only while the edge moves.
    return body == null || last.overflows
      ? [edge]
      : [edge, body.animate(HOLD, options)];
  };

  // A change of size with no motion, such as of the window or of a text area.
  const refresh = (): void => {
    if (!isMoving()) last = measure();
  };
  const resizes = new ResizeObserver(refresh);
  resizes.observe(surface);
  last.lines.forEach((_, el) => resizes.observe(el));

  const handleChange = (): void => {
    // Read before the old moves stop, so a change in the middle of one starts from what
    // is on the screen.
    const moving = isMoving();
    const before = new Map<HTMLElement, number>();
    last.lines.forEach(({ y }, el) => {
      if (el.isConnected) before.set(el, y - last.scroll + (moving ? getShift(el) : 0));
    });
    const height = moving ? getHeight(surface) : last.height;
    settle();
    last = measure();
    last.lines.forEach((_, el) => {
      if (!before.has(el)) resizes.observe(el);
    });
    const duration = getDuration(surface);
    if (!(duration > 0)) return;
    const kept = [...last.lines]
      .flatMap(([el, { y }]) => {
        const old = before.get(el);
        return old == null ? [] : [{ y, shift: old - (y - last.scroll) }];
      })
      .sort((a, b) => a.y - b.y);
    const still =
      Math.abs(height - last.height) < MIN_MOVE &&
      kept.every(({ shift }) => Math.abs(shift) < MIN_MOVE);
    // Last, since a search for transitions is slow and most changes move nothing.
    if (still || isTransitioning(surface)) return;
    // A second change starts at speed, so the motion does not stop and start again.
    const options = { duration, easing: moving ? "ease-out" : "ease-in-out" };
    moves = moveEdge(height, options);
    last.lines.forEach((line, el) => {
      const old = before.get(el);
      // A new line moves with the line above it.
      const shift =
        old == null
          ? (kept.findLast(({ y }) => y <= line.y)?.shift ?? 0)
          : old - (line.y - last.scroll);
      const frames: Keyframe[] = [
        { transform: `translateY(${shift}px)` },
        { transform: "none" },
      ];
      const bottom = line.y + line.height;
      const below = kept.find(({ y }) => y >= bottom - MIN_MOVE);
      // How much of the line the line below starts on top of, and uncovers as it moves.
      const covered = below == null ? 0 : bottom + shift - below.y - below.shift;
      if (below != null && covered >= MIN_MOVE)
        [covered, bottom - below.y].forEach((cut, i) => {
          frames[i].clipPath = `inset(${-RING}px ${-RING}px ${cut}px ${-RING}px)`;
        });
      if (Math.abs(shift) >= MIN_MOVE || covered >= MIN_MOVE)
        moves.push(el.animate(frames, options));
    });
  };

  const handleScroll = (): void => {
    last.scroll = getBody()?.scrollTop ?? 0;
  };
  const mutations = new MutationObserver(handleChange);
  mutations.observe(surface, { childList: true, characterData: true, subtree: true });
  surface.addEventListener("scroll", handleScroll, { capture: true, passive: true });
  const duration = getDuration(surface);
  if (from != null && duration > 0)
    moves = moveEdge(from, { duration, easing: "ease-in-out" });
  return () => {
    mutations.disconnect();
    resizes.disconnect();
    surface.removeEventListener("scroll", handleScroll, { capture: true });
    // A read here lays out the whole page again, so only a modal that moves is read.
    const height = isMoving() ? getHeight(surface) : last.height;
    settle();
    return height;
  };
};

/**
 * Animates each change in the size of a modal while it draws.
 *
 * @param surfaceRef - Holds the modal surface.
 * @param drawn - Whether the modal draws.
 * @param from - The height of the modal that this one replaces, if any.
 * @param topRef - Holds the top of the modal, in pixels.
 * @param replacedRef - Gets the place of this modal when it goes away. It holds the
 * place only until the render that removed the modal is done, so only a modal that
 * takes its place in the same render reads it.
 */
export const useModalMotion = (
  surfaceRef: RefObject<HTMLElement | null>,
  drawn: boolean,
  from: number | undefined,
  topRef: RefObject<number>,
  replacedRef: RefObject<ModalPlace | null>,
): void =>
  useLayoutEffect(() => {
    const surface = surfaceRef.current;
    if (!drawn || surface == null) return;
    const stop = animate(surface, from);
    return () => {
      replacedRef.current = { top: topRef.current, height: stop() };
      queueMicrotask(() => {
        replacedRef.current = null;
      });
    };
  }, [drawn]);
