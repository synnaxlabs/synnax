// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { net, numericTimeSpanZ, type patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/http/server/actions.gen";
import {
  authZ,
  healthCheckZ,
  readZ,
  type Server,
  writeZ,
} from "@/http/server/types.gen";
import { rack } from "@/rack";
import { tls } from "@/tls";

// The fields that path actions edit, checked for shape only. The Core validates them.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  transport: tls.transportZ,
  address: net.addressZ,
  basePath: z.string(),
  timeout: numericTimeSpanZ,
  maxConcurrentRequests: z.number(),
  auth: authZ,
  healthCheck: healthCheckZ,
  reads: readZ.array(),
  writes: writeZ.array(),
  group: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Server>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { server }) => actions.replace(state, server),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a server in order. Path actions edit every field but the key.
 * @throws {Error} if the server cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the server that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Server | undefined =>
  action.type === "create" ? action.create.server : undefined;
