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
import {
  type Action,
  createReduceAll,
  type HandlerResult,
  type Handlers,
} from "@/serial/port/actions.gen";
import { lineZ, type Port, portZ } from "@/serial/port/types.gen";

const documentZ = z.object({
  rack: rack.keyZ,
  name: z.string(),
  path: z.string(),
  line: lineZ,
  reads: portZ.shape.reads,
  writes: portZ.shape.writes,
  group: zod.nullToUndefined(z.string()),
  project: zod.nullToUndefined(z.string()),
});

const applyPath = (state: Draft<Port>, action: patch.Action): HandlerResult =>
  actions.applyField(state, action, documentZ);

const handlers: Handlers = {
  create: (state, { port }) => actions.replace(state, port),
  ...actions.createPathHandlers(applyPath),
};

/**
 * Applies actions to a port in order. Path actions edit every field but the key.
 * @throws {Error} if the port cannot hold an action, such as a set of its key.
 */
export const reduceAll = createReduceAll(handlers);

/** @returns the port that a create action carries, or undefined otherwise. */
export const createOf = (action: Action): Port | undefined =>
  action.type === "create" ? action.create.port : undefined;
