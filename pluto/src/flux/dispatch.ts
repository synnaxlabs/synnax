// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import {
  type actions,
  type query,
  ReversalTooLargeError,
  type Synnax as Client,
  TooLargeError,
} from "@synnaxlabs/client";
import { Status } from "@synnaxlabs/lyra/status";
import type { record } from "@synnaxlabs/x";
import { useSyncExternalStore } from "react";

import { type ErrorResult, errorResult } from "@/flux/result";
import { Synnax } from "@/synnax";

/** One or more actions aimed at the document with the given key. */
export interface DispatchInput<Key extends record.Key, Action> {
  key: Key;
  actions: Action | Action[];
}

const INERT_TX: actions.Transaction<unknown> = {
  add: () => {},
  commit: async () => false,
  abort: () => {},
  settled: async () => {},
};

/** Params for {@link createDispatch}. */
export interface CreateDispatchParams<
  Key extends record.Key,
  State extends query.Data,
  Action,
> {
  /** Selects the domain's dispatch surface off the client. */
  domain: (client: Client) => actions.Domain<Key, State, Action>;
  /**
   * Rewrites an action batch against the current document before replay and
   * send. Lives here rather than in the domain client when the rewrite needs
   * visualization-layer context (e.g. diagram geometry).
   */
  preprocess?: actions.Preprocess<State, Action>;
  /** Names what a user changed too much of at once, and what to do instead. */
  tooLarge?: TooLargeText;
  /** Writes to the Core of the window, also inside a linked provider. */
  onWindow?: boolean;
}

type TooLargeText = Required<Pick<Status.NotificationSpec, "message" | "description">>;

const TOO_LARGE: TooLargeText = {
  message: "Change is too large to save",
  description: "Make the change in smaller steps.",
};

// failure builds the error status of an operation. The sizes of a request that is too
// large stay in the details, since they tell the user nothing to do.
const failure = (
  op: string,
  error: unknown,
  tooLarge: TooLargeText,
): ErrorResult["status"] => {
  const { status } = errorResult(op, error);
  return TooLargeError.matches(error) ? { ...status, ...tooLarge } : status;
};

const tooLargeTo = (side: "undo" | "redo"): TooLargeText => ({
  message: `Failed to ${side} change`,
  description: `The change is too large to ${side} with your other edits. Try again.`,
});

// reversalFailure builds the error status of an undo or a redo. The changes below one
// on the undo stack are older, and those below one on the redo stack are later.
const reversalFailure = (
  side: "undo" | "redo",
  error: unknown,
): ErrorResult["status"] => {
  const status = failure(`${side} change`, error, tooLargeTo(side));
  if (!ReversalTooLargeError.matchExact(error)) return status;
  const sentences = [
    `The change is too large to ${side}, so the document stays as it is.`,
  ];
  if (error.droppedOthers)
    sentences.push(
      side === "undo"
        ? "Older changes to the same parts can no longer be undone."
        : "Later changes to the same parts can no longer be redone.",
    );
  if (error.othersLeft) sentences.push(`You can still ${side} other changes.`);
  return { ...status, description: sentences.join(" ") };
};

/** Return value for the `useDispatch` hook. */
export interface UseDispatchReturn<Key extends record.Key, Action> {
  /** Applies actions and reports a failure as an error status. */
  dispatch: (input: DispatchInput<Key, Action>) => void;
  /** Applies actions and resolves to whether they committed. */
  dispatchAsync: (input: DispatchInput<Key, Action>) => Promise<boolean>;
  /**
   * Groups actions so undo takes them back as one step.
   * @throws {NotCachedError} if the document is not cached.
   */
  beginTransaction: (input: { key: Key; kind?: string }) => actions.Transaction<Action>;
}

/** Return value for the `useUndo` hook. */
export interface UseUndoReturn {
  undo: () => void;
  canUndo: boolean;
}

