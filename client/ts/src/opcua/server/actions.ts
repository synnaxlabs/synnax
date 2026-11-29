// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import type { patch } from "@synnaxlabs/x";
import type { Draft } from "immer";
import { z } from "zod";

import { actions } from "@/actions";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/opcua/server/actions.gen";
import {
  connectionZ,
  readZ,
  type Server,
  unresolvedZ,
  writeZ,
} from "@/opcua/server/types.gen";
import { rack } from "@/rack";

// The fields that path actions edit, checked for shape only. The Core validates them.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  connection: connectionZ,
  reads: readZ.array(),
  writes: writeZ.array(),
  unresolved: unresolvedZ.array(),
});

const applyPath = (state: Draft<Server>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { server }) => actions.replace(state, server),
  // The Core refuses a pin that does not match the stored server, so only an echo of a
  // pin it applied reaches the cache.
  pin: (state, { certificate }) => {
    const { security } = state.connection;
    if (security.mode === "none") return actions.NO_OP_RESULT;
    security.serverTrust = { type: "pinned", certificate };
    return { inverse: [], targets: ["connection"] };
  },
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a server in order. Path actions edit every field but the key and
 * the status.
 * @throws {Error} if the server cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the server that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Server | undefined =>
  action.type === "create" ? action.create.server : undefined;
