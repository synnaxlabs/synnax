// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Component } from "@synnaxlabs/lyra/component";
import { Form } from "@synnaxlabs/lyra/form";
import type { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { formPath } from "@/text/queries";

/** The props of an input that holds the font size of text, in pixels. */
export const SIZE_INPUT_PROPS = {
  "aria-label": "Size",
  bounds: { lower: 8, upper: 120 },
  dragScale: { x: 0.1, y: 0.1 },
  endContent: "px",
  integer: true,
  onlyChangeOnBlur: true,
} satisfies Partial<Input.NumericProps>;

export interface FieldProps extends Pick<
  Input.ItemProps,
  "align" | "grow" | "padHelpText" | "showLabel"
> {
  /** The size of the control. */
  size?: Component.Size;
}

/** The font size of the text style in the enclosing form, in pixels. */
export const SizeField = ({ size, ...rest }: FieldProps): ReactElement => (
  <Form.NumericField
    path={formPath.size}
    label="Size"
    inputProps={{ ...SIZE_INPUT_PROPS, size }}
    {...rest}
  />
);

/** The font weight of the text style in the enclosing form. */
export const WeightField = ({ size, ...rest }: FieldProps): ReactElement => (
  <Form.Field<number> path={formPath.weight} label="Weight" {...rest}>
    {(p) => <Select.Text.Weight aria-label="Weight" size={size} {...p} />}
  </Form.Field>
);

/** The color of the text style in the enclosing form. With none, the theme picks. */
export const ColorField = (props: FieldProps): ReactElement => (
  <Color.Field
    path={formPath.color}
    fallback={Theming.use().colors.gray.l11}
    {...props}
  />
);
