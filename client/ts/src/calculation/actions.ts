// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { type patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
  setExpression,
} from "@/calculation/actions.gen";
import { type Calculation, operationZ } from "@/calculation/types.gen";
import { channel } from "@/channel";

// The fields that path actions edit, checked for shape only. The Core validates them,
// and sets the reads from each compile, and the units at the first unit of a channel.
const documentZ = z.object({
  expression: z.string(),
  operations: operationZ.array(),
  primary: zod.nullToUndefined(channel.keyZ),
  reads: channel.keyZ.array(),
  units: channel.unitUseZ.array(),
});

const applyPath = (state: Draft<Calculation>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { calculation }) => actions.replace(state, calculation),
  setExpression: (state, { expression }) => {
    const prev = state.expression;
    if (prev === expression) return actions.NO_OP_RESULT;
    state.expression = expression;
    return { inverse: [setExpression({ expression: prev })], targets: ["expression"] };
  },
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a calculation in order. Path actions edit the expression, the
 * operations, the primary, the reads, and the units.
 * @throws {Error} if the calculation cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the calculation that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Calculation | undefined =>
  action.type === "create" ? action.create.calculation : undefined;
