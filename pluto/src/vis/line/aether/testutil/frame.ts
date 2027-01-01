// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Layout, Line, LineProps } from "@/vis/line/aether/line";
import { canvasTest } from "@/vis/render/testutil";

const GL = ["gl"] as const;

/**
 * Runs one frame of l on the GL canvas, with no pointer.
 * @returns the layout of the frame.
 */
export const frame = (l: Line, props: LineProps): Layout =>
  canvasTest.frame(l, { ...props, canvases: GL, pointer: null });
