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
import type { color } from "@synnaxlabs/x";
import type { ReactElement } from "react";

import { ColorField } from "@/platform/multiedit/Colors";

/** The text of one element, and the color it paints when nothing sets one. */
export interface TextValue extends Text.StyledConfig {
  fallback: color.Crude;
}

/** Changes the text of one element, and keeps the rest of its config. */
export interface EditText {
  <C extends Text.StyledConfig>(config: C): C;
}

/** An element whose config holds a text style. */
export interface Texted<C extends object> {
  key: string;
  config: Extract<C, Text.StyledConfig>;
}

const hasText = <C extends object>(
  config: C,
): config is Extract<C, Text.StyledConfig> => "textStyle" in config;

/** @returns the elements whose config holds a text style, by key. */
export const textedOf = <C extends object>(configs: Map<string, C>): Texted<C>[] =>
  [...configs].flatMap(([key, config]) => (hasText(config) ? [{ key, config }] : []));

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
        onChange={(change) => onChange((config) => apply(config, change))}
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
      onChange={(textColor) => onChange((config) => ({ ...config, textColor }))}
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
