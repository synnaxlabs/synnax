// Copyright 2027 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { enumeration } from "@synnaxlabs/client";
import type { color } from "@synnaxlabs/x";

import { Color } from "@/color";
import { Enumeration } from "@/enumeration";

/** A state to draw: an entry of its enumeration, with its color resolved. */
export interface State
  extends
    Pick<enumeration.Entry, "key" | "name" | "value">,
    Partial<Pick<enumeration.Entry, "abnormal">> {
  color?: color.Color;
}

/** @returns the name a state shows, falling back to its value. */
export const optionName = ({ name, value }: Pick<State, "name" | "value">): string =>
  name || `Option ${value}`;

/** @returns whether any state has a color. With none, no strip shows the state. */
export const hasColors = (states: Pick<State, "color">[]): boolean =>
  states.some(({ color }) => color != null);

export interface UseReturn {
  /** The entries of the enumeration. Empty with no enumeration. */
  states: State[];
  /** Set while the enumeration loads, when states is empty. */
  loading: boolean;
}

/** Returns the states of an enumeration: its entries, with their colors resolved. */
export const use = (key: enumeration.Key | undefined): UseReturn => {
  const { data, variant } = Enumeration.useResult(key == null ? null : { key });
  const entries = data?.entries ?? [];
  const colors = Color.useValues(entries.map((e) => e.color));
  const states = entries.map(({ key, name, value, abnormal }, i) => ({
    key,
    name,
    value,
    abnormal,
    color: colors[i],
  }));
  return { states, loading: variant === "loading" };
};
