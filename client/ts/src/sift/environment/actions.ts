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
import { rack } from "@/rack";
import { secret } from "@/secret";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/sift/environment/actions.gen";
import { type Environment, transportZ } from "@/sift/environment/types.gen";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  handle: z.string(),
  address: z.object({ host: z.string(), port: zod.nullToUndefined(zod.uint16.min(1)) }),
  transport: transportZ,
  apiKey: zod.nullToUndefined(secret.keyZ),
  group: zod.nullToUndefined(z.string()),
  project: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Environment>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { environment }) => actions.replace(state, environment),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to an environment in order. Path actions edit every field but the
 * key.
 * @throws {Error} if the environment cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the environment that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Environment | undefined =>
  action.type === "create" ? action.create.environment : undefined;
