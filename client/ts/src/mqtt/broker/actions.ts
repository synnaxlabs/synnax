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
} from "@/mqtt/broker/actions.gen";
import {
  type Broker,
  brokerZ,
  edgeCommandZ,
  readZ,
  writeZ,
} from "@/mqtt/broker/types.gen";
import { rack } from "@/rack";

// The fields that path actions edit, checked for shape only. The Core validates them.
// A remove resets a defaulted field, so those fields keep the defaults of the broker.
const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  host: z.string(),
  port: z.number().optional(),
  transport: brokerZ.shape.transport,
  auth: brokerZ.shape.auth,
  clientId: z.string().optional(),
  keepAlive: brokerZ.shape.keepAlive,
  sparkplug: brokerZ.shape.sparkplug,
  reads: readZ.array(),
  writes: writeZ.array(),
  edgeCommands: edgeCommandZ.array(),
});

const applyPath = (state: Draft<Broker>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { broker }) => actions.replace(state, broker),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a broker in order. Path actions edit every field but the key and
 * the status.
 * @throws {Error} if the broker cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the broker that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Broker | undefined =>
  action.type === "create" ? action.create.broker : undefined;
