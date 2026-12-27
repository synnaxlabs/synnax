// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { patch } from "@synnaxlabs/x";
import type { Draft } from "immer";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/scale/actions.gen";
import { type Scale, scaleZ } from "@/scale/types.gen";

const documentZ = scaleZ.pick({
  name: true,
  inputUnit: true,
  outputUnit: true,
  curve: true,
  serialNumber: true,
  calibrated: true,
  due: true,
  project: true,
});

const applyPath = (state: Draft<Scale>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { scale }) => actions.replace(state, scale),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a scale in order. Path actions never edit its key or its uses.
 * @throws {Error} if the scale cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/**
 * Converts an action from the camelCase form of the cached scale into the snake_case
 * form that the Core stores.
 */
export const encode = (state: Scale, action: Action): Action =>
  action.type === "create"
    ? action
    : patch.camelToSnake(action, { schema: documentZ, data: state });

/** @returns the scale that a create action carries, or undefined for others. */
export const createOf = (action: Action): Scale | undefined =>
  action.type === "create" ? action.create.scale : undefined;
