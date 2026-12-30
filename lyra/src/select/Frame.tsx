// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, type destructor, type optional, type record } from "@synnaxlabs/x";
import {
  type PropsWithChildren,
  type ReactElement,
  useEffect,
  useState,
  useSyncExternalStore,
} from "react";

import { Dialog } from "@/dialog";
import { useSyncedRef } from "@/hooks";
import { List } from "@/list";
import { Context } from "@/select/Context";
import { onFirstInput } from "@/select/firstInput";
import { type Registry, RegistryContext, useRegistry } from "@/select/registry";
import { KeyboardContext, ViewingContext } from "@/select/scope";
import {
  useMultiple,
  type UseMultipleProps,
  useSingle,
  type UseSingleProps,
} from "@/select/use";

interface MultipleProviderProps<
  K extends record.Key = record.Key,
> extends PropsWithChildren<UseMultipleProps<K>> {}

const MultipleProvider = <K extends record.Key = record.Key>({
  children,
  ...rest
}: MultipleProviderProps<K>): ReactElement => {
  const { value, allowNone } = rest;
  const { keyboard, ...res } = useMultiple(rest);
  // Mirrors useMultiple: a click that would empty the selection returns before
  // onChange and before the dialog closes.
  const reselectNoop = allowNone === false;
  return (
    <Context value={value} reselectNoop={reselectNoop} {...res}>
      <KeyboardContext value={keyboard}>{children}</KeyboardContext>
    </Context>
  );
};

interface SingleProviderProps<
  K extends record.Key = record.Key,
> extends PropsWithChildren<UseSingleProps<K>> {}

const SingleProvider = <K extends record.Key = record.Key>({
  children,
  ...rest
}: SingleProviderProps<K>): ReactElement => {
  const { value, allowNone, closeDialogOnSelect, onReselect } = rest;
  const { keyboard, ...res } = useSingle(rest);
  // Mirrors useSingle: a re-select calls onReselect, closes the dialog when it closes
  // on select, and clears the selection otherwise when allowNone is set.
  const reselectNoop =
    allowNone !== true && closeDialogOnSelect !== true && onReselect == null;
  return (
    <Context<K> value={value} reselectNoop={reselectNoop} {...res}>
      <KeyboardContext value={keyboard}>{children}</KeyboardContext>
    </Context>
  );
};

/** Props a custom {@link Frame} trigger receives. */
export interface TriggerProps<
  K extends record.Key,
  E extends record.Keyed<K> | undefined,
> {
  value: K | null;
  /** Reads the entry for a key, subscribing to its changes. */
  useItem: (key: K) => E;
  /** Opens the dialog. */
  onClick: () => void;
}

interface BaseFrameProps<
  K extends record.Key,
  E extends record.Keyed<K> | undefined,
> extends optional.Optional<Omit<List.FrameProps<K, E>, "onChange">, "data"> {
  /**
   * Whether to list the selected entries first each time the enclosing dialog opens.
   * The order holds while the dialog stays open, except that an entry that loads before
   * the user's first input joins the front. A search lists its matches in their own
   * order.
   */
  selectedFirst?: boolean;
}

export interface MultipleFrameProps<
  K extends record.Key,
  E extends record.Keyed<K> | undefined,
>
  extends BaseFrameProps<K, E>, UseMultipleProps<K> {
  multiple: true;
}

export interface SingleFrameProps<
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K> | undefined,
>
  extends BaseFrameProps<K, E>, UseSingleProps<K> {
  multiple?: false;
}

/** Props for {@link Frame}. Set `multiple` to switch to a multi-entry selection. */
export type FrameProps<
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K>,
> = MultipleFrameProps<K, E> | SingleFrameProps<K, E>;

const EMPTY: never[] = [];
const NONE_SELECTED = { keys: EMPTY, pending: EMPTY };

const NOOP_SUBSCRIBE = (): destructor.Destructor => () => {};

