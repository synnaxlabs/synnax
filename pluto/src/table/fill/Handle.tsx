// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/table/fill/Handle.css";

import { Cursor } from "@synnaxlabs/lyra/cursor";
import { math } from "@synnaxlabs/x";
import type { PointerEventHandler, ReactElement } from "react";

import { CSS } from "@/css";
import type { Block } from "@/table/queries";

export interface HandleProps {
  block: Block;
  rowSizes: number[];
  colSizes: number[];
  /** The size of the strips with the letters and the numbers, in px. */
  inset: number;
  onPointerDown: PointerEventHandler;
}

/** The square at the lower right corner of a selected block, which fills cells. */
export const Handle = ({
  block: { end },
  rowSizes,
  colSizes,
  inset,
  onPointerDown,
}: HandleProps): ReactElement => (
  <div
    className={CSS.cls(CSS.BE("table-frame", "fill-handle"), Cursor.DRAG_CLASS)}
    style={{
      left: inset + math.sum(colSizes.slice(0, end.x + 1)),
      top: inset + math.sum(rowSizes.slice(0, end.y + 1)),
    }}
    onPointerDown={onPointerDown}
  />
);
