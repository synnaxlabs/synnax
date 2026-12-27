// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { scheduler, type xy } from "@synnaxlabs/x";
import { act, fireEvent, type RenderResult } from "@testing-library/react";

/** @returns the resize handle in the render. */
export const handleOf = (c: RenderResult): HTMLElement => {
  const handle = c.container.querySelector<HTMLElement>(".lyra-resize__handle");
  if (handle == null) throw new Error("resize handle not found");
  return handle;
};

/**
 * Presses the pointer on the resize handle at from, moves it to to, and waits for the
 * move to land on the next animation frame. The distance from from to to must pass the
 * activation threshold for the drag to begin.
 */
export const pressMove = async (
  c: RenderResult,
  from: xy.XY,
  to: xy.XY,
): Promise<void> => {
  // Cursor.useDrag captures the pointer on the handle, then tracks moves on window.
  fireEvent.pointerDown(handleOf(c), {
    pointerId: 1,
    button: 0,
    isPrimary: true,
    clientX: from.x,
    clientY: from.y,
  });
  fireEvent.pointerMove(window, { pointerId: 1, clientX: to.x, clientY: to.y });
  await act(async () => await scheduler.nextFrame());
};

/** Releases the pointer of a drag at to. */
export const release = (to: xy.XY): void => {
  fireEvent.pointerUp(window, { pointerId: 1, clientX: to.x, clientY: to.y });
};

/** Drags the resize handle from from to to, and releases it. */
export const drag = async (c: RenderResult, from: xy.XY, to: xy.XY): Promise<void> => {
  await pressMove(c, from, to);
  release(to);
};
