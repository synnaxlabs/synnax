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
} from "@/can/bus/actions.gen";
import { type Bus, busZ } from "@/can/bus/types.gen";
import { rack } from "@/rack";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  adapter: busZ.shape.adapter,
  bitrate: busZ.shape.bitrate,
  fd: zod.nullToUndefined(busZ.shape.fd),
  listenOnly: busZ.shape.listenOnly,
  reads: busZ.shape.reads,
  writes: busZ.shape.writes,
  project: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Bus>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { bus }) => actions.replace(state, bus),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a bus in order. Path actions edit every field but the key.
 * @throws {Error} if the bus cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the bus that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Bus | undefined =>
  action.type === "create" ? action.create.bus : undefined;
