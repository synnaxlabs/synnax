// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type destructor, xy } from "@synnaxlabs/x";

/** Holds the scroll offsets of the elements inside a root. */
export interface ScrollKeeper {
  /** Scrolls each element back to the last offset it reported. */
  restore: () => void;
  stop: destructor.Destructor;
}

/**
 * Records the scroll offsets inside root. A browser drops the offset of an element that
 * leaves the document, and sends no scroll event for it.
 */
export const keepScroll = (root: HTMLElement): ScrollKeeper => {
  const offsets = new Map<Element, xy.XY>();
  const offsetOf = (el: Element): xy.XY => ({ x: el.scrollLeft, y: el.scrollTop });
  const record = ({ target }: Event): void => {
    if (!(target instanceof Element)) return;
    const offset = offsetOf(target);
    if (xy.equals(offset, xy.ZERO)) offsets.delete(target);
    else offsets.set(target, offset);
  };
  // Scroll events do not bubble, so only a capture listener hears those of descendants.
  root.addEventListener("scroll", record, { capture: true, passive: true });
  return {
    restore: () =>
      offsets.forEach((offset, el) => {
        if (!root.contains(el)) {
          offsets.delete(el);
          return;
        }
        el.scrollTo({ left: offset.x, top: offset.y, behavior: "instant" });
        // An element that no longer overflows stays at zero, which sends no event.
        if (xy.equals(offsetOf(el), xy.ZERO)) el.dispatchEvent(new Event("scroll"));
      }),
    stop: () => root.removeEventListener("scroll", record, { capture: true }),
  };
};
