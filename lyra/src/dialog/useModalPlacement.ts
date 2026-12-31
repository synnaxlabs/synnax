// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type RefObject, useLayoutEffect, useRef } from "react";

import { CSS } from "@/css";
import { useWindowResize } from "@/hooks";

const TOP = CSS.variable("dialog-top");

/** A modal that takes more than this share of the window sits higher than its rest. */
const TALL = 0.6;

/** What a modal leaves to one that takes its place. */
export interface ReplacedModal {
  /** Where it drew, in pixels. */
  top: number;
  height: number;
  /** The element that gets the focus back when the last modal closes. */
  opener: Element | null;
}

/**
 * Places a modal by its full height when it draws and when the window changes size. The
 * top then holds still while the modal changes size.
 *
 * @param surfaceRef - Holds the modal surface.
 * @param drawn - Whether the modal draws. It is placed each time this turns true.
 * @param fullHeight - The tallest the modal gets in normal use, in pixels. A modal that
 * is taller when it is placed goes by its own height.
 * @param replacedTop - The top of the modal that this one replaces, if any. The top
 * holds still, unless this modal needs a higher one.
 * @returns a ref with the top of the modal, in pixels.
 */
export const useModalPlacement = (
  surfaceRef: RefObject<HTMLElement | null>,
  drawn: boolean,
  fullHeight = 0,
  replacedTop = Infinity,
): RefObject<number> => {
  const topRef = useRef(0);
  const place = (): void => {
    const surface = surfaceRef.current;
    if (!drawn || surface == null) return;
    const { style } = surface;
    // The top limits the height, so it must not cut the height that this reads.
    style.setProperty(TOP, "0px");
    const height = Math.max(fullHeight, surface.offsetHeight);
    if (height > window.innerHeight * TALL)
      style.setProperty(TOP, `clamp(0px, (100% - ${height}px) / 2, 8%)`);
    else style.removeProperty(TOP);
    topRef.current = parseFloat(getComputedStyle(surface).top);
    if (replacedTop >= topRef.current) return;
    topRef.current = replacedTop;
    style.setProperty(TOP, `${replacedTop}px`);
  };
  useWindowResize(place);
  useLayoutEffect(place, [drawn, fullHeight]);
  return topRef;
};
