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
import { type ReactElement, useEffect, useState } from "react";

import { useCauses } from "@/vis/problem/Provider";
import { Reason } from "@/vis/problem/Reason";
import type { Cause } from "@/vis/problem/resolve";

const causesOf = (causes: Cause[], part: string | null): Cause[] =>
  part == null
    ? []
    : causes.filter(({ parts }) => parts.some(({ key }) => key === part));

export interface HoverReasonProps extends Pick<Tooltip.FrameProps, "prefer"> {
  /** The element that holds the parts. */
  root: HTMLElement;
  /** Selects the element of each part. */
  selector: string;
  /** Returns the key of the part that an element shows. */
  keyOf: (element: HTMLElement) => string;
  /** Selects the elements inside a part that have a tooltip of their own. */
  ignored?: string;
}

/**
 * HoverReason tells why the part under the pointer has no good data. It holds the hover
 * itself, so a move of the pointer over the parts draws nothing else.
 */
export const HoverReason = ({
  root,
  selector,
  keyOf,
  ignored,
  prefer,
}: HoverReasonProps): ReactElement | null => {
  const causes = useCauses();
  const { anchor, hover, close } = Tooltip.useVisibility();
  const [part, setPart] = useState<HTMLElement | null>(null);
  useEffect(() => {
    // A press uses the part, so its reason stays away until the pointer leaves it.
    let pressed: Element | null = null;
    const partAt = ({ target }: Event): HTMLElement | null =>
      target instanceof Element ? target.closest<HTMLElement>(selector) : null;
    // A pointer that rests on a part while edit mode ends sends moves, but no enter.
    const handleMove = (e: PointerEvent): void => {
      if (e.pointerType === "touch") return;
      const next = partAt(e);
      if (next !== pressed) pressed = null;
      const isIgnored =
        ignored != null &&
        e.target instanceof Element &&
        e.target.closest(ignored) != null;
      setPart(next === pressed || isIgnored ? null : next);
    };
    const handleLeave = (): void => {
      pressed = null;
      setPart(null);
    };
    const handleDown = (e: PointerEvent): void => {
      pressed = partAt(e);
      setPart(null);
    };
    root.addEventListener("pointermove", handleMove);
    root.addEventListener("pointerleave", handleLeave);
    root.addEventListener("pointerdown", handleDown, { capture: true });
    return () => {
      root.removeEventListener("pointermove", handleMove);
      root.removeEventListener("pointerleave", handleLeave);
      root.removeEventListener("pointerdown", handleDown, { capture: true });
    };
  }, [root, selector, ignored]);
  // Only a part with a reason takes the one open tooltip, so the full text of a cut
  // name in any other part still shows.
  const isTouched = causesOf(causes, part == null ? null : keyOf(part)).length > 0;
  useEffect(() => {
    if (part != null && isTouched) hover(part);
    else close(true);
  }, [part, isTouched]);
  if (anchor == null) return null;
  const key = keyOf(anchor);
  const shown = causesOf(causes, key);
  if (shown.length === 0) return null;
  return (
    <Tooltip.Frame anchor={anchor} prefer={prefer} onAnchorLost={() => close(true)}>
      <Flex.Box y>
        {shown.map((cause) => (
          <Reason key={cause.key} cause={cause} part={key} />
        ))}
      </Flex.Box>
    </Tooltip.Frame>
  );
};
