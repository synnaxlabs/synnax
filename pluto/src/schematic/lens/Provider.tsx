// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { channel } from "@synnaxlabs/client";
import { primitive } from "@synnaxlabs/x";
import {
  createContext,
  type PropsWithChildren,
  type ReactElement,
  use,
  useLayoutEffect,
  useState,
  useSyncExternalStore,
} from "react";

import { type Facts, type Focus, type Key, Store } from "@/schematic/lens/store";

const Context = createContext<Store | null>(null);
Context.displayName = "Schematic.LensContext";

export interface ProviderProps extends PropsWithChildren {
  lens: Key;
}

/** Provider fades the parts inside it that its lens does not keep. */
export const Provider = ({ lens, children }: ProviderProps): ReactElement => {
  const [store] = useState(() => new Store(lens));
  useLayoutEffect(() => store.setLens(lens), [store, lens]);
  return <Context value={store}>{children}</Context>;
};

/** Reports what a lens reads of a part, by the key of its node or line. */
export const useReport = (
  key: string,
  { active, control, reading, offNominal, lost }: Facts,
): void => {
  const store = use(Context);
  // A layout effect, so a part that mounts under a lens never shows faded first.
  useLayoutEffect(
    () => store?.report(key, { active, control, reading, offNominal, lost }),
    [store, key, active, control, reading, offNominal, lost],
  );
  useLayoutEffect(() => () => store?.remove(key), [store, key]);
};

const subscribeNone = (): (() => void) => () => {};

/** @returns whether the part draws faded. Outside of a schematic no part does. */
export const useFaded = (key: string): boolean => {
  const store = use(Context);
  return useSyncExternalStore(
    store?.subscribe ?? subscribeNone,
    () => store?.isFaded(key) ?? false,
  );
};

/** @returns the keys of the parts among keys that draw faded. */
export const useFadedKeys = (keys: string[]): Set<string> => {
  const store = use(Context);
  // A string compares by value, so a change to other parts renders nothing.
  const faded = useSyncExternalStore(
    store?.subscribe ?? subscribeNone,
    () => store?.filterFaded(keys).join(",") ?? "",
  );
  return new Set(faded.split(","));
};

export interface LostProps {
  /** The channel that the part reads. */
  channel: channel.Key;
  stale: boolean;
  /** Whether a sample has arrived. */
  received: boolean;
  deleted: boolean;
}

/** @returns whether a part that reads a channel shows no live data. */
export const isLost = ({ channel, stale, received, deleted }: LostProps): boolean =>
  stale || deleted || (primitive.isNonZero(channel) && !received);

/** @returns a function that sets the part under the pointer, or null for none. */
export const useHover = (): ((key: string | null) => void) => {
  const store = use(Context);
  return (key) => store?.setHovered(key);
};

/** @returns the lens in effect, a preview included. It is all outside a schematic. */
export const useKey = (): Key => {
  const store = use(Context);
  return useSyncExternalStore(
    store?.subscribe ?? subscribeNone,
    () => store?.getLens() ?? "all",
  );
};

/** Keeps only the given parts bright, over the lens. Null leaves it to the lens. */
export const useFocus = (
  parts: ReadonlySet<string> | null,
  { fadesLost = false }: Pick<Focus, "fadesLost"> = {},
): void => {
  const store = use(Context);
  useLayoutEffect(
    () => store?.setFocus(parts == null ? null : { parts, fadesLost }),
    [store, parts, fadesLost],
  );
  // Apart, so a move from one line to the next never brings every part back between.
  useLayoutEffect(() => () => store?.setFocus(null), [store]);
};
