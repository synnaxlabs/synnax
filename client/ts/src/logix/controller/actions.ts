// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { net, type patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/logix/controller/actions.gen";
import { type Controller, readZ, writeZ } from "@/logix/controller/types.gen";
import { rack } from "@/rack";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  address: net.addressZ,
  path: z.string(),
  reads: readZ.array(),
  writes: writeZ.array(),
  group: zod.nullToUndefined(z.string()),
  project: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Controller>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { controller }) => actions.replace(state, controller),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a controller in order. Path actions edit every field but the key
 * and the status.
 * @throws {Error} if the controller cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the controller that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Controller | undefined =>
  action.type === "create" ? action.create.controller : undefined;
