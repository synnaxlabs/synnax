// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { Action as BaseAction, UnknownAction } from "@reduxjs/toolkit";

import type { Action } from "@/state";

const DRIFT_ACTION_INDICATOR = "DA@";
const DRIFT_PREFIX_SPLITTER = "://";

const sugarType = (type: string, emitter: string): string =>
  DRIFT_ACTION_INDICATOR.concat(emitter, DRIFT_PREFIX_SPLITTER, type);

const desugarType = (type: string): [string, string] => {
  if (!type.startsWith(DRIFT_ACTION_INDICATOR)) return [type, ""];
  const end = type.indexOf(DRIFT_PREFIX_SPLITTER);
  if (end === -1) return [type, ""];
  return [
    type.slice(end + DRIFT_PREFIX_SPLITTER.length),
    type.slice(DRIFT_ACTION_INDICATOR.length, end),
  ];
};

/**
 * Sugars an action, embedding the window label in the type.
 *
 * @returns - The sugared action.
 */
export const sugar = <A extends BaseAction = UnknownAction>(
  action: A,
  emitter: string,
): A => ({
  ...action,
  type: sugarType(action.type, emitter),
});

/**
 * @returns - {
 *    emitted: Whether the action was emitted by another window.
 *    emitter: The label of the window that emitted the action.
 *    action: The desugared action.
 * }
 */
export const desugar = <A extends BaseAction = UnknownAction>(
  action: A | Action,
): {
  emitted: boolean;
  emitter: string;
  action: A | Action;
} => {
  const [type, emitter] = desugarType(action.type);
  return {
    emitted: emitter != null && emitter.length > 0,
    emitter,
    action: { ...action, type },
  };
};
