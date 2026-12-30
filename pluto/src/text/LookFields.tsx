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
import { Picker, type PickerProps } from "@/text/Picker";
import { useResultAmong } from "@/text/queries";

export interface LookFieldsProps
  extends
    Omit<PickerProps, "onChange">,
    Required<Pick<LyraColor.InputProps, "fallback">> {
  /** What the text is, such as "Title", to start the two labels. */
  name?: string;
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
  ...rest
}: LookFieldsProps): ReactElement => {
  const keys = value.type === "named" ? [value.key] : [];
  const styleColor = useResultAmong({ keys }).data?.at(0)?.color;
  const [resolved] = Color.useValues([styleColor]);
  const handleChange = (next: text.Ref): void =>
    onChange(next, next.type === "fixed" && color == null ? styleColor : undefined);
  return (
    <>
      <Input.Item label={label(name, "Style")}>
        <Picker value={value} onChange={handleChange} disabled={disabled} {...rest} />
      </Input.Item>
      <Input.Item label={label(name, "Color")} align="start">
        <Color.Input
          value={color}
          fallback={resolved ?? fallback}
          onChange={onColorChange}
          disabled={disabled}
          className={CSS.BE("text-look", "color")}
        />
      </Input.Item>
    </>
  );
};
