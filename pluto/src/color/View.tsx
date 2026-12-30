// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Color } from "@synnaxlabs/lyra/color";
import { Form } from "@synnaxlabs/lyra/form";
import type { theme } from "@synnaxlabs/lyra/theme";
import { color } from "@synnaxlabs/x";
import type { ReactElement, ReactNode } from "react";

import { formPath } from "@/color/queries";
import { Item } from "@/item";

const ValuesField = (): ReactElement => {
  const light = Form.useField<color.Crude, color.Color>(formPath.light);
  const dark = Form.useField<color.Crude | undefined, color.Color | undefined>(
    formPath.dark,
  );
  return (
    <Color.PairEditor
      label={<Item.Label>Color</Item.Label>}
      value={{ light: light.value, dark: dark.value }}
      onChange={(next: theme.Pair) => {
        if (next.light !== light.value) light.onChange(color.construct(next.light));
        if (next.dark !== dark.value)
          dark.onChange(next.dark == null ? undefined : color.construct(next.dark));
      }}
    />
  );
};

export interface FieldsProps
  extends
    Pick<Item.ViewProps, "note" | "footer">,
    Pick<Item.NameFieldProps, "onEnter"> {
  /** The control of a Palette field, between the name and the color. */
  palette?: ReactNode;
}

/**
 * The fields of the named color of the enclosing form, as a picker view: the name, an
 * optional palette, and the color.
 */
export const Fields = ({ onEnter, palette, ...rest }: FieldsProps): ReactElement => (
  <Item.View {...rest}>
    <Item.NameField path={formPath.name} onEnter={onEnter} />
    {palette != null && <Item.Field label="Palette">{palette}</Item.Field>}
    <ValuesField />
  </Item.View>
);
