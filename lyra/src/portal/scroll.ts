// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { xy } from "@synnaxlabs/x";

const offsetOf = (el: Element): xy.XY => ({ x: el.scrollLeft, y: el.scrollTop });

/**
 * Keeps the scroll offsets of the elements inside a root. A browser drops the offset of
 * an element that leaves the document, and sends no scroll event for it.
 */
export class ScrollKeeper {
  private readonly root: HTMLElement;
  private readonly offsets = new Map<Element, xy.XY>();

  constructor(root: HTMLElement) {
    this.root = root;
    // Scroll events do not bubble, so only a capture listener hears those of
    // descendants.
    root.addEventListener("scroll", (e) => this.record(e), {
      capture: true,
      passive: true,
    });
  }

  /** Scrolls each element back to the last offset it had in the document. */
  restore(): void {
    for (const [el, offset] of this.offsets) {
      if (!this.root.contains(el)) {
        this.offsets.delete(el);
        continue;
      }
      el.scrollTo({ left: offset.x, top: offset.y, behavior: "instant" });
      // An element that no longer overflows stays at zero, which sends no event.
      if (xy.equals(offsetOf(el), xy.ZERO)) el.dispatchEvent(new Event("scroll"));
    }
  }

  private record({ target }: Event): void {
    // A queued event can arrive after its element leaves the document, where the
    // offset reads as zero.
    if (!(target instanceof Element) || !target.isConnected) return;
    const offset = offsetOf(target);
    if (xy.equals(offset, xy.ZERO)) this.offsets.delete(target);
    else this.offsets.set(target, offset);
  }
}