/** Return value for the `useRedo` hook. */
export interface UseRedoReturn {
  redo: () => void;
  canRedo: boolean;
}

/** The hooks {@link createDispatch} builds for one domain. */
export interface CreateDispatchReturn<Key extends record.Key, Action> {
  useDispatch: () => UseDispatchReturn<Key, Action>;
  useUndo: (params: { key: Key }) => UseUndoReturn;
  useRedo: (params: record.Keyed<Key>) => UseRedoReturn;
  useSingleDispatch: (params: record.Keyed<Key>) => (action: Action | Action[]) => void;
}

/**
 * Builds the dispatch, undo, and redo hooks for one editable document domain. Call it
 * once per domain, at module scope.
 */
export const createDispatch = <
  Key extends record.Key,
  State extends query.Data,
  Action,
>({
  domain,
  preprocess,
  tooLarge = TOO_LARGE,
  onWindow = false,
}: CreateDispatchParams<Key, State, Action>): CreateDispatchReturn<Key, Action> => {
  const useCanReverse = ({
    key,
    side,
  }: {
    key: Key;
    side: "undo" | "redo";
  }): boolean => {
    const client = Synnax.useOn(onWindow);
    const subscribe = (onStoreChange: () => void) => {
      if (client == null) return () => {};
      return domain(client).onUndoStateChange(onStoreChange, key);
    };
    const getSnapshot = () => {
      if (client == null) return false;
      const d = domain(client);
      return side === "undo" ? d.hasUndo(key) : d.hasRedo(key);
    };
    return useSyncExternalStore(subscribe, getSnapshot);
  };

  const useDispatch = () => {
    const client = Synnax.useOn(onWindow);
    const addStatus = Status.useAdder();

    const dispatchAsync = async (
      input: DispatchInput<Key, Action>,
    ): Promise<boolean> => {
      if (client == null) return false;
      try {
        return await domain(client).dispatch(input.key, input.actions, {
          preprocess,
        });
      } catch (e) {
        addStatus(failure("apply changes", e, tooLarge));
        return false;
      }
    };

    const dispatch = (input: DispatchInput<Key, Action>) => void dispatchAsync(input);

    const beginTransaction = (input: {
      key: Key;
      kind?: string;
    }): actions.Transaction<Action> => {
      if (client == null) return INERT_TX;
      const tx = domain(client).beginTransaction(input.key, input.kind);
      return {
        ...tx,
        // The substrate rolls back before rethrowing; surface the error to
        // the user and preserve the resolve-false contract for callers.
        commit: async (opts) => {
          try {
            return await tx.commit(opts);
          } catch (e) {
            addStatus(failure("apply changes", e, tooLarge));
            return false;
          }
        },
      };
    };

    return { dispatch, dispatchAsync, beginTransaction };
  };

  const useUndo = ({ key }: { key: Key }) => {
    const client = Synnax.useOn(onWindow);
    const addStatus = Status.useAdder();
    const canUndo = useCanReverse({ key, side: "undo" });
    const undo = () => {
      if (client == null) return;
      domain(client)
        .undo(key)
        .catch((e: unknown) => addStatus(reversalFailure("undo", e)));
    };
    return { undo, canUndo };
  };

  const useRedo = ({ key }: record.Keyed<Key>) => {
    const client = Synnax.useOn(onWindow);
    const addStatus = Status.useAdder();
    const canRedo = useCanReverse({ key, side: "redo" });
    const redo = () => {
      if (client == null) return;
      domain(client)
        .redo(key)
        .catch((e: unknown) => addStatus(reversalFailure("redo", e)));
    };
    return { redo, canRedo };
  };

  const useSingleDispatch = ({
    key,
  }: record.Keyed<Key>): ((action: Action | Action[]) => void) => {
    const { dispatch } = useDispatch();
    return (actions: Action | Action[]) => dispatch({ key, actions });
  };

  return { useDispatch, useUndo, useRedo, useSingleDispatch };
};
