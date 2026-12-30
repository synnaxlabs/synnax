// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { location } from "@synnaxlabs/x";
import { type ReactElement, type RefObject, useEffect, useState } from "react";

import { CSS } from "@/css";
import { Control } from "@/telem/control";
import { Problem } from "@/vis/problem";

const CELL_SELECTOR = `.${CSS.BE("table", "cell")}`;
// The content is over all of a merged cell. The cell itself is only its first part.
const CONTENT_SELECTOR = `.${CSS.BEM("table", "cell", "content")}`;
const CONTROL_ICON_SELECTOR = `.${Control.Parts.ICON_CLASS}`;

const PREFER: Tooltip.FrameProps["prefer"] = [
  { targetCorner: location.BOTTOM_CENTER, dialogCorner: location.TOP_CENTER },
  { targetCorner: location.TOP_CENTER, dialogCorner: location.BOTTOM_CENTER },
];

const keyOf = (content: HTMLElement): string =>
  content.closest(CELL_SELECTOR)?.id ?? "";

export interface HoverReasonProps {
  tableRef: RefObject<HTMLElement | null>;
}

/** HoverReason tells why the cell under the pointer has no good data. */
export const HoverReason = ({ tableRef }: HoverReasonProps): ReactElement | null => {
  // It holds the element itself, so the table draws once when it mounts. The table is
  // its parent, whose ref is not set yet in a layout effect.
  const [table, setTable] = useState<HTMLElement | null>(null);
  useEffect(() => setTable(tableRef.current), [tableRef]);
  if (table == null) return null;
  return (
    <Problem.HoverReason
      root={table}
      selector={CONTENT_SELECTOR}
      keyOf={keyOf}
      ignored={CONTROL_ICON_SELECTOR}
      prefer={PREFER}
    />
  );
};
