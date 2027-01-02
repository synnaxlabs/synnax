// Copyright 2027 Synnax Labs, Inc.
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
import {
  type Action,
  createReduceAll,
  type Handlers,
} from "@/replication/policy/actions.gen";
import { type Policy, sourceZ } from "@/replication/policy/types.gen";
import { samplesZ } from "@/replication/types.gen";

const documentZ = z.object({
  every: z.boolean(),
  cores: sourceZ.array(),
  samples: samplesZ,
} satisfies Record<Exclude<keyof Policy, "key" | "saved">, z.ZodType>);

const handlers: Handlers = {
  create: (state, { policy }) => actions.replace(state, policy),
  // Only the Core sends it, so nothing undoes it.
  saved: (state, { saved }) => {
    state.saved = saved;
    return { inverse: [], targets: ["saved"] };
  },
  ...actions.createFieldHandlers(documentZ),
};

/**
 * Applies actions to a replication policy in order. Path actions edit every field but
 * the key and the time of the save.
 * @throws {Error} if the policy cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/**
 * Converts an action from the camelCase form of the cached policy into the snake_case
 * form that the Core stores.
 */
export const encode = (state: Policy, action: Action): Action =>
  action.type === "create" || action.type === "saved"
    ? action
    : patch.camelToSnake(action, { schema: documentZ, data: state });

/** @returns the policy that a create action carries, or undefined for other actions. */
export const createOf = (action: Action): Policy | undefined =>
  action.type === "create" ? action.create.policy : undefined;
