// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { Input } from "@synnaxlabs/lyra/input";
import { Text } from "@synnaxlabs/pluto";
import type { color as xcolor } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ColorField } from "@/platform/multiedit/Colors";

/** The text of one element, and the color it paints when nothing sets one. */
export interface TextValue extends Text.Item {
  fallback: xcolor.Crude;
}

/** Changes the text of one element, and keeps the rest of its config. */
export interface EditText {
  <I extends Text.Item>(item: I): I;
}

export interface TextFieldsProps {
  /** The text of each element. Must not be empty. */
  values: TextValue[];
  /** Called with the change to make to each element, as one edit. */
  onChange: (edit: EditText) => void;
}

/** Edits the text style of several elements. It shows Mixed where they differ. */
export const TextStyleField = ({ values, onChange }: TextFieldsProps): ReactElement => {
  const apply = Text.useApply();
  return (
    <Input.Item label="Style" padHelpText={false}>
      <Text.Picker
        values={values.map((v) => v.textStyle)}
        onChange={(change) => onChange((item) => apply(item, change))}
      />
    </Input.Item>
  );
};

/**
 * Edits the text color of several elements. Auto shows the color of the text style. It
 * shows Mixed where the elements differ.
 */
export const TextColorField = ({ values, onChange }: TextFieldsProps): ReactElement => {
  const resolve = Text.useResolve();
  return (
    <ColorField
      label="Color"
      values={values.map(({ textStyle, textColor, fallback }) => ({
        value: textColor,
        fallback: resolve(textStyle).color ?? fallback,
      }))}
      onChange={(textColor) => onChange((item) => ({ ...item, textColor }))}
    />
  );
};

/** Edits the text style of several elements, and the color beside it. */
export const TextFields = (props: TextFieldsProps): ReactElement => (
  <>
    <TextStyleField {...props} />
    <TextColorField {...props} />
  </>
);
