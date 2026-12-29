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
} from "@/opcua/server/actions.gen";
import {
  connectionZ,
  readZ,
  type Server,
  type Trust,
  unresolvedZ,
  writeZ,
} from "@/opcua/server/types.gen";
import { rack } from "@/rack";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  connection: connectionZ,
  reads: readZ.array(),
  writes: writeZ.array(),
  unresolved: unresolvedZ.array(),
  group: zod.nullToUndefined(z.string()),
  project: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Server>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

// The Core refuses a trust action on a connection without security.
const setTrust = (state: Draft<Server>, trust: Trust): HandlerResult => {
  const { security } = state.connection;
  if (security.mode === "none") return actions.NO_OP_RESULT;
  security.serverTrust = trust;
  return { inverse: [], targets: ["connection"] };
};

const handlers: Handlers = {
  create: (state, { server }) => actions.replace(state, server),
  // The Core refuses a pin that does not match the stored server, so only an echo of a
  // pin it applied reaches the cache.
  pin: (state, { certificate, unconfirmed }) => {
    const { security } = state.connection;
    // A late unconfirmed pin never undoes the confirmation of a person.
    if (
      unconfirmed &&
      security.mode !== "none" &&
      security.serverTrust.type === "pinned" &&
      security.serverTrust.certificate === certificate
    )
      return actions.NO_OP_RESULT;
    return setTrust(state, { type: "pinned", certificate, unconfirmed });
  },
  disableValidation: (state) => setTrust(state, { type: "validation_disabled" }),
  resetTrust: (state) => setTrust(state, { type: "first_use" }),
  resolve: (state, { key, from, node, endpoint }) => {
    const i = state.unresolved.findIndex((u) => u.key === key);
    if (
      i < 0 ||
      state.unresolved[i].node !== from ||
      state.connection.endpoint !== endpoint
    )
      return actions.NO_OP_RESULT;
    const [binding] = state.unresolved.splice(i, 1);
    if (binding.kind === "read") {
      const { kind: _, ...read } = binding;
      state.reads.push({ ...read, node });
      return { inverse: [], targets: ["unresolved", "reads"] };
    }
    const { kind: _, ...write } = binding;
    state.writes.push({ ...write, node });
    return { inverse: [], targets: ["unresolved", "writes"] };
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
