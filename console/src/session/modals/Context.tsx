// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { resource } from "@synnaxlabs/client";
import { context } from "@synnaxlabs/lyra/context";
import { id, type record } from "@synnaxlabs/x";
import {
  type ComponentType,
  type PropsWithChildren,
  type ReactElement,
  type ReactNode,
  useState,
  useSyncExternalStore,
} from "react";

/**
 * Prop names a modal's params may not use. Params are spread directly into the content
 * component's props, so they follow React's prop rules: React consumes `key` and `ref`
 * without them ever reaching the component, and `close` would be shadowed by the
 * injected close callback. Name key-like params semantically instead (`userKey`,
 * `rangeKey`).
 */
export type ReservedParams = object & {
  key?: never;
  ref?: never;
  close?: never;
};

/**
 * The props handed to every modal content component: the modal's typed params spread
 * alongside a single close callback. Calling close with a result resolves the caller's
 * promise (for prompts); calling it with no argument dismisses without a result.
 */
export type ContentProps<
  Params extends ReservedParams = record.Empty,
  Result = unknown,
> = Omit<Params, "close"> & {
  close: (result?: Result) => void;
};

/** A component that renders a modal's content of a particular params/result type. */
export type Content<
  Params extends ReservedParams = record.Empty,
  Result = unknown,
> = ComponentType<ContentProps<Params, Result>>;

/** Resolves true to let a modal close, or false to keep it open. */
export type Guard = () => Promise<boolean>;

/**
 * A single open modal. Its closures bind the modal's params and result type at push
 * time, so the stack holds modals of every type. Closures cannot live in Redux.
 */
export interface Entry {
  /** A unique identity for the open modal. */
  key: string;
  /** Renders the modal's content with its bound params and close callback. */
  render: () => ReactNode;
  /**
   * Dismisses the modal, resolving its caller with null. Does nothing while busy. With
   * a guard, it dismisses only when the guard resolves true.
   * @returns whether the modal closed.
   */
  dismiss: () => Promise<boolean>;
  /** Marks the modal busy or idle. */
  setBusy: (busy: boolean) => void;
  /** Sets the guard that a dismiss asks first, or removes it. */
  setGuard: (guard: Guard | undefined) => void;
  /** Sets the resources whose state the modal shows. */
  setShown: (ids: resource.ID[]) => void;
  /** @returns whether the modal shows the state of the resource. */
  isShowing: (id: resource.ID) => boolean;
}

type Listener = () => void;

/**
 * An in-memory, per-window stack of open modals. Created once by {@link Context} and
 * read via {@link useStore}. The store is both a React external store (via
 * {@link subscribe}/{@link getState}) and imperatively readable (via {@link isAnyOpen})
 * for event-handler consumers that cannot use hooks.
 */
export class Store {
  private stack: readonly Entry[] = [];
  private readonly listeners = new Set<Listener>();

  getState = (): readonly Entry[] => this.stack;

  subscribe = (listener: Listener): (() => void) => {
    this.listeners.add(listener);
    return () => this.listeners.delete(listener);
  };

  /** isAnyOpen reports whether at least one modal is currently open in this window. */
  isAnyOpen = (): boolean => this.stack.length > 0;

  /** isShowing reports whether an open modal of this window shows the resource. */
  isShowing = (id: resource.ID): boolean => this.stack.some((e) => e.isShowing(id));

  private emit(next: readonly Entry[]): void {
    this.stack = next;
    for (const l of this.listeners) l();
  }

  /**
   * push opens a modal that renders Component with the given params bound, appending it
   * to the top of the stack. resolve settles the caller's promise: it receives the
   * result the content passes to close, or null on dismissal.
   */
  push<Params extends ReservedParams, Result>(
    Component: Content<Params, Result>,
    params: Params | undefined,
    resolve: (result: Result | null) => void,
  ): void {
    const key = id.create();
    // params is only absent when every field is optional (see optional.Arg in the
    // factory), so an empty object is a valid Params.
    const bound = params ?? ({} as Params);
    let busy = false;
    let guard: Guard | undefined;
    let shown: resource.ID[] = [];
    const settle = (result?: Result): void => {
      this.emit(this.stack.filter((e) => e.key !== key));
      resolve(result ?? null);
    };
    const entry: Entry = {
      key,
      render: () => <Component {...bound} close={settle} />,
      dismiss: async () => {
        if (busy) return false;
        if (guard != null && !(await guard())) return false;
        settle();
        return true;
      },
      setBusy: (next) => {
        busy = next;
      },
      setGuard: (next) => {
        guard = next;
      },
      setShown: (next) => {
        shown = next;
      },
      isShowing: (id) =>
        shown.some(({ type, key }) => type === id.type && key === id.key),
    };
    this.emit([...this.stack, entry]);
  }

  /** closeTop dismisses the topmost open modal unless it is busy. */
  closeTop(): void {
    void this.stack.at(-1)?.dismiss();
  }

  /** clear dismisses every open modal, busy and guarded ones included. */
  clear(): void {
    for (const e of this.stack) {
      e.setBusy(false);
      e.setGuard(undefined);
      void e.dismiss();
    }
  }
}

const [BaseContext, useStore] = context.create<Store>({
  displayName: "Modal.StoreContext",
  providerName: "Modal.StoreProvider",
});

export { useStore };

/**
 * Context creates the modal store of a window and provides it to its descendants. Mount
 * it once near the root of each window.
 */
export const Context = ({ children }: PropsWithChildren): ReactElement => {
  const [store] = useState(() => new Store());
  return <BaseContext value={store}>{children}</BaseContext>;
};

/** useStack subscribes to and returns the current modal stack. */
export const useStack = (): readonly Entry[] => {
  const store = useStore("useStack");
  return useSyncExternalStore(store.subscribe, store.getState);
};