// Lists first the entries that were selected when the dialog opened. A null value
// turns the order off.
const useSelectedFirst = <K extends record.Key, E extends record.Keyed<K> | undefined>(
  registry: Registry,
  data: K[],
  getItem: List.GetItem<K, E> | undefined,
  subscribe: List.FrameProps<K, E>["subscribe"],
  value: K[] | null,
): K[] => {
  const { visible } = Dialog.useContext();
  const [opened, setOpened] = useState(false);
  const [front, setFront] = useState<K[]>(EMPTY);
  const [selected, setSelected] = useState<{ keys: K[]; pending: K[] }>(NONE_SELECTED);
  // Only a readable entry goes first. A fixed item keeps its own place, and a deleted
  // entry stays out of the list.
  const readable = (key: K): boolean =>
    getItem == null ? data.includes(key) : getItem(key) != null;
  if (opened !== visible) {
    setOpened(visible);
    const keys = visible && value != null ? value : EMPTY;
    const first = keys.filter(readable);
    setFront(first);
    const loading = (key: K): boolean => !registry.hasItem(key) && !readable(key);
    const pending = getItem == null ? EMPTY : keys.filter(loading);
    setSelected({ keys: [...first, ...pending], pending });
  }
  // An entry still loading when the dialog opens goes first once it loads, after the
  // entries already there, until the user's first input. An entry that is deleted while
  // the dialog is open leaves the front. Subscribing fetches only what is not loaded.
  const readRef = useSyncedRef({ getItem, subscribe });
  useEffect(() => {
    const { getItem, subscribe } = readRef.current;
    if (getItem == null || subscribe == null || selected.keys.length === 0) return;
    const waiting = new Set(selected.pending);
    const read = (key: K): void => {
      const loaded = readRef.current.getItem?.(key) != null;
      if (loaded) {
        if (waiting.delete(key)) setFront((keys) => [...keys, key]);
      } else if (!waiting.has(key)) setFront((keys) => keys.filter((k) => k !== key));
    };
    const stops = new Map(
      selected.keys.map((key) => [key, subscribe(() => read(key), key)]),
    );
    const stopWaiting = (): void => {
      waiting.forEach((key) => {
        stops.get(key)?.();
        stops.delete(key);
      });
      waiting.clear();
    };
    const stopInput = onFirstInput(registry, stopWaiting);
    return () => {
      stopInput();
      stops.forEach((stop) => stop());
    };
  }, [selected, readRef, registry]);
  const isSearching = (): boolean => registry.getTerm() !== "";
  const searching = useSyncExternalStore(
    value == null ? NOOP_SUBSCRIBE : registry.subscribe,
    isSearching,
    isSearching,
  );
  if (searching || front.length === 0) return data;
  const first = front.filter(readable);
  if (first.length === 0) return data;
  const placed = new Set(first);
  return [...first, ...data.filter((k) => !placed.has(k))];
};

/**
 * Provides the options and the selection state to its children, with no UI of its own.
 * The options are its `data`, if any, and the {@link Item}s rendered outside an
 * {@link Items} block.
 */
export const Frame = <
  K extends record.Key = record.Key,
  E extends record.Keyed<K> | undefined = record.Keyed<K>,
>(
  props: FrameProps<K, E>,
): ReactElement => {
  const {
    data = EMPTY,
    getItem,
    subscribe,
    itemHeight,
    multiple,
    onFetchMore,
    overscan,
    virtual = false,
    pinned,
    value,
    onChange,
    selectedFirst = false,
    keysActive,
    ...rest
  } = props;
  const registry = useRegistry();
  const { visible } = Dialog.useContext();
  const [viewing, setViewing] = useState(false);
  // A dialog that closes drops its view.
  if (viewing && !visible) setViewing(false);
  const ordered = useSelectedFirst(
    registry,
    data,
    getItem,
    subscribe,
    selectedFirst ? array.toArray<K>(value) : null,
  );
  return (
    <List.Frame<K, E>
      data={ordered}
      getItem={getItem}
      subscribe={subscribe}
      onFetchMore={onFetchMore}
      itemHeight={itemHeight}
      overscan={overscan}
      virtual={virtual}
      pinned={pinned}
    >
      <RegistryContext value={registry}>
        <ViewingContext value={setViewing}>
          {multiple ? (
            <MultipleProvider
              value={value}
              onChange={onChange}
              keysActive={viewing ? false : keysActive}
              {...rest}
            />
          ) : (
            <SingleProvider
              value={value}
              onChange={onChange}
              keysActive={viewing ? false : keysActive}
              {...rest}
            />
          )}
        </ViewingContext>
      </RegistryContext>
    </List.Frame>
  );
};
Frame.displayName = "Select.Frame";
