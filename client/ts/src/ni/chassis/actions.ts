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
} from "@/ni/chassis/actions.gen";
import type { Chassis } from "@/ni/chassis/types.gen";
import { rack } from "@/rack";

// The fields that path actions edit, checked for shape only. The Core validates them.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  serial: z.string(),
  resourceName: z.string(),
  model: z.string(),
  group: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Chassis>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { chassis }) => actions.replace(state, chassis),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a chassis in order. Path actions edit every field but the key and
 * the status.
 * @throws {Error} if the chassis cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the chassis that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Chassis | undefined =>
  action.type === "create" ? action.create.chassis : undefined;
