// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, destructor, type record } from "@synnaxlabs/x";
import {
  type Context as ReactContext,
  type PropsWithChildren,
  type ReactElement,
  useLayoutEffect,
  useRef,
  useSyncExternalStore,
} from "react";

import { context } from "@/context";
import { useSyncedRef } from "@/hooks";
import { useKeyedListeners, type UseKeyedListenersReturn } from "@/store/store";

export type MembershipValue<K extends record.Key = record.Key> = K | K[] | undefined;

const contains = <K extends record.Key>(value: MembershipValue<K>, key: K): boolean => {
  if (value === undefined) return false;
  if (Array.isArray(value)) return value.includes(key);
  return value === key;
};

interface ContextValue<K extends record.Key = record.Key> extends Pick<
  UseKeyedListenersReturn<K>,
  "subscribe"
> {
  onItem: (key: K) => void;
  setValue: (keys: K[]) => void;
  clear: () => void;
  getValue: () => MembershipValue<K>;
}

export interface MembershipProps<K extends record.Key = record.Key>
  extends
    PropsWithChildren,
    Partial<Pick<ContextValue<K>, "onItem" | "setValue" | "clear">> {
  value: MembershipValue<K>;
}

export interface MembershipItem {
  member: boolean;
  onItem: () => void;
}

/**
 * Membership is a created set-membership context: a provider that publishes a
 * controlled set of keys plus hooks bound to its own React context. Nesting is
 * independent, so a created membership never reads or writes the set of another.
 */
export interface Membership<K extends record.Key = record.Key> {
  /**
   * Context distributes the controlled set to keyed consumers. It diffs value changes
   * and notifies only the listeners whose keys entered, left, or moved in the set, so
   * item re-renders stay surgical via useItem.
   */
  Context: (props: MembershipProps<K>) => ReactElement;
  /** The React context under {@link Context}, for a part drawn elsewhere. */
  base: ReactContext<unknown>;
  useContext: () => ContextValue<K>;
  /**
   * useItem subscribes a single keyed item to the enclosing Provider, re-rendering only
   * when this key's membership flips, and returns a bound onItem action request.
   */
  useItem: (key: K) => MembershipItem;
  /** useIsMember subscribes a single keyed item, re-rendering only when it enters or
   * leaves the set. */
  useIsMember: (key: K) => boolean;
  /** useMembers returns the current members in order. */
  useMembers: () => K[];
  /**
   * useMemberAmong returns the member among the given keys, or undefined when none of
   * them is a member. It subscribes only to the given keys, so consumers stay isolated
   * from changes to the rest of the set. When more than one is a member, the earliest
   * in the set's order wins.
   */
  useMemberAmong: (keys: K[]) => K | undefined;
}

const NOOP = () => {};

const indexes = (value: MembershipValue): Map<record.Key, number> =>
  new Map(array.toArray(value).map((k, i) => [k, i]));

/**
 * createMembership mints a typed set-membership context: a Provider that publishes a
 * controlled set of keys and hooks that read it. Call once per use case so each set
 * carries its own React context and nests independently of other sets.
 * @param name - identifies the set in the context display name.
 */
export const createMembership = (name: string): Membership => {
  const [BaseContext, useCtx] = context.create<ContextValue>({
    defaultValue: {
      clear: NOOP,
      getValue: () => undefined,
      onItem: NOOP,
      setValue: NOOP,
      subscribe: () => NOOP,
    },
    displayName: `${name}.Context`,
  });

  const Context = ({
    value,
    onItem = NOOP,
    setValue = NOOP,
    clear = NOOP,
    children,
  }: MembershipProps): ReactElement => {
    const valueRef = useRef(value);
    const { notifyListeners, subscribe } = useKeyedListeners();
    const getValue = () => valueRef.current;
    // Read through a ref so a caller's new callbacks do not re-render every item.
    const actionsRef = useSyncedRef({ onItem, setValue, clear });
    const ctx: ContextValue = {
      onItem: (key) => actionsRef.current.onItem(key),
      setValue: (keys) => actionsRef.current.setValue(keys),
      clear: () => actionsRef.current.clear(),
      subscribe,
      getValue,
    };
    useLayoutEffect(() => {
      const prev = indexes(valueRef.current);
      const next = indexes(value);
      const changed = [...new Set([...prev.keys(), ...next.keys()])].filter(
        (k) => prev.get(k) !== next.get(k),
      );
      valueRef.current = value;
      if (changed.length > 0) notifyListeners(changed);
    }, [value, notifyListeners]);
    return <BaseContext value={ctx}>{children}</BaseContext>;
  };

  const useContext = (): ContextValue => useCtx();

  // The value is known on the first render, so the server renders it too.
  const useIsMember = (key: record.Key): boolean => {
    const { getValue, subscribe } = useContext();
    const isMember = (): boolean => contains(getValue(), key);
    return useSyncExternalStore(
      (onStoreChange) => subscribe(onStoreChange, key),
      isMember,
      isMember,
    );
  };

  const useItem = (key: record.Key): MembershipItem => {
    const { onItem } = useContext();
    const member = useIsMember(key);
    const handleItem = () => onItem(key);
    return { member, onItem: handleItem };
  };

  const useMemberAmong = (keys: record.Key[]): record.Key | undefined => {
    const { getValue, subscribe } = useContext();
    const memberAmong = (): record.Key | undefined => {
      const value = getValue();
      if (value === undefined) return undefined;
      return array.toArray(value).find((key) => keys.includes(key));
    };
    return useSyncExternalStore(
      (onStoreChange) => {
        const destructors = keys.map((key) => subscribe(onStoreChange, key));
        return () => destructor.unwind(...destructors);
      },
      memberAmong,
      memberAmong,
    );
  };

  const useMembers = (): record.Key[] => {
    const { getValue, subscribe } = useContext();
    const res = useSyncExternalStore(subscribe, getValue, getValue);
    return res == null ? [] : array.toArray(res);
  };

  return {
    base: BaseContext as unknown as ReactContext<unknown>,
    Context,
    useContext,
    useItem,
    useIsMember,
    useMembers,
    useMemberAmong,
  };
};
