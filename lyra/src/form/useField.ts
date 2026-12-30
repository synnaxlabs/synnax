// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { array, type compare, deep, type record, state } from "@synnaxlabs/x";
import { useEffect, useRef, useSyncExternalStore } from "react";

import { type ContextValue, useContext } from "@/form/Context";
import type { FieldState, GetOptions, RequiredGetOptions } from "@/form/state";
import type { Status } from "@/status";

export type ContextOptions = {
  ctx?: ContextValue<any>;
};

export type UseFieldOptions<I, O = I> = ContextOptions & {
  onChange?: (value: O, ctx: ContextValue) => void;
};

/** Return value for {@link useField}. Spread it onto an input. */
export interface UseFieldReturn<I, O = I> extends Omit<FieldState<I>, "draft"> {
  onChange: (value: O) => void;
  setStatus: (status: Status.Crude) => void;
  status: Status.Crude;
  preview?: boolean;
}

interface UseField {
  <I, O = I>(
    path: deep.Target<I>,
    opts?: RequiredGetOptions & UseFieldOptions<I, O>,
  ): UseFieldReturn<I, O>;
  <I, O = I>(
    path: deep.Target<I>,
    opts?: GetOptions & UseFieldOptions<I, O>,
  ): UseFieldReturn<I, O> | null;
}

/**
 * Binds one field of the enclosing form, re-rendering the caller only when that field
 * changes. The return value satisfies {@link Input.Control}, so it spreads onto any
 * input.
 *
 * @example const { value, onChange } = Form.useField(path.name);
 * @throws {Error} if the path holds no value and `optional` is not set.
 */
export const useField = (<I, O = I>(
  path: deep.Target<I>,
  opts: UseFieldOptions<I, O> & GetOptions = {},
): UseFieldReturn<I, O> | null => {
  const { optional = false, onChange } = opts;
  const ctx = useContext(opts?.ctx, `useField(${String(path)})`);
  const { get, bind, set, setStatus, clearDraft } = ctx;

  const handleChange = (value: O) => {
    onChange?.(value, ctx);
    set(path, value as unknown as I);
  };

  const handleSetStatus = (status: Status.Crude) => setStatus(path, status);
  // The form state lives in memory, so a server render reads it like the client does.
  const getSnapshot = () => get(path, { optional });
  const state = useSyncExternalStore(bind, getSnapshot, getSnapshot);
  const key = String(path);
  const drafting = state?.draft != null;
  useEffect(() => {
    if (!drafting) return;
    // An input that sends its text on blur has already lost the focus.
    if (document.activeElement === document.body) {
      clearDraft(key);
      return;
    }
    const handleFocusOut = ({ target }: FocusEvent): void => {
      // A window that loses focus keeps its active element, and the user can type on.
      if (target !== document.activeElement) clearDraft(key);
    };
    document.addEventListener("focusout", handleFocusOut);
    return () => document.removeEventListener("focusout", handleFocusOut);
  }, [drafting, clearDraft, key]);
  if (state == null) {
    if (!optional) throw new Error(`Field state is null: ${String(path)}`);
    return null;
  }
  const preview = ctx.mode === "preview" ? true : undefined;
  const { draft, ...rest } = state;
  // Only a text field has a draft.
  const value = (draft ?? rest.value) as I;
  return {
    onChange: handleChange,
    setStatus: handleSetStatus,
    preview,
    ...rest,
    value,
  };
}) as UseField;

export interface UseFieldValue {
  <I>(path: deep.Target<I>, opts?: RequiredGetOptions & ContextOptions): I;
  <I>(path: deep.Target<I>, opts?: GetOptions & ContextOptions): I | null;
}

export interface UseFieldState {
  <I>(path: deep.Target<I>, opts?: RequiredGetOptions & ContextOptions): FieldState<I>;
  <I>(path: deep.Target<I>, opts?: GetOptions & ContextOptions): FieldState<I> | null;
}

/** Reads a field's value together with its status and required flag. */
export const useFieldState = (<I>(
  path: deep.Target<I>,
  opts?: GetOptions & ContextOptions,
): FieldState<I> | null => {
  const { get, bind } = useContext(opts?.ctx);
  const getSnapshot = () => get(path, opts);
  return useSyncExternalStore(bind, getSnapshot, getSnapshot);
}) as UseFieldState;

/** Reads a field's value, for rendering a field the caller does not edit. */
export const useFieldValue = (<I>(
  path: deep.Target<I>,
  opts?: GetOptions & ContextOptions,
): I | null => useFieldState(path, opts)?.value ?? null) as UseFieldValue;

/** @returns whether the field at the path passed its last validation. */
export const useFieldValid = (path: deep.Target<unknown>): boolean =>
  useFieldState(path, { optional: true })?.status?.variant === "success";

