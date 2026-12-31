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

/** An attribute, since a render of the dialog writes its whole class again. */
const RESIZING = "data-resizing";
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

interface Layout extends ModalPlace {
  scroll: number;
  lines: Map<HTMLElement, Line>;
}

const findLines = (stack: Element): HTMLElement[] =>
  [...stack.children].flatMap((child) => {
    if (!(child instanceof HTMLElement)) return [];
    const { display } = getComputedStyle(child);
    if (display === "none") return [];
    if (display === "contents" || child.matches(STACK)) return findLines(child);
    return [child];
  });

const getPlace = (surface: HTMLElement): ModalPlace => {
  const { top, height } = getComputedStyle(surface);
  return { top: parseFloat(top), height: parseFloat(height) };
};

/** A change of size takes as long as the entrance of the modal, in milliseconds. */
const getDuration = (surface: HTMLElement): number =>
  prefersReducedMotion()
    ? 0
    : 1000 * parseFloat(getComputedStyle(surface).animationDuration);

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
 * @returns a function that stops it and returns the place that shows.
 */
const animate = (surface: HTMLElement, from?: number): (() => ModalPlace) => {
  let moves: Animation[] = [];

  const getBody = () => surface.querySelector<HTMLElement>(STACK);

  const measure = (): Layout => {
    const body = getBody();
    const layout: Layout = { ...getPlace(surface), scroll: 0, lines: new Map() };
    if (body == null) return layout;
    // The entrance animation scales the modal.
    const scale = surface.getBoundingClientRect().height / surface.offsetHeight;
    const top = body.getBoundingClientRect().top;
    layout.scroll = body.scrollTop;
    findLines(body).forEach((el) => {
      const rect = el.getBoundingClientRect();
      layout.lines.set(el, {
        y: (rect.top - top) / scale + body.scrollTop,
        height: rect.height / scale,
      });
    });
    return layout;
  };

  let last = measure();

  const settle = (): void => {
    moves.forEach((move) => move.cancel());
    moves = [];
    surface.removeAttribute(RESIZING);
  };

  const start = (next: Animation[]): void => {
    if (next.length === 0) return;
    moves = next;
    surface.setAttribute(RESIZING, "");
    Promise.all(next.map(async (move) => await move.finished))
      .then(() => {
        if (moves === next) settle();
      })
      // A later change cancels the moves and starts its own.
      .catch(() => undefined);
  };

  const moveEdge = (height: number, options: KeyframeAnimationOptions): Animation[] =>
    Math.abs(height - last.height) >= MIN_MOVE
      ? [surface.animate({ height: [`${height}px`, `${last.height}px`] }, options)]
      : [];

  const handleChange = (): void => {
    // Read before the old moves stop, so a change in the middle of one starts from what
    // is on the screen.
    const moving = moves.length > 0;
    const before = new Map<HTMLElement, Line>();
    last.lines.forEach(({ y, height }, el) => {
      if (!el.isConnected) return;
      before.set(el, { y: y - last.scroll + (moving ? getShift(el) : 0), height });
    });
    const { height } = moving ? getPlace(surface) : last;
    settle();
    last = measure();
    const duration = getDuration(surface);
    if (!(duration > 0)) return;
    // A second change starts at speed, so the motion does not stop and start again.
    const options = { duration, easing: moving ? "ease-out" : "ease-in-out" };
    const next = moveEdge(height, options);
    const kept = [...last.lines]
      .flatMap(([el, { y }]) => {
        const old = before.get(el);
        return old == null ? [] : [{ y, shift: old.y - (y - last.scroll) }];
      })
      .sort((a, b) => a.y - b.y);
    last.lines.forEach((line, el) => {
      const old = before.get(el);
      // A new line moves with the line above it.
      const shift =
        old == null
          ? (kept.findLast(({ y }) => y <= line.y)?.shift ?? 0)
          : old.y - (line.y - last.scroll);
      const frames: Keyframe[] = [
        { transform: `translateY(${shift}px)` },
        { transform: "none" },
      ];
      const moved = Math.abs(shift) >= MIN_MOVE;
      const bottom = line.y + line.height;
      const below = kept.find(({ y }) => y >= bottom - MIN_MOVE);
      // The line below uncovers a line that is new or got taller.
      const covered =
        below != null &&
        shift - below.shift >= MIN_MOVE &&
        (old == null || line.height - old.height >= MIN_MOVE);
      if (covered)
        [bottom + shift - below.y - below.shift, bottom - below.y].forEach((cut, i) => {
          frames[i].clipPath = `inset(${-RING}px ${-RING}px ${cut}px ${-RING}px)`;
        });
      if (moved || covered) next.push(el.animate(frames, options));
    });
    start(next);
  };

  // A change of size with no motion, such as of the window.
  const refresh = (): void => {
    if (moves.length === 0) last = measure();
  };
  const handleScroll = (): void => {
    last.scroll = getBody()?.scrollTop ?? 0;
  };
  const mutations = new MutationObserver(handleChange);
  mutations.observe(surface, { childList: true, subtree: true });
  const resizes = new ResizeObserver(refresh);
  resizes.observe(surface);
  surface.addEventListener("scroll", handleScroll, { capture: true, passive: true });
  const duration = getDuration(surface);
  if (from != null && duration > 0)
    start(moveEdge(from, { duration, easing: "ease-in-out" }));
  return () => {
    mutations.disconnect();
    resizes.disconnect();
    surface.removeEventListener("scroll", handleScroll, { capture: true });
    const { top, height } = moves.length > 0 ? getPlace(surface) : last;
    settle();
    return { top, height };
  };
};

/**
 * Animates each change in the size of a modal while it draws.
 *
 * @param surfaceRef - Holds the modal surface.
 * @param drawn - Whether the modal draws.
 * @param from - The height of the modal that this one replaces, if any.
 * @param replacedRef - Gets the place of this modal when it goes away. It holds the
 * place only until the render that removed the modal is done, so only a modal that
 * takes its place in the same render reads it.
 */
export const useModalMotion = (
  surfaceRef: RefObject<HTMLElement | null>,
  drawn: boolean,
  from: number | undefined,
  replacedRef: RefObject<ModalPlace | null>,
): void =>
  useLayoutEffect(() => {
    const surface = surfaceRef.current;
    if (!drawn || surface == null) return;
    const stop = animate(surface, from);
    return () => {
      replacedRef.current = stop();
      queueMicrotask(() => {
        replacedRef.current = null;
      });
    };
  }, [drawn]);
