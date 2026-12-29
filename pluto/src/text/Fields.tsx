// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Form } from "@synnaxlabs/lyra/form";
import type { Input } from "@synnaxlabs/lyra/input";
import { Select } from "@synnaxlabs/lyra/select";
import { Theming } from "@synnaxlabs/lyra/theming";
import type { ReactElement } from "react";

import { Color } from "@/color";
import { formPath } from "@/text/queries";

const SIZE_BOUNDS = { lower: 8, upper: 120 };
const SIZE_DRAG_SCALE = { x: 0.1, y: 0.1 };

export interface FieldProps extends Pick<
  Input.ItemProps,
  "align" | "padHelpText" | "showLabel"
> {}

/** The font size of the text style in the enclosing form, in pixels. */
export const SizeField = (props: FieldProps): ReactElement => (
  <Form.NumericField
    path={formPath.size}
    label="Size"
    inputProps={{
      "aria-label": "Size",
      bounds: SIZE_BOUNDS,
      dragScale: SIZE_DRAG_SCALE,
      endContent: "px",
      integer: true,
      onlyChangeOnBlur: true,
    }}
    {...props}
  />
);

/** The font weight of the text style in the enclosing form. */
export const WeightField = (props: FieldProps): ReactElement => (
  <Form.Field<number> path={formPath.weight} label="Weight" {...props}>
    {(p) => <Select.Text.Weight aria-label="Weight" {...p} />}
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
