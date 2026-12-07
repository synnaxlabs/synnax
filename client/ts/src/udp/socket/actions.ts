// Copyright 2026 Synnax Labs, Inc.
//
// Use of this software is governed by the Business Source License included in the file
// licenses/BSL.txt.
//
// As of the Change Date specified in that file, in accordance with the Business Source
// License, use of this software will be governed by the Apache License, Version 2.0,
// included in the file licenses/APL.txt.

import { net, type patch } from "@synnaxlabs/x";
import type { Draft } from "immer";
import { z } from "zod";

import { actions } from "@/actions";
import { rack } from "@/rack";
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/udp/socket/actions.gen";
import { readChannelsZ, type Socket, writeChannelZ } from "@/udp/socket/types.gen";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  local: net.bindAddressZ,
  remote: net.endpointZ.optional(),
  reads: z.record(z.string(), readChannelsZ),
  writes: z.record(z.string(), writeChannelZ),
});

const applyPath = (state: Draft<Socket>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { socket }) => actions.replace(state, socket),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a socket in order. Path actions edit every field but the key.
 * @throws {Error} if the socket cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the socket that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Socket | undefined =>
  action.type === "create" ? action.create.socket : undefined;
