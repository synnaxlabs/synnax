// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { destructor, type primitive, type record } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
  useSyncExternalStore,
} from "react";

import { context } from "@/context";
import { useKeyedListeners, type UseKeyedListenersReturn } from "@/store/store";

interface ContextValue<K extends record.Key, V> extends Pick<
  UseKeyedListenersReturn<K>,
  "subscribe"
> {
  getEntries: () => ReadonlyMap<K, V>;
}

export interface EntriesProps<K extends record.Key, V> extends PropsWithChildren {
  value: ReadonlyMap<K, V>;
}

/**
 * Entries is a created map context: a provider that publishes a value for each key, and
 * hooks bound to its own React context. Nesting is independent, so created entries
 * never read or write the map of others.
 */
export interface Entries<K extends record.Key, V> {
  /**
   * Context distributes the map to keyed consumers. It diffs value changes and notifies
   * only the listeners whose entries changed. An entry equal to the last one keeps its
   * identity.
   */
  Context: (props: EntriesProps<K, V>) => ReactElement;
  /** useEntry returns the value of the key, or undefined when it has none, re-rendering
   * only when that value changes. */
  useEntry: (key: K) => V | undefined;
  /** useEntries returns the whole map, re-rendering when any entry changes. */
  useEntries: () => ReadonlyMap<K, V>;
  /** useSelect returns the primitive that select takes from the whole map, re-rendering
   * only when it changes. */
  useSelect: <T extends primitive.Value>(
    select: (entries: ReadonlyMap<K, V>) => T,
  ) => T;
}

/**
 * createEntries mints a typed map context: a Provider that publishes a value for each
 * key and hooks that read it. Call once per use case so each map carries its own React
 * context and nests independently of other maps.
 * @param name - identifies the map in the context display name.
 * @param equal - returns whether two values of a key count as the same.
 */
export const createEntries = <V, K extends record.Key = string>(
  name: string,
  equal: (a: V, b: V) => boolean = Object.is,
): Entries<K, V> => {
  const EMPTY: ReadonlyMap<K, V> = new Map();
  const [BaseContext, useCtx] = context.create<ContextValue<K, V>>({
    defaultValue: { getEntries: () => EMPTY, subscribe: () => destructor.NOOP },
    displayName: `${name}.Context`,
  });

  const Context = ({ value, children }: EntriesProps<K, V>): ReactElement => {
    const entriesRef = useRef(value);
    const { notifyListeners, subscribe } = useKeyedListeners<K>();
    const getEntries = () => entriesRef.current;
    const ctx: ContextValue<K, V> = { getEntries, subscribe };
    useLayoutEffect(() => {
      const prev = entriesRef.current;
      if (prev === value) return;
      const next = new Map(value);
      const changed = [...prev.keys()].filter((key) => !value.has(key));
      for (const [key, entry] of value) {
        const last = prev.get(key);
        if (last !== undefined && equal(last, entry)) next.set(key, last);
        else changed.push(key);
      }
      if (changed.length === 0) return;
      entriesRef.current = next;
      notifyListeners(changed);
    }, [value, notifyListeners]);
    return <BaseContext value={ctx}>{children}</BaseContext>;
  };

  // The map is known on the first render, so the server renders it too.
  const useEntry = (key: K): V | undefined => {
    const { getEntries, subscribe } = useCtx();
    const getEntry = (): V | undefined => getEntries().get(key);
    return useSyncExternalStore(
      (onStoreChange) => subscribe(onStoreChange, key),
      getEntry,
      getEntry,
    );
  };

  const useEntries = (): ReadonlyMap<K, V> => {
    const { getEntries, subscribe } = useCtx();
    return useSyncExternalStore(subscribe, getEntries, getEntries);
  };

  const useSelect = <T extends primitive.Value>(
    select: (entries: ReadonlyMap<K, V>) => T,
  ): T => {
    const { getEntries, subscribe } = useCtx();
    const getSelected = (): T => select(getEntries());
    return useSyncExternalStore(subscribe, getSelected, getSelected);
  };

  return { Context, useEntry, useEntries, useSelect };
};
