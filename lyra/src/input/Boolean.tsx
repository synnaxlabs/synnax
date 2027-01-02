// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/input/Boolean.css";

import { type ReactElement, type ReactNode, useLayoutEffect, useRef } from "react";

import { Button } from "@/button";
import { CSS } from "@/css";
import { useCombinedRefs } from "@/hooks";
import { useItemStatus, useLabelledBy } from "@/input/Item";
import type { InputProps } from "@/input/types";
import { preventDefault } from "@/util";

export interface BooleanProps
  extends Omit<InputProps<boolean>, "onClick">, Omit<Button.ExtensionProps, "variant"> {
  inputType: "switch" | "checkbox";
  onClick?: (e: React.MouseEvent<HTMLElement>) => void;
  /**
   * Draws the input between its two values, for a value that is partly made or not
   * known.
   */
  indeterminate?: boolean;
  /** When set, replaces the box indicator with this glyph in the checked state. */
  checkedIcon?: ReactNode;
  /** Glyph shown in the unchecked state when {@link checkedIcon} is set. */
  uncheckedIcon?: ReactNode;
}

const parseTextColor = (
  preview: boolean | undefined,
  textColor: Button.ButtonProps["color"],
  value: boolean,
): Button.ButtonProps["color"] => {
  if (preview === true && value === true) return "var(--pluto-primary-z)";
  return textColor;
};

/**
 * Base Boolean input component for switch and checkbox variants.
 */
export const Boolean = ({
  ref,
  className,
  value,
  reveal,
  disabled,
  onChange,
  inputType,
  indeterminate = false,
  size,
  variant = "text",
  preview,
  style,
  color,
  borderColor,
  borderWidth,
  bordered,
  rounded,
  background,
  textColor,
  onClick,
  checkedIcon,
  uncheckedIcon,
  status,
  tooltip,
  tooltipLocation,
  hideTooltip,
  onKeyDown,
  ...rest
}: BooleanProps): ReactElement => {
  const inputRef = useRef<HTMLInputElement>(null);
  // A screen reader reads the mixed state only from this property, which has no
  // attribute. It runs on each render, as a preview swaps in a new input.
  useLayoutEffect(() => {
    if (inputRef.current != null) inputRef.current.indeterminate = indeterminate;
  });
  const combinedRef = useCombinedRefs(ref, inputRef);
  const ariaLabelledBy = useLabelledBy(rest);
  const itemStatus = useItemStatus(
    {
      status,
      tooltip,
      hideTooltip,
      "aria-invalid": rest["aria-invalid"],
      "aria-describedby": rest["aria-describedby"],
    },
    variant === "outlined" && preview !== true,
  );
  return (
    <Button.Button
      el="label"
      variant={variant}
      className={CSS.cls(
        CSS.BE("input", inputType),
        checkedIcon != null && CSS.M("icon"),
        indeterminate && CSS.M("indeterminate"),
        className,
      )}
      reveal={reveal}
      disabled={disabled}
      size={size}
      preview={preview}
      preventClick
      style={style}
      color={color}
      borderColor={borderColor}
      borderWidth={borderWidth}
      bordered={bordered}
      rounded={rounded}
      background={background}
      textColor={parseTextColor(preview, textColor, value)}
      onClick={onClick}
      status={itemStatus.status}
      tooltip={itemStatus.tooltip}
      tooltipLocation={tooltipLocation}
      hideTooltip={itemStatus.hideTooltip}
    >
      {preview !== true ? (
        <>
          <input
            className={CSS.BE("input", inputType, "input")}
            type="checkbox"
            ref={combinedRef}
            checked={value ?? false}
            onChange={(e) => {
              e.stopPropagation();
              onChange?.(e.target.checked);
            }}
            value=""
            disabled={disabled}
            onClick={onClick}
            // WebKit toggles a checkbox on a secondary click with no onChange, so the
            // controlled value could never restore.
            onAuxClick={preventDefault}
            onKeyDown={(e) => {
              onKeyDown?.(e);
              if (
                inputType !== "switch" ||
                e.key !== "Enter" ||
                e.defaultPrevented ||
                e.metaKey ||
                e.ctrlKey ||
                e.altKey ||
                e.shiftKey
              )
                return;
              e.preventDefault();
              e.stopPropagation();
              if (!e.repeat) onChange?.(!e.currentTarget.checked);
            }}
            {...rest}
            aria-invalid={itemStatus["aria-invalid"]}
            aria-describedby={itemStatus["aria-describedby"]}
            aria-labelledby={ariaLabelledBy}
          />
          <span className={CSS.BE("input", inputType, "indicator")}>
            {value ? checkedIcon : uncheckedIcon}
          </span>
        </>
      ) : value ? (
        "True"
      ) : (
        "False"
      )}
    </Button.Button>
  );
};
