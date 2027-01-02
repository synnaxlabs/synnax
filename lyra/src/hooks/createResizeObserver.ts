// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

/**
 * Creates a ResizeObserver that starts to observe an element in the next animation
 * frame, for an element that its caller measures when it mounts.
 *
 * A store update in a ResizeObserver callback makes React render at once, along with
 * each update that waits, such as one that opens a modal. An element that is observed
 * inside that render can cause a ResizeObserver loop error.
 *
 * WebKit can hold the animation frames of a page out of view for seconds, so a caller
 * that needs the first report uses a ResizeObserver.
 *
 * @param callback - Called with the first size of each element and each new size.
 */
export const createResizeObserver = (
  callback: ResizeObserverCallback,
): ResizeObserver => {
  const observer = new ResizeObserver(callback);
  const waiting = new Map<Element, ResizeObserverOptions | undefined>();
  let frame: number | null = null;
  const start = (): void => {
    frame = null;
    for (const [el, options] of waiting) observer.observe(el, options);
    waiting.clear();
  };
  return {
    observe: (el, options) => {
      waiting.set(el, options);
      frame ??= requestAnimationFrame(start);
    },
    unobserve: (el) => {
      waiting.delete(el);
      observer.unobserve(el);
    },
    disconnect: () => {
      if (frame != null) cancelAnimationFrame(frame);
      frame = null;
      waiting.clear();
      observer.disconnect();
    },
  };
};
