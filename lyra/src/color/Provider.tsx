// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { color, TimeStamp } from "@synnaxlabs/x";
import type { PropsWithChildren, ReactElement } from "react";
import * as z from "zod";

import { context } from "@/context";
import { useSyncedRef } from "@/hooks";
import { state } from "@/state";

export const relevancyZ = z.object({
  lastUsed: z.number(),
  count: z.number(),
  relevance: z.number(),
});

export const frequentZ = z.record(z.string(), relevancyZ);

export interface Frequent extends z.infer<typeof frequentZ> {}

export const contextStateZ = z.object({ frequent: frequentZ });

export interface ContextState extends z.infer<typeof contextStateZ> {}

export interface ContextValue extends ContextState {
  presets: color.Color[];
  updateFrequent: (color: color.Color) => void;
}

export const ZERO_CONTEXT_STATE: ContextState = { frequent: {} };

const [Context, useContext] = context.create<ContextValue>({
  defaultValue: { ...ZERO_CONTEXT_STATE, presets: [], updateFrequent: () => undefined },
  displayName: "Color.Context",
});

/** The contexts of this module, for a bridge to another place in the React tree. */
export const CONTEXTS = [Context];
export { useContext };

const RECENCY_WEIGHT = 0.6;
const FREQUENCY_WEIGHT = 0.4;

export const recalculate = (limit: number, frequent: Frequent): Frequent => {
  const now = Number(TimeStamp.now().valueOf());
  const maxFrequency = Object.values(frequent).reduce(
    (acc, { count }) => Math.max(acc, count),
    0,
  );
  const maxAge = Object.values(frequent).reduce(
    (acc, { lastUsed }) => Math.max(acc, now - lastUsed),
    0,
  );
  Object.entries(frequent).forEach(([hex, { lastUsed, count }]) => {
    const age = Math.max(0, now - lastUsed);
    const normalizedRecency = maxAge === 0 ? 1 : 1 - age / maxAge;
    const normalizedFrequency = count / maxFrequency;
    const relevance =
      normalizedRecency * RECENCY_WEIGHT + normalizedFrequency * FREQUENCY_WEIGHT;
    frequent[hex] = { lastUsed, count, relevance };
  });
  const entries = Object.entries(frequent);
  if (entries.length <= limit) return frequent;
  entries.sort((a, b) => b[1].relevance - a[1].relevance);
  return Object.fromEntries(entries.slice(0, limit));
};

export interface ProviderProps extends PropsWithChildren<{}> {
  /** The color state. Set it, with `onChange`, to let the caller own it. */
  value?: ContextState;
  onChange?: (state: ContextState) => void;
  /** Colors that every picker below offers after the theme colors. */
  presets?: color.Crude[];
}

export const Provider = ({
  value: controlled,
  onChange,
  presets = [],
  children,
}: ProviderProps): ReactElement => {
  const [value, setValue] = state.usePurePassthrough({
    initialValue: ZERO_CONTEXT_STATE,
    value: controlled,
    onChange,
  });

  const valueRef = useSyncedRef(value);

  const updateFrequent = (colorVal: color.Color) => {
    const prev = valueRef.current;
    const hex = color.hex(colorVal);
    const count = prev.frequent[hex]?.count ?? 0;
    const next: Frequent = {
      ...prev.frequent,
      [hex]: {
        lastUsed: Number(TimeStamp.now().valueOf()),
        count: count + 1,
        relevance: 0,
      },
    };
    const nextFreq = recalculate(10, next);
    setValue({ ...prev, frequent: nextFreq });
  };

  const memoValue = { ...value, presets: presets.map(color.construct), updateFrequent };
  return <Context value={memoValue}>{children}</Context>;
};

export const useFrequent = (): color.Color[] => {
  const { frequent } = useContext();
  return Object.keys(frequent).map((hex) => color.construct(hex));
};

/** @returns the presets of the nearest {@link Provider}. */
export const usePresets = (): color.Color[] => useContext().presets;

export const useFrequentUpdater = (): ((color: color.Color) => void) => {
  const { updateFrequent } = useContext();
  return updateFrequent;
};
