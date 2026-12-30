// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import "@/text/LookFields.css";

import type { color, text } from "@synnaxlabs/client";
import type { Color as LyraColor } from "@synnaxlabs/lyra/color";
import { Input } from "@synnaxlabs/lyra/input";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { CSS } from "@/css";
import { type Change, useApply, useLook } from "@/text/library";
import { Picker, type PickerProps } from "@/text/Picker";

export interface LookFieldsProps
  extends
    Omit<PickerProps, "values" | "onChange">,
    Required<Pick<LyraColor.InputProps, "fallback">> {
  /** What the text is, such as "Title", to start the two labels. */
  name?: string;
  /** What the item points at or holds. */
  value: text.Ref;
  /** The color of the item itself. Absent, it shows the color of its style. */
  color?: color.Ref;
  /**
   * Called when the user picks a style, a size, or a weight. A size or a weight takes
   * the item off its style, so a color that only the style gave comes with it, and the
   * item keeps its look.
   */
  onChange: (value: text.Ref, color?: color.Ref) => void;
  onColorChange: (color?: color.Ref) => void;
}

const label = (name: string | undefined, field: "Style" | "Color"): string =>
  name == null ? field : `${name} ${field.toLowerCase()}`;

/**
 * The text style of an item, with its color beside it. A color never takes the item off
 * its style, and Auto shows the color of the style.
 */
export const LookFields = ({
  name,
  value,
  color,
  fallback,
  onChange,
  onColorChange,
  disabled,
}: LookFieldsProps): ReactElement => {
  const apply = useApply();
  const styleColor = useLook(value).color;
  const handleChange = (change: Change): void => {
    const next = apply({ textStyle: value, textColor: color }, change);
    onChange(next.textStyle, color == null ? next.textColor : undefined);
  };
  return (
    <>
      <Input.Item label={label(name, "Style")}>
        <Picker values={[value]} onChange={handleChange} disabled={disabled} />
      </Input.Item>
      <Input.Item label={label(name, "Color")} align="start">
        <Color.Input
          value={color}
          fallback={styleColor ?? fallback}
          onChange={onColorChange}
          disabled={disabled}
          className={CSS.BE("text-look", "color")}
        />
      </Input.Item>
    </>
  );
};
