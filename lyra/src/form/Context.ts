// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { deep, destructor } from "@synnaxlabs/x";
import type { z } from "zod";

import { context } from "@/context";
import type { FieldState, GetOptions, RequiredGetOptions } from "@/form/state";
import type { Entry } from "@/form/store";
import type { Status } from "@/status";

export interface RemoveFunc {
  (path: deep.Target<unknown>): void;
}

export interface InsertFunc {
  <E extends Entry>(path: deep.Target<E[]>, value: NoInfer<E>, after?: string): void;
}

export interface MoveFunc {
  (path: deep.Target<unknown[]>, key: string, after?: string): void;
}

/** Options for {@link SetFunc}. */
export interface SetOptions {
  /** Whether to call the form's `onChange`. Defaults to true. */
  notifyOnChange?: boolean;
  /** Whether the write counts as a user edit. Defaults to true. */
  markTouched?: boolean;
  /**
   * Whether the user is still typing the value. The field then keeps showing the text
   * as typed when the form trims it. Defaults to false.
   */
  typing?: boolean;
}

export interface SetFunc {
  <V>(path: deep.Target<V>, value: NoInfer<V>, options?: SetOptions): void;
}

export interface GetFunc {
  <V>(path: deep.Target<V>, opts?: RequiredGetOptions): FieldState<V>;
  <V>(path: deep.Target<V>, opts?: GetOptions): FieldState<V> | null;
}

export interface Listener {
  (): void;
}

export interface BindFunc {
  (props: Listener): destructor.Destructor;
}

/** Options for {@link ContextValue.focus}. */
export interface FocusOptions {
  /** Returns false instead of throwing when nothing takes focus. */
  optional?: boolean;
  /** Takes focus only at the path itself, never through a handler above it. */
  exact?: boolean;
}

/** Whether the form takes edits, or renders flat and inert. */
export type Mode = "normal" | "preview";

/** The form API. Every field hook and component reads it from context. */
export interface ContextValue<Z extends z.ZodType = z.ZodType> {
  mode: Mode;
  /** Subscribes to every change in the form, returning the unsubscribe. */
  bind: BindFunc;
  /** Writes the value at a dot-separated path, validating and notifying. */
  set: SetFunc;
  /** Reads the state at a path: its value, status, and whether it is required. */
  get: GetFunc;
  /** Restores the initial values, or the given ones. */
  reset: (values?: z.infer<Z>) => void;
  /** Removes the object field or the keyed list entry at the path. */
  remove: RemoveFunc;
  /**
   * Inserts an entry into the keyed list at the path, after the entry with the key
   * `after`. An absent `after` inserts first, and one that names no entry inserts last.
   */
  insert: InsertFunc;
  /** Moves the entry with the key after the entry with the key `after`, as insert. */
  move: MoveFunc;
  /**
   * Runs the edits that the function makes with one validation and one notification.
   * `onChange` still runs once for each edit.
   */
  batch: (fn: () => void) => void;
  /** Reads the whole value tree. It does not re-render the caller. */
  value: () => z.infer<Z>;
  /** Validates the whole form, or one subtree, writing statuses onto the fields. */
  validate: (path?: deep.Target<unknown>) => boolean;
  validateAsync: (path?: deep.Target<unknown>) => Promise<boolean>;
  has: (path: deep.Target<unknown>) => boolean;
  /** Makes the field show its saved value in place of {@link FieldState.draft}. */
  clearDraft: (path: deep.Target<unknown>) => void;
  setStatus: (path: deep.Target<unknown>, status: Status.Crude) => void;
  /** Clears the status at the path, leaving the statuses at other paths. */
  clearStatus: (path: deep.Target<unknown>) => void;
  clearStatuses: () => void;
  /**
   * Adds a schema that validates the value at the path with every validation. Its
   * issues show on the fields they name, touched or not, but never make the form
   * invalid. The schema must parse synchronously.
   *
   * @returns a function that removes the check.
   */
  addCheck: (path: deep.Target<unknown>, schema: z.ZodType) => destructor.Destructor;
  /**
   * Asks the part of the form that shows the path to take focus: a handler at the path,
   * else a status display at the path, else the nearest handler above the path unless
   * the call is exact. A handler decides what focus means: a select can open its list,
   * and a list can select the entry that the path names.
   *
   * @returns whether a handler or a status display took focus.
   * @throws {Error} if nothing takes focus and the call is not optional.
   */
  focus: (path: deep.Target<unknown>, opts?: FocusOptions) => boolean;
  /**
   * Runs the handler with the path that {@link ContextValue.focus} names, when the
   * handler is the one that takes it. A later handler for the same path replaces it.
   *
   * @returns a function that removes the handler.
   */
  addFocusHandler: (
    path: deep.Target<unknown>,
    handler: (path: string) => void,
  ) => destructor.Destructor;
  /**
   * Adds a status display: a part of the form that shows the status at the path, so
   * {@link ContextValue.focus} finds it.
   *
   * @returns a function that removes the status display.
   */
  addStatusDisplay: (path: deep.Target<unknown>) => destructor.Destructor;
  /** Takes the current values as the baseline, clearing the touched flag. */
  setCurrentStateAsInitialValues: () => void;
  getStatuses: () => Status.Status[];
}

const [Context, useCtx] = context.create<ContextValue | null>({
  defaultValue: null,
  displayName: "Form.Context",
});
export { Context };

/**
 * @returns the enclosing form's {@link ContextValue}, or the override when one is
 * given.
 * @throws {Error} if there is neither an enclosing form nor an override.
 */
export const useContext = <Z extends z.ZodType = z.ZodType>(
  override?: ContextValue<Z>,
  funcName: string = "Form.useContext",
): ContextValue<Z> => {
  const internal = useCtx();
  if (internal == null && override == null)
    throw new Error(`${funcName} must be used within a Form context value`);
  return override ?? (internal as unknown as ContextValue<Z>);
};
