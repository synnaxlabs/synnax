// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { patch, TimeSpan, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import { label } from "@/label";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/retention/actions.gen";
import type { Rule } from "@/retention/types.gen";

// The fields that path actions edit. It checks shape but not validity: the Core
// validates, and a form holds an invalid value unsent while the cache shows it.
const documentZ = z.object({
  keep: zod.nullToUndefined(TimeSpan.z),
  keepLonger: z
    .object({
      label: zod.nullToUndefined(label.keyZ),
      keep: zod.nullToUndefined(TimeSpan.z),
    })
    .array(),
});

const applyPath = (state: Draft<Rule>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { rule }) => actions.replace(state, rule),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a retention rule in order. Path actions edit only its times.
 * @throws {Error} if the rule cannot hold an action, such as a set of its target.
 */
export const reduceAll = createReduceAll(handlers);

/**
 * Converts an action from the camelCase form of the cached rule into the snake_case
 * form that the Core stores.
 */
export const encode = (state: Rule, action: Action): Action =>
  action.type === "create"
    ? action
    : patch.camelToSnake(action, { schema: documentZ, data: state });

/** @returns the rule that a create action carries, or undefined for other actions. */
export const createOf = (action: Action): Rule | undefined =>
  action.type === "create" ? action.create.rule : undefined;
