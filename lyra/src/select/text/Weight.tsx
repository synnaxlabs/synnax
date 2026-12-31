// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { ReactElement } from "react";

import type { Component } from "@/component";
import type { Select } from "@/select";
import { Buttons } from "@/select/Buttons";
import { Item } from "@/select/Item";

export interface WeightProps extends Select.ButtonsProps<number> {
  /** The size of each button. */
  size?: Component.Size;
}

const NAMES: ReadonlyMap<number, string> = new Map([
  [250, "Light"],
  [400, "Normal"],
  [500, "Medium"],
  [600, "Bold"],
]);

/** @returns the name of the font weight, or its number when it has no name. */
export const weightName = (weight: number): string =>
  NAMES.get(weight) ?? weight.toString();

/**
 * Buttons that pick a font weight by its name. A value with no name, such as 700, gets
 * a button of its own that shows the number.
 */
export const Weight = ({ value, size, ...rest }: WeightProps): ReactElement => (
  <Buttons value={value} {...rest}>
    {Array.from(NAMES, ([weight, name]) => (
      <Item key={weight} itemKey={weight} size={size}>
        {name}
      </Item>
    ))}
    {typeof value === "number" && !NAMES.has(value) && (
      <Item itemKey={value} size={size}>
        {value}
      </Item>
    )}
  </Buttons>
);
