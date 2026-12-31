// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

type ResizeHandler = (e: unknown, d: { width: number; height: number }) => void;

/** resizeHandlers holds the resize callback of each NodeResizeControl that renders. */
export const resizeHandlers: ResizeHandler[] = [];

/**
 * @returns React Flow with a NodeResizeControl that keeps its resize callback in
 * resizeHandlers. React Flow resizes a node by pointer drags that jsdom cannot run, so
 * a spec calls the callback. Pass it the importOriginal of a vi.mock factory.
 */
export const mockResizeControl = async (
  importOriginal: () => Promise<Record<string, unknown>>,
): Promise<Record<string, unknown>> => ({
  ...(await importOriginal()),
  NodeResizeControl: ({ onResize }: { onResize: ResizeHandler }) => {
    resizeHandlers.push(onResize);
    return null;
  },
});
