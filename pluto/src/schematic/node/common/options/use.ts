// Copyright 2026 Synnax Labs, Inc.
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

/** A state that a node draws: an entry of its enumeration, with its color resolved. */
export interface State
  extends
    Pick<enumeration.Entry, "key" | "name" | "value">,
    Partial<Pick<enumeration.Entry, "abnormal">> {
  color?: color.Color;
}

/** @returns the name a state shows, falling back to its value. */
export const optionName = ({ name, value }: Pick<State, "name" | "value">): string =>
  name || `Option ${value}`;

export interface UseReturn {
  /** The entries of the enumeration. Empty for a node that names none. */
  states: State[];
  /** Set while the enumeration loads, when states is empty. */
  loading: boolean;
}

/** Returns the states that a node draws: the entries of the enumeration it names. */
export const use = (key: enumeration.Key | undefined): UseReturn => {
  const resolve = Color.useResolve();
  const { data, variant } = Enumeration.useResult(key == null ? null : { key });
  const states = (data?.entries ?? []).map(({ key, name, value, abnormal, color }) => ({
    key,
    name,
    value,
    abnormal,
    color: color == null ? undefined : resolve(color),
  }));
  return { states, loading: variant === "loading" };
};
