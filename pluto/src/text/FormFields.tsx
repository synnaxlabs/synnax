// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { color, text } from "@synnaxlabs/client";
import { Form } from "@synnaxlabs/lyra/form";
import type { deep } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import type { StyledConfig } from "@/text/library";
import { LookFields, type LookFieldsProps } from "@/text/LookFields";

export interface FormFieldsProps extends Pick<LookFieldsProps, "name" | "fallback"> {
  /** The path of the values that hold the style and the color of the text. */
  path: deep.Path<StyledConfig>;
}

/** The text style and the color of an item in the enclosing form. */
export const FormFields = ({ path, ...rest }: FormFieldsProps): ReactElement => {
  const { set, batch } = Form.useContext();
  const value = Form.useFieldValue(path.textStyle);
  const itemColor = Form.useFieldValue(path.textColor, { optional: true });
  const handleColorChange = (next?: color.Ref): void => set(path.textColor, next);
  const handleChange = (next: text.Ref, nextColor?: color.Ref): void => {
    if (nextColor == null) {
      set(path.textStyle, next);
      return;
    }
    batch(() => {
      set(path.textStyle, next);
      set(path.textColor, nextColor);
    });
  };
  return (
    <LookFields
      {...rest}
      value={value}
      color={itemColor ?? undefined}
      onChange={handleChange}
      onColorChange={handleColorChange}
    />
  );
};
