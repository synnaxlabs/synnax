// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/platform/suggestions/Suggestions.css";

import { Button } from "@synnaxlabs/lyra/button";
import { Flex } from "@synnaxlabs/lyra/flex";
import { preventDefault } from "@synnaxlabs/lyra/util";
import { type ReactElement, type ReactNode, useEffect, useRef } from "react";

import { CSS } from "@/platform/css";

export interface ListProps {
  /** Names the list for assistive technology. */
  "aria-label"?: string;
  className?: string;
  /** The options, and any line that tells why there are none. */
  children: ReactNode;
}

/**
 * The list of suggestions under a field. The parent of the list is positioned, and the
 * field keeps the focus while the list shows.
 */
export const List = ({
  "aria-label": ariaLabel = "Suggestions",
  className,
  children,
}: ListProps): ReactElement => (
  <Flex.Box
    y
    empty
    bordered
    rounded="small"
    role="listbox"
    aria-label={ariaLabel}
    className={CSS.cls(CSS.B("suggestions"), className)}
    onMouseDown={preventDefault}
  >
    {children}
  </Flex.Box>
);

export interface OptionProps {
  /** Whether the arrow keys highlight the option. */
  active: boolean;
  /** Called when the person picks the option with the mouse. */
  onChoose: () => void;
  children: ReactNode;
}

/** One suggestion of a {@link List}. */
export const Option = ({ active, onChoose, children }: OptionProps): ReactElement => {
  const ref = useRef<HTMLButtonElement>(null);
  useEffect(() => {
    if (active) ref.current?.scrollIntoView({ block: "nearest" });
  }, [active]);
  return (
    <Button.Button
      ref={ref}
      variant="text"
      size="small"
      justify="start"
      role="option"
      aria-selected={active}
      className={CSS.cls(CSS.BE("suggestions", "option"), active && CSS.M("active"))}
      onMouseDown={onChoose}
    >
      {children}
    </Button.Button>
  );
};

/**
 * @returns the option that an arrow key highlights next, in a list of count options.
 * With nothing highlighted, ArrowUp starts at the last option. Returns -1 when the list
 * is empty.
 */
export const move = (
  active: number,
  count: number,
  key: "ArrowDown" | "ArrowUp",
): number => {
  if (count === 0) return -1;
  const step = key === "ArrowDown" ? 1 : -1;
  if (active < 0 && step < 0) return count - 1;
  return (active + step + count) % count;
};
