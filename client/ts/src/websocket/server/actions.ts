// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { http, net, type patch, zod } from "@synnaxlabs/x";
import type { Draft } from "immer";
import * as z from "zod";

import { actions } from "@/actions";
import { httpAuth } from "@/http/auth";
import { rack } from "@/rack";
import { tls } from "@/tls";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/websocket/server/actions.gen";
import { type Server, serverZ } from "@/websocket/server/types.gen";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  transport: tls.transportZ,
  address: net.addressZ.extend({ port: zod.nullToUndefined(zod.uint16.min(1)) }),
  path: http.pathZ,
  query: http.queryParamZ.array(),
  auth: httpAuth.authZ,
  headers: http.headerZ.array(),
  maxMessageSize: z.number(),
  reads: serverZ.shape.reads,
  writes: serverZ.shape.writes,
  group: zod.nullToUndefined(z.string()),
  project: zod.nullToUndefined(z.string()),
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
