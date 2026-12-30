// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type RefCallback, useLayoutEffect, useRef } from "react";

import { CSS } from "@/css";
import { useWindowResize } from "@/hooks";

const TOP = CSS.variable("dialog-top");

/** A modal that takes more than this share of the window sits higher than its rest. */
const TALL = 0.6;

/**
 * Places a modal by its full height when it opens and when the window changes size. The
 * top then holds still while the modal changes size.
 *
 * @param enabled - Whether the hook acts.
 * @param pending - Whether the modal waits for its content. It is placed again after.
 * @param fullHeight - The tallest the modal gets in normal use, in pixels. Defaults to
 * its height when it is placed.
 * @returns a ref callback for the modal surface.
 */
export const useModalPlacement = (
  enabled: boolean,
  pending: boolean,
  fullHeight?: number,
): RefCallback<HTMLElement> => {
  const surfaceRef = useRef<HTMLElement | null>(null);
  const place = (): void => {
    const surface = surfaceRef.current;
    if (!enabled || surface == null) return;
    const { style } = surface;
    // The top limits the height, so it must not cut the height that this reads.
    style.setProperty(TOP, "0px");
    const height = fullHeight ?? surface.offsetHeight;
    if (height > window.innerHeight * TALL)
      style.setProperty(TOP, `clamp(0px, (100% - ${height}px) / 2, 8%)`);
    else style.removeProperty(TOP);
  };
  useWindowResize(place, { enabled });
  useLayoutEffect(place, [pending, fullHeight]);
  return (surface) => {
    surfaceRef.current = surface;
    place();
  };
};
