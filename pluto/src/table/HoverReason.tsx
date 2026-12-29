// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Flex } from "@synnaxlabs/lyra/flex";
import { Tooltip } from "@synnaxlabs/lyra/tooltip";
import { location } from "@synnaxlabs/x";
import { type ReactElement, type RefObject, useEffect, useState } from "react";

import { CSS } from "@/css";
import { Control } from "@/telem/control";
import { Problem } from "@/vis/problem";

const CELL_SELECTOR = `.${CSS.BE("table", "cell")}`;
const CONTROL_ICON_SELECTOR = `.${Control.Parts.ICON_CLASS}`;

const PREFER: Tooltip.FrameProps["prefer"] = [
  { targetCorner: location.BOTTOM_CENTER, dialogCorner: location.TOP_CENTER },
  { targetCorner: location.TOP_CENTER, dialogCorner: location.BOTTOM_CENTER },
];

const causesOf = (
  causes: Problem.Cause[],
  cell: HTMLElement | null,
): Problem.Cause[] =>
  cell == null
    ? []
    : causes.filter(({ parts }) => parts.some(({ key }) => key === cell.id));

export interface HoverReasonProps {
  tableRef: RefObject<HTMLElement | null>;
}

/**
 * HoverReason tells why the cell under the pointer has no good data. It holds the hover
 * itself, so a move of the pointer over the table draws nothing else.
 */
export const HoverReason = ({ tableRef }: HoverReasonProps): ReactElement | null => {
  const causes = Problem.useCauses();
  const { anchor, hover, close } = Tooltip.useVisibility();
  const [cell, setCell] = useState<HTMLElement | null>(null);
  useEffect(() => {
    const table = tableRef.current;
    if (table == null) return;
    // A press uses the cell, so its reason stays away until the pointer leaves it.
    let pressed: Element | null = null;
    const cellAt = ({ target }: Event): HTMLElement | null =>
      target instanceof Element ? target.closest<HTMLElement>(CELL_SELECTOR) : null;
    // A pointer that rests on a cell while edit mode ends sends moves, but no enter.
    const handleMove = (e: PointerEvent): void => {
      if (e.pointerType === "touch") return;
      const next = cellAt(e);
      if (next !== pressed) pressed = null;
      // The control icon has a tooltip of its own.
      const isOverIcon =
        e.target instanceof Element && e.target.closest(CONTROL_ICON_SELECTOR) != null;
      setCell(next === pressed || isOverIcon ? null : next);
    };
    const handleLeave = (): void => {
      pressed = null;
      setCell(null);
    };
    const handleDown = (e: PointerEvent): void => {
      pressed = cellAt(e);
      setCell(null);
    };
    table.addEventListener("pointermove", handleMove);
    table.addEventListener("pointerleave", handleLeave);
    table.addEventListener("pointerdown", handleDown, { capture: true });
    return () => {
      table.removeEventListener("pointermove", handleMove);
      table.removeEventListener("pointerleave", handleLeave);
      table.removeEventListener("pointerdown", handleDown, { capture: true });
    };
  }, [tableRef]);
  // Only a cell with a reason takes the one open tooltip, so the full text of a cut
  // name in any other cell still shows.
  const isTouched = causesOf(causes, cell).length > 0;
  useEffect(() => {
    if (cell != null && isTouched) hover(cell);
    else close(true);
  }, [cell, isTouched]);
  const shown = causesOf(causes, anchor);
  if (anchor == null || shown.length === 0) return null;
  return (
    <Tooltip.Frame anchor={anchor} prefer={PREFER} onAnchorLost={() => close(true)}>
      <Flex.Box y>
        {shown.map((cause) => (
          <Problem.Reason key={cause.key} cause={cause} part={anchor.id} />
        ))}
      </Flex.Box>
    </Tooltip.Frame>
  );
};
