// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { vi } from "vitest";

/**
 * Installs a pointer capture that tracks the captured pointers of each element. The
 * shared setup file stubs the capture APIs with no-ops, with hasPointerCapture always
 * false, which leaves the capture and release paths untested.
 * @returns the spies of the installed capture APIs.
 */
export const installPointerCapture = () => {
  const captured = new WeakMap<HTMLElement, Set<number>>();
  const setPointerCapture = vi.fn(function (this: HTMLElement, id: number) {
    const ids = captured.get(this) ?? new Set<number>();
    ids.add(id);
    captured.set(this, ids);
  });
  const releasePointerCapture = vi.fn(function (this: HTMLElement, id: number) {
    captured.get(this)?.delete(id);
  });
  const hasPointerCapture = vi.fn(function (this: HTMLElement, id: number) {
    return captured.get(this)?.has(id) ?? false;
  });
  HTMLElement.prototype.setPointerCapture = setPointerCapture;
  HTMLElement.prototype.releasePointerCapture = releasePointerCapture;
  HTMLElement.prototype.hasPointerCapture = hasPointerCapture;
  return { setPointerCapture, releasePointerCapture, hasPointerCapture };
};

/** Restores the no-op capture stubs of the shared setup file. */
export const restorePointerCapture = (): void => {
  HTMLElement.prototype.setPointerCapture = () => {};
  HTMLElement.prototype.releasePointerCapture = () => {};
  HTMLElement.prototype.hasPointerCapture = () => false;
};