/**
 * Reads the statuses other than success at and under a path, each keyed by its path.
 * Re-renders the caller only when one of them changes.
 */
export const useStatuses = (
  target: deep.Target<unknown>,
  opts?: ContextOptions,
): Status.Crude[] => {
  const { bind, getStatuses } = useContext(opts?.ctx);
  const path = String(target);
  const cached = useRef<Status.Crude[]>([]);
  const getSnapshot = () => {
    const next = getStatuses().filter(
      ({ key }) => key != null && deep.pathsMatch(key, path),
    );
    if (array.equal(next, cached.current)) return cached.current;
    cached.current = next;
    return next;
  };
  return useSyncExternalStore(bind, getSnapshot, getSnapshot);
};

/**
 * Edits for a form field holding an array of keyed entries. Each edit names entries by
 * key, so it merges with a concurrent edit to another entry.
 */
export interface FieldListUtils<E extends record.Keyed<string>> {
  /** Appends entries, optionally re-sorting after. */
  push: (value: E | E[], sort?: compare.Comparator<E>) => void;
  /** Inserts entries at an index. */
  add: (value: E | E[], start: number) => void;
  /** Drops the named entries. @returns the keys that remain. */
  remove: (keys: E["key"] | E["key"][]) => E["key"][];
  /** Drops everything but the named entries. @returns the keys that remain. */
  keepOnly: (keys: E["key"] | E["key"][]) => E["key"][];
  /** Replaces the whole array. */
  set: (values: state.SetArg<E[]>) => void;
  value(): E[];
  sort?: (compareFn: compare.Comparator<E>) => void;
}

/** Builds {@link FieldListUtils} over a form context, outside of a React render. */
export const fieldListUtils = <E extends record.Keyed<string>>(
  ctx: ContextValue<any>,
  path: deep.Target<E[]>,
): FieldListUtils<E> => {
  type K = E["key"];
  const value = () => ctx.get(path).value;
  const keys = () => value().map(({ key }) => key);
  const insert = (entries: E[], after: K | undefined) =>
    entries.forEach((entry) => {
      ctx.insert(path, entry, after);
      after = entry.key;
    });
  // Moves each entry that is out of place, so an entry already in place is untouched.
  const reorder = (target: E[]) => {
    const current = keys();
    target.forEach(({ key }, i) => {
      if (current[i] === key) return;
      ctx.move(path, key, i === 0 ? undefined : target[i - 1].key);
      current.splice(current.indexOf(key), 1);
      current.splice(i, 0, key);
    });
  };
  // A path reads a list index before a key, so an entry is removed by its index. The
  // last entry goes first, which keeps the other indexes valid.
  const removeWhere = (drop: (key: K) => boolean) => {
    const entries = deep.widen<unknown[]>(path);
    ctx.batch(() => {
      for (let i = keys().length - 1; i >= 0; i--) {
        // A store can drop every entry that repeats a key at once, so read the list
        // again.
        const entry = value().at(i);
        if (entry != null && drop(entry.key)) ctx.remove(entries[i]);
      }
    });
    return keys();
  };
  return {
    value,
    add: (entries, start) =>
      ctx.batch(() => {
        const current = keys();
        const at = Math.min(start, current.length);
        insert(array.toArray(entries), at > 0 ? current[at - 1] : undefined);
      }),
    push: (entries, sort) =>
      ctx.batch(() => {
        insert(array.toArray(entries), keys().at(-1));
        if (sort != null) reorder(value().toSorted(sort));
      }),
    remove: (key) => {
      const dropped = new Set(array.toArray(key));
      return removeWhere((k) => dropped.has(k));
    },
    keepOnly: (key) => {
      const kept = new Set(array.toArray(key));
      return removeWhere((k) => !kept.has(k));
    },
    set: (values) => ctx.set(path, state.resolve(values, value())),
    sort: (compareFn) => ctx.batch(() => reorder(value().toSorted(compareFn))),
  };
};

/** @returns edits for an array field, without subscribing to its contents. */
export const useFieldListUtils = <E extends record.Keyed<string>>(
  path: deep.Target<E[]>,
  opts?: ContextOptions,
): FieldListUtils<E> => fieldListUtils(useContext(opts?.ctx), path);

export interface UseFieldListReturn<
  E extends record.Keyed<string>,
> extends FieldListUtils<E> {
  data: E["key"][];
}

/**
 * Binds an array field, returning its keys alongside the edits. Feed `data` straight
 * into a {@link List.Frame}.
 */
export const useFieldList = <E extends record.Keyed<string>>(
  path: deep.Target<E[]>,
  opts: ContextOptions = {},
): UseFieldListReturn<E> => {
  const ctx = useContext(opts?.ctx);
  const value = useFieldValue(path, opts);
  return { data: value.map(({ key }) => key), ...fieldListUtils(ctx, path) };
};
