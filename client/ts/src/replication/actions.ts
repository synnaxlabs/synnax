// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { patch } from "@synnaxlabs/x";
import * as z from "zod";

import { actions } from "@/actions";
import { type Action, createReduceAll, type Handlers } from "@/replication/actions.gen";
import { type Rule, samplesZ } from "@/replication/types.gen";
import { resource } from "@/resource";

// The fields that path actions edit. The Core validates what they hold.
const documentZ = z.object({ except: resource.idZ.array(), samples: samplesZ });

const handlers: Handlers = {
  create: (state, { rule }) => actions.replace(state, rule),
  ...actions.createFieldHandlers(documentZ),
};

/**
 * Applies actions to a replication rule in order. Path actions edit only what the rule
 * leaves out and its samples.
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
